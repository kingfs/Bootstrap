// Package giturl 把用户给出的各种仓库地址写法归一化为一个仓库引用。
//
// 支持的输入形态（详见 docs/design.md §9.1）：
//
//	kingfs/Bootstrap
//	https://github.com/kingfs/Bootstrap
//	https://github.com/kingfs/Bootstrap.git
//	git@github.com:kingfs/Bootstrap.git
//	ssh://git@gitlab.com/group/sub/proj.git
//	https://github.com/kingfs/Bootstrap/tree/main/internal/foo
//	https://github.com/kingfs/Bootstrap/releases/tag/v0.3.0
//	https://github.com/kingfs/Bootstrap#dev
//
// 纯字符串处理，不发任何网络请求，因此可被大量表驱动测试覆盖。
package giturl

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// DefaultHost 是简写形式（owner/repo）默认归属的主机。
const DefaultHost = "github.com"

// Ref 是一个归一化后的仓库引用。
type Ref struct {
	Host    string // github.com / gitlab.com / <自建域名>
	Owner   string // kingfs；GitLab 多级 namespace 形如 group/sub
	Repo    string // Bootstrap
	Ref     string // 分支/标签/提交，可空
	SubPath string // 仓库内路径，可空
	Raw     string // 原始输入
	SCP     bool   // 输入是否是 git@host:path 形式
	Scheme  string // https / http / ssh / git，可空
}

// Slug 返回 host/owner/repo 三段式标识。
func (r Ref) Slug() string {
	return r.Host + "/" + r.Owner + "/" + r.Repo
}

// String 返回人类可读的完整标识（含 ref/subpath）。
func (r Ref) String() string {
	s := r.Slug()
	if r.Ref != "" {
		s += "@" + r.Ref
	}
	if r.SubPath != "" {
		s += " (" + r.SubPath + ")"
	}
	return s
}

// CloneURL 按协议生成 git clone 用的地址。
//
// protocol 取值 "https"（默认）或 "ssh"；来自 scp-like 或 ssh scheme 的输入天然按 ssh 处理。
func (r Ref) CloneURL(protocol string) string {
	if strings.EqualFold(protocol, "ssh") || r.SCP || r.Scheme == "ssh" || r.Scheme == "git" {
		return "git@" + r.Host + ":" + r.Owner + "/" + r.Repo + ".git"
	}
	return "https://" + r.Host + "/" + r.Owner + "/" + r.Repo + ".git"
}

// webPathKeywords 是出现在 owner/repo 之后、用于定位 ref 与子路径的网页路径关键字。
//
// 只在段下标 >= 2 处匹配，因此 owner 与 repo 自身叫这些名字不受影响
// （仓库名在 index 1，多级 namespace 的中间段在 index >= 2，存在理论歧义，见 docs）。
var webPathKeywords = map[string]bool{
	"tree": true, "blob": true, "commit": true, "commits": true,
	"releases": true, "pull": true, "pulls": true, "merge_requests": true,
	"issues": true, "compare": true, "raw": true, "archive": true,
	"wiki": true, "actions": true, "blame": true, "tags": true,
	"branches": true, "network": true, "discussions": true,
	"security": true, "projects": true, "graphs": true, "settings": true,
}

var segmentRe = regexp.MustCompile(`^[A-Za-z0-9._~-]+$`)

