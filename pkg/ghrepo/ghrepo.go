// Package ghrepo 封装 GitHub 用户/组织仓库列表的 REST 约定。
//
// 与业务无关（可独立复用于任何"列出 GitHub owner 下仓库"的场景），因此放在 pkg/。
// 本包不读环境变量、不写配置：API 前缀与带凭据的客户端由调用方传入，便于镜像前缀
// （BS_GITHUB_API）与单测注入。
package ghrepo

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"github.com/kingfs/Bootstrap/pkg/httpx"
)

// maxPageBody 防止异常响应把整页读进无限内存；100 个仓库的 JSON 远小于这个值。
const maxPageBody = 8 << 20

// Repository 是列仓库时用到的字段（只保留 mirror 决策需要的部分）。
type Repository struct {
	Name     string `json:"name"`
	FullName string `json:"full_name"`
	Fork     bool   `json:"fork"`
	Archived bool   `json:"archived"`
}

type ownerInfo struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// ListOwnerRepos 列出 GitHub 用户或组织拥有的仓库（包含 fork，由调用方决定是否过滤）。
//
// 先查 /users/{owner} 判断类型：user 走 /users/{owner}/repos（type=owner，只列其
// 自己拥有的仓库，不含仅作为成员可访问的仓库），organization 走 /orgs/{owner}/repos。
// 带令牌查询"令牌本人"的用户时改走 /user/repos：GitHub 的 /users/{user}/repos 只列公开仓库，
// 私有仓库要从 /user/repos 取。返回结果按 full_name 排序，便于稳定输出与测试。
func ListOwnerRepos(ctx context.Context, c *httpx.Client, apiBase, owner string) ([]Repository, error) {
	if c == nil {
		return nil, errors.New("list GitHub repositories: nil HTTP client")
	}
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		return nil, errors.New("list GitHub repositories: empty API base URL")
	}
	owner = strings.TrimSpace(owner)
	if owner == "" {
		return nil, errors.New("list GitHub repositories: empty owner")
	}

	login, kind, err := lookupOwner(ctx, c, base, owner)
	if err != nil {
		return nil, err
	}
	var listURL string
	if strings.EqualFold(kind, "organization") {
		listURL = base + "/orgs/" + url.PathEscape(login) + "/repos?per_page=100&type=all&sort=full_name&direction=asc"
	} else {
		listURL = base + "/users/" + url.PathEscape(login) + "/repos?per_page=100&type=owner&sort=full_name&direction=asc"
		if strings.TrimSpace(c.Token) != "" {
			me, merr := authenticatedLogin(ctx, c, base)
			if merr != nil {
				return nil, merr
			}
			if me != "" && strings.EqualFold(me, login) {
				listURL = base + "/user/repos?per_page=100&type=owner&sort=full_name&direction=asc"
			}
		}
	}
	repos, err := listAllPages(ctx, c, base, login, listURL)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(repos, func(i, j int) bool {
		li, lj := strings.ToLower(repos[i].FullName), strings.ToLower(repos[j].FullName)
		if li != lj {
			return li < lj
		}
		return repos[i].FullName < repos[j].FullName
	})
	return repos, nil
}

// authenticatedLogin 返回当前令牌对应的 GitHub 登录名。
func authenticatedLogin(ctx context.Context, c *httpx.Client, base string) (string, error) {
	data, err := c.GetBytes(ctx, base+"/user")
	if err != nil {
		return "", githubAPIError("resolve authenticated GitHub user", err)
	}
	var info ownerInfo
	if jerr := json.Unmarshal(data, &info); jerr != nil {
		return "", fmt.Errorf("parse authenticated GitHub user: %w", jerr)
	}
	return strings.TrimSpace(info.Login), nil
}

// lookupOwner 判断 owner 是用户还是组织，并返回 GitHub 返回的规范 login。
//
// 某些代理/镜像只实现了 /orgs 而没实现 /users 对组织的返回，所以 /users 404 时
// 再试一次 /orgs；其它错误（限流、认证、网络）直接返回，不做第二次请求。
func lookupOwner(ctx context.Context, c *httpx.Client, base, owner string) (login, kind string, err error) {
	data, uerr := c.GetBytes(ctx, base+"/users/"+url.PathEscape(owner))
	if uerr == nil {
		var info ownerInfo
		if jerr := json.Unmarshal(data, &info); jerr != nil {
			return "", "", fmt.Errorf("parse GitHub owner %s: %w", owner, jerr)
		}
		login = strings.TrimSpace(info.Login)
		if login == "" {
			login = owner
		}
		return login, strings.ToLower(strings.TrimSpace(info.Type)), nil
	}
	if statusCode(uerr) == http.StatusNotFound {
		data, oerr := c.GetBytes(ctx, base+"/orgs/"+url.PathEscape(owner))
		if oerr == nil {
			var info ownerInfo
			if jerr := json.Unmarshal(data, &info); jerr != nil {
				return "", "", fmt.Errorf("parse GitHub organization %s: %w", owner, jerr)
			}
			login = strings.TrimSpace(info.Login)
			if login == "" {
				login = owner
			}
			return login, "organization", nil
		}
		// /orgs 回退如果撞上限流/认证错误，要报那个真正的失败，而不是原始 404。
		if statusCode(oerr) != http.StatusNotFound {
			return "", "", githubAPIError("resolve GitHub owner "+owner, oerr)
		}
		return "", "", githubAPIError("resolve GitHub owner "+owner, uerr)
	}
	return "", "", githubAPIError("resolve GitHub owner "+owner, uerr)
}

