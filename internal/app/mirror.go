package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kingfs/Bootstrap/internal/gitrepo"
	"github.com/kingfs/Bootstrap/pkg/fsx"
	"github.com/kingfs/Bootstrap/pkg/ghrelease"
	"github.com/kingfs/Bootstrap/pkg/ghrepo"
	"github.com/kingfs/Bootstrap/pkg/giturl"
)

// MirrorOptions 控制 mirror get/sync。
type MirrorOptions struct {
	Root     string
	Protocol string
	LFS      string
	// IncludeForks 控制 owner 展开时是否把 fork 仓库也纳入镜像；默认排除。
	IncludeForks bool
}

func (o MirrorOptions) toManager(root string) gitrepo.MirrorOptions {
	return gitrepo.MirrorOptions{Root: root, Protocol: o.Protocol, LFS: o.LFS}
}

// MirrorGetResult 是单个 mirror get 的结果。
type MirrorGetResult struct {
	Input        string   `json:"input"`
	ExpandedFrom string   `json:"expanded_from,omitempty"`
	Slug         string   `json:"slug,omitempty"`
	Path         string   `json:"path"`
	Action       string   `json:"action,omitempty"`
	Reason       string   `json:"reason,omitempty"`
	Status       string   `json:"status,omitempty"`
	Message      string   `json:"message,omitempty"`
	Note         string   `json:"note,omitempty"`
	Commands     []string `json:"commands,omitempty"`
}

// MirrorStatusView 在 mirror 状态上补充根目录来源。
type MirrorStatusView struct {
	gitrepo.MirrorStatus
	RootSource string `json:"root_source,omitempty"`
}

// MirrorRoot 返回 mirror 根目录及其来源。
func (a *App) MirrorRoot() (string, string) {
	return a.RepoManager().MirrorRoot()
}

// resolveMirrorRoot 展开 ~、转成绝对路径，并尽量对已存在的部分解析符号链接。
// 不创建目录：只有真正写入（clone/convert）时才 MkdirAll。
func (a *App) resolveMirrorRoot(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw, _ = a.MirrorRoot()
	}
	p := fsx.ExpandPath(raw, a.Paths.HomeDir)
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("resolve mirror root %s: %w", raw, err)
	}
	abs = filepath.Clean(abs)
	info, err := os.Stat(abs)
	switch {
	case err == nil:
		if !info.IsDir() {
			return "", fmt.Errorf("mirror root %s is not a directory", abs)
		}
		if resolved, rerr := filepath.EvalSymlinks(abs); rerr == nil {
			abs = resolved
		}
	case errors.Is(err, os.ErrNotExist):
		if resolved, rerr := resolveExistingAncestor(abs); rerr == nil {
			abs = resolved
		}
	default:
		return "", fmt.Errorf("stat mirror root %s: %w", abs, err)
	}
	return abs, nil
}

// mirrorInput 是展开后的一条待处理项：要么是具体仓库，要么是某个输入的失败。
type mirrorInput struct {
	raw          string // 失败时展示的原始输入
	planInput    string // 传给 PlanMirror 的仓库输入
	expandedFrom string // owner 展开来源（仅展开出的仓库有值）
	failure      error
}

