package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"golang.org/x/sync/errgroup"

	"github.com/kingfs/Bootstrap/internal/config"
	"github.com/kingfs/Bootstrap/pkg/cmdx"
	"github.com/kingfs/Bootstrap/pkg/fsx"
	"github.com/kingfs/Bootstrap/pkg/giturl"
)

// 本文件实现 bare mirror（`git clone --mirror`）相关能力：计划、执行、发现与批量同步。
//
// 与 `bs repo get` 的关键区别：
//   - mirror 没有工作区，所有 refs 必须与上游一致；同步用 `fetch --prune`，绝不做 pull；
//   - mirror 目录名通常以 .git 结尾，识别规则是"bare 仓库结构"而不是找 .git 子目录；
//   - 上游可能删除/强推分支，mirror 的 refspec 必须是 `+refs/*:refs/*`；
//   - LFS 对象不在 git 对象库里，fetch 完 refs 后还要 `git lfs fetch --all origin`。

// MirrorOptions 控制一次 mirror 操作。
type MirrorOptions struct {
	// Root 是 mirror 根目录；空表示用配置里的 mirror.root。
	Root string
	// Protocol 覆盖 repo.clone.protocol（仅 mirror get 新建 clone 时生效）。
	Protocol string
	// LFS 覆盖 mirror.lfs（auto|always|never）；空表示用配置。
	LFS string
}

// MirrorPlan 是一次 mirror get 的执行计划。
type MirrorPlan struct {
	Raw      string
	Ref      giturl.Ref
	Path     string
	Action   Action
	Reason   string
	Commands []cmdx.Command
	CloneURL string
	Existed  bool
}

// MirrorOutcome 是 ApplyMirror 的结果。
type MirrorOutcome struct {
	Plan    MirrorPlan
	Status  string // cloned | updated | up-to-date | skipped | failed | planned
	Message string
	Note    string
}

// MirrorStatus 是一个 mirror 仓库的状态快照（mirror list / mirror sync）。
type MirrorStatus struct {
	Path          string `json:"path"`
	Origin        string `json:"origin,omitempty"`
	DefaultBranch string `json:"default_branch,omitempty"`
	Refs          int    `json:"refs"`
	Action        string `json:"action,omitempty"`
	Message       string `json:"message,omitempty"`
}

// MirrorRoot 返回 mirror 根目录及其来源说明。
func (m *Manager) MirrorRoot() (string, string) {
	root := strings.TrimSpace(m.Cfg.Mirror.Root)
	if root == "" {
		root = config.DefaultMirrorRoot
	}
	if root == config.DefaultMirrorRoot {
		return root, "default"
	}
	return root, "config mirror.root"
}

// MirrorTargetPath 计算某个仓库本地的 mirror 目标路径。
func (m *Manager) MirrorTargetPath(ref giturl.Ref, root string) (string, error) {
	if strings.TrimSpace(root) == "" {
		root = m.Cfg.Mirror.Root
	}
	if strings.TrimSpace(root) == "" {
		root = config.DefaultMirrorRoot
	}
	layout := m.Cfg.Mirror.Layout
	if strings.TrimSpace(layout) == "" {
		layout = config.DefaultMirrorLayout
	}
	rel, err := giturl.RenderLayout(layout, ref)
	if err != nil {
		return "", err
	}
	return filepath.Join(root, filepath.FromSlash(rel)), nil
}

// mirrorLFSMode 返回本次生效的 LFS 模式。
func (m *Manager) mirrorLFSMode(opts MirrorOptions) string {
	mode := strings.ToLower(strings.TrimSpace(opts.LFS))
	if mode == "" {
		mode = strings.ToLower(strings.TrimSpace(m.Cfg.Mirror.LFS))
	}
	if mode == "" {
		mode = "auto"
	}
	return mode
}

// hasGitLFS 报告 PATH 上是否有 git-lfs。只做本地查找，不发网络请求。
func hasGitLFS() bool {
	_, err := exec.LookPath("git-lfs")
	return err == nil
}

