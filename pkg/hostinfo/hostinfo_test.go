package hostinfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/kingfs/Bootstrap/pkg/fsx"
)

const ubuntuOSRelease = `PRETTY_NAME="Ubuntu 24.04.1 LTS"
NAME="Ubuntu"
VERSION_ID="24.04"
ID=ubuntu
ID_LIKE=debian
`

func fakeEnv(goos string, files map[string]string, lookPath ...string) Env {
	available := map[string]bool{}
	for _, p := range lookPath {
		available[p] = true
	}
	return Env{
		GOOS:   goos,
		GOARCH: "arm64",
		Getenv: func(k string) string {
			if k == "SHELL" {
				return "/bin/zsh"
			}
			return ""
		},
		LookPath: func(name string) (string, error) {
			if available[name] {
				return "/usr/bin/" + name, nil
			}
			return "", exec.ErrNotFound
		},
		ReadFile: func(p string) ([]byte, error) {
			if v, ok := files[p]; ok {
				return []byte(v), nil
			}
			return nil, os.ErrNotExist
		},
		Stat: func(p string) (os.FileInfo, error) {
			if _, ok := files[p]; ok {
				return nil, nil
			}
			return nil, os.ErrNotExist
		},
		HomeDir: "/home/kingfs",
		Euid:    1000,
		// 默认"父进程未知"：真实探测会去看 go test 的父进程（不是 shell），
		// 让用例依赖宿主的进程树就失去确定性了；需要时各自覆盖。
		ParentProcess: func() string { return "" },
	}
}

func TestDetectLinuxUbuntu(t *testing.T) {
	p := DetectWith(fakeEnv("linux", map[string]string{
		"/etc/os-release": ubuntuOSRelease,
	}, "apt-get", "brew", "sudo"))

	if p.OS != "linux" || p.Arch != "arm64" {
		t.Fatalf("OS/Arch = %s/%s, want linux/arm64", p.OS, p.Arch)
	}
	if p.Distro != "ubuntu" || p.DistroVer != "24.04" {
		t.Errorf("Distro = %q %q, want ubuntu 24.04", p.Distro, p.DistroVer)
	}
	if len(p.DistroLike) != 1 || p.DistroLike[0] != "debian" {
		t.Errorf("DistroLike = %v, want [debian]", p.DistroLike)
	}
	if p.Shell != "zsh" {
		t.Errorf("Shell = %q, want zsh", p.Shell)
	}
	if p.IsRoot {
		t.Error("IsRoot = true, want false (euid 1000)")
	}
	if !p.HasSudo {
		t.Error("HasSudo = false, want true")
	}
	want := []string{"apt-get", "brew"}
	if len(p.PackageManagers) != len(want) {
		t.Fatalf("PackageManagers = %v, want %v", p.PackageManagers, want)
	}
	for i := range want {
		if p.PackageManagers[i] != want[i] {
			t.Errorf("PackageManagers = %v, want %v", p.PackageManagers, want)
		}
	}
	if p.HomeDir != "/home/kingfs" {
		t.Errorf("HomeDir = %q", p.HomeDir)
	}
}

func TestDetectLinuxContainerAndWSL(t *testing.T) {
	p := DetectWith(fakeEnv("linux", map[string]string{
		"/etc/os-release": ubuntuOSRelease,
		"/.dockerenv":     "",
	}))
	if !p.IsContainer {
		t.Error("IsContainer = false, want true with /.dockerenv")
	}
	if p.IsWSL {
		t.Error("IsWSL = true, want false")
	}
}

func TestDetectDarwin(t *testing.T) {
	env := fakeEnv("darwin", map[string]string{}, "brew")
	env.Getenv = func(k string) string {
		if k == "SHELL" {
			return "/bin/bash"
		}
		return ""
	}
	p := DetectWith(env)
	if p.OS != "darwin" {
		t.Fatalf("OS = %q, want darwin", p.OS)
	}
	if p.Distro != "" {
		t.Errorf("Distro = %q, want empty on darwin", p.Distro)
	}
	if len(p.PackageManagers) != 1 || p.PackageManagers[0] != "brew" {
		t.Errorf("PackageManagers = %v, want [brew]", p.PackageManagers)
	}
}