// MirrorGet 处理一批仓库或 GitHub 用户/组织输入：不存在则 mirror clone，已存在则更新。
func (a *App) MirrorGet(ctx context.Context, inputs []string, opts MirrorOptions) ([]MirrorGetResult, error) {
	mgr := a.RepoManager()
	root := opts.Root
	if strings.TrimSpace(root) == "" {
		root, _ = a.MirrorRoot()
	}
	root, err := a.resolveMirrorRoot(root)
	if err != nil {
		return nil, err
	}
	mopts := opts.toManager(root)

	items := a.expandMirrorInputs(ctx, inputs, opts.IncludeForks)
	results := make([]MirrorGetResult, 0, len(items))
	var errs []error
	for _, item := range items {
		if item.failure != nil {
			res, err := mirrorFailureResult(item.raw, item.failure)
			res.ExpandedFrom = item.expandedFrom
			results = append(results, res)
			errs = append(errs, err)
			continue
		}
		plan, err := mgr.PlanMirror(item.planInput, root, mopts)
		if err != nil {
			res, werr := mirrorFailureResult(item.planInput, err)
			res.ExpandedFrom = item.expandedFrom
			results = append(results, res)
			errs = append(errs, werr)
			continue
		}
		res := MirrorGetResult{
			Input:        item.planInput,
			ExpandedFrom: item.expandedFrom,
			Slug:         plan.Ref.Slug(),
			Path:         plan.Path,
			Action:       string(plan.Action),
			Reason:       plan.Reason,
		}
		for _, c := range plan.Commands {
			res.Commands = append(res.Commands, c.String())
		}
		if plan.Action == gitrepo.ActionSkip {
			res.Status = "skipped"
			res.Message = plan.Reason
			results = append(results, res)
			continue
		}
		out, err := mgr.ApplyMirror(ctx, plan, mopts)
		res.Status, res.Message, res.Note = out.Status, out.Message, out.Note
		if err != nil {
			res.Status = "failed"
			results = append(results, res)
			errs = append(errs, fmt.Errorf("%s: %w", item.planInput, err))
			continue
		}
		results = append(results, res)
		// 只要目标确实是一个 bare mirror 且不是干跑，就顺手记进 mirrors.db，
		// 后续 `mirror list` 无需先跑 `mirror scan`。
		if !a.DryRun && gitrepo.IsBareMirrorDir(plan.Path) {
			if ierr := upsertMirrorIndex(ctx, mgr, root, plan.Path); ierr != nil {
				errs = append(errs, fmt.Errorf("%s: %w", item.planInput, ierr))
			}
		}
	}
	return results, errors.Join(errs...)
}

// mirrorFailureResult 把一次输入/计划失败转成结果行，并尽量让错误文本带上原始输入。
func mirrorFailureResult(raw string, err error) (MirrorGetResult, error) {
	msg := err.Error()
	if raw != "" && !strings.Contains(msg, raw) {
		msg = raw + ": " + msg
		err = fmt.Errorf("%s: %w", raw, err)
	}
	return MirrorGetResult{Input: raw, Status: "failed", Message: msg}, err
}

// expandMirrorInputs 把仓库输入和 GitHub owner 输入展开成具体的单仓库处理项。
//
// owner 展开只对 GitHub 生效（由 giturl.ParseSource 保证）；fork 默认排除，
// opts.IncludeForks 时才纳入。失败项保留在原输入位置，其他输入继续处理。
func (a *App) expandMirrorInputs(ctx context.Context, inputs []string, includeForks bool) []mirrorInput {
	seen := make(map[string]bool)
	out := make([]mirrorInput, 0, len(inputs))
	for _, raw := range inputs {
		src, err := giturl.ParseSource(raw, a.Cfg.Repo.DefaultHost)
		if err != nil {
			out = append(out, mirrorInput{raw: raw, failure: err})
			continue
		}
		switch src.Kind {
		case giturl.SourceRepo:
			key := strings.ToLower(src.Ref.Slug())
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, mirrorInput{raw: raw, planInput: raw})
		case giturl.SourceOwner:
			items, err := a.expandMirrorOwner(ctx, raw, src.Owner, includeForks, seen)
			if err != nil {
				out = append(out, mirrorInput{raw: raw, failure: err})
				continue
			}
			out = append(out, items...)
		default:
			out = append(out, mirrorInput{raw: raw, failure: fmt.Errorf("unsupported mirror input %q", raw)})
		}
	}
	return out
}