// mirrorShouldFetchLFS 决定本次计划是否显式包含 LFS 抓取命令。
//
// auto 模式下只有装了 git-lfs 才跑；always 模式即使没装也照常生成（执行时会给出
// 更明确的报错）；never 完全不碰 LFS。
func (m *Manager) mirrorShouldFetchLFS(opts MirrorOptions) bool {
	switch m.mirrorLFSMode(opts) {
	case "never":
		return false
	case "always":
		return true
	default:
		return hasGitLFS()
	}
}

func lfsFetchCommand(path string) cmdx.Command {
	return cmdx.Command{Name: "git", Args: []string{"-C", path, "lfs", "fetch", "--all", "origin"}}
}

// mirrorUpdateCommands 生成 mirror 更新命令。
//
// 显式带 `+refs/*:refs/*` 而不是只依赖 remote.origin.fetch：这样手工创建的、配置
// 不完全标准的 bare 仓库也能被正确同步；fetch --prune 会把上游已删除的 refs 一并清掉。
func (m *Manager) mirrorUpdateCommands(path string, opts MirrorOptions) []cmdx.Command {
	cmds := []cmdx.Command{{Name: "git", Args: []string{
		"-C", path, "fetch", "--prune", "origin", "+refs/*:refs/*",
	}}}
	if m.mirrorShouldFetchLFS(opts) {
		cmds = append(cmds, lfsFetchCommand(path))
	}
	return cmds
}

// mirrorPlanUpdate 根据已存在的 mirror 路径生成更新计划。
func (m *Manager) mirrorPlanUpdate(path string, opts MirrorOptions) MirrorPlan {
	return MirrorPlan{
		Path:     path,
		Action:   ActionFetch,
		Reason:   "目标已是 bare mirror，将更新",
		Commands: m.mirrorUpdateCommands(path, opts),
		Existed:  true,
	}
}

// PlanMirror 计算"这个 mirror 要做什么"。
func (m *Manager) PlanMirror(raw, root string, opts MirrorOptions) (MirrorPlan, error) {
	if strings.TrimSpace(root) == "" {
		root = m.Cfg.Mirror.Root
	}
	ref, err := giturl.Parse(raw, m.Cfg.Repo.DefaultHost)
	if err != nil {
		return MirrorPlan{}, err
	}
	path, err := m.MirrorTargetPath(ref, root)
	if err != nil {
		return MirrorPlan{}, err
	}
	protocol := strings.TrimSpace(opts.Protocol)
	if protocol == "" {
		protocol = m.Cfg.Repo.Clone.Protocol
	}
	plan := MirrorPlan{
		Raw:      raw,
		Ref:      ref,
		Path:     path,
		CloneURL: ref.CloneURL(protocol),
	}
	if mode := m.mirrorLFSMode(opts); mode == "always" && !hasGitLFS() {
		return MirrorPlan{}, fmt.Errorf("mirror.lfs=always requires git-lfs in PATH")
	}

	switch {
	case !fsx.Exists(path):
		plan.Action = ActionClone
		plan.Reason = "目标不存在，将 mirror clone"
		plan.Commands = []cmdx.Command{{Name: "git", Args: []string{"clone", "--mirror", plan.CloneURL, path}}}
		if m.mirrorShouldFetchLFS(opts) {
			plan.Commands = append(plan.Commands, lfsFetchCommand(path))
		}
	case isBareMirrorDir(path):
		plan = m.mirrorPlanUpdate(path, opts)
	case isDirEmpty(path):
		plan.Action = ActionClone
		plan.Reason = "目标为空目录，将 mirror clone 进去"
		plan.Commands = []cmdx.Command{{Name: "git", Args: []string{"clone", "--mirror", plan.CloneURL, path}}}
		if m.mirrorShouldFetchLFS(opts) {
			plan.Commands = append(plan.Commands, lfsFetchCommand(path))
		}
	default:
		plan.Existed = true
		plan.Action = ActionSkip
		plan.Reason = fmt.Sprintf("目标 %s 已存在且不是 bare mirror，为避免覆盖已跳过（现有 clone 可用 `bs mirror convert` 转换）", path)
	}
	return plan, nil
}