func TestDetectWindowsShell(t *testing.T) {
	env := fakeEnv("windows", map[string]string{}, "winget", "scoop")
	env.Getenv = func(k string) string {
		if k == "PSModulePath" {
			return `C:\Program Files\PowerShell\Modules`
		}
		return ""
	}
	p := DetectWith(env)
	if p.Shell != "pwsh" {
		t.Errorf("Shell = %q, want pwsh", p.Shell)
	}
	if len(p.PackageManagers) != 2 {
		t.Errorf("PackageManagers = %v, want 2 entries", p.PackageManagers)
	}

	// 没有 PowerShell 痕迹时判定为 cmd。
	env.Getenv = func(string) string { return "" }
	if got := DetectWith(env).Shell; got != "cmd" {
		t.Errorf("Shell = %q, want cmd", got)
	}
}

// TestDetectWindowsShellFromParentProcess：Windows 上看"bs 是被哪个进程拉起来的"。
// 这是 cmd 与 PowerShell 之间唯一可靠的判据（见 detectWindowsShell 的注释）。
func TestDetectWindowsShellFromParentProcess(t *testing.T) {
	cases := []struct{ parent, want string }{
		{`C:\Windows\System32\cmd.exe`, "cmd"},
		{`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`, "powershell"},
		{`C:\Program Files\PowerShell\7\pwsh.exe`, "pwsh"},
		{`C:\Program Files\Git\bin\bash.exe`, "bash"},
	}
	for _, tc := range cases {
		env := fakeEnv("windows", map[string]string{})
		env.Getenv = func(string) string { return "" }
		env.ParentProcess = func() string { return tc.parent }
		if got := DetectWith(env).Shell; got != tc.want {
			t.Errorf("父进程 %q：Shell = %q，want %q", tc.parent, got, tc.want)
		}
	}
}

