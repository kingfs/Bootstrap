package gitrepo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/kingfs/Bootstrap/internal/config"
	"github.com/kingfs/Bootstrap/pkg/cmdx"
)

// mirrorTestEnv 返回一套隔离的 git 执行环境与可直接调用的 git 帮助函数。
func mirrorTestEnv(t *testing.T, root string) (*cmdx.Runner, func(args ...string) string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	if runtime.GOOS == "windows" {
		// 集成用例用 file://localhost 同时充当"可联网 URL"和本地上游；
		// Windows 的盘符路径 + file://localhost 不是本仓库验证过的形态，跳过。
		t.Skip("mirror integration tests use POSIX file://localhost upstreams")
	}
	home := filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	runner := &cmdx.Runner{DefaultTimeout: time.Minute, Env: map[string]string{
		"HOME": home, "USERPROFILE": home,
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME": "Test", "GIT_AUTHOR_EMAIL": "test@example.invalid",
		"GIT_COMMITTER_NAME": "Test", "GIT_COMMITTER_EMAIL": "test@example.invalid",
		"GIT_TERMINAL_PROMPT": "0",
	}}
	git := func(args ...string) string {
		t.Helper()
		res, err := runner.Run(context.Background(), cmdx.Command{Name: "git", Args: args})
		if err != nil {
			t.Fatalf("git %v: %v\nstdout=%s\nstderr=%s", args, err, res.Stdout, res.Stderr)
		}
		return strings.TrimSpace(res.Stdout)
	}
	return runner, git
}

func mirrorTestManager(t *testing.T, runner *cmdx.Runner, root string) *Manager {
	t.Helper()
	cfg := config.Defaults()
	cfg.Mirror.Root = root
	cfg.Mirror.LFS = "never"
	return NewManager(&cfg, runner)
}

