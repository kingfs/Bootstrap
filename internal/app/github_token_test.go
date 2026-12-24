package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingfs/Bootstrap/pkg/ghrelease"
)

func githubTokenTestApp(t *testing.T) *App {
	t.Helper()
	t.Setenv("GITHUB_TOKEN", "")
	t.Setenv("GH_TOKEN", "")
	t.Setenv("BS_GITHUB_API", "")
	t.Setenv("BS_GITHUB_ASSET_BASE", "")
	a, _ := newTestApp(t)
	return a
}

func writeTokenFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGitHubTokenSourcesAndPrecedence(t *testing.T) {
	a := githubTokenTestApp(t)
	if got := a.githubToken(); got != "" {
		t.Fatalf("no token sources should yield empty, got %q", got)
	}

	// 默认文件 ~/.github-token（允许首尾换行）。
	homeToken := filepath.Join(a.Paths.HomeDir, ".github-token")
	writeTokenFile(t, homeToken, "filetok\n")
	if got := a.githubToken(); got != "filetok" {
		t.Fatalf("default token file = %q, want filetok", got)
	}

	// 环境变量优先于默认文件，GITHUB_TOKEN 优先于 GH_TOKEN。
	t.Setenv("GH_TOKEN", "ghtok")
	if got := a.githubToken(); got != "ghtok" {
		t.Fatalf("GH_TOKEN = %q, want ghtok", got)
	}
	t.Setenv("GITHUB_TOKEN", "envtok")
	if got := a.githubToken(); got != "envtok" {
		t.Fatalf("GITHUB_TOKEN = %q, want envtok", got)
	}

	// 显式 --github-token 优先于环境变量与文件。
	if err := a.ResolveGitHubToken("clitok", ""); err != nil {
		t.Fatalf("ResolveGitHubToken token: %v", err)
	}
	if got := a.githubToken(); got != "clitok" {
		t.Fatalf("explicit token = %q, want clitok", got)
	}

	// 显式 --github-token-file 同样优先于环境变量，并支持 ~ 展开。
	custom := filepath.Join(a.Paths.HomeDir, "other-token")
	writeTokenFile(t, custom, "  file2tok  \r\n")
	if err := a.ResolveGitHubToken("", "~/other-token"); err != nil {
		t.Fatalf("ResolveGitHubToken file: %v", err)
	}
	if got := a.githubToken(); got != "file2tok" {
		t.Fatalf("explicit token file = %q, want file2tok", got)
	}

	// 重置回自动模式后环境变量重新生效。
	if err := a.ResolveGitHubToken("", ""); err != nil {
		t.Fatalf("reset: %v", err)
	}
	if got := a.githubToken(); got != "envtok" {
		t.Fatalf("auto token after reset = %q, want envtok", got)
	}
}

func TestGitHubTokenExplicitFileErrors(t *testing.T) {
	a := githubTokenTestApp(t)
	home := a.Paths.HomeDir
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}

	if err := a.ResolveGitHubToken("tok", "file"); err == nil {
		t.Error("token string + token file should be rejected")
	}
	if err := a.ResolveGitHubToken("", filepath.Join(home, "missing")); err == nil {
		t.Error("missing explicit token file should fail")
	}
	empty := filepath.Join(home, "empty")
	writeTokenFile(t, empty, " \n")
	if err := a.ResolveGitHubToken("", empty); err == nil {
		t.Error("empty explicit token file should fail")
	}
	multi := filepath.Join(home, "multi")
	writeTokenFile(t, multi, "one\ntwo\n")
	if err := a.ResolveGitHubToken("", multi); err == nil || !strings.Contains(err.Error(), "single token") {
		t.Errorf("multi-line explicit token file err = %v, want single-token error", err)
	}
}

func TestGitHubTokenDefaultFileInvalidIsIgnored(t *testing.T) {
	a := githubTokenTestApp(t)
	writeTokenFile(t, filepath.Join(a.Paths.HomeDir, ".github-token"), "two tokens\n")
	if got := a.githubToken(); got != "" {
		t.Fatalf("invalid default token file should be ignored, got %q", got)
	}
}

func TestGitHubHTTPClientTokenAttachment(t *testing.T) {
	oldAPI := ghrelease.APIBaseURL
	t.Cleanup(func() { ghrelease.APIBaseURL = oldAPI })
	a := githubTokenTestApp(t)
	if err := a.ResolveGitHubToken("clitok", ""); err != nil {
		t.Fatal(err)
	}

	ghrelease.APIBaseURL = ghrelease.DefaultAPIBaseURL
	c := a.httpClient()
	if c.Token != "clitok" {
		t.Errorf("official API client token = %q, want clitok", c.Token)
	}
	if len(c.TokenHosts) != 1 || c.TokenHosts[0] != "api.github.com" {
		t.Errorf("TokenHosts = %v, want api.github.com", c.TokenHosts)
	}

	// 镜像前缀不是 GitHub 官方地址，令牌不能跟着发过去。
	ghrelease.APIBaseURL = "https://mirror.example.com/api"
	c = a.httpClient()
	if c.Token != "" || len(c.TokenHosts) != 0 {
		t.Errorf("mirror client must not get token: token=%q hosts=%v", c.Token, c.TokenHosts)
	}
}