// TestWindowsShellName 钉住"进程名可能是 Windows 路径，而测试可能跑在 Linux 上"：
// 两种分隔符都要认（曾经用 filepath.Base，Linux 上不认 `\`，CI 直接红）。
func TestWindowsShellName(t *testing.T) {
	cases := map[string]string{
		`C:\Windows\System32\cmd.exe`:                               "cmd",
		`c:/windows/system32/CMD.EXE`:                               "cmd",
		`C:\Windows\System32\WindowsPowerShell\v1.0\powershell.exe`: "powershell",
		`C:\Program Files\PowerShell\7\pwsh.exe`:                    "pwsh",
		"/usr/bin/bash":                                             "bash",
		`C:\Program Files\Git\usr\bin\sh.exe`:                       "bash",
		"powershell":                                                "powershell",
		`C:\Windows\System32\conhost.exe`:                           "", // 不认识的进程：空串，由调用方兜底
		"":                                                          "",
	}
	for in, want := range cases {
		if got := windowsShellName(in); got != want {
			t.Errorf("windowsShellName(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestDetectWindowsShellParentWinsOverEnv：PSModulePath 是**机器级**变量，cmd 里
// 也有；父进程已经说清是 cmd 时不能因为它就改判 PowerShell（这正是用户遇到的 bug：
// cmd 里 `bs proxy env` 输出 `$env:FOO = ...`，cmd 根本执行不了）。
func TestDetectWindowsShellParentWinsOverEnv(t *testing.T) {
	env := fakeEnv("windows", map[string]string{})
	env.Getenv = func(k string) string {
		switch k {
		case "PSModulePath":
			return `C:\Program Files\WindowsPowerShell\Modules`
		case "BS_SHELL":
			return "pwsh"
		}
		return ""
	}
	env.ParentProcess = func() string { return `C:\Windows\System32\cmd.exe` }
	if got := DetectWith(env).Shell; got != "cmd" {
		t.Errorf("Shell = %q, want cmd（父进程优先）", got)
	}
}

// TestDetectWindowsShellFallsBackToBSShell：父进程名拿不到时，才看片段设置的
// BS_SHELL（它知道自己是 5.x 还是 7+）。
func TestDetectWindowsShellFallsBackToBSShell(t *testing.T) {
	env := fakeEnv("windows", map[string]string{})
	env.Getenv = func(k string) string {
		if k == "BS_SHELL" {
			return "powershell"
		}
		return ""
	}
	if got := DetectWith(env).Shell; got != "powershell" {
		t.Errorf("Shell = %q, want powershell", got)
	}
}

// TestDocumentsDir：非 Windows 就是 <home>/Documents；Windows 也只在"home 就是
// 当前登录用户的家目录"时才读注册表——测试里的临时 home 必须退回约定路径，
// 否则会写到真实用户的 profile（绝对不能发生的副作用）。
func TestDocumentsDir(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if got, want := DocumentsDir("linux", home), fsx.JoinFor("linux", home, "Documents"); got != want {
		t.Errorf("DocumentsDir(linux) = %q, want %q", got, want)
	}
	if got, want := DocumentsDir("windows", home), fsx.JoinFor("windows", home, "Documents"); got != want {
		t.Errorf("DocumentsDir(windows, 沙箱 home) = %q, want %q（不能读注册表）", got, want)
	}
}

// TestDetectShellFallsBackToPasswd：容器里常常没有 $SHELL（`docker run -it ubuntu bash`
// 就是如此）。这时改看 /etc/passwd 里当前用户的登录 shell，别把 shell 探测成空串——
// 空串会让 `bs init` 的 shell 集成整段失败。
func TestDetectShellFallsBackToPasswd(t *testing.T) {
	env := fakeEnv("linux", map[string]string{
		"/etc/os-release": ubuntuOSRelease,
		"/etc/passwd":     "root:x:0:0:root:/root:/bin/bash\ndaemon:x:1:1::/:/usr/sbin/nologin\n",
	})
	env.Getenv = func(string) string { return "" }
	env.Euid = 0
	if p := DetectWith(env); p.Shell != "bash" {
		t.Errorf("Shell = %q, want bash（$SHELL 缺失时应看 /etc/passwd）", p.Shell)
	}

	// 用户名优先于 uid：同一个 uid 匹配不上时按 $USER 找。
	env.Euid = 1000
	env.Getenv = func(k string) string {
		if k == "USER" {
			return "daemon"
		}
		return ""
	}
	// daemon 的登录 shell 是 nologin（不是 shell）→ 不能被当成 shell 返回。
	if p := DetectWith(env); p.Shell != "" {
		t.Errorf("Shell = %q, want empty（nologin 不是 shell）", p.Shell)
	}
}

// TestDetectShellFallsBackToParentProcess：/etc/passwd 也给不出答案时，
// 看父进程是谁（bs 是被哪个 shell 拉起来的）。
func TestDetectShellFallsBackToParentProcess(t *testing.T) {
	env := fakeEnv("linux", map[string]string{
		"/etc/os-release":   ubuntuOSRelease,
		"/proc/self/status": "Name:\tbs\nPPid:\t4242\n",
		"/proc/4242/comm":   "zsh\n",
	})
	env.Getenv = func(string) string { return "" }
	if p := DetectWith(env); p.Shell != "zsh" {
		t.Errorf("Shell = %q, want zsh（父进程是 zsh）", p.Shell)
	}

	// 什么都拿不到时必须是空串（调用方据此跳过 shell 集成），不能瞎猜 bash。
	bare := fakeEnv("linux", map[string]string{})
	bare.Getenv = func(string) string { return "" }
	if p := DetectWith(bare); p.Shell != "" {
		t.Errorf("Shell = %q, want empty（探测不到就如实报告）", p.Shell)
	}
}

func TestNormalizeArch(t *testing.T) {
	tests := map[string]string{"x86_64": "amd64", "aarch64": "arm64", "i686": "386", "arm64": "arm64", "riscv64": "riscv64"}
	for in, want := range tests {
		if got := normalizeArch(in); got != want {
			t.Errorf("normalizeArch(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParseOSReleaseTolerant(t *testing.T) {
	got := parseOSRelease("# comment\n\nID=fedora\nVERSION_ID=\"39\"\nID_LIKE=\"rhel centos\"\n")
	if got["ID"] != "fedora" || got["VERSION_ID"] != "39" {
		t.Errorf("parseOSRelease = %v", got)
	}
	if got["ID_LIKE"] != "rhel centos" {
		t.Errorf("ID_LIKE = %q", got["ID_LIKE"])
	}
}

func TestArchAndOSAliases(t *testing.T) {
	if aliases := ArchAliases("amd64"); len(aliases) < 2 || aliases[0] != "amd64" {
		t.Errorf("ArchAliases(amd64) = %v", aliases)
	}
	if aliases := OSAliases("darwin"); len(aliases) < 2 || aliases[0] != "darwin" {
		t.Errorf("OSAliases(darwin) = %v", aliases)
	}
	if aliases := OSAliases("windows"); len(aliases) < 2 {
		t.Errorf("OSAliases(windows) = %v", aliases)
	}
}