// Parse 归一化输入。defaultHost 为空时使用 DefaultHost。
func Parse(raw, defaultHost string) (Ref, error) {
	if defaultHost == "" {
		defaultHost = DefaultHost
	}
	in := strings.TrimSpace(raw)
	if in == "" {
		return Ref{}, fmt.Errorf("empty repository reference")
	}
	ref := Ref{Raw: raw, Host: defaultHost}

	// 1) 去掉 query 与 fragment；fragment 可能是 ref 分隔符（repo.git#branch）。
	if i := strings.IndexAny(in, "?#"); i >= 0 {
		if in[i] == '#' {
			frag := strings.Trim(in[i+1:], "/")
			if frag != "" && !strings.Contains(frag, "/") {
				ref.Ref = frag
			}
		}
		in = in[:i]
	}
	in = strings.TrimSuffix(strings.TrimSpace(in), "/")
	if in == "" {
		return Ref{}, fmt.Errorf("empty repository reference %q", raw)
	}

	var path string
	switch {
	case strings.Contains(in, "://"):
		scheme, rest, _ := strings.Cut(in, "://")
		ref.Scheme = strings.ToLower(scheme)
		if at := strings.LastIndex(rest, "@"); at >= 0 && !strings.Contains(rest[:at], "/") {
			rest = rest[at+1:]
		}
		host, p, ok := strings.Cut(rest, "/")
		if !ok {
			return Ref{}, fmt.Errorf("cannot parse repository reference %q: missing path", raw)
		}
		ref.Host = strings.ToLower(host)
		path = p
	case scpLike(in):
		ref.SCP = true
		ref.Scheme = "ssh"
		before, after, _ := strings.Cut(in, ":")
		if at := strings.LastIndex(before, "@"); at >= 0 {
			before = before[at+1:]
		}
		ref.Host = strings.ToLower(before)
		path = after
	default:
		path = in
	}

	segs := splitSegments(path)
	if len(segs) == 0 {
		return Ref{}, fmt.Errorf("cannot parse repository reference %q: no path segments", raw)
	}

	// 2) 判定首段是 host 还是 owner（简写形式）。
	if ref.Scheme == "" && !ref.SCP && looksLikeHost(segs[0]) {
		ref.Host = strings.ToLower(segs[0])
		segs = segs[1:]
	}
	if len(segs) < 2 {
		return Ref{}, fmt.Errorf("cannot parse repository reference %q: expected owner/repo", raw)
	}

	// 3) 切出 owner/repo 与网页路径部分。
	repoSegs, wp := segs, webPart{}
	if !ref.SCP && ref.Scheme != "ssh" && ref.Scheme != "git" && !strings.HasSuffix(segs[len(segs)-1], ".git") {
		if ref.Host == "github.com" || ref.Host == "gitee.com" || ref.Host == "codeberg.org" || ref.Host == "bitbucket.org" {
			repoSegs, wp = splitAtWebKeyword(segs)
		} else {
			// GitLab 用 /-/ 分隔 namespace 和网页路径，不能把子组名 tree/issues 当关键字。
			for i := 2; i+1 < len(segs); i++ {
				if segs[i] == "-" && webPathKeywords[strings.ToLower(segs[i+1])] {
					repoSegs = segs[:i]
					wp = webPart{keyword: strings.ToLower(segs[i+1]), rest: segs[i+2:]}
					break
				}
			}
		}
	}
	if len(repoSegs) < 2 {
		return Ref{}, fmt.Errorf("cannot parse repository reference %q: expected owner/repo, got %q", raw, strings.Join(segs, "/"))
	}
	ref.Repo = strings.TrimSuffix(repoSegs[len(repoSegs)-1], ".git")
	ref.Owner = strings.Join(repoSegs[:len(repoSegs)-1], "/")

	// 4) 从网页路径提取 ref 与子路径（显式 fragment 优先）。
	webRef, subPath := interpretWebPath(wp)
	if ref.Ref == "" {
		ref.Ref = webRef
	}
	ref.SubPath = subPath

	if err := ref.validate(); err != nil {
		return Ref{}, err
	}
	return ref, nil
}

// SourceKind 区分一条输入是具体仓库还是用户/组织（要求展开其下仓库）。
type SourceKind string

const (
	// SourceRepo 表示输入归一化为一个仓库引用。
	SourceRepo SourceKind = "repo"
	// SourceOwner 表示输入是一个用户/组织引用，需要列仓库后再逐个镜像。
	SourceOwner SourceKind = "owner"
)

// OwnerRef 是一个归一化后的用户/组织引用。
//
// 只有 GitHub 的 owner 展开受支持：GitLab 的多级 namespace（group/sub）与
// owner/repo 在语法上无法离线区分，所以不把那种形态猜成 owner。
type OwnerRef struct {
	Host  string
	Owner string
	Raw   string
}

// String 返回 host/owner。
func (o OwnerRef) String() string {
	return o.Host + "/" + o.Owner
}

// Source 是 ParseSource 的结果。
type Source struct {
	Kind  SourceKind
	Ref   Ref
	Owner OwnerRef
}

// ParseSource 把输入分为"仓库引用"或"GitHub 用户/组织引用"。
//
// 判定顺序：先按原有规则解析仓库（行为完全不变）；只有当仓库解析失败、且输入
// 确实只有一段 owner 路径时才考虑 owner。这样 `owner/repo`、带 ref/subpath 的
// 网页地址等仍走原有路径，不会因为新增 owner 能力而改变含义。
//
// 支持的单段形态：`https://github.com/owner`、`http://github.com/owner`、
// `github.com/owner`、`git@github.com:owner`、以及使用默认 host 的裸 `owner`
// （仅当默认 host 是 github.com）。其他 host 返回明确错误。
func ParseSource(raw, defaultHost string) (Source, error) {
	ref, repoErr := Parse(raw, defaultHost)
	if repoErr == nil {
		return Source{Kind: SourceRepo, Ref: ref}, nil
	}
	owner, shaped, err := parseOwnerCandidate(raw, defaultHost)
	if !shaped {
		return Source{}, repoErr
	}
	if err != nil {
		return Source{}, err
	}
	return Source{Kind: SourceOwner, Owner: owner}, nil
}