// expandMirrorOwner 列出 GitHub owner 下的仓库并生成处理项。
//
// 只有整份列表都成功校验后才更新 seen，避免中途失败留下"已处理"的假状态；
// 仓库名一律用 `github.com/owner/name` 重新解析，既不受 repo.default_host 影响，
// 也防止 API 返回的异常名字被直接当成路径。
func (a *App) expandMirrorOwner(ctx context.Context, raw string, owner giturl.OwnerRef, includeForks bool, seen map[string]bool) ([]mirrorInput, error) {
	repos, err := ghrepo.ListOwnerRepos(ctx, a.httpClient(), ghrelease.APIBaseURL, owner.Owner)
	if err != nil {
		return nil, err
	}
	var items []mirrorInput
	localSeen := make(map[string]bool)
	excludedForks := 0
	eligible := 0
	for _, repo := range repos {
		if repo.Fork && !includeForks {
			excludedForks++
			continue
		}
		full := strings.TrimSpace(repo.FullName)
		if full == "" {
			full = owner.Owner + "/" + repo.Name
		}
		planInput := "github.com/" + full
		ref, perr := giturl.Parse(planInput, "")
		if perr != nil {
			return nil, fmt.Errorf("GitHub API returned invalid repository %q for owner %s: %w", full, owner.Owner, perr)
		}
		eligible++
		key := strings.ToLower(ref.Slug())
		if seen[key] || localSeen[key] {
			continue
		}
		localSeen[key] = true
		items = append(items, mirrorInput{raw: raw, planInput: planInput, expandedFrom: raw})
	}
	if len(repos) == 0 {
		return nil, fmt.Errorf("GitHub owner %s has no repositories", owner)
	}
	if excludedForks == len(repos) {
		return nil, fmt.Errorf("GitHub owner %s has only fork repositories (%d); use --include-forks to mirror them", owner, excludedForks)
	}
	if eligible == 0 {
		return nil, fmt.Errorf("GitHub owner %s has no non-fork repositories", owner)
	}
	for key := range localSeen {
		seen[key] = true
	}
	return items, nil
}

// MirrorSync 并发更新 mirror.root 下所有 mirror。
func (a *App) MirrorSync(ctx context.Context, jobs int, opts MirrorOptions) ([]MirrorStatusView, error) {
	mgr := a.RepoManager()
	root := strings.TrimSpace(opts.Root)
	source := ""
	if root == "" {
		root, source = a.MirrorRoot()
	} else if root == a.Cfg.Mirror.Root {
		_, source = a.MirrorRoot()
	}
	resolved, rerr := a.resolveMirrorRoot(root)
	if rerr != nil {
		return nil, rerr
	}
	root = resolved
	mopts := opts.toManager(root)
	var statuses []gitrepo.MirrorStatus
	var syncErr error
	statuses, syncErr = mgr.SyncMirrors(ctx, root, jobs, mopts)
	if syncErr != nil {
		return nil, syncErr
	}
	out := make([]MirrorStatusView, 0, len(statuses))
	for _, st := range statuses {
		out = append(out, MirrorStatusView{MirrorStatus: st, RootSource: source})
	}
	if !a.DryRun {
		for _, st := range statuses {
			if st.Path == "" {
				continue
			}
			if ierr := upsertMirrorIndex(ctx, mgr, root, st.Path); ierr != nil {
				return out, ierr
			}
		}
	}
	return out, nil
}

// MirrorList 从 mirrors.db 列出已有的 mirror；不扫描目录、不联网。
func (a *App) MirrorList(ctx context.Context) ([]MirrorStatusView, string, error) {
	root, source := a.MirrorRoot()
	root, err := a.resolveMirrorRoot(root)
	if err != nil {
		return nil, root, err
	}
	if !fsx.IsDir(root) {
		return nil, root, nil
	}
	idx, err := gitrepo.LoadMirrorIndex(ctx, root)
	if err != nil {
		return nil, root, err
	}
	out := make([]MirrorStatusView, 0, len(idx))
	for _, st := range idx {
		out = append(out, MirrorStatusView{MirrorStatus: st, RootSource: source})
	}
	return out, root, nil
}

