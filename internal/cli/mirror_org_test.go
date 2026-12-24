package cli

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingfs/Bootstrap/internal/app"
	"github.com/kingfs/Bootstrap/pkg/ghrelease"
)

func startMirrorOwnerAPI(t *testing.T, status int, body string) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			w.WriteHeader(status)
		}
		switch r.URL.Path {
		case "/users/acme":
			if status != 0 {
				fmt.Fprint(w, body)
				return
			}
			fmt.Fprint(w, `{"login":"acme","type":"Organization"}`)
		case "/orgs/acme/repos":
			fmt.Fprint(w, body)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	old := ghrelease.APIBaseURL
	ghrelease.APIBaseURL = server.URL
	t.Cleanup(func() { ghrelease.APIBaseURL = old })
}

func mirrorOwnerCLI(t *testing.T) (*Runtime, string) {
	t.Helper()
	t.Setenv("BS_GITHUB_API", "")
	t.Setenv("BS_GITHUB_ASSET_BASE", "")
	rt, _, _, root := sandbox(t)
	writeConfig(t, root, "version: 1\nmirror:\n  root: "+filepath.Join(root, "mirrors")+"\n  lfs: never\n")
	return rt, root
}

func TestMirrorGetOwnerDryRunJSONExcludesForks(t *testing.T) {
	startMirrorOwnerAPI(t, 0, `[
		{"name":"forked","full_name":"acme/forked","fork":true},
		{"name":"beta","full_name":"acme/beta","fork":false},
		{"name":"alpha","full_name":"acme/alpha","fork":false}
	]`)
	rt, root := mirrorOwnerCLI(t)
	code, out, stderr := run(t, rt, "mirror", "get", "https://github.com/acme", "--dry-run", "--json")
	if code != ExitOK {
		t.Fatalf("mirror get owner exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	var results []app.MirrorGetResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want 2 non-fork repos", results)
	}
	if results[0].Input != "github.com/acme/alpha" || results[1].Input != "github.com/acme/beta" {
		t.Errorf("inputs = %q, %q", results[0].Input, results[1].Input)
	}
	if results[0].ExpandedFrom != "https://github.com/acme" {
		t.Errorf("ExpandedFrom = %q", results[0].ExpandedFrom)
	}
	if results[0].Status != "planned" {
		t.Errorf("status = %q, want planned", results[0].Status)
	}
	if _, err := os.Stat(filepath.Join(root, "mirrors")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created mirror root: %v", err)
	}
}

// 单个仓库走原有仓库地址解析，完全不碰 GitHub API：即使 API 不可达也应能计划成功。
func TestMirrorGetRepoURLDoesNotNeedOwnerAPI(t *testing.T) {
	old := ghrelease.APIBaseURL
	ghrelease.APIBaseURL = "http://127.0.0.1:9"
	t.Cleanup(func() { ghrelease.APIBaseURL = old })
	rt, root := mirrorOwnerCLI(t)
	url := "https://github.com/kata-containers/repo_name"
	code, out, stderr := run(t, rt, "mirror", "get", url, "--dry-run", "--json")
	if code != ExitOK {
		t.Fatalf("repo URL exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	var results []app.MirrorGetResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(results) != 1 || results[0].Input != url {
		t.Fatalf("results = %+v, want one repo result with original input", results)
	}
	wantPath := filepath.Join(root, "mirrors", "github.com", "kata-containers", "repo_name.git")
	if results[0].Path != wantPath {
		t.Errorf("path = %q, want %q", results[0].Path, wantPath)
	}
	if results[0].ExpandedFrom != "" {
		t.Errorf("ExpandedFrom = %q, want empty for direct repo URL", results[0].ExpandedFrom)
	}
}

func TestMirrorGetOwnerIncludeForksFlag(t *testing.T) {
	startMirrorOwnerAPI(t, 0, `[
		{"name":"forked","full_name":"acme/forked","fork":true},
		{"name":"alpha","full_name":"acme/alpha","fork":false}
	]`)
	rt, _ := mirrorOwnerCLI(t)
	code, out, stderr := run(t, rt, "mirror", "get", "https://github.com/acme", "--include-forks", "--dry-run")
	if code != ExitOK {
		t.Fatalf("mirror get --include-forks exit=%d\nstdout=%s\nstderr=%s", code, out, stderr)
	}
	if !strings.Contains(out, "acme/alpha") || !strings.Contains(out, "acme/forked") {
		t.Errorf("output should include fork when flag is set:\n%s", out)
	}
}

func TestMirrorGetOwnerPartialFailureExitCode(t *testing.T) {
	startMirrorOwnerAPI(t, http.StatusInternalServerError, `{"message":"boom"}`)
	rt, _ := mirrorOwnerCLI(t)
	code, out, stderr := run(t, rt, "mirror", "get", "https://github.com/acme", "acme/ok", "--dry-run", "--json")
	if code != ExitPartial {
		t.Fatalf("partial failure exit=%d, want %d\nstdout=%s\nstderr=%s", code, ExitPartial, out, stderr)
	}
	var results []app.MirrorGetResult
	if err := json.Unmarshal([]byte(out), &results); err != nil {
		t.Fatalf("invalid JSON: %v\n%s", err, out)
	}
	if len(results) != 2 || results[0].Status != "failed" || results[1].Status != "planned" {
		t.Fatalf("results = %+v", results)
	}
	if stderr == "" {
		t.Error("partial failure should report an error on stderr")
	}
}

func TestMirrorGetOwnerAllForksExitFail(t *testing.T) {
	startMirrorOwnerAPI(t, 0, `[{"name":"fork","full_name":"acme/fork","fork":true}]`)
	rt, _ := mirrorOwnerCLI(t)
	code, out, stderr := run(t, rt, "mirror", "get", "https://github.com/acme", "--dry-run")
	if code != ExitFail {
		t.Fatalf("all-forks exit=%d, want %d\nstdout=%s\nstderr=%s", code, ExitFail, out, stderr)
	}
	if out == "" || stderr == "" {
		t.Errorf("all-forks should show failed result and error:\nstdout=%s\nstderr=%s", out, stderr)
	}
}

func TestGitHubTokenFlagsValidation(t *testing.T) {
	t.Run("conflicting flags", func(t *testing.T) {
		rt, _, _, _ := sandbox(t)
		code, _, stderr := run(t, rt,
			"--github-token", "tok", "--github-token-file", "file",
			"mirror", "get", "acme/repo", "--dry-run")
		if code != ExitUsage {
			t.Fatalf("conflicting token flags exit=%d, want %d\nstderr=%s", code, ExitUsage, stderr)
		}
		if !strings.Contains(stderr, "不能同时使用") {
			t.Errorf("stderr = %q", stderr)
		}
	})
	t.Run("missing explicit token file", func(t *testing.T) {
		rt, _, _, root := sandbox(t)
		missing := filepath.Join(root, "no-such-token")
		code, _, stderr := run(t, rt,
			"--github-token-file", missing,
			"mirror", "get", "acme/repo", "--dry-run")
		if code != ExitPrecondition {
			t.Fatalf("missing token file exit=%d, want %d\nstderr=%s", code, ExitPrecondition, stderr)
		}
		if !strings.Contains(stderr, "GitHub token file") {
			t.Errorf("stderr should explain token file failure: %q", stderr)
		}
	})
	t.Run("explicit token string accepted", func(t *testing.T) {
		rt, _, _, _ := sandbox(t)
		code, _, stderr := run(t, rt, "--github-token", "tok", "version")
		if code != ExitOK {
			t.Fatalf("--github-token version exit=%d\nstderr=%s", code, stderr)
		}
	})
}
