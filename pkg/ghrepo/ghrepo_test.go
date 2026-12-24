package ghrepo

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/kingfs/Bootstrap/pkg/httpx"
)

func testClient() *httpx.Client {
	// 显式空 env：不继承宿主代理，localhost 请求必定直达 httptest。
	return httpx.New(2*time.Second, map[string]string{})
}

func TestListOwnerReposOrganizationPaginationAndForkField(t *testing.T) {
	var pages []string
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/acme":
			fmt.Fprint(w, `{"login":"acme","type":"Organization"}`)
		case "/orgs/acme/repos":
			pages = append(pages, r.URL.RawQuery)
			if r.URL.Query().Get("page") == "2" {
				fmt.Fprint(w, `[{"name":"alpha","full_name":"acme/alpha","fork":false},{"name":"archived","full_name":"acme/archived","fork":false,"archived":true}]`)
				return
			}
			w.Header().Set("Link", `</orgs/acme/repos?per_page=100&type=all&page=2>; rel="next"`)
			fmt.Fprint(w, `[{"name":"forked","full_name":"acme/forked","fork":true},{"name":"beta","full_name":"acme/beta","fork":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	repos, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "acme")
	if err != nil {
		t.Fatalf("ListOwnerRepos: %v", err)
	}
	if len(pages) != 2 {
		t.Fatalf("requested pages = %v, want 2 pages", pages)
	}
	if !strings.Contains(pages[0], "per_page=100") || !strings.Contains(pages[0], "type=all") {
		t.Errorf("first page query = %q, want per_page=100 & type=all", pages[0])
	}
	want := []string{"acme/alpha", "acme/archived", "acme/beta", "acme/forked"}
	if len(repos) != len(want) {
		t.Fatalf("repos = %+v, want %d entries", repos, len(want))
	}
	for i, full := range want {
		if repos[i].FullName != full {
			t.Errorf("repos[%d].FullName = %q, want %q", i, repos[i].FullName, full)
		}
	}
	if !repos[3].Fork {
		t.Errorf("fork flag lost: %+v", repos[3])
	}
	if !repos[1].Archived {
		t.Errorf("archived flag lost: %+v", repos[1])
	}
}

func TestListOwnerReposUserEndpoint(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/alice":
			fmt.Fprint(w, `{"login":"Alice","type":"User"}`)
		case "/users/Alice/repos":
			gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
			fmt.Fprint(w, `[{"name":"notes","full_name":"Alice/notes","fork":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	repos, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "alice")
	if err != nil {
		t.Fatalf("ListOwnerRepos: %v", err)
	}
	if len(repos) != 1 || repos[0].FullName != "Alice/notes" {
		t.Fatalf("repos = %+v", repos)
	}
	if gotPath != "/users/Alice/repos" || !strings.Contains(gotQuery, "type=owner") {
		t.Errorf("user listing request = %s?%s, want /users/Alice/repos with type=owner", gotPath, gotQuery)
	}
}

func TestListOwnerReposUsesUserReposForAuthenticatedSelf(t *testing.T) {
	var gotPath, gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/alice":
			fmt.Fprint(w, `{"login":"Alice","type":"User"}`)
		case "/user":
			fmt.Fprint(w, `{"login":"Alice"}`)
		case "/user/repos":
			gotPath, gotQuery = r.URL.Path, r.URL.RawQuery
			fmt.Fprint(w, `[{"name":"private","full_name":"Alice/private","fork":false,"private":true}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := testClient()
	c.Token = "tok"
	repos, err := ListOwnerRepos(context.Background(), c, srv.URL, "alice")
	if err != nil {
		t.Fatalf("ListOwnerRepos: %v", err)
	}
	if len(repos) != 1 || repos[0].FullName != "Alice/private" {
		t.Fatalf("repos = %+v", repos)
	}
	if gotPath != "/user/repos" || !strings.Contains(gotQuery, "type=owner") {
		t.Errorf("request = %s?%s, want /user/repos with type=owner", gotPath, gotQuery)
	}
}

func TestListOwnerReposOtherUserDoesNotUseUserRepos(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/bob":
			fmt.Fprint(w, `{"login":"bob","type":"User"}`)
		case "/user":
			fmt.Fprint(w, `{"login":"alice"}`)
		case "/users/bob/repos":
			gotPath = r.URL.Path
			fmt.Fprint(w, `[{"name":"pub","full_name":"bob/pub","fork":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := testClient()
	c.Token = "tok"
	repos, err := ListOwnerRepos(context.Background(), c, srv.URL, "bob")
	if err != nil {
		t.Fatalf("ListOwnerRepos: %v", err)
	}
	if len(repos) != 1 || repos[0].FullName != "bob/pub" {
		t.Fatalf("repos = %+v", repos)
	}
	if gotPath != "/users/bob/repos" {
		t.Errorf("request path = %q, want /users/bob/repos", gotPath)
	}
}

func TestListOwnerReposFallsBackToOrgs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/users/acme-legacy":
			// 有些代理 /users 对 org 返回 404。
			http.NotFound(w, r)
		case "/orgs/acme-legacy":
			fmt.Fprint(w, `{"login":"acme","type":"Organization"}`)
		case "/orgs/acme/repos":
			fmt.Fprint(w, `[{"name":"repo","full_name":"acme/repo","fork":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	repos, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "acme-legacy")
	if err != nil {
		t.Fatalf("ListOwnerRepos: %v", err)
	}
	if len(repos) != 1 || repos[0].FullName != "acme/repo" {
		t.Fatalf("repos = %+v", repos)
	}
}

func TestNextPageRewritesCanonicalGitHubToMirrorBase(t *testing.T) {
	var srv *httptest.Server
	var sawPage2 string
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/users/acme":
			fmt.Fprint(w, `{"login":"acme","type":"Organization"}`)
		case "/api/orgs/acme/repos":
			if r.URL.Query().Get("page") == "2" {
				sawPage2 = r.URL.Path + "?" + r.URL.RawQuery
				fmt.Fprint(w, `[{"name":"two","full_name":"acme/two","fork":false}]`)
				return
			}
			w.Header().Set("Link", `<https://api.github.com/orgs/acme/repos?page=2>; rel="next"`)
			fmt.Fprint(w, `[{"name":"one","full_name":"acme/one","fork":false}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	repos, err := ListOwnerRepos(context.Background(), testClient(), srv.URL+"/api", "acme")
	if err != nil {
		t.Fatalf("ListOwnerRepos: %v", err)
	}
	if len(repos) != 2 || repos[0].FullName != "acme/one" || repos[1].FullName != "acme/two" {
		t.Fatalf("repos = %+v", repos)
	}
	if sawPage2 != "/api/orgs/acme/repos?page=2" {
		t.Errorf("page 2 request = %q, want mirror base /api preserved", sawPage2)
	}
}

func TestListOwnerReposErrors(t *testing.T) {
	t.Run("not found", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer srv.Close()
		_, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "missing")
		if err == nil || !strings.Contains(err.Error(), "not found") || !strings.Contains(err.Error(), "missing") {
			t.Fatalf("err = %v, want owner-not-found error", err)
		}
	})

	t.Run("rate limit", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"message":"API rate limit exceeded"}`)
		}))
		defer srv.Close()
		_, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "acme")
		if err == nil || !strings.Contains(err.Error(), "rate limit") || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
			t.Fatalf("err = %v, want actionable rate-limit hint", err)
		}
	})

	t.Run("unauthorized", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"message":"Bad credentials"}`)
		}))
		defer srv.Close()
		_, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "acme")
		if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "GITHUB_TOKEN") {
			t.Fatalf("err = %v, want unauthorized hint", err)
		}
	})

	t.Run("bad JSON", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/users/acme" {
				fmt.Fprint(w, `{"login":"acme","type":"User"}`)
				return
			}
			fmt.Fprint(w, `<html>not json</html>`)
		}))
		defer srv.Close()
		_, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "acme")
		if err == nil || !strings.Contains(err.Error(), "decode response") {
			t.Fatalf("err = %v, want decode error", err)
		}
	})

	t.Run("pagination loop", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/users/acme":
				fmt.Fprint(w, `{"login":"acme","type":"User"}`)
			case "/users/acme/repos":
				w.Header().Set("Link", `<`+r.URL.RequestURI()+`>; rel="next"`)
				fmt.Fprint(w, `[{"name":"a","full_name":"acme/a","fork":false}]`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		_, err := ListOwnerRepos(context.Background(), testClient(), srv.URL, "acme")
		if err == nil || !strings.Contains(err.Error(), "pagination loop") {
			t.Fatalf("err = %v, want pagination loop error", err)
		}
	})
}

func TestListOwnerReposValidation(t *testing.T) {
	c := testClient()
	if _, err := ListOwnerRepos(context.Background(), nil, "https://api.github.com", "acme"); err == nil {
		t.Error("nil client should fail")
	}
	if _, err := ListOwnerRepos(context.Background(), c, "  ", "acme"); err == nil {
		t.Error("empty API base should fail")
	}
	if _, err := ListOwnerRepos(context.Background(), c, "https://api.github.com", " "); err == nil {
		t.Error("empty owner should fail")
	}
}
