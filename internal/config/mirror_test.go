package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingfs/Bootstrap/pkg/proxyenv"
)

func TestMirrorDefaults(t *testing.T) {
	cfg := Defaults()
	if cfg.Mirror.Root != "/data/repos" {
		t.Errorf("mirror.root default = %q, want /data/repos", cfg.Mirror.Root)
	}
	if cfg.Mirror.Layout != "{{.Host}}/{{.Owner}}/{{.Repo}}.git" {
		t.Errorf("mirror.layout default = %q", cfg.Mirror.Layout)
	}
	if cfg.Mirror.LFS != "auto" {
		t.Errorf("mirror.lfs default = %q, want auto", cfg.Mirror.LFS)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("default config should be valid: %v", err)
	}
}

func TestMirrorValidation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*Config)
		wantSub string
	}{
		{"empty layout", func(c *Config) { c.Mirror.Layout = " " }, "mirror.layout"},
		{"layout without repo", func(c *Config) { c.Mirror.Layout = "{{.Host}}/{{.Owner}}" }, "{{.Repo}}"},
		{"layout escapes", func(c *Config) { c.Mirror.Layout = "../../{{.Repo}}.git" }, "escapes"},
		{"bad lfs", func(c *Config) { c.Mirror.LFS = "sometimes" }, "mirror.lfs"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg := Defaults()
			cfg.Proxy.Profiles = map[string]proxyenv.Profile{}
			tc.mutate(&cfg)
			err := cfg.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("Validate() = %v, want substring %q", err, tc.wantSub)
			}
		})
	}
}

func TestMirrorEnvAndTildeExpansion(t *testing.T) {
	tmp := t.TempDir()
	paths := Paths{
		ConfigDir: filepath.Join(tmp, "config"),
		StateDir:  filepath.Join(tmp, "state"),
		CacheDir:  filepath.Join(tmp, "cache"),
		HomeDir:   filepath.Join(tmp, "home"),
	}
	if err := os.MkdirAll(paths.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(paths.ConfigFile(), []byte("version: 1\nmirror:\n  root: ~/mirrors\n  lfs: never\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := Load(LoadOptions{Paths: paths, GOOS: "linux", Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := filepath.Join(paths.HomeDir, "mirrors"); res.Config.Mirror.Root != want {
		t.Errorf("mirror.root = %q, want %q (expand ~)", res.Config.Mirror.Root, want)
	}
	if res.Config.Mirror.LFS != "never" {
		t.Errorf("mirror.lfs = %q, want never", res.Config.Mirror.LFS)
	}

	// 环境变量覆盖配置文件；空字符串不算显式设置。
	env := map[string]string{"BS_MIRROR_ROOT": "/env/mirrors"}
	res, err = Load(LoadOptions{Paths: paths, GOOS: "linux", Getenv: func(k string) string { return env[k] }})
	if err != nil {
		t.Fatalf("Load env: %v", err)
	}
	if res.Config.Mirror.Root != "/env/mirrors" {
		t.Errorf("mirror.root = %q, want env override", res.Config.Mirror.Root)
	}

	// 旧配置没有 mirror 段时仍得到默认值（不能因为新增配置让老用户起不来）。
	if err := os.WriteFile(paths.ConfigFile(), []byte("version: 1\nrepo:\n  root: ~/code\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = Load(LoadOptions{Paths: paths, GOOS: "linux", Getenv: func(string) string { return "" }})
	if err != nil {
		t.Fatalf("Load legacy config: %v", err)
	}
	if res.Config.Mirror.Root != DefaultMirrorRoot || res.Config.Mirror.LFS != "auto" {
		t.Errorf("legacy config should get mirror defaults, got %+v", res.Config.Mirror)
	}
}