// MirrorScan 扫描 mirror.root 下已有的 bare mirror 并重建 mirrors.db。
func (a *App) MirrorScan(ctx context.Context) ([]MirrorStatusView, string, error) {
	mgr := a.RepoManager()
	root, source := a.MirrorRoot()
	root, err := a.resolveMirrorRoot(root)
	if err != nil {
		return nil, root, err
	}
	paths, err := gitrepo.DiscoverMirrorsContext(ctx, root, gitrepo.ScanOptionsFrom(a.Cfg.Repo.Scan))
	if err != nil {
		return nil, root, err
	}
	entries := make([]gitrepo.MirrorStatus, 0, len(paths))
	out := make([]MirrorStatusView, 0, len(paths))
	for _, p := range paths {
		if err := ctx.Err(); err != nil {
			return nil, root, err
		}
		st := mgr.InspectMirror(ctx, p)
		entries = append(entries, st)
		out = append(out, MirrorStatusView{MirrorStatus: st, RootSource: source})
	}
	if err := ctx.Err(); err != nil {
		return nil, root, err
	}
	if a.DryRun {
		return out, root, nil
	}
	if err := gitrepo.SaveMirrorIndex(ctx, root, entries); err != nil {
		return nil, root, err
	}
	return out, root, nil
}

// MirrorConvertOptions 控制 `bs mirror convert` 的输入。
type MirrorConvertOptions struct {
	Root  string
	Force bool
	LFS   string
}

func (o MirrorConvertOptions) toManager(root string, dryRun bool) gitrepo.MirrorConvertOptions {
	return gitrepo.MirrorConvertOptions{Root: root, Force: o.Force, LFS: o.LFS, DryRun: dryRun}
}

// MirrorConvertPlan 只读地计算转换计划；不会移动/删除任何文件，也不访问网络。
func (a *App) MirrorConvertPlan(ctx context.Context, paths []string, opts MirrorConvertOptions) (gitrepo.MirrorConvertReport, error) {
	if len(paths) == 0 {
		return gitrepo.MirrorConvertReport{}, errors.New("no source paths given")
	}
	root, err := a.resolveMirrorRoot(opts.Root)
	if err != nil {
		return gitrepo.MirrorConvertReport{}, err
	}
	// 源路径支持 ~；PlanMirrorConversions 负责发现单个仓库/group 与只读检查。
	expanded := make([]string, 0, len(paths))
	for _, p := range paths {
		expanded = append(expanded, fsx.ExpandPath(p, a.Paths.HomeDir))
	}
	mgr := a.RepoManager()
	// 预检用的 status/rev-list 必须真的执行（否则无法报告本地改动）；写操作全部
	// 在 MirrorConvertApply 里，并由 a.DryRun 把关，和 repo merge 的 Plan 一样。
	prev := a.Runner.DryRun
	a.Runner.DryRun = false
	defer func() { a.Runner.DryRun = prev }()

	plans, err := mgr.PlanMirrorConversions(ctx, expanded, opts.toManager(root, a.DryRun))
	if err != nil {
		return gitrepo.MirrorConvertReport{}, err
	}
	entries := make([]gitrepo.MirrorConvertResult, 0, len(plans))
	for _, plan := range plans {
		status := "planned"
		switch plan.Action {
		case gitrepo.MirrorConvertSkip:
			status = "skipped"
		case gitrepo.MirrorConvertConflict:
			status = "conflict"
		}
		entries = append(entries, gitrepo.MirrorConvertResult{Plan: plan, Status: status, Message: plan.Reason})
	}
	return gitrepo.MirrorConvertReport{MirrorRoot: root, DryRun: a.DryRun, Entries: entries}, nil
}

