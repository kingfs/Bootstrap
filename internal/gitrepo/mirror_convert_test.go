package gitrepo

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingfs/Bootstrap/internal/config"
	"github.com/kingfs/Bootstrap/pkg/cmdx"
)

// convertFixture 建一个 bare 上游 + 一个普通 clone；origin 用 file://localhost
// 既是 git 能读的本地地址，也能被 parseRemote 当成带 host 的上游 URL。
type convertFixture struct {
	runner     *cmdx.Runner
	git        func(...string) string
	upstream   string
	originURL  string
	source     string
	mirrorRoot string
	cfg        *config.Config
	mgr        *Manager
}

func newConvertFixture(t *testing.T, root, name string) *convertFixture {
	t.Helper()
	runner, git := mirrorTestEnv(t, root)
	upstream := filepath.Join(root, name+"-upstream.git")
	git("init", "--bare", "--initial-branch=main", upstream)
	seed := filepath.Join(root, name+"-seed")
	git("init", "--initial-branch=main", seed)
	git("-C", seed, "config", "user.name", "Test")
	git("-C", seed, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", seed, "add", "a.txt")
	git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "upstream one")
	git("-C", seed, "branch", "feature")
	git("-C", seed, "tag", "v1")
	originURL := "file://localhost" + upstream
	git("-C", seed, "remote", "add", "origin", originURL)
	git("-C", seed, "push", "origin", "main", "feature", "v1")

	source := filepath.Join(root, "src", name)
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	git("clone", originURL, source)
	git("-C", source, "config", "user.name", "Test")
	git("-C", source, "config", "user.email", "test@example.invalid")

	mirrorRoot := filepath.Join(root, "mirrors")
	cfg := config.Defaults()
	cfg.Mirror.Root = mirrorRoot
	cfg.Mirror.LFS = "never"
	// file://localhost 的上游，owner 是临时目录的绝对路径，因此需要把 localhost
	// 当子组站点并给足层数，后续 sync 才能发现 mirror。
	cfg.Repo.Scan = config.ScanConfig{Depth: 2, SubgroupHosts: []string{"localhost"}, SubgroupDepth: 8}
	cfg.Repo.Hosts = []string{"localhost"}
	mgr := NewManager(&cfg, runner)
	return &convertFixture{
		runner: runner, git: git, upstream: upstream, originURL: originURL,
		source: source, mirrorRoot: mirrorRoot, cfg: &cfg, mgr: mgr,
	}
}

func (f *convertFixture) opts() MirrorConvertOptions {
	return MirrorConvertOptions{Root: f.mirrorRoot, LFS: "never"}
}