// ApplyMirror 执行 mirror 计划。
func (m *Manager) ApplyMirror(ctx context.Context, plan MirrorPlan, opts MirrorOptions) (MirrorOutcome, error) {
	out := MirrorOutcome{Plan: plan}
	switch plan.Action {
	case ActionSkip:
		out.Status = "skipped"
		out.Message = plan.Reason
		return out, nil
	case ActionClone:
		return m.applyMirrorClone(ctx, plan, opts)
	case ActionFetch:
		return m.applyMirrorFetch(ctx, plan, opts)
	default:
		return out, fmt.Errorf("unknown mirror action %q", plan.Action)
	}
}

func (m *Manager) applyMirrorClone(ctx context.Context, plan MirrorPlan, opts MirrorOptions) (MirrorOutcome, error) {
	out := MirrorOutcome{Plan: plan}
	if mode := m.mirrorLFSMode(opts); mode == "always" && !hasGitLFS() {
		out.Status = "failed"
		out.Message = "mirror.lfs=always requires git-lfs in PATH"
		return out, errors.New(out.Message)
	}

	note, env := m.prepareSSHFor(ctx, "", plan.CloneURL)
	out.Note = note
	for i := range plan.Commands {
		setCommandEnv(&plan.Commands[i], env)
	}

	if len(plan.Commands) == 0 {
		out.Status = "failed"
		out.Message = "empty mirror command plan"
		return out, errors.New(out.Message)
	}
	res, err := m.Runner.Run(ctx, plan.Commands[0])
	if err != nil {
		out.Status = "failed"
		out.Message = err.Error()
		return out, err
	}
	if res.DryRun {
		out.Status = "planned"
		out.Message = "dry-run：未执行任何命令"
		return out, nil
	}
	// 后续命令目前只有 LFS fetch：clone 成功后再跑。
	for _, cmd := range plan.Commands[1:] {
		if _, err := m.Runner.Run(ctx, cmd); err != nil {
			out.Status = "failed"
			out.Message = fmt.Sprintf("mirror git refs cloned, but LFS mirror failed: %v", err)
			return out, err
		}
	}
	// auto 模式且没有 git-lfs 时，如果仓库确实用 LFS，要明确告诉用户镜像不完整，
	// 而不是悄悄成功。检测只用本地对象/HEAD 的 .gitattributes，不发网络请求。
	if mode := m.mirrorLFSMode(opts); mode == "auto" && !hasGitLFS() {
		if m.mirrorUsesLFS(ctx, plan.Path) {
			out.Status = "failed"
			out.Message = "mirror contains LFS pointers but git-lfs is not installed; install git-lfs or set mirror.lfs=never"
			return out, errors.New(out.Message)
		}
	}
	out.Status = "cloned"
	out.Message = plan.Ref.Slug()
	return out, nil
}

