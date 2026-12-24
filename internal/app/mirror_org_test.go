package app

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/kingfs/Bootstrap/pkg/ghrelease"
)

func clearProxyEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
		"http_proxy", "https_proxy", "all_proxy", "NO_PROXY", "no_proxy",
	} {
		t.Setenv(k, "")
	}
}

func fakeOwnerAPI(t *testing.T, body string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/acme":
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
	return server.URL
}

func mirrorOrgTestApp(t *testing.T) (*App, string) {
	t.Helper()
	clearProxyEnv(t)
	t.Setenv("BS_GITHUB_API", "")
	t.Setenv("BS_GITHUB_ASSET_BASE", "")
	a, root := newTestApp(t)
	a.Cfg.Repo.DefaultHost = "github.com"
	a.Cfg.Mirror.Root = filepath.Join(root, "mirrors")
	a.Cfg.Mirror.LFS = "never"
	a.DryRun = true
	a.Runner.DryRun = true
	return a, root
}

func TestMirrorGetExpandsOwnerExcludingForks(t *testing.T) {
	fakeOwnerAPI(t, `[
		{"name":"forked","full_name":"acme/forked","fork":true},
		{"name":"beta","full_name":"acme/beta","fork":false},
		{"name":"alpha","full_name":"acme/alpha","fork":false}
	]`)
	a, root := mirrorOrgTestApp(t)
	input := "https://github.com/acme"
	results, err := a.MirrorGet(context.Background(), []string{input}, MirrorOptions{})
	if err != nil {
		t.Fatalf("MirrorGet: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want 2 non-fork repos", results)
	}
	// 列表按 full_name 排序，fork 被排除。
	wantInputs := []string{"github.com/acme/alpha", "github.com/acme/beta"}
	for i, want := range wantInputs {
		got := results[i]
		if got.Input != want || got.ExpandedFrom != input {
			t.Errorf("results[%d] = %+v, want input=%s expanded_from=%s", i, got, want, input)
		}
		if got.Status != "planned" {
			t.Errorf("results[%d].Status = %q, want planned", i, got.Status)
		}
		if got.Path != filepath.Join(a.Cfg.Mirror.Root, "github.com", "acme", filepath.Base(want)+".git") {
			t.Errorf("results[%d].Path = %q", i, got.Path)
		}
	}
	if _, statErr := os.Stat(a.Cfg.Mirror.Root); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run owner expansion wrote mirror root: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(root, "mirrors")); !os.IsNotExist(statErr) {
		t.Fatalf("dry-run created mirror root: %v", statErr)
	}
}

func TestMirrorGetOwnerIncludeForks(t *testing.T) {
	fakeOwnerAPI(t, `[
		{"name":"forked","full_name":"acme/forked","fork":true},
		{"name":"alpha","full_name":"acme/alpha","fork":false}
	]`)
	a, _ := mirrorOrgTestApp(t)
	results, err := a.MirrorGet(context.Background(), []string{"acme"}, MirrorOptions{IncludeForks: true})
	if err != nil {
		t.Fatalf("MirrorGet: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want 2 repos including fork", results)
	}
	if results[0].Input != "github.com/acme/alpha" || results[1].Input != "github.com/acme/forked" {
		t.Errorf("inputs = %q, %q", results[0].Input, results[1].Input)
	}
}