func writeBareMirrorStub(t *testing.T, path string) {
	t.Helper()
	for _, d := range []string{"objects", "refs"} {
		if err := os.MkdirAll(filepath.Join(path, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(path, "HEAD"), []byte("ref: refs/heads/main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMirrorPlanCloneUpdateAndSkip(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults()
	mgr := NewManager(&cfg, &fakeRunner{})
	opts := MirrorOptions{LFS: "never"}

	plan, err := mgr.PlanMirror("kingfs/Bootstrap", root, opts)
	if err != nil {
		t.Fatalf("PlanMirror clone: %v", err)
	}
	wantTarget := filepath.Join(root, "github.com", "kingfs", "Bootstrap.git")
	if plan.Action != ActionClone || plan.Path != wantTarget {
		t.Fatalf("plan = %+v, want clone to %s", plan, wantTarget)
	}
	if len(plan.Commands) != 1 || strings.Join(plan.Commands[0].Args, " ") != "clone --mirror https://github.com/kingfs/Bootstrap.git "+wantTarget {
		t.Fatalf("clone command = %v", plan.Commands)
	}

	// 已存在空目录 → 仍然 clone 进去（不能因目录在就当成已有 mirror）。
	if err := os.MkdirAll(wantTarget, 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err = mgr.PlanMirror("kingfs/Bootstrap", root, opts)
	if err != nil || plan.Action != ActionClone {
		t.Fatalf("empty target plan = %+v, err=%v", plan, err)
	}

	// 已有 bare mirror → 更新，且命令强制/prune 全部 refs。
	writeBareMirrorStub(t, wantTarget)
	plan, err = mgr.PlanMirror("kingfs/Bootstrap", root, opts)
	if err != nil || plan.Action != ActionFetch {
		t.Fatalf("existing mirror plan = %+v, err=%v", plan, err)
	}
	if len(plan.Commands) != 1 || !strings.Contains(plan.Commands[0].String(), "fetch --prune origin") ||
		!strings.Contains(strings.Join(plan.Commands[0].Args, " "), "+refs/*:refs/*") {
		t.Fatalf("update commands = %v", plan.Commands)
	}

	// 普通 clone 目录（有 .git 子目录）→ skip，绝不覆盖。
	normal := filepath.Join(root, "github.com", "kingfs", "Bootstrap.git")
	if err := os.RemoveAll(normal); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(normal, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	plan, err = mgr.PlanMirror("kingfs/Bootstrap", root, opts)
	if err != nil || plan.Action != ActionSkip || !strings.Contains(plan.Reason, "convert") {
		t.Fatalf("normal clone plan = %+v, err=%v", plan, err)
	}

	// 非空且非仓库目录 → skip，任何文件都不动。
	other := filepath.Join(root, "github.com", "kingfs", "other.git")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "precious.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err = mgr.PlanMirror("kingfs/other", root, opts)
	if err != nil || plan.Action != ActionSkip {
		t.Fatalf("non-repo target plan = %+v, err=%v", plan, err)
	}
	if data, _ := os.ReadFile(filepath.Join(other, "precious.txt")); string(data) != "keep" {
		t.Fatal("plan must not touch existing files")
	}
}

func TestApplyMirrorDryRunHasNoSideEffects(t *testing.T) {
	root := t.TempDir()
	cfg := config.Defaults()
	cfg.Mirror.Root = root
	runner := &cmdx.Runner{DryRun: true}
	mgr := NewManager(&cfg, runner)
	opts := MirrorOptions{LFS: "never"}
	plan, err := mgr.PlanMirror("kingfs/Bootstrap", root, opts)
	if err != nil {
		t.Fatal(err)
	}
	out, err := mgr.ApplyMirror(context.Background(), plan, opts)
	if err != nil {
		t.Fatalf("dry-run ApplyMirror: %v", err)
	}
	if out.Status != "planned" {
		t.Fatalf("status = %q, want planned", out.Status)
	}
	if _, err := os.Stat(plan.Path); !os.IsNotExist(err) {
		t.Fatalf("dry-run created target: %v", err)
	}
}

func TestDiscoverMirrorsBySiteDepth(t *testing.T) {
	root := t.TempDir()
	// 普通站点：<host>/<owner>/<repo>.git
	writeBareMirrorStub(t, filepath.Join(root, "github.com", "team", "repo.git"))
	writeBareMirrorStub(t, filepath.Join(root, "github.com", "team", "other.git"))
	// 普通目录、非 bare 的同名 .git 目录、普通检出都不算 mirror。
	if err := os.MkdirAll(filepath.Join(root, "github.com", "team", "not-mirror"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "github.com", "team", "fake.git", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "github.com", "other", "clone", ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	// gitlab 子组：<host>/<group>/<sub>/<repo>.git
	writeBareMirrorStub(t, filepath.Join(root, "gitlab.com", "group", "sub", "proj.git"))

	got, err := DiscoverMirrors(root, DefaultScanOptions())
	if err != nil {
		t.Fatalf("DiscoverMirrors: %v", err)
	}
	want := []string{
		filepath.Join(root, "github.com", "team", "other.git"),
		filepath.Join(root, "github.com", "team", "repo.git"),
		filepath.Join(root, "gitlab.com", "group", "sub", "proj.git"),
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("discovered = %v\nwant = %v", got, want)
	}

	if _, err := DiscoverMirrors(filepath.Join(root, "missing"), DefaultScanOptions()); !errors.Is(err, ErrNoRoot) {
		t.Fatalf("missing root should wrap ErrNoRoot: %v", err)
	}
}

// setupMirrorSyncFixture 建一个 bare 上游、一个位于 github.com/team/repo.git 的 mirror，
// origin 用 file://localhost 让 repo.hosts 白名单能识别为网络远端。
func setupMirrorSyncFixture(t *testing.T, root string) (mirrorRoot, mirrorPath, upstream string, git func(...string) string) {
	t.Helper()
	runner, git := mirrorTestEnv(t, root)
	upstream = filepath.Join(root, "upstream.git")
	git("init", "--bare", "--initial-branch=main", upstream)
	seed := filepath.Join(root, "seed")
	git("init", "--initial-branch=main", seed)
	git("-C", seed, "config", "user.name", "Test")
	git("-C", seed, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", seed, "add", "f.txt")
	git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "one")
	git("-C", seed, "branch", "feature")
	git("-C", seed, "tag", "v1")
	git("-C", seed, "remote", "add", "origin", upstream)
	git("-C", seed, "push", "origin", "main", "feature", "v1")

	mirrorRoot = filepath.Join(root, "mirrors")
	mirrorPath = filepath.Join(mirrorRoot, "github.com", "team", "repo.git")
	if err := os.MkdirAll(filepath.Dir(mirrorPath), 0o755); err != nil {
		t.Fatal(err)
	}
	// 先按本地路径镜像，再把 origin 改成 file://localhost（git 仍能本地读取，但
	// 对 repo.hosts 来说它是带 host 的网络 URL）。
	git("clone", "--mirror", upstream, mirrorPath)
	git("-C", mirrorPath, "remote", "set-url", "origin", "file://localhost"+upstream)
	_ = runner
	return mirrorRoot, mirrorPath, upstream, git
}

func TestSyncMirrorsUpdatesAndPrunes(t *testing.T) {
	root := t.TempDir()
	mirrorRoot, mirrorPath, upstream, git := setupMirrorSyncFixture(t, root)
	runner, _ := mirrorTestEnv(t, root)
	cfg := config.Defaults()
	cfg.Mirror.Root = mirrorRoot
	cfg.Mirror.LFS = "never"
	cfg.Repo.Hosts = []string{"localhost"}
	mgr := NewManager(&cfg, runner)
	opts := MirrorOptions{Root: mirrorRoot, LFS: "never"}

	// 上游推进 main、新增分支、删除旧分支 feature。
	seed := filepath.Join(root, "seed")
	git("-C", seed, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", seed, "add", "f.txt")
	git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "two")
	git("-C", seed, "checkout", "-q", "-b", "newbr")
	git("-C", seed, "push", "-q", "origin", "main", "newbr")
	git("-C", seed, "push", "-q", "origin", "--delete", "feature")

	got, err := mgr.SyncMirrors(context.Background(), mirrorRoot, 1, opts)
	if err != nil {
		t.Fatalf("SyncMirrors: %v", err)
	}
	if len(got) != 1 || got[0].Path != mirrorPath || got[0].Action != "updated" {
		t.Fatalf("sync results = %+v", got)
	}
	refs := git("-C", mirrorPath, "for-each-ref", "--format=%(refname)")
	if strings.Contains(refs, "refs/heads/feature") {
		t.Fatalf("deleted upstream branch was not pruned:\n%s", refs)
	}
	if !strings.Contains(refs, "refs/heads/newbr") {
		t.Fatalf("new upstream branch missing:\n%s", refs)
	}
	if gotMain, want := git("-C", mirrorPath, "rev-parse", "main"), git("-C", upstream, "rev-parse", "main"); gotMain != want {
		t.Fatalf("main = %s, upstream main = %s", gotMain, want)
	}

	// 第二次没有变化 → up-to-date（幂等）。
	got, err = mgr.SyncMirrors(context.Background(), mirrorRoot, 1, opts)
	if err != nil || len(got) != 1 || got[0].Action != "up-to-date" {
		t.Fatalf("second sync = %+v, err=%v", got, err)
	}

	// 主机不在 repo.hosts → 跳过，不访问网络。
	cfg.Repo.Hosts = []string{"github.com"}
	got, err = mgr.SyncMirrors(context.Background(), mirrorRoot, 1, opts)
	if err != nil || len(got) != 1 || got[0].Action != "skipped" || !strings.Contains(got[0].Message, "repo.hosts") {
		t.Fatalf("host guard result = %+v, err=%v", got, err)
	}
}

func TestInspectMirror(t *testing.T) {
	root := t.TempDir()
	_, mirrorPath, _, _ := setupMirrorSyncFixture(t, root)
	runner, _ := mirrorTestEnv(t, root)
	mgr := mirrorTestManager(t, runner, filepath.Join(root, "mirrors"))
	st := mgr.InspectMirror(context.Background(), mirrorPath)
	if st.Origin == "" || !strings.Contains(st.Origin, "upstream.git") {
		t.Errorf("origin = %q", st.Origin)
	}
	if st.DefaultBranch != "main" {
		t.Errorf("default branch = %q, want main", st.DefaultBranch)
	}
	if st.Refs != 3 { // main + feature + v1
		t.Errorf("refs = %d, want 3", st.Refs)
	}
}

func TestApplyMirrorUpdateFetchesLFS(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(seed, "data.bin"), []byte("hello-lfs\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("-C", seed, "add", ".gitattributes", "data.bin")
	git("-C", seed, "-c", "commit.gpgsign=false", "commit", "-m", "lfs one")
	git("-C", seed, "remote", "add", "origin", upstream)
	git("-C", seed, "push", "origin", "main")

	mirrorRoot := filepath.Join(root, "mirrors")
	mirrorPath := filepath.Join(mirrorRoot, "github.com", "team", "repo.git")
	if err := os.MkdirAll(filepath.Dir(mirrorPath), 0o755); err != nil {
		t.Fatal(err)
	}
	git("clone", "--mirror", upstream, mirrorPath)
	git("-C", mirrorPath, "remote", "set-url", "origin", "file://localhost"+upstream)

	cfg := config.Defaults()
	cfg.Mirror.Root = mirrorRoot
	cfg.Mirror.LFS = "auto"
	mgr := NewManager(&cfg, runner)
	opts := MirrorOptions{Root: mirrorRoot}
	plan, err := mgr.PlanMirror("team/repo", mirrorRoot, opts)
	if err != nil {
		t.Fatalf("PlanMirror: %v", err)
	}
	if plan.Action != ActionFetch {
		t.Fatalf("plan action = %s", plan.Action)
	}
	hasLFSCommand := false
	for _, c := range plan.Commands {
		if strings.Contains(c.String(), "lfs fetch --all origin") {
			hasLFSCommand = true
		}
	}
	if !hasLFSCommand {
		t.Fatalf("LFS fetch command missing from plan: %v", plan.Commands)
	}
	out, err := mgr.ApplyMirror(context.Background(), plan, opts)
	if err != nil {
		t.Fatalf("ApplyMirror LFS: %v", err)
	}
	if out.Status != "updated" && out.Status != "up-to-date" {
		t.Fatalf("status = %q, message = %s", out.Status, out.Message)
	}
	if !hasLFSObjects(filepath.Join(mirrorPath, "lfs", "objects")) {
		t.Fatal("mirror has no LFS objects after update")
	}
}

func TestMaskMirrorOrigin(t *testing.T) {
	if got := maskMirrorOrigin("https://user:secret@example.com/o/r.git"); got != "https://user:***@example.com/o/r.git" {
		t.Errorf("masked origin = %q", got)
	}
	if got := maskMirrorOrigin("git@example.com:o/r.git"); got != "git@example.com:o/r.git" {
		t.Errorf("scp-like origin should be unchanged: %q", got)
	}
	if got := maskMirrorOrigin("file://localhost/tmp/r.git"); got != "file://localhost/tmp/r.git" {
		t.Errorf("file URL unchanged: %q", got)
	}
}

func TestSyncMirrorsDryRunPlansWithoutUpdating(t *testing.T) {
	root := t.TempDir()
	mirrorRoot, mirrorPath, _, git := setupMirrorSyncFixture(t, root)
	baseRunner, _ := mirrorTestEnv(t, root)
	dryRunner := *baseRunner
	dryRunner.DryRun = true
	cfg := config.Defaults()
	cfg.Mirror.Root = mirrorRoot
	cfg.Mirror.LFS = "never"
	cfg.Repo.Hosts = []string{"localhost"}
	mgr := NewManager(&cfg, &dryRunner)

	before := git("-C", mirrorPath, "rev-parse", "main")
	got, err := mgr.SyncMirrors(context.Background(), mirrorRoot, 1, MirrorOptions{Root: mirrorRoot, LFS: "never"})
	if err != nil || len(got) != 1 || got[0].Action != "planned" {
		t.Fatalf("dry-run sync = %+v, err=%v", got, err)
	}
	if after := git("-C", mirrorPath, "rev-parse", "main"); after != before {
		t.Fatalf("dry-run changed mirror refs: %s -> %s", before, after)
	}
}