func listAllPages(ctx context.Context, c *httpx.Client, base, owner, firstURL string) ([]Repository, error) {
	var all []Repository
	next := firstURL
	seen := make(map[string]bool)
	for next != "" {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if seen[next] {
			return nil, fmt.Errorf("list repositories for %s: pagination loop at %s", owner, next)
		}
		seen[next] = true
		resp, err := c.GetCtx(ctx, next)
		if err != nil {
			return nil, githubAPIError("list repositories for "+owner, err)
		}
		var page []Repository
		var decodeErr error
		func() {
			defer resp.Body.Close()
			decodeErr = json.NewDecoder(io.LimitReader(resp.Body, maxPageBody)).Decode(&page)
		}()
		if decodeErr != nil {
			return nil, fmt.Errorf("list repositories for %s: decode response: %w", owner, decodeErr)
		}
		for i := range page {
			r := page[i]
			r.Name = strings.TrimSpace(r.Name)
			r.FullName = strings.TrimSpace(r.FullName)
			if r.FullName == "" && r.Name != "" {
				r.FullName = owner + "/" + r.Name
			}
			if r.Name == "" && r.FullName != "" {
				if idx := strings.LastIndex(r.FullName, "/"); idx >= 0 {
					r.Name = r.FullName[idx+1:]
				}
			}
			if r.Name == "" || r.FullName == "" {
				return nil, fmt.Errorf("list repositories for %s: response entry missing name", owner)
			}
			page[i] = r
		}
		all = append(all, page...)
		current := resp.Request.URL
		if current == nil {
			current, _ = url.Parse(next)
		}
		next, err = nextPageURL(resp.Header.Get("Link"), current, base)
		if err != nil {
			return nil, fmt.Errorf("list repositories for %s: %w", owner, err)
		}
	}
	return all, nil
}

// nextPageURL 从 Link 头里取 rel="next" 的地址。
//
// 支持相对地址；当 API 前缀被 BS_GITHUB_API 指到镜像、而 Link 仍给的是官方
// api.github.com 地址时，把主机（以及镜像的前缀路径）换回配置的前缀，避免翻页
// 时绕过镜像。令牌是否发送仍由 httpx 的白名单决定，这里不碰凭据。
func nextPageURL(header string, current *url.URL, apiBase string) (string, error) {
	if strings.TrimSpace(header) == "" {
		return "", nil
	}
	for _, part := range strings.Split(header, ",") {
		segs := strings.Split(strings.TrimSpace(part), ";")
		if len(segs) < 2 {
			continue
		}
		raw := strings.TrimSpace(segs[0])
		if !strings.HasPrefix(raw, "<") || !strings.HasSuffix(raw, ">") {
			continue
		}
		isNext := false
		for _, p := range segs[1:] {
			p = strings.TrimSpace(p)
			if !strings.HasPrefix(strings.ToLower(p), "rel=") {
				continue
			}
			val := strings.Trim(p[len("rel="):], `"`)
			for _, rel := range strings.Fields(val) {
				if strings.EqualFold(rel, "next") {
					isNext = true
					break
				}
			}
		}
		if !isNext {
			continue
		}
		u, err := url.Parse(strings.TrimSuffix(strings.TrimPrefix(raw, "<"), ">"))
		if err != nil {
			return "", fmt.Errorf("parse next page URL %q: %w", raw, err)
		}
		if current != nil {
			u = current.ResolveReference(u)
		}
		if u.Scheme != "http" && u.Scheme != "https" {
			return "", fmt.Errorf("next page URL %q is not HTTP(S)", raw)
		}
		if strings.EqualFold(u.Hostname(), "api.github.com") {
			if base, berr := url.Parse(apiBase); berr == nil && base.Host != "" &&
				!strings.EqualFold(u.Host, base.Host) {
				prefix := strings.TrimRight(base.Path, "/")
				u.Scheme = base.Scheme
				u.Host = base.Host
				if prefix != "" && !strings.HasPrefix(u.Path, prefix+"/") && u.Path != prefix {
					u.Path = prefix + u.Path
				}
			}
		}
		return u.String(), nil
	}
	return "", nil
}

func statusCode(err error) int {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		return se.Status
	}
	return 0
}

// githubAPIError 把常见的 GitHub API 失败翻译成可行动的提示（限流/认证/私有仓库）。
func githubAPIError(action string, err error) error {
	var se *httpx.StatusError
	if errors.As(err, &se) {
		body := strings.ToLower(se.Body)
		switch {
		case se.Status == http.StatusUnauthorized:
			return fmt.Errorf("%s: GitHub API returned 401 Unauthorized (check GITHUB_TOKEN/GH_TOKEN, --github-token, or ~/.github-token): %w", action, err)
		case (se.Status == http.StatusForbidden || se.Status == http.StatusTooManyRequests) &&
			(se.Status == http.StatusTooManyRequests || strings.Contains(body, "rate limit") || strings.Contains(body, "secondary rate")):
			return fmt.Errorf("%s: GitHub API rate limit reached; provide a token via GITHUB_TOKEN/GH_TOKEN, --github-token, --github-token-file, or ~/.github-token to raise the limit from 60 to 5000 requests/hour: %w", action, err)
		case se.Status == http.StatusForbidden:
			return fmt.Errorf("%s: GitHub API denied access (403); for private repositories provide a token via GITHUB_TOKEN/GH_TOKEN, --github-token, or ~/.github-token: %w", action, err)
		case se.Status == http.StatusNotFound:
			return fmt.Errorf("%s: not found or not accessible: %w", action, err)
		}
	}
	return fmt.Errorf("%s: %w", action, err)
}
