package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// cliGit 在测试沙箱里执行 git；身份/配置全走显式 env，不依赖宿主机 gitconfig。
func cliGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Test",
		"GIT_AUTHOR_EMAIL=test@example.invalid",
		"GIT_COMMITTER_NAME=Test",
		"GIT_COMMITTER_EMAIL=test@example.invalid",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v in %s: %v\n%s", args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

type cliMirrorFixture struct {
	rt         *Runtime
	root       string
	source     string
	upstream   string
	originURL  string
	mirrorRoot string
}

// newCLIMirrorFixture 准备一个 bare 上游 + 普通 clone + 带 mirror.root 的配置。
func newCLIMirrorFixture(t *testing.T, name string) *cliMirrorFixture {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("CLI mirror integration tests use POSIX file://localhost upstreams")
	}
	rt, _, _, root := sandbox(t)
	upstream := filepath.Join(root, "upstreams", name+".git")
	cliGit(t, root, "init", "--bare", "--initial-branch=main", upstream)
	seed := filepath.Join(root, "seed-"+name)
	cliGit(t, root, "init", "--initial-branch=main", seed)
	cliGit(t, seed, "config", "user.name", "Test")
	cliGit(t, seed, "config", "user.email", "test@example.invalid")
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cliGit(t, seed, "add", "f.txt")
	cliGit(t, seed, "-c", "commit.gpgsign=false", "commit", "-m", "one")
	originURL := "file://localhost" + upstream
	cliGit(t, seed, "remote", "add", "origin", originURL)
	cliGit(t, seed, "push", "origin", "main")
	cliGit(t, seed, "branch", "feature")
	cliGit(t, seed, "push", "origin", "feature")

	source := filepath.Join(root, "src", "github.com", "team", name)
	if err := os.MkdirAll(filepath.Dir(source), 0o755); err != nil {
		t.Fatal(err)
	}
	cliGit(t, root, "clone", originURL, source)
	cliGit(t, source, "config", "user.name", "Test")
	cliGit(t, source, "config", "user.email", "test@example.invalid")

	mirrorRoot := filepath.Join(root, "mirrors")
	writeConfig(t, root, `version: 1
repo:
  root: `+filepath.Join(root, "src")+`
  hosts: [localhost]
  scan:
    depth: 2
    subgroup_hosts: [localhost]
    subgroup_depth: 12
mirror:
  root: `+mirrorRoot+`
  lfs: never
`)
	return &cliMirrorFixture{rt: rt, root: root, source: source, upstream: upstream, originURL: originURL, mirrorRoot: mirrorRoot}
}