// MirrorConvertApply 执行转换计划，并在成功后清理 repo 索引里的旧条目。
func (a *App) MirrorConvertApply(ctx context.Context, report gitrepo.MirrorConvertReport, opts MirrorConvertOptions) (gitrepo.MirrorConvertReport, error) {
	if a.DryRun || report.DryRun {
		return report, nil
	}
	mgr := a.RepoManager()
	prev := a.Runner.DryRun
	a.Runner.DryRun = false
	defer func() { a.Runner.DryRun = prev }()

	plans := make([]gitrepo.MirrorConvertPlan, 0, len(report.Entries))
	for _, e := range report.Entries {
		plans = append(plans, e.Plan)
	}
	var results []gitrepo.MirrorConvertResult
	var err error
	results, err = mgr.ApplyMirrorConversions(ctx, plans, opts.toManager(report.MirrorRoot, false))
	report.DryRun = false
	report.Entries = results
	a.removeConvertedFromRepoIndex(ctx, &report)
	a.upsertConvertedMirrors(ctx, &report)
	return report, err
}

// upsertConvertedMirrors 把转换/合并后确实存在的 mirror 目标写入 mirrors.db。
// 索引失败只记警告，不回滚已完成的文件操作。
func (a *App) upsertConvertedMirrors(ctx context.Context, report *gitrepo.MirrorConvertReport) {
	mgr := a.RepoManager()
	for _, e := range report.Entries {
		target := e.Plan.Target
		if target == "" || !gitrepo.IsBareMirrorDir(target) {
			continue
		}
		if err := upsertMirrorIndex(ctx, mgr, report.MirrorRoot, target); err != nil {
			report.IndexWarnings = append(report.IndexWarnings, fmt.Sprintf("更新 mirror 索引失败：%v", err))
		}
	}
}

// upsertMirrorIndex 把一个本地 bare mirror 并进 mirrors.db（索引不存在时创建）。
func upsertMirrorIndex(ctx context.Context, mgr *gitrepo.Manager, root, path string) error {
	idx, err := gitrepo.LoadMirrorIndex(ctx, root)
	if err != nil && !errors.Is(err, gitrepo.ErrNoMirrorIndex) {
		return fmt.Errorf("load mirror index: %w", err)
	}
	st := mgr.InspectMirror(ctx, path)
	entry := gitrepo.MirrorStatus{Path: path, Origin: st.Origin, DefaultBranch: st.DefaultBranch, Refs: st.Refs}
	for i := range idx {
		if idx[i].Path == path {
			idx[i] = entry
			return saveMirrorIndex(ctx, root, idx)
		}
	}
	return saveMirrorIndex(ctx, root, append(idx, entry))
}

func saveMirrorIndex(ctx context.Context, root string, entries []gitrepo.MirrorStatus) error {
	if err := gitrepo.SaveMirrorIndex(ctx, root, entries); err != nil {
		return fmt.Errorf("save mirror index: %w", err)
	}
	return nil
}

// removeConvertedFromRepoIndex 把已转换/删除的源 clone 从 repo.root 的索引里移除。
//
// 索引是尽力而为：不存在就跳过（用户在别的目录转换也完全合法），写失败只记警告，
// 不回滚已经完成的文件移动（与 repo merge 的语义一致）。
func (a *App) removeConvertedFromRepoIndex(ctx context.Context, report *gitrepo.MirrorConvertReport) {
	converted := map[string]bool{}
	for _, e := range report.Entries {
		if e.Status == "converted" {
			converted[filepath.Clean(e.Plan.Source)] = true
		}
	}
	if len(converted) == 0 {
		return
	}
	root, _ := a.RepoRoot()
	if !fsx.IsDir(root) {
		return
	}
	entries, err := gitrepo.LoadIndex(ctx, root)
	if err != nil {
		if errors.Is(err, gitrepo.ErrNoIndex) {
			return
		}
		report.IndexWarnings = append(report.IndexWarnings, fmt.Sprintf("读取仓库索引失败：%v", err))
		return
	}
	kept := make([]gitrepo.IndexEntry, 0, len(entries))
	changed := false
	for _, e := range entries {
		if converted[filepath.Clean(e.Path)] {
			changed = true
			continue
		}
		kept = append(kept, e)
	}
	if !changed {
		return
	}
	if err := gitrepo.SaveIndex(ctx, root, kept); err != nil {
		report.IndexWarnings = append(report.IndexWarnings, fmt.Sprintf("更新仓库索引失败：%v", err))
	}
}
