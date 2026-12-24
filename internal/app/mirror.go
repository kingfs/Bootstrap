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
)

// MirrorOptions 控制 mirror get/sync。
type MirrorOptions struct {
	Root     string
	Protocol string
	LFS      string
}

func (o MirrorOptions) toManager(root string) gitrepo.MirrorOptions {
	return gitrepo.MirrorOptions{Root: root, Protocol: o.Protocol, LFS: o.LFS}
}

// MirrorGetResult 是单个 mirror get 的结果。
type MirrorGetResult struct {
	Input    string   `json:"input"`
	Slug     string   `json:"slug,omitempty"`
	Path     string   `json:"path"`
	Action   string   `json:"action,omitempty"`
	Reason   string   `json:"reason,omitempty"`
	Status   string   `json:"status,omitempty"`
	Message  string   `json:"message,omitempty"`
	Note     string   `json:"note,omitempty"`
	Commands []string `json:"commands,omitempty"`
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

// MirrorGet 处理一批仓库输入：不存在则 mirror clone，已存在则更新。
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

	results := make([]MirrorGetResult, 0, len(inputs))
	var applyErr error
	for _, in := range inputs {
		plan, err := mgr.PlanMirror(in, root, mopts)
		if err != nil {
			applyErr = err
			return results, applyErr
		}
		res := MirrorGetResult{
			Input:  in,
			Slug:   plan.Ref.Slug(),
			Path:   plan.Path,
			Action: string(plan.Action),
			Reason: plan.Reason,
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
			applyErr = fmt.Errorf("%s: %w", in, err)
			return results, applyErr
		}
		results = append(results, res)
		// 只要目标确实是一个 bare mirror 且不是干跑，就顺手记进 mirrors.db，
		// 后续 `mirror list` 无需先跑 `mirror scan`。
		if !a.DryRun && gitrepo.IsBareMirrorDir(plan.Path) {
			if ierr := upsertMirrorIndex(ctx, mgr, root, plan.Path); ierr != nil {
				return results, ierr
			}
		}
	}
	return results, applyErr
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