func TestMirrorConvertMovesObjectsAndSyncsFromUpstream(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "demo")
	ctx := context.Background()

	// 记录一个对象文件的 inode：转换是 rename .git，不是重新下载/复制对象。
	objFile := ""
	_ = filepath.WalkDir(filepath.Join(f.source, ".git", "objects"), func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && objFile == "" {
			objFile = path
		}
		return nil
	})
	if objFile == "" {
		t.Fatal("no object file in source clone")
	}
	beforeInfo, err := os.Stat(objFile)
	if err != nil {
		t.Fatal(err)
	}

	plans, err := f.mgr.PlanMirrorConversions(ctx, []string{f.source}, f.opts())
	if err != nil {
		t.Fatalf("PlanMirrorConversions: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != MirrorConvertConvert {
		t.Fatalf("plans = %+v", plans)
	}
	target := plans[0].Target
	if !strings.HasSuffix(target, "upstream.git") || !strings.HasPrefix(target, f.mirrorRoot+string(filepath.Separator)) {
		t.Fatalf("unexpected target: %s", target)
	}

	results, err := f.mgr.ApplyMirrorConversions(ctx, plans, f.opts())
	if err != nil {
		t.Fatalf("ApplyMirrorConversions: %v", err)
	}
	if len(results) != 1 || results[0].Status != "converted" {
		t.Fatalf("results = %+v", results)
	}
	if _, err := os.Stat(f.source); !os.IsNotExist(err) {
		t.Fatalf("source clone should be removed, stat err = %v", err)
	}
	if !isBareMirrorDir(target) {
		t.Fatalf("target is not a bare mirror: %s", target)
	}
	afterInfo, err := os.Stat(filepath.Join(target, "objects", filepath.Base(filepath.Dir(objFile)), filepath.Base(objFile)))
	if err != nil {
		// 对象可能被 fetch 重新打包/压缩；只要 -> 同 inode 能证明是移动。
		t.Fatalf("object file not found in moved mirror: %v", err)
	}
	if !os.SameFile(beforeInfo, afterInfo) {
		t.Error("objects were copied/re-downloaded instead of moved with .git")
	}
	if got := f.git("-C", target, "config", "--get", "core.bare"); got != "true" {
		t.Errorf("core.bare = %q", got)
	}
	if got := f.git("-C", target, "config", "--get", "remote.origin.url"); got != f.originURL {
		t.Errorf("origin = %q, want upstream %q", got, f.originURL)
	}
	if got := f.git("-C", target, "config", "--get", "remote.origin.fetch"); got != "+refs/*:refs/*" {
		t.Errorf("fetch refspec = %q", got)
	}
	if got := f.git("-C", target, "symbolic-ref", "--short", "HEAD"); got != "main" {
		t.Errorf("mirror HEAD = %q, want main", got)
	}
	if got, want := f.git("-C", target, "for-each-ref", "--format=%(refname)"), "refs/heads/feature\nrefs/heads/main\nrefs/tags/v1"; got != want {
		t.Errorf("refs = %q, want %q", got, want)
	}

	// 转换后的 mirror 必须能继续从上游同步：新增/删除分支 + 新提交都要进来。
	seed := filepath.Join(root, "demo-seed")
	f.git("-C", seed, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("-C", seed, "add", "a.txt")
	f.git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "upstream two")
	f.git("-C", seed, "checkout", "-q", "-b", "newbr")
	f.git("-C", seed, "push", "-q", "origin", "main", "newbr")
	f.git("-C", seed, "push", "-q", "origin", "--delete", "feature")

	syncRes, err := f.mgr.SyncMirrors(ctx, f.mirrorRoot, 1, MirrorOptions{Root: f.mirrorRoot, LFS: "never"})
	if err != nil {
		t.Fatalf("SyncMirrors after convert: %v", err)
	}
	if len(syncRes) != 1 || syncRes[0].Action != "updated" {
		t.Fatalf("sync results = %+v", syncRes)
	}
	if got, want := f.git("-C", target, "rev-parse", "main"), f.git("-C", f.upstream, "rev-parse", "main"); got != want {
		t.Errorf("main after sync = %s, upstream = %s", got, want)
	}
	refs := f.git("-C", target, "for-each-ref", "--format=%(refname)")
	if strings.Contains(refs, "refs/heads/feature") || !strings.Contains(refs, "refs/heads/newbr") {
		t.Errorf("refs after sync = %q", refs)
	}

	// 再克隆一份同一上游的普通 clone 来 convert：目标已是 mirror → 更新目标后删源，
	// 最终只保留 mirror（不能留两份）。
	seed = filepath.Join(root, "demo-seed")
	f.git("-C", seed, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte("a3\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("-C", seed, "add", "a.txt")
	f.git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "upstream three")
	f.git("-C", seed, "push", "-q", "origin", "main")

	again := filepath.Join(root, "src", "again")
	f.git("clone", f.originURL, again)
	plans, err = f.mgr.PlanMirrorConversions(ctx, []string{again}, f.opts())
	if err != nil {
		t.Fatalf("PlanMirrorConversions again: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != MirrorConvertConvert || !plans[0].Merge {
		t.Fatalf("merge plan = %+v", plans)
	}
	mergeRes, err := f.mgr.ApplyMirrorConversions(ctx, plans, f.opts())
	if err != nil || len(mergeRes) != 1 || mergeRes[0].Status != "converted" {
		t.Fatalf("merge result = %+v, err=%v", mergeRes, err)
	}
	if _, err := os.Stat(again); !os.IsNotExist(err) {
		t.Errorf("source clone should be removed after merge, stat err=%v", err)
	}
	if got, want := f.git("-C", target, "rev-parse", "main"), f.git("-C", f.upstream, "rev-parse", "main"); got != want {
		t.Errorf("target main after merge = %s, want upstream %s", got, want)
	}
}

func TestMirrorConvertReportsLocalStateUnlessForced(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "dirty")
	ctx := context.Background()

	// 未推送提交 + stash + 工作区改动（含未跟踪文件）。
	if err := os.WriteFile(filepath.Join(f.source, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("-C", f.source, "add", "local.txt")
	f.git("-C", f.source, "-c", "commit.gpgsign=false", "commit", "-m", "local only")
	if err := os.WriteFile(filepath.Join(f.source, "a.txt"), []byte("stashed change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("-C", f.source, "stash", "push", "-m", "wip")
	if err := os.WriteFile(filepath.Join(f.source, "a.txt"), []byte("dirty change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.source, "untracked.txt"), []byte("u\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	plans, err := f.mgr.PlanMirrorConversions(ctx, []string{f.source}, f.opts())
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != MirrorConvertSkip {
		t.Fatalf("dirty plan = %+v", plans)
	}
	p := plans[0]
	for _, want := range []string{"未提交改动", "stash", "未推送"} {
		if !strings.Contains(p.Reason, want) {
			t.Errorf("reason missing %q: %s", want, p.Reason)
		}
	}
	if p.Unpushed != 1 || len(p.UnpushedLog) == 0 || !strings.Contains(strings.Join(p.UnpushedLog, "\n"), "local only") {
		t.Errorf("unpushed report = %d / %v", p.Unpushed, p.UnpushedLog)
	}
	if !p.Dirty || !p.Stash || len(p.StatusLines) == 0 || len(p.StashLines) == 0 {
		t.Errorf("dirty/stash details missing: %+v", p)
	}

	// 不 --force 执行：不动源、不产生目标。
	res, err := f.mgr.ApplyMirrorConversions(ctx, plans, f.opts())
	if err != nil {
		t.Fatalf("apply skipped: %v", err)
	}
	if len(res) != 1 || res[0].Status != "skipped" {
		t.Fatalf("results = %+v", res)
	}
	if _, err := os.Stat(f.source); err != nil {
		t.Errorf("source should remain when skipped: %v", err)
	}
	if _, err := os.Stat(p.Target); !os.IsNotExist(err) {
		t.Errorf("target should not exist when skipped: %v", err)
	}

	// --force 规划：仍会列出将被丢弃的内容（Forced=true + Issues），执行后源被删除。
	forceOpts := f.opts()
	forceOpts.Force = true
	plans, err = f.mgr.PlanMirrorConversions(ctx, []string{f.source}, forceOpts)
	if err != nil {
		t.Fatalf("force plan: %v", err)
	}
	if len(plans) != 1 || plans[0].Action != MirrorConvertConvert || !plans[0].Forced || len(plans[0].Issues) == 0 {
		t.Fatalf("force plan = %+v", plans)
	}
	// 计划的 DryRun 应用不执行任何操作。
	dry := forceOpts
	dry.DryRun = true
	dryRes, err := f.mgr.ApplyMirrorConversions(ctx, plans, dry)
	if err != nil || len(dryRes) != 1 || dryRes[0].Status != "planned" {
		t.Fatalf("dry apply = %+v, err=%v", dryRes, err)
	}
	if _, err := os.Stat(f.source); err != nil {
		t.Errorf("dry-run must keep source: %v", err)
	}

	res, err = f.mgr.ApplyMirrorConversions(ctx, plans, forceOpts)
	if err != nil {
		t.Fatalf("force apply: %v", err)
	}
	if len(res) != 1 || res[0].Status != "converted" {
		t.Fatalf("force results = %+v", res)
	}
	if _, err := os.Stat(f.source); !os.IsNotExist(err) {
		t.Errorf("source should be removed after force conversion: %v", err)
	}
	target := res[0].Plan.Target
	// mirror refs 必须与上游一致：本地提交/stash/本地分支不能留在 refs 里。
	if got, want := f.git("-C", target, "rev-parse", "main"), f.git("-C", f.upstream, "rev-parse", "main"); got != want {
		t.Errorf("main = %s, want upstream %s", got, want)
	}
	refs := f.git("-C", target, "for-each-ref", "--format=%(refname)")
	if strings.Contains(refs, "stash") || strings.Contains(refs, "local") {
		t.Errorf("local-only refs survived mirror conversion: %q", refs)
	}
}

func TestMirrorConvertGroupSkipsLinkedWorktree(t *testing.T) {
	root := t.TempDir()
	// 两个独立上游 + 两个 clone，放在同一个 group 目录下。
	fa := newConvertFixture(t, root, "one")
	fb := newConvertFixture(t, root, "two")
	group := filepath.Join(root, "group")
	if err := os.MkdirAll(group, 0o755); err != nil {
		t.Fatal(err)
	}
	srcA := filepath.Join(group, "one")
	srcB := filepath.Join(group, "two")
	if err := os.Rename(fa.source, srcA); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(fb.source, srcB); err != nil {
		t.Fatal(err)
	}
	// b 有 linked worktree（放在 group 外，避免被当成第三个仓库发现）。
	wt := filepath.Join(root, "two-wt")
	fb.git("-C", srcB, "worktree", "add", "-q", "-b", "wt-local", wt)

	ctx := context.Background()
	plans, err := fb.mgr.PlanMirrorConversions(ctx, []string{group}, fb.opts())
	if err != nil {
		t.Fatalf("group plan: %v", err)
	}
	if len(plans) != 2 {
		t.Fatalf("group plans = %d: %+v", len(plans), plans)
	}
	bySource := map[string]MirrorConvertPlan{}
	for _, p := range plans {
		bySource[p.Source] = p
	}
	if p := bySource[srcA]; p.Action != MirrorConvertConvert {
		t.Errorf("clean repo plan = %+v", p)
	}
	if p := bySource[srcB]; p.Action != MirrorConvertConflict || !strings.Contains(p.Reason, "linked worktree") {
		t.Errorf("linked worktree plan = %+v", p)
	}

	// 即使 --force，linked worktree 也必须拒绝。
	forceOpts := fb.opts()
	forceOpts.Force = true
	forced, err := fb.mgr.PlanMirrorConversions(ctx, []string{srcB}, forceOpts)
	if err != nil || len(forced) != 1 || forced[0].Action != MirrorConvertConflict {
		t.Fatalf("forced linked worktree plan = %+v, err=%v", forced, err)
	}

	results, err := fb.mgr.ApplyMirrorConversions(ctx, plans, fb.opts())
	if err != nil {
		t.Fatalf("apply group: %v", err)
	}
	status := map[string]string{}
	for _, r := range results {
		status[r.Plan.Source] = r.Status
	}
	if status[srcA] != "converted" || status[srcB] != "conflict" {
		t.Fatalf("group results = %v", status)
	}
	if _, err := os.Stat(srcA); !os.IsNotExist(err) {
		t.Errorf("converted source A should be gone: %v", err)
	}
	if _, err := os.Stat(srcB); err != nil {
		t.Errorf("conflicting source B should remain: %v", err)
	}
	if _, err := os.Stat(bySource[srcA].Target); err != nil {
		t.Errorf("target A missing: %v", err)
	}
	if _, err := os.Stat(bySource[srcB].Target); !os.IsNotExist(err) {
		t.Errorf("target B should not exist: %v", err)
	}
}

func TestMirrorConvertLFSObjectsMoveAndSync(t *testing.T) {
	if !hasGitLFS() {
		t.Skip("git-lfs is unavailable")
	}
	root := t.TempDir()
	runner, git := mirrorTestEnv(t, root)
	upstream := filepath.Join(root, "upstream.git")
	git("init", "--bare", "--initial-branch=main", upstream)
	seed := filepath.Join(root, "seed")
	git("init", "--initial-branch=main", seed)
	git("-C", seed, "config", "user.name", "Test")
	git("-C", seed, "config", "user.email", "test@example.invalid")
	git("-C", seed, "lfs", "install", "--local")
	git("-C", seed, "lfs", "track", "*.bin")
	if err := os.WriteFile(filepath.Join(seed, "data.bin"), []byte("lfs one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", seed, "add", ".gitattributes", "data.bin")
	git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "lfs one")
	originURL := "file://localhost" + upstream
	git("-C", seed, "remote", "add", "origin", originURL)
	git("-C", seed, "push", "origin", "main")

	source := filepath.Join(root, "src", "lfsrepo")
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	git("clone", originURL, source)
	git("-C", source, "config", "user.name", "Test")
	git("-C", source, "config", "user.email", "test@example.invalid")

	cfg := config.Defaults()
	cfg.Mirror.Root = filepath.Join(root, "mirrors")
	cfg.Mirror.LFS = "auto"
	cfg.Repo.Scan = config.ScanConfig{Depth: 2, SubgroupHosts: []string{"localhost"}, SubgroupDepth: 8}
	cfg.Repo.Hosts = []string{"localhost"}
	mgr := NewManager(&cfg, runner)
	opts := MirrorConvertOptions{Root: cfg.Mirror.Root, LFS: "auto"}

	plans, err := mgr.PlanMirrorConversions(context.Background(), []string{source}, opts)
	if err != nil || len(plans) != 1 || plans[0].Action != MirrorConvertConvert {
		t.Fatalf("plan = %+v, err=%v", plans, err)
	}
	results, err := mgr.ApplyMirrorConversions(context.Background(), plans, opts)
	if err != nil || len(results) != 1 || results[0].Status != "converted" {
		t.Fatalf("apply = %+v, err=%v", results, err)
	}
	target := results[0].Plan.Target
	if !hasLFSObjects(filepath.Join(target, "lfs", "objects")) {
		t.Fatal("LFS objects were not carried into the mirror")
	}
	beforeCount := countFiles(t, filepath.Join(target, "lfs", "objects"))

	// 上游新增一个 LFS 对象，mirror sync 应继续补齐。
	if err := os.WriteFile(filepath.Join(seed, "second.bin"), []byte("lfs two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", seed, "add", "second.bin")
	git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "lfs two")
	git("-C", seed, "push", "origin", "main")

	syncRes, err := mgr.SyncMirrors(context.Background(), cfg.Mirror.Root, 1, MirrorOptions{Root: cfg.Mirror.Root, LFS: "auto"})
	if err != nil || len(syncRes) != 1 || syncRes[0].Action != "updated" {
		t.Fatalf("sync = %+v, err=%v", syncRes, err)
	}
	afterCount := countFiles(t, filepath.Join(target, "lfs", "objects"))
	if afterCount <= beforeCount {
		t.Fatalf("LFS objects did not grow after sync: before=%d after=%d", beforeCount, afterCount)
	}
}

func countFiles(t *testing.T, dir string) int {
	t.Helper()
	n := 0
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}

func TestMirrorConvertUnshallowsShallowClone(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "shallow")
	// 让上游有多段历史，再做一个 --depth 1 的浅克隆来转换。
	seed := filepath.Join(root, "shallow-seed")
	for _, msg := range []string{"two", "three"} {
		f.git("-C", seed, "checkout", "-q", "main")
		if err := os.WriteFile(filepath.Join(seed, "a.txt"), []byte(msg+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f.git("-C", seed, "add", "a.txt")
		f.git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", msg)
	}
	f.git("-C", seed, "push", "-q", "origin", "main")

	shallow := filepath.Join(root, "src", "shallow-clone")
	f.git("clone", "--depth", "1", f.originURL, shallow)
	f.git("-C", shallow, "config", "user.name", "Test")
	f.git("-C", shallow, "config", "user.email", "test@example.invalid")
	if got := f.git("-C", shallow, "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Fatalf("fixture is not shallow: %q", got)
	}

	plans, err := f.mgr.PlanMirrorConversions(context.Background(), []string{shallow}, f.opts())
	if err != nil || len(plans) != 1 || plans[0].Action != MirrorConvertConvert || !plans[0].Shallow {
		t.Fatalf("shallow plan = %+v, err=%v", plans, err)
	}
	results, err := f.mgr.ApplyMirrorConversions(context.Background(), plans, f.opts())
	if err != nil || len(results) != 1 || results[0].Status != "converted" {
		t.Fatalf("shallow convert = %+v, err=%v", results, err)
	}
	target := results[0].Plan.Target
	if got := f.git("-C", target, "rev-parse", "--is-shallow-repository"); got != "false" {
		t.Fatalf("converted mirror is still shallow: %q", got)
	}
	gotCount := f.git("-C", target, "rev-list", "--count", "main")
	wantCount := f.git("-C", f.upstream, "rev-list", "--count", "main")
	if gotCount != wantCount || gotCount == "1" {
		t.Fatalf("mirror history count = %s, upstream = %s (want full history)", gotCount, wantCount)
	}
}

func TestMirrorConvertRejectsPartialClone(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "partial")
	// 模拟 partial clone 的配置标记（真实 --filter 克隆还允许懒加载，这里只验证闸门）。
	f.git("-C", f.source, "config", "remote.origin.promisor", "true")
	for _, force := range []bool{false, true} {
		opts := f.opts()
		opts.Force = force
		plans, err := f.mgr.PlanMirrorConversions(context.Background(), []string{f.source}, opts)
		if err != nil || len(plans) != 1 {
			t.Fatalf("plan = %+v, err=%v", plans, err)
		}
		if plans[0].Action != MirrorConvertConflict || !strings.Contains(plans[0].Reason, "partial clone") {
			t.Errorf("force=%v: partial clone plan = %+v", force, plans[0])
		}
	}
	if _, err := os.Stat(f.source); err != nil {
		t.Errorf("partial source should remain: %v", err)
	}
}

// 上游标签可能指向不在任何远端分支历史里的提交（主线被重写后留下的旧版本标签）；
// 这些提交不是“未推送的本地提交”，不能因此阻止转换。
func TestMirrorConvertIgnoresUpstreamTagOutsideRemoteBranches(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "tagonly")
	seed := filepath.Join(root, "tagonly-seed")
	f.git("-C", seed, "checkout", "--orphan", "legacy")
	if err := os.WriteFile(filepath.Join(seed, "legacy.txt"), []byte("legacy\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("-C", seed, "add", "legacy.txt")
	f.git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "legacy only")
	f.git("-C", seed, "tag", "v0")
	f.git("-C", seed, "push", "origin", "v0")
	f.git("-C", seed, "checkout", "-q", "main")
	f.git("-C", seed, "branch", "-D", "legacy")
	// 让源 clone 拿到只挂标签、不在远端分支历史里的提交。
	f.git("-C", f.source, "fetch", "origin", "--tags")
	if got := f.git("-C", f.source, "rev-list", "--count", "HEAD", "--branches", "--tags", "--not", "--remotes=origin"); got == "0" {
		t.Fatalf("fixture did not reproduce tag-only lineage")
	}

	plans, err := f.mgr.PlanMirrorConversions(context.Background(), []string{f.source}, f.opts())
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan = %+v, err=%v", plans, err)
	}
	if plans[0].Action != MirrorConvertConvert || plans[0].Unpushed != 0 {
		t.Fatalf("upstream tag-only history must not block convert: %+v", plans[0])
	}
	results, err := f.mgr.ApplyMirrorConversions(context.Background(), plans, f.opts())
	if err != nil || len(results) != 1 || results[0].Status != "converted" {
		t.Fatalf("convert = %+v, err=%v", results, err)
	}
	target := results[0].Plan.Target
	if got, want := f.git("-C", target, "rev-parse", "refs/tags/v0"), f.git("-C", f.upstream, "rev-parse", "refs/tags/v0"); got != want {
		t.Errorf("tag v0 = %s, want %s", got, want)
	}
}

// 本地新建/改动（上游没有或对象不同）的标签会被转换后的 fetch --prune 覆盖/删除；
// 没有 --force 时应拒绝，而不是悄悄丢掉。
func TestMirrorConvertRefusesLocalOnlyTagUnlessForced(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "localtag")
	f.git("-C", f.source, "tag", "local-only")

	plans, err := f.mgr.PlanMirrorConversions(context.Background(), []string{f.source}, f.opts())
	if err != nil || len(plans) != 1 || plans[0].Action != MirrorConvertConvert {
		t.Fatalf("plan = %+v, err=%v", plans, err)
	}
	results, err := f.mgr.ApplyMirrorConversions(context.Background(), plans, f.opts())
	if err == nil || len(results) != 1 || results[0].Status != "failed" {
		t.Fatalf("apply with local-only tag = %+v, err=%v", results, err)
	}
	if !strings.Contains(err.Error(), "local-only") {
		t.Errorf("error should name the local-only tag: %v", err)
	}
	if _, serr := os.Stat(f.source); serr != nil {
		t.Errorf("source should remain after refusal: %v", serr)
	}

	forceOpts := f.opts()
	forceOpts.Force = true
	plans, err = f.mgr.PlanMirrorConversions(context.Background(), []string{f.source}, forceOpts)
	if err != nil || len(plans) != 1 || plans[0].Action != MirrorConvertConvert {
		t.Fatalf("force plan = %+v, err=%v", plans, err)
	}
	results, err = f.mgr.ApplyMirrorConversions(context.Background(), plans, forceOpts)
	if err != nil || len(results) != 1 || results[0].Status != "converted" {
		t.Fatalf("forced apply = %+v, err=%v", results, err)
	}
	target := results[0].Plan.Target
	if tags := f.git("-C", target, "tag", "--list"); strings.Contains(tags, "local-only") {
		t.Errorf("local-only tag should have been dropped with --force: %q", tags)
	}
}

func TestMirrorConvertMergeRefusesLocalChangesUnlessForced(t *testing.T) {
	root := t.TempDir()
	f := newConvertFixture(t, root, "mergedirty")
	ctx := context.Background()
	mopts := MirrorOptions{Root: f.mirrorRoot, LFS: "never"}
	mp, err := f.mgr.PlanMirror(f.originURL, f.mirrorRoot, mopts)
	if err != nil {
		t.Fatalf("plan mirror: %v", err)
	}
	// PlanMirror 的 CloneURL 会用配置里的默认协议（测试里是 https）；这里直接用
	// 源 origin 的 file:// 地址建出目标 mirror，验证"目标已存在"的合并路径。
	f.git("clone", "--mirror", f.originURL, mp.Path)
	if err := os.WriteFile(filepath.Join(f.source, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.git("-C", f.source, "add", "local.txt")
	f.git("-C", f.source, "-c", "commit.gpgsign=false", "commit", "-m", "local only")

	plans, err := f.mgr.PlanMirrorConversions(ctx, []string{f.source}, f.opts())
	if err != nil || len(plans) != 1 {
		t.Fatalf("plan = %+v, err=%v", plans, err)
	}
	if plans[0].Action != MirrorConvertSkip || !plans[0].Merge || len(plans[0].Issues) == 0 {
		t.Fatalf("dirty merge plan = %+v", plans[0])
	}
	results, err := f.mgr.ApplyMirrorConversions(ctx, plans, f.opts())
	if err != nil || len(results) != 1 || results[0].Status != "skipped" {
		t.Fatalf("dirty merge apply = %+v, err=%v", results, err)
	}
	if _, serr := os.Stat(f.source); serr != nil {
		t.Errorf("source should remain when merge is skipped: %v", serr)
	}

	forceOpts := f.opts()
	forceOpts.Force = true
	plans, err = f.mgr.PlanMirrorConversions(ctx, []string{f.source}, forceOpts)
	if err != nil || len(plans) != 1 || plans[0].Action != MirrorConvertConvert || !plans[0].Merge || !plans[0].Forced {
		t.Fatalf("force merge plan = %+v, err=%v", plans, err)
	}
	results, err = f.mgr.ApplyMirrorConversions(ctx, plans, forceOpts)
	if err != nil || len(results) != 1 || results[0].Status != "converted" {
		t.Fatalf("force merge apply = %+v, err=%v", results, err)
	}
	if _, serr := os.Stat(f.source); !os.IsNotExist(serr) {
		t.Errorf("source should be removed after forced merge: %v", serr)
	}
}