func (f *cliMirrorFixture) addUpstreamCommit(t *testing.T) {
	t.Helper()
	seed := filepath.Join(f.root, "seed-"+filepath.Base(f.upstream[:len(f.upstream)-len(".git")]))
	// seed 目录名是 seed-<name>；upstream 是 upstreams/<name>.git。
	seed = filepath.Join(f.root, "seed-"+strings.TrimSuffix(filepath.Base(f.upstream), ".git"))
	cliGit(t, seed, "checkout", "-q", "main")
	if err := os.WriteFile(filepath.Join(seed, "f.txt"), []byte("two\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cliGit(t, seed, "add", "f.txt")
	cliGit(t, seed, "-c", "commit.gpgsign=false", "commit", "-m", "two")
	cliGit(t, seed, "push", "-q", "origin", "main")
}

func TestMirrorRootAndConfigGetSet(t *testing.T) {
	rt, _, _, _ := sandbox(t)
	code, out, _ := run(t, rt, "mirror", "root")
	if code != ExitOK {
		t.Fatalf("mirror root exit=%d", code)
	}
	if !strings.Contains(out, "/data/repos") {
		t.Errorf("default mirror root should be /data/repos:\n%s", out)
	}
	code, out, _ = run(t, rt, "mirror", "root", "--json")
	if code != ExitOK || !strings.Contains(out, `"/data/repos"`) {
		t.Fatalf("mirror root --json: code=%d out=%s", code, out)
	}
	// 全局 --mirror-root 与配置文件同样生效。
	code, out, _ = run(t, rt, "--mirror-root", "/tmp/override-mirrors", "mirror", "root")
	if code != ExitOK || !strings.Contains(out, "/tmp/override-mirrors") {
		t.Fatalf("--mirror-root override: code=%d out=%s", code, out)
	}
}

func TestMirrorConvertDryRunAndConfirm(t *testing.T) {
	f := newCLIMirrorFixture(t, "demo")
	// 先把源 clone 写进 repo.root 的索引：转换成功后旧条目应被清掉。
	if code, out, stderr := run(t, f.rt, "repo", "scan"); code != ExitOK {
		t.Fatalf("repo scan exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	// dry-run：展示计划，但源在、目标不存在。
	code, out, stderr := run(t, f.rt, "mirror", "convert", f.source, "--dry-run")
	if code != ExitOK {
		t.Fatalf("dry-run exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if !strings.Contains(out, "计划转换") || !strings.Contains(out, "dry-run") {
		t.Errorf("dry-run report should show planned + dry-run:\n%s", out)
	}
	if strings.Contains(out, "STATUS") {
		t.Errorf("dry-run success should not print the verbose table:\n%s", out)
	}
	if _, err := os.Stat(f.source); err != nil {
		t.Errorf("dry-run should keep source: %v", err)
	}
	if _, err := os.Stat(f.mirrorRoot); !os.IsNotExist(err) {
		t.Errorf("dry-run created mirror root: %v", err)
	}

	// 非交互环境没有 --yes：必须退出码 5，且不做任何事。
	code, _, stderr = run(t, f.rt, "mirror", "convert", f.source)
	if code != ExitNeedsInteraction {
		t.Fatalf("no --yes exit=%d, want %d\nstderr=%s", code, ExitNeedsInteraction, stderr)
	}
	if _, err := os.Stat(f.source); err != nil {
		t.Errorf("non-confirmed convert should keep source: %v", err)
	}

	// --yes：真正转换。
	code, out, stderr = run(t, f.rt, "mirror", "convert", f.source, "--yes")
	if code != ExitOK {
		t.Fatalf("convert exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if !strings.Contains(out, "已转换") {
		t.Errorf("convert report:\n%s", out)
	}
	// 正常成功只保留结论行，不再刷整张表格。
	if strings.Contains(out, "STATUS") {
		t.Errorf("successful convert should stay quiet:\n%s", out)
	}
	if _, err := os.Stat(f.source); !os.IsNotExist(err) {
		t.Errorf("source should be removed after convert: %v", err)
	}
	targets := findCLIMirrorTargets(t, f.mirrorRoot)
	if len(targets) != 1 {
		t.Fatalf("expected one mirror target, got %v", targets)
	}
	target := targets[0]
	code, out, _ = run(t, f.rt, "repo", "list", "--json")
	if code != ExitOK || strings.Contains(out, f.source) {
		t.Fatalf("converted source should be removed from repo index (code=%d):\n%s", code, out)
	}

	// mirror list / root 能看到它。
	code, out, _ = run(t, f.rt, "mirror", "list")
	if code != ExitOK || !strings.Contains(out, target) {
		t.Fatalf("mirror list: code=%d\n%s", code, out)
	}
	code, out, _ = run(t, f.rt, "mirror", "get", f.originURL)
	if code != ExitOK || !strings.Contains(out, "up-to-date") {
		t.Fatalf("mirror get up-to-date: code=%d\n%s", code, out)
	}

	// 上游前进后 sync / get 都能更新。
	f.addUpstreamCommit(t)
	code, out, stderr = run(t, f.rt, "mirror", "sync")
	if code != ExitOK || !strings.Contains(out, "updated") {
		t.Fatalf("mirror sync: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if got, want := cliGit(t, target, "rev-parse", "main"), cliGit(t, f.upstream, "rev-parse", "main"); got != want {
		t.Errorf("mirror main = %s, upstream = %s", got, want)
	}
	code, out, _ = run(t, f.rt, "mirror", "get", f.originURL)
	if code != ExitOK || !strings.Contains(out, "up-to-date") {
		t.Fatalf("mirror get after sync: code=%d\n%s", code, out)
	}
}

func TestMirrorConvertDirtyReportAndForce(t *testing.T) {
	f := newCLIMirrorFixture(t, "dirty")
	if err := os.WriteFile(filepath.Join(f.source, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cliGit(t, f.source, "add", "local.txt")
	cliGit(t, f.source, "-c", "commit.gpgsign=false", "commit", "-m", "local only")
	if err := os.WriteFile(filepath.Join(f.source, "f.txt"), []byte("dirty\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, stderr := run(t, f.rt, "mirror", "convert", f.source, "--yes")
	if code != ExitPartial {
		t.Fatalf("dirty convert exit=%d, want %d\nstdout=%s\nstderr=%s", code, ExitPartial, out, stderr)
	}
	if !strings.Contains(out, "未执行的仓库") || !strings.Contains(out, "未提交") || !strings.Contains(out, "local only") {
		t.Errorf("dirty report should include unpushed log + summary:\n%s", out)
	}
	if _, err := os.Stat(f.source); err != nil {
		t.Errorf("dirty source should remain: %v", err)
	}

	// --force：报告里仍显示被丢弃的内容，但执行成功。
	code, out, stderr = run(t, f.rt, "mirror", "convert", f.source, "--force", "--yes")
	if code != ExitOK {
		t.Fatalf("forced convert exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if !strings.Contains(out, "已转换") || !strings.Contains(out, "--force") {
		t.Errorf("forced report:\n%s", out)
	}
	if _, err := os.Stat(f.source); !os.IsNotExist(err) {
		t.Errorf("source should be removed after forced convert: %v", err)
	}
}

func TestMirrorSyncMissingRootIsPrecondition(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("sandbox path assumptions are POSIX-specific")
	}
	rt, _, _, root := sandbox(t)
	writeConfig(t, root, "version: 1\nmirror:\n  root: "+filepath.Join(root, "no-such-mirrors")+"\n")
	code, _, stderr := run(t, rt, "mirror", "sync")
	if code != ExitPrecondition {
		t.Fatalf("missing mirror root sync exit=%d, want %d\nstderr=%s", code, ExitPrecondition, stderr)
	}
	if !strings.Contains(stderr, "mirror.root") && !strings.Contains(stderr, "does not exist") {
		t.Errorf("precondition message should explain missing root:\n%s", stderr)
	}
}

func TestMirrorGetWritesIndexAndScanRebuilds(t *testing.T) {
	f := newCLIMirrorFixture(t, "indexed")
	target := manualMirrorTarget(t, f)
	code, _, stderr := run(t, f.rt, "mirror", "get", f.originURL)
	if code != ExitOK {
		t.Fatalf("mirror get exit=%d\nstderr=%s", code, stderr)
	}
	targets := findCLIMirrorTargets(t, f.mirrorRoot)
	if len(targets) != 1 {
		t.Fatalf("expected one mirror target, got %v", targets)
	}
	if targets[0] != target {
		t.Fatalf("mirror target = %s, want %s", targets[0], target)
	}
	code, out, stderr := run(t, f.rt, "mirror", "list")
	if code != ExitOK || !strings.Contains(out, target) {
		t.Fatalf("mirror get should update mirrors.db immediately: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}

	// 删掉索引后 list 必须提示先 scan，而不是偷偷扫描目录。
	dbPath := filepath.Join(f.mirrorRoot, ".bootstrap", "mirrors.db")
	if err := os.Remove(dbPath); err != nil {
		t.Fatalf("remove mirrors.db: %v", err)
	}
	code, _, stderr = run(t, f.rt, "mirror", "list")
	if code != ExitPrecondition {
		t.Fatalf("mirror list without index exit=%d, want %d\nstderr=%s", code, ExitPrecondition, stderr)
	}
	if !strings.Contains(stderr, "mirror scan") {
		t.Errorf("missing index message should point to mirror scan:\n%s", stderr)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("read-only list recreated mirrors.db: %v", err)
	}

	code, out, stderr = run(t, f.rt, "mirror", "scan", "--dry-run")
	if code != ExitOK || !strings.Contains(out, "dry-run") {
		t.Fatalf("mirror scan --dry-run: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if _, err := os.Stat(dbPath); !os.IsNotExist(err) {
		t.Fatalf("dry-run scan created mirrors.db: %v", err)
	}
	code, out, stderr = run(t, f.rt, "mirror", "scan")
	if code != ExitOK || !strings.Contains(out, "已扫描") || !strings.Contains(out, "索引已更新") {
		t.Fatalf("mirror scan: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	code, out, stderr = run(t, f.rt, "mirror", "list")
	if code != ExitOK || !strings.Contains(out, target) {
		t.Fatalf("mirror list after scan: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
}

func TestMirrorConvertMergesIntoExistingMirror(t *testing.T) {
	f := newCLIMirrorFixture(t, "merge")
	if code, out, stderr := run(t, f.rt, "repo", "scan"); code != ExitOK {
		t.Fatalf("repo scan exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	target := manualMirrorTarget(t, f)
	f.addUpstreamCommit(t)

	code, out, stderr := run(t, f.rt, "mirror", "convert", f.source, "--yes")
	if code != ExitOK || !strings.Contains(out, "已转换") {
		t.Fatalf("merge convert exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if _, err := os.Stat(f.source); !os.IsNotExist(err) {
		t.Errorf("source should be removed after merge convert: %v", err)
	}
	if got, want := cliGit(t, target, "rev-parse", "main"), cliGit(t, f.upstream, "rev-parse", "main"); got != want {
		t.Errorf("target main = %s, want upstream %s", got, want)
	}
	// 源 clone 已删除，repos.db 里对应的旧条目也要消失。
	code, out, stderr = run(t, f.rt, "repo", "list", "--json")
	if code != ExitOK || strings.Contains(out, f.source) {
		t.Fatalf("repo index should drop converted source: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	// 目标 mirror 必须在 mirrors.db 里，list 直接能查到。
	code, out, stderr = run(t, f.rt, "mirror", "list", "--json")
	if code != ExitOK || !strings.Contains(out, target) {
		t.Fatalf("mirrors.db should contain target: code=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
}

// manualMirrorTarget 用原生 git clone --mirror 建一个目标 mirror，模拟
// "用户之前已经建过 mirror"的现场（不经过 bs，因此 mirrors.db 也还不存在）。
func manualMirrorTarget(t *testing.T, f *cliMirrorFixture) string {
	t.Helper()
	target := filepath.Join(f.mirrorRoot, "localhost", strings.TrimPrefix(f.upstream, "/"))
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		t.Fatal(err)
	}
	cliGit(t, f.root, "clone", "--mirror", f.originURL, target)
	return target
}

func findCLIMirrorTargets(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && strings.HasSuffix(d.Name(), ".git") {
			if _, serr := os.Stat(filepath.Join(path, "HEAD")); serr == nil {
				out = append(out, path)
				return filepath.SkipDir
			}
		}
		return nil
	})
	return out
}