func (m *Manager) applyMirrorFetch(ctx context.Context, plan MirrorPlan, opts MirrorOptions) (MirrorOutcome, error) {
	out := MirrorOutcome{Plan: plan}
	if !isBareMirrorDir(plan.Path) {
		out.Status = "skipped"
		out.Message = fmt.Sprintf("目标 %s 不是 bare mirror，已跳过", plan.Path)
		return out, nil
	}
	if mode := m.mirrorLFSMode(opts); mode == "always" && !hasGitLFS() {
		out.Status = "failed"
		out.Message = "mirror.lfs=always requires git-lfs in PATH"
		return out, errors.New(out.Message)
	}
	note, env := m.prepareSSHFor(ctx, plan.Path, "origin")
	out.Note = note
	for i := range plan.Commands {
		setCommandEnv(&plan.Commands[i], env)
	}
	if len(plan.Commands) == 0 {
		out.Status = "failed"
		out.Message = "empty mirror command plan"
		return out, errors.New(out.Message)
	}

	before, _ := m.mirrorRefsDigest(ctx, plan.Path)
	res, err := m.Runner.Run(ctx, plan.Commands[0])
	if err != nil {
		out.Status = "failed"
		out.Message = err.Error()
		return out, err
	}
	if res.DryRun {
		out.Status = "planned"
		out.Message = "dry-run：未执行任何命令"
		return out, nil
	}
	for _, cmd := range plan.Commands[1:] {
		if _, err := m.Runner.Run(ctx, cmd); err != nil {
			out.Status = "failed"
			out.Message = fmt.Sprintf("mirror refs updated, but LFS mirror failed: %v", err)
			return out, err
		}
	}
	// 上游改了默认分支名时，旧的 HEAD 符号引用可能指向已不存在的分支；仅在这种
	// HEAD 已经悬空的情况下才额外问一次 ls-remote，正常同步不多打一次网络请求。
	if err := m.ensureMirrorHead(ctx, plan.Path, env); err != nil {
		out.Status = "failed"
		out.Message = fmt.Sprintf("mirror refs updated, but HEAD is dangling: %v", err)
		return out, err
	}
	if mode := m.mirrorLFSMode(opts); mode == "auto" && !hasGitLFS() {
		if m.mirrorUsesLFS(ctx, plan.Path) {
			out.Status = "failed"
			out.Message = "mirror contains LFS pointers but git-lfs is not installed; install git-lfs or set mirror.lfs=never"
			return out, errors.New(out.Message)
		}
	}
	after, _ := m.mirrorRefsDigest(ctx, plan.Path)
	if before != "" && before == after {
		out.Status = "up-to-date"
		out.Message = "已是最新"
		return out, nil
	}
	out.Status = "updated"
	out.Message = "已更新"
	return out, nil
}

// ensureMirrorHead 在 HEAD 悬空（例如上游重命名了默认分支）时尝试按上游 HEAD 修复。
func (m *Manager) ensureMirrorHead(ctx context.Context, path string, env map[string]string) error {
	if _, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		return nil
	}
	branch, err := m.remoteDefaultBranch(ctx, path, env)
	if err != nil {
		return err
	}
	return m.setMirrorHead(ctx, path, branch)
}

// mirrorRefsDigest 返回所有 refs 的稳定摘要，用来判断一套 mirror 是否真的发生变化。
func (m *Manager) mirrorRefsDigest(ctx context.Context, path string) (string, error) {
	res, err := m.Runner.Run(ctx, cmdx.Command{Name: "git", Args: []string{
		"--no-optional-locks", "-C", path, "for-each-ref", "--format=%(refname) %(objectname)",
	}})
	if err != nil {
		return "", err
	}
	lines := strings.Split(strings.TrimSpace(res.Stdout), "\n")
	sort.Strings(lines)
	return strings.Join(lines, "\n"), nil
}

// mirrorUsesLFS 粗略判断一个 mirror 是否引用 LFS 对象。
//
// 两条独立证据：本地已经有 LFS 对象，或默认 HEAD 的 .gitattributes 声明了 filter=lfs。
// 仅用于 git-lfs 缺失时的告警，不参与正常 fetch 决策，因此宁可保守（可能漏报个别
// 只在非默认分支使用 LFS 的仓库）也不发网络请求。
func (m *Manager) mirrorUsesLFS(ctx context.Context, path string) bool {
	if hasLFSObjects(filepath.Join(path, "lfs", "objects")) {
		return true
	}
	res, err := m.Runner.Run(ctx, cmdx.Command{Name: "git", Args: []string{
		"--no-optional-locks", "-C", path, "grep", "-l", "-e", "filter=lfs", "HEAD", "--", ".gitattributes", "*.gitattributes",
	}})
	if err != nil {
		return false
	}
	return strings.TrimSpace(res.Stdout) != ""
}

func hasLFSObjects(dir string) bool {
	if !fsx.IsDir(dir) {
		return false
	}
	var found bool
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found
}

// isBareMirrorDir 判断 path 是否像一个 bare git 仓库（HEAD + objects + refs）。
func isBareMirrorDir(path string) bool {
	if !fsx.IsDir(path) || fsx.IsDir(filepath.Join(path, ".git")) {
		return false
	}
	return fsx.IsFile(filepath.Join(path, "HEAD")) &&
		fsx.IsDir(filepath.Join(path, "objects")) &&
		(fsx.IsDir(filepath.Join(path, "refs")) || fsx.IsFile(filepath.Join(path, "packed-refs")))
}