// parseOwnerCandidate 尝试把输入解析为单段 owner。
//
// shaped 为 false 表示输入根本不是 owner 形态（例如有两段以上），调用方应保留
// 原来的仓库解析错误。shaped 为 true 时 err 说明为什么这个 owner 不能用
// （非 GitHub host / 非法字符等），比笼统的 expected owner/repo 更容易排查。
func parseOwnerCandidate(raw, defaultHost string) (OwnerRef, bool, error) {
	if defaultHost == "" {
		defaultHost = DefaultHost
	}
	in := strings.TrimSpace(raw)
	if in == "" {
		return OwnerRef{}, false, nil
	}
	// owner 引用没有 ref/subpath 语义：query/fragment 都只是网页上的定位参数。
	if i := strings.IndexAny(in, "?#"); i >= 0 {
		in = in[:i]
	}
	in = strings.TrimSuffix(strings.TrimSpace(in), "/")
	if in == "" {
		return OwnerRef{}, false, nil
	}

	host := defaultHost
	var path string
	explicitHost := false
	switch {
	case strings.Contains(in, "://"):
		_, rest, _ := strings.Cut(in, "://")
		if at := strings.LastIndex(rest, "@"); at >= 0 && !strings.Contains(rest[:at], "/") {
			rest = rest[at+1:]
		}
		h, p, ok := strings.Cut(rest, "/")
		if !ok {
			return OwnerRef{}, false, nil
		}
		host = strings.ToLower(h)
		path = p
		explicitHost = true
	case scpLike(in):
		before, after, _ := strings.Cut(in, ":")
		if at := strings.LastIndex(before, "@"); at >= 0 {
			before = before[at+1:]
		}
		host = strings.ToLower(before)
		path = after
		explicitHost = true
	default:
		path = in
	}

	segs := splitSegments(path)
	if len(segs) == 0 {
		return OwnerRef{}, false, nil
	}
	// 无 scheme 的 `github.com/owner` 形式：首段是 host 时不能把它当 owner。
	if !explicitHost && looksLikeHost(segs[0]) {
		if len(segs) == 1 {
			return OwnerRef{}, false, nil
		}
		host = strings.ToLower(segs[0])
		segs = segs[1:]
	}
	if len(segs) != 1 {
		return OwnerRef{}, false, nil
	}
	owner := segs[0]
	if !strings.EqualFold(host, "github.com") {
		return OwnerRef{}, true, fmt.Errorf("cannot expand owner reference %q: only github.com owners are supported", raw)
	}
	if !validGitHubOwner(owner) {
		return OwnerRef{}, true, fmt.Errorf("cannot expand owner reference %q: invalid GitHub owner %q", raw, owner)
	}
	return OwnerRef{Host: "github.com", Owner: owner, Raw: raw}, true, nil
}

// validGitHubOwner 校验 GitHub 的用户/组织名：1-39 个字符，只允许字母、数字和
// 连字符，且不能以连字符开头或结尾。比仓库名的宽松字符集更严格，避免把路径穿越
// 或奇怪字符带进后续 API 请求与本地目录。
func validGitHubOwner(s string) bool {
	if len(s) == 0 || len(s) > 39 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		alnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 || i == len(s)-1 {
			if !alnum {
				return false
			}
			continue
		}
		if !alnum && c != '-' {
			return false
		}
	}
	return true
}

// SSHTarget 是 git 走 SSH 传输时要连的主机与端口。
type SSHTarget struct {
	Host string // 不带方括号、不带端口
	Port int    // 默认 22
}