func TestMirrorGetOwnerDedupesAndContinuesAfterFailures(t *testing.T) {
	fakeOwnerAPI(t, `[
		{"name":"alpha","full_name":"acme/alpha","fork":false},
		{"name":"beta","full_name":"acme/beta","fork":false}
	]`)
	a, _ := mirrorOrgTestApp(t)
	// 第一个 owner 展开出 alpha/beta；显式 alpha 应去重；GitLab 单段输入失败但不能
	// 阻断其他输入；最后显式 beta 也去重。
	inputs := []string{
		"https://github.com/acme",
		"github.com/acme/alpha",
		"https://gitlab.com/group",
		"acme/beta",
	}
	results, err := a.MirrorGet(context.Background(), inputs, MirrorOptions{})
	if err == nil {
		t.Fatal("expected an error for the unsupported GitLab owner input")
	}
	if len(results) != 3 {
		t.Fatalf("results = %+v, want alpha, beta and one failure", results)
	}
	if results[0].Input != "github.com/acme/alpha" || results[1].Input != "github.com/acme/beta" {
		t.Errorf("first two results = %+v", results[:2])
	}
	if results[2].Status != "failed" || !strings.Contains(results[2].Message, "github.com") {
		t.Errorf("failure result = %+v, want failed GitLab/GitHub-only message", results[2])
	}
	if !strings.Contains(err.Error(), "only github.com owners are supported") {
		t.Errorf("err = %v, want unsupported host hint", err)
	}
}

func TestMirrorGetOwnerListingFailureContinuesWithOtherInputs(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/users/acme" {
			w.WriteHeader(http.StatusInternalServerError)
			fmt.Fprint(w, `{"message":"boom"}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer server.Close()
	old := ghrelease.APIBaseURL
	ghrelease.APIBaseURL = server.URL
	defer func() { ghrelease.APIBaseURL = old }()
	a, _ := mirrorOrgTestApp(t)
	a.Cfg.Repo.DefaultHost = "github.com"

	results, err := a.MirrorGet(context.Background(), []string{"https://github.com/acme", "acme/ok"}, MirrorOptions{})
	if err == nil {
		t.Fatal("expected API failure")
	}
	if len(results) != 2 {
		t.Fatalf("results = %+v, want failed owner + planned repo", results)
	}
	if results[0].Status != "failed" || results[0].Input != "https://github.com/acme" {
		t.Errorf("owner failure result = %+v", results[0])
	}
	if results[1].Status != "planned" || results[1].Input != "acme/ok" {
		t.Errorf("later repo should still be planned: %+v", results[1])
	}
}

func TestMirrorGetOwnerAllForksAndEmpty(t *testing.T) {
	t.Run("all forks", func(t *testing.T) {
		fakeOwnerAPI(t, `[{"name":"fork","full_name":"acme/fork","fork":true}]`)
		a, _ := mirrorOrgTestApp(t)
		results, err := a.MirrorGet(context.Background(), []string{"https://github.com/acme"}, MirrorOptions{})
		if err == nil {
			t.Fatal("expected all-forks error")
		}
		if len(results) != 1 || results[0].Status != "failed" || !strings.Contains(results[0].Message, "--include-forks") {
			t.Fatalf("results = %+v, want actionable all-forks failure", results)
		}
	})
	t.Run("empty owner", func(t *testing.T) {
		fakeOwnerAPI(t, `[]`)
		a, _ := mirrorOrgTestApp(t)
		results, err := a.MirrorGet(context.Background(), []string{"https://github.com/acme"}, MirrorOptions{})
		if err == nil {
			t.Fatal("expected empty-owner error")
		}
		if len(results) != 1 || results[0].Status != "failed" || !strings.Contains(results[0].Message, "no repositories") {
			t.Fatalf("results = %+v, want no-repositories failure", results)
		}
	})
}

func TestMirrorGetOwnerRejectsMalformedAPIRepoName(t *testing.T) {
	// API（或镜像）返回越界/非法仓库名时必须整份 owner 失败，不能拼出 mirror 之外的路径。
	fakeOwnerAPI(t, `[{"name":"../escape","full_name":"acme/../escape","fork":false}]`)
	a, _ := mirrorOrgTestApp(t)
	results, err := a.MirrorGet(context.Background(), []string{"https://github.com/acme"}, MirrorOptions{})
	if err == nil {
		t.Fatal("expected invalid repository error")
	}
	if len(results) != 1 || results[0].Status != "failed" || !strings.Contains(results[0].Message, "invalid repository") {
		t.Fatalf("results = %+v, want invalid-repository failure", results)
	}
}