// IsBareMirrorDir 是 isBareMirrorDir 的只读导出版：app 层在写索引前用它确认
// 目标确实是 bare mirror，避免把普通目录当成 mirror 记进 mirrors.db。
func IsBareMirrorDir(path string) bool { return isBareMirrorDir(path) }

// DiscoverMirrorsContext 在 mirror.root 下按站点层数发现 bare mirror。
//
// 与 `DiscoverContext`（普通检出）使用同一套 scan.depth / subgroup_hosts 规则：
// <mirror.root>/<site>/<owner>/<repo>.git；识别 bare 仓库结构，而不是 .git 子目录。
// 不跟随符号链接，遇到 mirror 或普通检出就停止下钻，不进入仓库内部找"嵌套 mirror"。
func DiscoverMirrorsContext(ctx context.Context, root string, opts ScanOptions) ([]string, error) {
	opts = opts.normalized()
	if !fsx.IsDir(root) {
		return nil, fmt.Errorf("%w: %s", ErrNoRoot, root)
	}
	sites, err := dirsAtLevel(ctx, root, 1)
	if err != nil {
		return nil, err
	}
	var found []string
	for _, site := range sites {
		if isBareMirrorDir(site) {
			found = append(found, site)
			continue
		}
		if isCheckout(site) {
			continue
		}
		maxDepth := opts.Depth
		if opts.isSubgroupHost(filepath.Base(site)) {
			maxDepth = opts.SubgroupDepth
		}
		if err := walkMirrors(ctx, site, 1, maxDepth, &found); err != nil {
			return nil, err
		}
	}
	sort.Strings(found)
	return found, nil
}

// DiscoverMirrors 是 DiscoverMirrorsContext 的非取消版本（测试/便捷入口）。
func DiscoverMirrors(root string, opts ScanOptions) ([]string, error) {
	return DiscoverMirrorsContext(context.Background(), root, opts)
}

func walkMirrors(ctx context.Context, dir string, level, maxDepth int, found *[]string) error {
	if level > maxDepth {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("scan mirror root %s: %w", dir, err)
	}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if name == ".git" || name == ".bootstrap" {
			continue
		}
		p := filepath.Join(dir, name)
		if isBareMirrorDir(p) {
			*found = append(*found, p)
			continue
		}
		if isCheckout(p) {
			continue
		}
		if level < maxDepth {
			if err := walkMirrors(ctx, p, level+1, maxDepth, found); err != nil {
				return err
			}
		}
	}
	return nil
}

// InspectMirror 读取一个 mirror 仓库的 origin、默认分支与 ref 数量。
//
// 这是只读探测：即使外层命令在 --dry-run（例如 `bs mirror sync --dry-run`），也必须
// 真的执行 git config/for-each-ref 才能拿到 origin（否则 host 白名单会把所有 mirror
// 误判成未知远端并跳过，`.dry-run` 就看不到"将更新"）。写操作仍由外层 Runner 把关。
func (m *Manager) InspectMirror(ctx context.Context, path string) MirrorStatus {
	st := MirrorStatus{Path: path}
	runner := m.inspectRunner()
	if res, err := runner.Run(ctx, cmdx.Command{Name: "git", Args: []string{
		"--no-optional-locks", "-C", path, "config", "--get", "remote.origin.url",
	}}); err == nil {
		st.Origin = maskMirrorOrigin(res.Stdout)
	}
	if res, err := runner.Run(ctx, cmdx.Command{Name: "git", Args: []string{
		"--no-optional-locks", "-C", path, "symbolic-ref", "--quiet", "--short", "HEAD",
	}}); err == nil {
		st.DefaultBranch = strings.TrimSpace(res.Stdout)
	}
	if res, err := runner.Run(ctx, cmdx.Command{Name: "git", Args: []string{
		"--no-optional-locks", "-C", path, "for-each-ref", "--format=%(refname)",
	}}); err == nil {
		for _, line := range strings.Split(strings.TrimSpace(res.Stdout), "\n") {
			if strings.TrimSpace(line) != "" {
				st.Refs++
			}
		}
	}
	return st
}