// ParseSSHTarget 判断克隆地址是否走 SSH，并解析出主机与端口。
//
// 覆盖两种写法：scp-like（git@host:owner/repo.git，语法上不带端口）与
// ssh://[user@]host[:port]/owner/repo.git。git:// 是原生 git 协议，
// 没有主机公钥要信任，因此返回 false。
//
// 用途见 internal/gitrepo/hostkey.go：首次连接前按 SSH 约定把主机公钥写进
// known_hosts，避免 ssh 在"是否信任该主机"的提问上一直等下去。
func ParseSSHTarget(raw string) (SSHTarget, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return SSHTarget{}, false
	}
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil || !strings.EqualFold(u.Scheme, "ssh") {
			return SSHTarget{}, false
		}
		host := strings.ToLower(u.Hostname())
		if host == "" {
			return SSHTarget{}, false
		}
		port := 22
		if p := u.Port(); p != "" {
			n, err := strconv.Atoi(p)
			if err != nil || n < 1 || n > 65535 {
				return SSHTarget{}, false
			}
			port = n
		}
		return SSHTarget{Host: host, Port: port}, true
	}
	if !scpLike(s) {
		return SSHTarget{}, false
	}
	before, after, _ := strings.Cut(s, ":")
	if at := strings.LastIndex(before, "@"); at >= 0 {
		before = before[at+1:]
	}
	if before == "" || after == "" {
		return SSHTarget{}, false
	}
	return SSHTarget{Host: strings.ToLower(before), Port: 22}, true
}

func scpLike(in string) bool {
	i := strings.Index(in, ":")
	if i < 0 {
		return false
	}
	if strings.Contains(in[:i], "/") {
		return false
	}
	return strings.Contains(in, "@") || strings.Contains(in[:i], ".")
}

func splitSegments(p string) []string {
	raw := strings.Split(strings.Trim(p, "/"), "/")
	out := make([]string, 0, len(raw))
	for _, s := range raw {
		if s != "" && s != "." {
			out = append(out, s)
		}
	}
	return out
}

func looksLikeHost(seg string) bool {
	if strings.EqualFold(seg, "localhost") {
		return true
	}
	return strings.Contains(seg, ".") && !strings.HasPrefix(seg, ".")
}

// webPart 描述 owner/repo 之后的网页路径。
type webPart struct {
	keyword string   // tree / blob / releases / ...，空表示没有
	rest    []string // 关键字之后的段
}

func (w webPart) empty() bool { return w.keyword == "" }

// splitAtWebKeyword 把段列表切成 owner/repo 与网页路径两部分。
//
// 同时兼容 GitLab 的 `/-/tree/...` 分隔符（末尾的 "-" 段会被丢弃）。
func splitAtWebKeyword(segs []string) ([]string, webPart) {
	for i := 2; i < len(segs); i++ {
		if !webPathKeywords[strings.ToLower(segs[i])] {
			continue
		}
		repo := segs[:i]
		if len(repo) > 0 && repo[len(repo)-1] == "-" {
			repo = repo[:len(repo)-1]
		}
		return repo, webPart{keyword: strings.ToLower(segs[i]), rest: segs[i+1:]}
	}
	return segs, webPart{}
}

// interpretWebPath 把网页路径翻译成 (ref, subPath)。
func interpretWebPath(wp webPart) (string, string) {
	if wp.empty() {
		return "", ""
	}
	rest := wp.rest
	switch wp.keyword {
	case "tree", "blob":
		// 注意：分支名本身含 '/' 时（feat/x）无法离线消除歧义，按"第一段是 ref"处理，
		// 需要时用 `bs repo get <url> --ref feat/x` 显式覆盖。
		if len(rest) == 0 {
			return "", ""
		}
		return rest[0], strings.Join(rest[1:], "/")
	case "commit", "commits", "branches", "tags":
		if len(rest) == 0 {
			return "", ""
		}
		return rest[0], ""
	case "releases":
		if len(rest) >= 2 && strings.EqualFold(rest[0], "tag") {
			return rest[1], ""
		}
		return "", ""
	case "compare":
		if len(rest) == 0 {
			return "", ""
		}
		return strings.Join(rest, "/"), ""
	default:
		// issues / pull / actions / wiki 等：只识别到"这是仓库的某个页面"，
		// ref 与子路径留空，不做无根据的猜测。
		return "", ""
	}
}

func (r Ref) validate() error {
	if r.Host == "" {
		return fmt.Errorf("cannot parse repository reference %q: empty host", r.Raw)
	}
	if r.Owner == "" || r.Repo == "" {
		return fmt.Errorf("cannot parse repository reference %q: empty owner or repo", r.Raw)
	}
	for _, part := range strings.Split(r.Owner, "/") {
		// "." / ".." 会通过字符集匹配，但拼进本地路径时会向上穿越；必须单独拒绝。
		if part == "." || part == ".." || !segmentRe.MatchString(part) {
			return fmt.Errorf("cannot parse repository reference %q: invalid owner segment %q", r.Raw, part)
		}
	}
	if r.Repo == "." || r.Repo == ".." || !segmentRe.MatchString(r.Repo) {
		return fmt.Errorf("cannot parse repository reference %q: invalid repo name %q", r.Raw, r.Repo)
	}
	return nil
}