// inspectRunner 返回一个"干跑也真的执行只读探测"的 Runner。
//
// 只对真实的 cmdx.Runner 生效：拷贝一份并把 DryRun 置 false（共享的 Env/Log 只读，
// 不会改到调用方的 Runner）；fake Runner 保持原样，测试语义不变。
func (m *Manager) inspectRunner() Runner {
	if r, ok := m.Runner.(*cmdx.Runner); ok && r.DryRun {
		cp := *r
		cp.DryRun = false
		return &cp
	}
	return m.Runner
}

// maskMirrorOrigin 在展示 origin 时把 URL 里的密码（PAT）替换成 ***；
// SSH 的 user@host 没有密码，原样保留。同步时只用它判断 host，不影响真实 origin 配置。
func maskMirrorOrigin(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		return raw
	}
	if _, hasPassword := u.User.Password(); !hasPassword {
		return u.String()
	}
	username := url.User(u.User.Username()).String()
	u.User = nil
	plain := u.String()
	i := strings.Index(plain, "://")
	if i < 0 {
		return raw
	}
	// url.UserPassword 会把 *** 转义成 %2A%2A%2A；这里拼回字面 *** 方便阅读。
	return plain[:i+3] + username + ":***@" + plain[i+3:]
}

// SyncMirrors 并发更新 root 下的所有 mirror。
//
// 与 repo sync 一样：只同步 origin 主机在 repo.hosts 白名单里的仓库；单个失败不中断整体。
func (m *Manager) SyncMirrors(ctx context.Context, root string, jobs int, opts MirrorOptions) ([]MirrorStatus, error) {
	paths, err := DiscoverMirrorsContext(ctx, root, ScanOptionsFrom(m.Cfg.Repo.Scan))
	if err != nil {
		return nil, err
	}
	if jobs <= 0 {
		jobs = m.Cfg.Repo.Sync.Jobs
	}
	if jobs <= 0 {
		jobs = config.DefaultSyncJobs
	}
	results := make([]MirrorStatus, len(paths))
	g, gctx := errgroup.WithContext(ctx)
	sem := make(chan struct{}, jobs)
	for i, p := range paths {
		g.Go(func() error {
			select {
			case sem <- struct{}{}:
			case <-gctx.Done():
				return gctx.Err()
			}
			defer func() { <-sem }()
			results[i] = m.syncMirrorOne(gctx, p, opts)
			return nil // 单仓库失败不中断整体
		})
	}
	if err := g.Wait(); err != nil {
		return nil, err
	}
	return results, nil
}

func (m *Manager) syncMirrorOne(ctx context.Context, path string, opts MirrorOptions) MirrorStatus {
	st := m.InspectMirror(ctx, path)
	allowed := false
	if ref, err := parseRemote(st.Origin); err == nil {
		for _, host := range m.Cfg.Repo.Hosts {
			if strings.EqualFold(strings.TrimSpace(host), ref.Host) {
				allowed = true
				break
			}
		}
	}
	if !allowed {
		st.Action = "skipped"
		st.Message = "远端不在 repo.hosts 中，未执行网络同步（可调整 hosts 后重试）"
		return st
	}
	plan := m.mirrorPlanUpdate(path, opts)
	out, err := m.ApplyMirror(ctx, plan, opts)
	switch {
	case err != nil:
		st.Action = "failed"
		st.Message = out.Message
	case out.Status == "planned":
		st.Action = "planned"
		st.Message = out.Message
	case out.Status == "skipped":
		st.Action = "skipped"
		st.Message = out.Message
	default:
		st.Action = out.Status
		st.Message = out.Message
	}
	if out.Note != "" {
		if st.Message == "" {
			st.Message = out.Note
		} else {
			st.Message += "；" + out.Note
		}
	}
	return st
}
