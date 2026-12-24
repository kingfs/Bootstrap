package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/kingfs/Bootstrap/internal/config"
	"github.com/kingfs/Bootstrap/pkg/cmdx"
)

// 本文件实现 `bs mirror convert`：把已有的普通 clone 原地转换成 bare mirror。
//
// 设计目标（用户明确要求）：
//   - 默认移动并删除源 clone，不保留两份副本；
//   - 尽量复用源仓库 `.git` 里的对象（直接移动 `.git`，不重新下载），
//     之后只从上游增量 fetch + LFS；
//   - 转换后 origin 必须指回上游，后续 `bs mirror sync` 才能继续同步；
//   - 源有未提交改动、stash 或未推送提交时默认只报告并跳过，`--force` 才丢弃。

// MirrorConvertAction 是对一个源仓库将要执行的转换动作。
type MirrorConvertAction string

const (
	// MirrorConvertConvert 表示可以转换。
	MirrorConvertConvert MirrorConvertAction = "convert"
	// MirrorConvertSkip 表示因源状态（脏工作区、无 origin 等）跳过。
	MirrorConvertSkip MirrorConvertAction = "skip"
	// MirrorConvertConflict 表示目标冲突、linked worktree 等需要人工处理。
	MirrorConvertConflict MirrorConvertAction = "conflict"
)

// MirrorConvertOptions 控制一次转换。
type MirrorConvertOptions struct {
	// Root 是 mirror 根目录；空表示用配置的 mirror.root。
	Root string
	// Force 允许丢弃源仓库的本地改动、stash 与未推送提交。
	Force bool
	// LFS 覆盖 mirror.lfs（auto|always|never）；空表示用配置。
	LFS string
	// DryRun 为真时只返回计划，不移动、不删除、不执行任何网络命令。
	DryRun bool
}

func (o MirrorConvertOptions) mirrorOptions() MirrorOptions {
	return MirrorOptions{Root: o.Root, LFS: o.LFS}
}

// MirrorConvertPlan 是单个源仓库的转换计划。
type MirrorConvertPlan struct {
	Source string              `json:"source"`
	Target string              `json:"target,omitempty"`
	Origin string              `json:"origin,omitempty"`
	Slug   string              `json:"slug,omitempty"`
	Action MirrorConvertAction `json:"action"`
	Reason string              `json:"reason,omitempty"`
	// Issues 是默认阻止转换的本地状态；--force 时会被丢弃。
	Issues      []string `json:"issues,omitempty"`
	UnpushedLog []string `json:"unpushed_log,omitempty"`
	StatusLines []string `json:"status_lines,omitempty"`
	StashLines  []string `json:"stash_lines,omitempty"`
	Dirty       bool     `json:"dirty,omitempty"`
	Stash       bool     `json:"stash,omitempty"`
	Unpushed    int      `json:"unpushed_commits,omitempty"`
	Forced      bool     `json:"forced,omitempty"`
	// Merge 表示目标已经是 bare mirror：不移动源 .git，而是更新目标后删除源 clone。
	Merge bool `json:"merge,omitempty"`
	// Shallow 表示源是浅克隆；转换后会 `fetch --unshallow` 补全历史再当 mirror 用。
	Shallow bool `json:"shallow,omitempty"`
}

// MirrorConvertResult 是单个仓库转换的结果。
type MirrorConvertResult struct {
	Plan    MirrorConvertPlan `json:"plan"`
	Status  string            `json:"status"` // planned | converted | skipped | conflict | failed
	Message string            `json:"message,omitempty"`
}

// MirrorConvertReport 是一次转换的完整报告。
type MirrorConvertReport struct {
	MirrorRoot    string                `json:"mirror_root"`
	DryRun        bool                  `json:"dry_run"`
	Entries       []MirrorConvertResult `json:"entries"`
	IndexWarnings []string              `json:"index_warnings,omitempty"`
}

// ConvertedCount 是实际完成转换的仓库数。
func (r MirrorConvertReport) ConvertedCount() int {
	n := 0
	for _, e := range r.Entries {
		if e.Status == "converted" {
			n++
		}
	}
	return n
}

// UnresolvedCount 是未执行（跳过/冲突/失败）的仓库数，用于退出码 3 与最后汇总。
func (r MirrorConvertReport) UnresolvedCount() int {
	n := 0
	for _, e := range r.Entries {
		switch e.Status {
		case "skipped", "conflict", "failed":
			n++
		}
	}
	return n
}

// PlannedCount 是 dry-run 计划转换的数量。
func (r MirrorConvertReport) PlannedCount() int {
	n := 0
	for _, e := range r.Entries {
		if e.Status == "planned" {
			n++
		}
	}
	return n
}

// PlanMirrorConversions 只读地计算转换计划。
//
// 参数可以是单个仓库路径，也可以是 group（目录）：group 会递归发现其下的主检出，
// 遇到检出/bare mirror 就停止下钻，不跟随符号链接；worktree/submodule 的 gitdir
// 文件会被当成"不可转换"的条目报告出来，而不是悄悄忽略。
func (m *Manager) PlanMirrorConversions(ctx context.Context, paths []string, opts MirrorConvertOptions) ([]MirrorConvertPlan, error) {
	root := strings.TrimSpace(opts.Root)
	if root == "" {
		root = m.Cfg.Mirror.Root
	}
	if strings.TrimSpace(root) == "" {
		root = config.DefaultMirrorRoot
	}
	var plans []MirrorConvertPlan
	for _, raw := range paths {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		abs, err := filepath.Abs(raw)
		if err != nil {
			return nil, fmt.Errorf("resolve %s: %w", raw, err)
		}
		abs = filepath.Clean(abs)
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("stat %s: %w", abs, err)
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("%s is not a directory", abs)
		}
		var sources []string
		switch {
		case isPrimaryCheckout(abs), isCheckout(abs), isBareMirrorDir(abs):
			sources = []string{abs}
		default:
			sources, err = discoverConversionSources(ctx, abs)
			if err != nil {
				return nil, err
			}
			if len(sources) == 0 {
				return nil, fmt.Errorf("no git repositories found under %s", abs)
			}
		}
		for _, src := range sources {
			plan, perr := m.planMirrorConvertOne(ctx, src, root, opts)
			if perr != nil {
				if ctx.Err() != nil {
					return nil, ctx.Err()
				}
				plan = MirrorConvertPlan{
					Source: src,
					Action: MirrorConvertConflict,
					Reason: perr.Error(),
				}
			}
			plans = append(plans, plan)
		}
	}
	markDuplicateConvertTargets(plans)
	return plans, nil
}

// discoverConversionSources 在 group 目录下递归查找顶层检出与 bare mirror。
func discoverConversionSources(ctx context.Context, group string) ([]string, error) {
	const maxDepth = 8
	var out []string
	var walk func(dir string, depth int) error
	walk = func(dir string, depth int) error {
		if depth > maxDepth {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return fmt.Errorf("scan group %s: %w", dir, err)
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
			if isPrimaryCheckout(p) || isCheckout(p) || isBareMirrorDir(p) {
				out = append(out, p)
				continue
			}
			if depth < maxDepth {
				if err := walk(p, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(group, 0); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// markDuplicateConvertTargets 把指向同一 mirror 目标的多个源标成冲突，避免第二个覆盖第一个。
func markDuplicateConvertTargets(plans []MirrorConvertPlan) {
	seen := map[string]string{}
	for i := range plans {
		p := &plans[i]
		if p.Target == "" {
			continue
		}
		key := filepath.Clean(p.Target)
		if first, ok := seen[key]; ok {
			if p.Action == MirrorConvertConvert {
				p.Action = MirrorConvertConflict
				p.Reason = fmt.Sprintf("目标 %s 已由 %s 占用（同一上游的多个 clone），未转换", p.Target, first)
			}
			continue
		}
		seen[key] = p.Source
	}
}

func (m *Manager) planMirrorConvertOne(ctx context.Context, source, root string, opts MirrorConvertOptions) (MirrorConvertPlan, error) {
	plan := MirrorConvertPlan{Source: source}
	switch {
	case isBareMirrorDir(source):
		plan.Action = MirrorConvertSkip
		plan.Reason = "源已经是 bare mirror，无需转换"
		return plan, nil
	case !isPrimaryCheckout(source):
		plan.Action = MirrorConvertConflict
		plan.Reason = "源不是主检出（.git 不是目录，可能是 linked worktree/submodule），不支持转换"
		return plan, nil
	}
	origin, err := m.mirrorSourceOrigin(ctx, source)
	if err != nil {
		plan.Action = MirrorConvertSkip
		plan.Reason = err.Error()
		return plan, nil
	}
	ref, err := parseRemote(origin)
	if err != nil {
		plan.Action = MirrorConvertSkip
		plan.Reason = "origin 不是可解析的网络仓库 URL，无法确定 mirror 目标与上游"
		return plan, nil
	}
	target, err := m.MirrorTargetPath(ref, root)
	if err != nil {
		return plan, err
	}
	plan.Origin = origin
	plan.Slug = ref.Slug()
	plan.Target = target

	if sameOrWithin(source, target) || sameOrWithin(target, source) {
		plan.Action = MirrorConvertConflict
		plan.Reason = fmt.Sprintf("源路径 %s 与 mirror 目标 %s 重叠", source, target)
		return plan, nil
	}

	// 目标状态：不存在/空目录可转换；已是 mirror 则合并（更新目标后删源）；
	// 其他一律不覆盖。
	mergeTarget := false
	if info, lerr := os.Lstat(target); lerr == nil {
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			plan.Action = MirrorConvertConflict
			plan.Reason = fmt.Sprintf("目标 %s 是符号链接，未覆盖", target)
			return plan, nil
		case info.IsDir() && isBareMirrorDir(target):
			mergeTarget = true
		case info.IsDir() && isDirEmpty(target):
			// 允许；执行时先移除空目录再 move。
		default:
			plan.Action = MirrorConvertConflict
			plan.Reason = fmt.Sprintf("目标 %s 已存在且不是空的 bare mirror，未覆盖", target)
			return plan, nil
		}
	} else if !os.IsNotExist(lerr) {
		return plan, fmt.Errorf("stat target %s: %w", target, lerr)
	}
	if mergeTarget {
		// 目标已是 mirror 时整条路线变成"更新目标 + 删源"，必须先确认它确实是
		// 同一个上游的 mirror，避免把源的本地内容删掉却更新了另一个仓库。
		torigin, terr := m.mirrorSourceOrigin(ctx, target)
		if terr != nil {
			plan.Action = MirrorConvertConflict
			plan.Reason = fmt.Sprintf("目标 %s 是 bare mirror，但读取其 origin 失败: %v", target, terr)
			return plan, nil
		}
		tref, terr := parseRemote(torigin)
		if terr != nil || !strings.EqualFold(tref.Slug(), ref.Slug()) {
			plan.Action = MirrorConvertConflict
			plan.Reason = fmt.Sprintf("目标 %s 的 origin（%s）与源不是同一个仓库，未合并", target, torigin)
			return plan, nil
		}
	}

	shallow, serr := m.isShallowRepo(ctx, source)
	if serr != nil {
		plan.Action = MirrorConvertConflict
		plan.Reason = fmt.Sprintf("检查源仓库是否浅克隆失败: %v", serr)
		return plan, nil
	}
	plan.Shallow = shallow
	if partial, perr := m.isPartialClone(ctx, source); perr != nil {
		plan.Action = MirrorConvertConflict
		plan.Reason = fmt.Sprintf("检查源仓库是否 partial clone 失败: %v", perr)
		return plan, nil
	} else if partial {
		plan.Action = MirrorConvertConflict
		plan.Reason = "源是 partial clone（git clone --filter），缺少部分对象，转换后得不到完整 mirror；请先补全对象或重新完整 clone"
		return plan, nil
	}

	// linked worktree 永远拒绝：移动 .git 会让其它 worktree 失效，且不属于"丢弃本地改动"。
	if wt, werr := m.linkedWorktrees(ctx, source); werr != nil {
		plan.Action = MirrorConvertConflict
		plan.Reason = fmt.Sprintf("检查 worktree 失败: %v", werr)
		return plan, nil
	} else if wt {
		plan.Action = MirrorConvertConflict
		plan.Reason = fmt.Sprintf("%s 还有 linked worktree，先 `git worktree remove` 再转换", source)
		return plan, nil
	}

	safety, serr := m.convertSafety(ctx, source)
	if serr != nil {
		plan.Action = MirrorConvertConflict
		plan.Reason = fmt.Sprintf("检查源仓库本地状态失败: %v", serr)
		return plan, nil
	}
	plan.Dirty = safety.Dirty
	plan.Stash = safety.Stash
	plan.Unpushed = safety.Unpushed
	plan.StatusLines = safety.StatusLines
	plan.StashLines = safety.StashLines
	plan.UnpushedLog = safety.UnpushedLog
	plan.Issues = safety.Issues
	plan.Merge = mergeTarget

	if len(safety.Issues) > 0 && !opts.Force {
		plan.Action = MirrorConvertSkip
		plan.Reason = strings.Join(safety.Issues, "；") + "；确认可丢弃后加 --force"
		return plan, nil
	}
	plan.Action = MirrorConvertConvert
	switch {
	case len(safety.Issues) > 0:
		plan.Forced = true
		if mergeTarget {
			plan.Reason = "将更新已有 mirror 并删除源 clone（--force 丢弃本地改动/未推送提交）"
		} else {
			plan.Reason = "将转换并删除源 clone（--force 丢弃本地改动/未推送提交）"
		}
	case mergeTarget:
		plan.Reason = "目标已是 bare mirror，将更新目标并删除源 clone"
	case shallow:
		plan.Reason = "将转换并删除源 clone（源是浅克隆，会补全历史）"
	default:
		plan.Reason = "将转换并删除源 clone"
	}
	return plan, nil
}

// isShallowRepo 报告源仓库是否是浅克隆。浅克隆转成 mirror 必须先补全历史，
// 否则 mirror 会缺对象，称不上镜像。
func (m *Manager) isShallowRepo(ctx context.Context, source string) (bool, error) {
	res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(res.Stdout) == "true", nil
}

// isPartialClone 报告源是否是 partial clone（`git clone --filter=...`）。
//
// partial clone 的 .git 本来就缺对象，直接把 .git 搬走只会得到一个"看起来是 mirror、
// 实际缺 blob"的仓库；当前不做自动 refetch，明确拒绝并让用户先补全。
func (m *Manager) isPartialClone(ctx context.Context, source string) (bool, error) {
	if res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "config", "--get", "extensions.partialClone"); err == nil && strings.TrimSpace(res.Stdout) != "" {
		return true, nil
	}
	if res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "config", "--get", "remote.origin.promisor"); err == nil && strings.EqualFold(strings.TrimSpace(res.Stdout), "true") {
		return true, nil
	}
	return false, nil
}

// sameOrWithin 报告 path 是否等于 base 或位于 base 之下（两者都应是已清理的绝对路径）。
func sameOrWithin(base, path string) bool {
	base = filepath.Clean(base)
	path = filepath.Clean(path)
	if base == path {
		return true
	}
	return strings.HasPrefix(path, base+string(filepath.Separator))
}

// mirrorSourceOrigin 读取源仓库的 origin URL，并确认它是可联网的仓库地址。
func (m *Manager) mirrorSourceOrigin(ctx context.Context, source string) (string, error) {
	res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "config", "--get", "remote.origin.url")
	if err != nil {
		return "", fmt.Errorf("source has no usable origin: %w", err)
	}
	origin := strings.TrimSpace(res.Stdout)
	if origin == "" {
		return "", errors.New("source has no remote.origin.url")
	}
	if _, err := parseRemote(origin); err != nil {
		return "", errors.New("origin is not a network repository URL (local-path remotes cannot be used as an upstream mirror source)")
	}
	return origin, nil
}

// convertSafetyReport 是转换前对源 clone 的只读检查结果。
type convertSafetyReport struct {
	Dirty       bool
	Stash       bool
	Unpushed    int
	StatusLines []string
	StashLines  []string
	UnpushedLog []string
	Issues      []string
}

// convertSafety 检查源 clone 是否"干净且没有只存在于本地的提交"。
//
// 判定 deliberately 保守：远端跟踪引用可能过期，所以用"本地 refs 中不在
// refs/remotes/origin/* 的提交"作为未推送信号；无法判断时也要报出来，让用户确认。
func (m *Manager) convertSafety(ctx context.Context, source string) (convertSafetyReport, error) {
	var rep convertSafetyReport
	res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "status", "--porcelain", "--untracked-files=all")
	if err != nil {
		return rep, fmt.Errorf("git status: %w", err)
	}
	rep.StatusLines = capLines(nonEmptyLines(res.Stdout), 20)
	if len(rep.StatusLines) > 0 {
		rep.Dirty = true
		rep.Issues = append(rep.Issues, fmt.Sprintf("工作区有未提交改动或未跟踪文件（%d 项）", len(nonEmptyLines(res.Stdout))))
	}

	res, err = m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "stash", "list")
	if err != nil {
		return rep, fmt.Errorf("git stash list: %w", err)
	}
	if lines := nonEmptyLines(res.Stdout); len(lines) > 0 {
		rep.Stash = true
		rep.StashLines = capLines(lines, 20)
		rep.Issues = append(rep.Issues, fmt.Sprintf("stash 列表非空（%d 条）", len(lines)))
	}

	// 只统计本地分支/当前 HEAD 中不在 origin 远端分支里的提交，不把 refs/tags 算进来：
	// 上游标签完全可能指向不在任何远端分支历史里的提交（例如上游重写主分支后仍保留的
	// 老 v1.0.0 标签），把它当作"未推送的本地提交"会误报。本地新建/改动的标签会在
	// 执行转换前用 ls-remote 与上游核对（见 localOnlyTags）。
	res, err = m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "rev-list", "--count", "HEAD", "--branches", "--not", "--remotes=origin")
	if err != nil {
		return rep, fmt.Errorf("git rev-list unpushed: %w", err)
	}
	if n, aerr := strconv.Atoi(strings.TrimSpace(res.Stdout)); aerr == nil && n > 0 {
		rep.Unpushed = n
		rep.Issues = append(rep.Issues, fmt.Sprintf("有 %d 个未推送的本地提交（不在 origin 的远端跟踪引用中）", n))
		logRes, lerr := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "log", "--oneline", "--decorate", "--max-count=20", "HEAD", "--branches", "--not", "--remotes=origin")
		if lerr == nil {
			rep.UnpushedLog = capLines(nonEmptyLines(logRes.Stdout), 20)
		}
	}
	return rep, nil
}

// upstreamTagRefs 返回上游 tag ref 到对象 id 的映射（不含 peeled 的 ^{} 行）。
func (m *Manager) upstreamTagRefs(ctx context.Context, source string, env map[string]string) (map[string]string, error) {
	res, err := m.gitRun(ctx, env, "--no-optional-locks", "-C", source, "ls-remote", "--tags", "origin")
	if err != nil {
		return nil, err
	}
	refs := map[string]string{}
	for _, line := range nonEmptyLines(res.Stdout) {
		fields := strings.Fields(line)
		if len(fields) < 2 || strings.HasSuffix(fields[1], "^{}") {
			continue
		}
		refs[fields[1]] = fields[0]
	}
	return refs, nil
}

// localOnlyTags 返回本地与上游不一致的标签（上游没有，或指向不同对象）。
//
// 转换后的 fetch --prune +refs/*:refs/* 会按上游覆盖/删除这些标签，所以没有 --force
// 时不能悄悄丢掉；上游存在但不在分支历史里的标签不在此列（见 convertSafety）。
func (m *Manager) localOnlyTags(ctx context.Context, source string, env map[string]string) ([]string, error) {
	res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", source, "for-each-ref", "--format=%(refname) %(objectname)", "refs/tags")
	if err != nil {
		return nil, err
	}
	upstream, err := m.upstreamTagRefs(ctx, source, env)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, line := range nonEmptyLines(res.Stdout) {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if upstream[fields[0]] != fields[1] {
			out = append(out, fields[0])
		}
	}
	sort.Strings(out)
	return out, nil
}

func nonEmptyLines(s string) []string {
	var out []string
	for _, line := range strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) != "" {
			out = append(out, strings.TrimRight(line, "\r"))
		}
	}
	return out
}

func capLines(lines []string, n int) []string {
	if len(lines) <= n {
		return lines
	}
	return lines[:n]
}

// ApplyMirrorConversions 执行转换计划。
//
// 每个仓库独立处理；单个失败不会中断其余仓库。只有转换成功后才删除源 clone。
func (m *Manager) ApplyMirrorConversions(ctx context.Context, plans []MirrorConvertPlan, opts MirrorConvertOptions) ([]MirrorConvertResult, error) {
	results := make([]MirrorConvertResult, 0, len(plans))
	var errs []error
	for _, plan := range plans {
		if err := ctx.Err(); err != nil {
			return results, err
		}
		res := MirrorConvertResult{Plan: plan}
		switch plan.Action {
		case MirrorConvertSkip:
			res.Status = "skipped"
			res.Message = plan.Reason
		case MirrorConvertConflict:
			res.Status = "conflict"
			res.Message = plan.Reason
		case MirrorConvertConvert:
			if opts.DryRun {
				res.Status = "planned"
				res.Message = "dry-run：未移动、未删除任何仓库"
				break
			}
			var note string
			var err error
			if plan.Merge {
				note, err = m.mergeMirrorIntoExisting(ctx, plan, opts)
			} else {
				note, err = m.convertMirrorOne(ctx, plan, opts)
			}
			if err != nil {
				res.Status = "failed"
				res.Message = err.Error()
				errs = append(errs, fmt.Errorf("%s: %w", plan.Source, err))
			} else {
				res.Status = "converted"
				if plan.Merge {
					res.Message = "已更新已有 mirror 并删除源 clone"
				} else {
					res.Message = "已转换为 bare mirror 并删除源 clone"
				}
				if plan.Forced {
					res.Message += "（--force 已丢弃本地改动/未推送提交）"
				}
				if note != "" {
					res.Message += "；" + note
				}
			}
		default:
			res.Status = "failed"
			res.Message = fmt.Sprintf("unknown conversion action %q", plan.Action)
			errs = append(errs, errors.New(res.Message))
		}
		results = append(results, res)
	}
	return results, errors.Join(errs...)
}

// mirrorRefSnapshot 保存源仓库转换前的全部 refs 与 HEAD，用于失败回滚。
type mirrorRefSnapshot struct {
	refs         map[string]string
	headSymbolic string
	headCommit   string
}

func (m *Manager) snapshotMirrorRefs(ctx context.Context, path string) (mirrorRefSnapshot, error) {
	snap := mirrorRefSnapshot{refs: map[string]string{}}
	res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "for-each-ref", "--format=%(refname) %(objectname)")
	if err != nil {
		return snap, err
	}
	for _, line := range nonEmptyLines(res.Stdout) {
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			snap.refs[fields[0]] = fields[1]
		}
	}
	if res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "symbolic-ref", "--quiet", "HEAD"); err == nil {
		snap.headSymbolic = strings.TrimSpace(res.Stdout)
	}
	if res, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		snap.headCommit = strings.TrimSpace(res.Stdout)
	}
	return snap, nil
}

func (m *Manager) restoreMirrorRefs(ctx context.Context, path string, env map[string]string, snap mirrorRefSnapshot) error {
	current, err := m.snapshotMirrorRefs(ctx, path)
	if err != nil {
		return err
	}
	for ref := range current.refs {
		if _, ok := snap.refs[ref]; !ok {
			if _, err := m.gitRun(ctx, env, "-C", path, "update-ref", "-d", ref); err != nil {
				return fmt.Errorf("delete ref %s: %w", ref, err)
			}
		}
	}
	for ref, hash := range snap.refs {
		if current.refs[ref] == hash {
			continue
		}
		if _, err := m.gitRun(ctx, env, "-C", path, "update-ref", ref, hash); err != nil {
			return fmt.Errorf("restore ref %s: %w", ref, err)
		}
	}
	if snap.headSymbolic != "" {
		if _, err := m.gitRun(ctx, env, "-C", path, "symbolic-ref", "HEAD", snap.headSymbolic); err != nil {
			return fmt.Errorf("restore HEAD symbolic ref: %w", err)
		}
	} else if snap.headCommit != "" {
		if _, err := m.gitRun(ctx, env, "-C", path, "update-ref", "--no-deref", "HEAD", snap.headCommit); err != nil {
			return fmt.Errorf("restore detached HEAD: %w", err)
		}
	}
	return nil
}

// mergeMirrorIntoExisting 处理"目标已是 bare mirror、源 clone 也还在"的转换：
// 先把目标从上游同步到最新，成功后再删除源 clone。
//
// 这里不移动源的 .git（目标本来就有自己的对象库），也不会把源里未推送的本地内容
// 搬到目标；因此源有未提交改动/stash/未推送提交/本地独占标签时仍然默认拒绝，
// 只有 --force 才丢弃。
func (m *Manager) mergeMirrorIntoExisting(ctx context.Context, plan MirrorConvertPlan, opts MirrorConvertOptions) (string, error) {
	source, target := filepath.Clean(plan.Source), filepath.Clean(plan.Target)
	if !isPrimaryCheckout(source) {
		return "", fmt.Errorf("source %s is no longer a primary checkout", source)
	}
	if !isBareMirrorDir(target) {
		return "", fmt.Errorf("target %s is no longer a bare mirror; refusing to merge", target)
	}
	origin, err := m.mirrorSourceOrigin(ctx, source)
	if err != nil {
		return "", err
	}
	ref, err := parseRemote(origin)
	if err != nil {
		return "", errors.New("origin is not a network repository URL")
	}
	targetOrigin, err := m.mirrorSourceOrigin(ctx, target)
	if err != nil {
		return "", fmt.Errorf("read target origin: %w", err)
	}
	tref, err := parseRemote(targetOrigin)
	if err != nil || !strings.EqualFold(tref.Slug(), ref.Slug()) {
		return "", fmt.Errorf("target %s origin does not match source origin %s", target, origin)
	}
	if wt, err := m.linkedWorktrees(ctx, source); err != nil {
		return "", fmt.Errorf("check worktrees: %w", err)
	} else if wt {
		return "", fmt.Errorf("%s 还有 linked worktree，先 `git worktree remove` 再转换", source)
	}
	if !opts.Force {
		safety, err := m.convertSafety(ctx, source)
		if err != nil {
			return "", fmt.Errorf("re-check source: %w", err)
		}
		if len(safety.Issues) > 0 {
			return "", fmt.Errorf("源仓库在规划后发生变化，未转换：%s", strings.Join(safety.Issues, "；"))
		}
		_, env := m.prepareSSHFor(ctx, source, "origin")
		if tags, err := m.localOnlyTags(ctx, source, env); err != nil {
			return "", fmt.Errorf("check local-only tags: %w", err)
		} else if len(tags) > 0 {
			return "", fmt.Errorf("source has tags that differ from upstream: %s (push or delete them, or re-run with --force to drop them)", strings.Join(tags, ", "))
		}
	}
	mode := m.mirrorLFSMode(opts.mirrorOptions())
	if mode == "always" && !hasGitLFS() {
		return "", errors.New("mirror.lfs=always requires git-lfs in PATH")
	}
	if mode == "auto" && !hasGitLFS() && m.mirrorUsesLFS(ctx, source) {
		return "", errors.New("source contains LFS pointers but git-lfs is not installed; install git-lfs or set mirror.lfs=never")
	}
	mopts := opts.mirrorOptions()
	out, err := m.ApplyMirror(ctx, m.mirrorPlanUpdate(target, mopts), mopts)
	if err != nil {
		return "", fmt.Errorf("update existing mirror %s: %w", target, err)
	}
	if out.Status == "failed" {
		return "", fmt.Errorf("update existing mirror %s: %s", target, out.Message)
	}
	if err := os.RemoveAll(source); err != nil {
		return "", fmt.Errorf("mirror updated at %s, but failed to remove source %s: %w", target, source, err)
	}
	return out.Note, nil
}

// convertMirrorOne 完成单个仓库的转换：预检 -> 移动 .git -> 改成 mirror 配置 -> fetch/LFS -> 删除源工作区。
func (m *Manager) convertMirrorOne(ctx context.Context, plan MirrorConvertPlan, opts MirrorConvertOptions) (string, error) {
	source, target := filepath.Clean(plan.Source), filepath.Clean(plan.Target)
	if !isPrimaryCheckout(source) {
		return "", fmt.Errorf("source %s is no longer a primary checkout", source)
	}
	if info, err := os.Lstat(target); err == nil {
		if !(info.IsDir() && isDirEmpty(target)) {
			return "", fmt.Errorf("target %s appeared since planning; refusing to overwrite", target)
		}
		if err := os.Remove(target); err != nil {
			return "", fmt.Errorf("remove empty target %s: %w", target, err)
		}
	} else if !os.IsNotExist(err) {
		return "", fmt.Errorf("stat target %s: %w", target, err)
	}

	origin, err := m.mirrorSourceOrigin(ctx, source)
	if err != nil {
		return "", err
	}
	ref, err := parseRemote(origin)
	if err != nil {
		return "", errors.New("origin is not a network repository URL")
	}
	root := opts.Root
	if strings.TrimSpace(root) == "" {
		root = m.Cfg.Mirror.Root
	}
	targetNow, err := m.MirrorTargetPath(ref, root)
	if err != nil {
		return "", err
	}
	if filepath.Clean(targetNow) != target {
		return "", fmt.Errorf("source origin changed since planning: mirror target is now %s", targetNow)
	}
	if wt, err := m.linkedWorktrees(ctx, source); err != nil {
		return "", fmt.Errorf("check worktrees: %w", err)
	} else if wt {
		return "", fmt.Errorf("%s 还有 linked worktree，先 `git worktree remove` 再转换", source)
	}
	if !opts.Force {
		safety, err := m.convertSafety(ctx, source)
		if err != nil {
			return "", fmt.Errorf("re-check source: %w", err)
		}
		if len(safety.Issues) > 0 {
			return "", fmt.Errorf("源仓库在规划后发生变化，未转换：%s", strings.Join(safety.Issues, "；"))
		}
	}

	mode := m.mirrorLFSMode(opts.mirrorOptions())
	if mode == "always" && !hasGitLFS() {
		return "", errors.New("mirror.lfs=always requires git-lfs in PATH")
	}
	note, env := m.prepareSSHFor(ctx, source, "origin")

	// 先确认上游可达并拿到默认分支：失败时源仓库一个字节都还没动。
	defaultBranch, err := m.remoteDefaultBranch(ctx, source, env)
	if err != nil {
		return "", fmt.Errorf("verify upstream origin: %w", err)
	}
	if !opts.Force {
		if tags, terr := m.localOnlyTags(ctx, source, env); terr != nil {
			return "", fmt.Errorf("check local-only tags: %w", terr)
		} else if len(tags) > 0 {
			return "", fmt.Errorf("source has tags that differ from upstream: %s (push or delete them, or re-run with --force to drop them)", strings.Join(tags, ", "))
		}
	}

	// LFS 对象在移动前先抓到源仓库自己的 .git/lfs 里：移动 .git 时就一起带走了，
	// 不用重复下载；失败也在移动前中止。移动后再 fetch 一次以覆盖预检期间的更新。
	prefetchLFS := mode == "always" || (mode == "auto" && hasGitLFS())
	if prefetchLFS {
		if _, err := m.gitRun(ctx, env, "-C", source, "lfs", "fetch", "--all", "origin"); err != nil {
			return "", fmt.Errorf("prefetch LFS from upstream: %w", err)
		}
	} else if mode == "auto" && !hasGitLFS() {
		if m.mirrorUsesLFS(ctx, source) {
			return "", errors.New("source contains LFS pointers but git-lfs is not installed; install git-lfs or set mirror.lfs=never")
		}
	}

	shallow, err := m.isShallowRepo(ctx, source)
	if err != nil {
		return "", fmt.Errorf("check shallow clone: %w", err)
	}
	if partial, perr := m.isPartialClone(ctx, source); perr != nil {
		return "", fmt.Errorf("check partial clone: %w", perr)
	} else if partial {
		return "", errors.New("source is a partial clone (--filter) and lacks objects; complete it or re-clone in full before converting")
	}

	snap, err := m.snapshotMirrorRefs(ctx, source)
	if err != nil {
		return "", fmt.Errorf("snapshot source refs: %w", err)
	}
	sourceGit := filepath.Join(source, ".git")
	origConfig, err := os.ReadFile(filepath.Join(sourceGit, "config"))
	if err != nil {
		return "", fmt.Errorf("read source config: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", fmt.Errorf("create mirror parent: %w", err)
	}
	if err := os.Rename(sourceGit, target); err != nil {
		return "", fmt.Errorf("move %s -> %s failed (source and mirror.root must be on the same filesystem; no copy is made): %w", sourceGit, target, err)
	}

	rollback := func(cause error) (string, error) {
		var problems []error
		if rerr := m.restoreMirrorRefs(ctx, target, env, snap); rerr != nil {
			problems = append(problems, fmt.Errorf("restore refs: %w", rerr))
		}
		if werr := os.WriteFile(filepath.Join(target, "config"), origConfig, 0o644); werr != nil {
			problems = append(problems, fmt.Errorf("restore config: %w", werr))
		}
		if merr := os.Rename(target, sourceGit); merr != nil {
			problems = append(problems, fmt.Errorf("move back to %s: %w", sourceGit, merr))
		}
		if len(problems) > 0 {
			return "", fmt.Errorf("%v; rollback failed: %v (mirror may remain at %s)", cause, errors.Join(problems...), target)
		}
		return "", cause
	}

	if err := m.configureMirrorRepo(ctx, target, origin); err != nil {
		return rollback(fmt.Errorf("configure mirror repository: %w", err))
	}
	fetchArgs := []string{"-C", target, "fetch", "--prune"}
	if shallow {
		// 源是浅克隆：补全历史后才能得到完整 mirror（这是转换额外需要的少量下载）。
		fetchArgs = append(fetchArgs, "--unshallow")
	}
	fetchArgs = append(fetchArgs, "origin", "+refs/*:refs/*")
	if _, err := m.gitRun(ctx, env, fetchArgs...); err != nil {
		return rollback(fmt.Errorf("fetch mirror from upstream: %w", err))
	}
	if err := m.setMirrorHead(ctx, target, defaultBranch); err != nil {
		return rollback(fmt.Errorf("set mirror HEAD: %w", err))
	}
	if prefetchLFS {
		if _, err := m.gitRun(ctx, env, "-C", target, "lfs", "fetch", "--all", "origin"); err != nil {
			return rollback(fmt.Errorf("mirror LFS objects: %w", err))
		}
	}
	// 到这里 mirror 已完整可用；删除源工作区（.git 已经移走）。失败不回滚 mirror。
	if err := os.RemoveAll(source); err != nil {
		return "", fmt.Errorf("mirror converted at %s, but failed to remove source %s: %w", target, source, err)
	}
	return note, nil
}

// configureMirrorRepo 把移动过来的 .git 配置改成标准 bare mirror。
func (m *Manager) configureMirrorRepo(ctx context.Context, target, origin string) error {
	pairs := [][2]string{
		{"core.bare", "true"},
		{"remote.origin.url", origin},
		{"remote.origin.fetch", "+refs/*:refs/*"},
		{"remote.origin.mirror", "true"},
		{"remote.origin.tagOpt", "--no-tags"},
	}
	for _, kv := range pairs {
		if _, err := m.gitRun(ctx, nil, "-C", target, "config", "--replace-all", kv[0], kv[1]); err != nil {
			return fmt.Errorf("git config %s: %w", kv[0], err)
		}
	}
	for _, key := range []string{"core.worktree", "remote.origin.promisor", "remote.origin.partialclonefilter"} {
		if _, err := m.gitRun(ctx, nil, "-C", target, "config", "--unset-all", key); err != nil {
			var exitErr *cmdx.ExitError
			if errors.As(err, &exitErr) && exitErr.Result.ExitCode == 5 {
				continue // 本来就没有这个键
			}
			return fmt.Errorf("git config --unset-all %s: %w", key, err)
		}
	}
	return nil
}

// remoteDefaultBranch 通过 ls-remote --symref 获取上游 HEAD 指向的默认分支。
//
// 返回空串表示上游 HEAD 不是符号引用（detached）或仓库为空；调用方会退回保留
// 当前 HEAD/猜 main/master。
func (m *Manager) remoteDefaultBranch(ctx context.Context, path string, env map[string]string) (string, error) {
	res, err := m.gitRun(ctx, env, "--no-optional-locks", "-C", path, "ls-remote", "--symref", "origin", "HEAD")
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(strings.ReplaceAll(res.Stdout, "\r\n", "\n"), "\n") {
		if !strings.HasSuffix(line, "\tHEAD") || !strings.HasPrefix(line, "ref: ") {
			continue
		}
		refname := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(line, "ref: "), "\tHEAD"))
		if strings.HasPrefix(refname, "refs/heads/") {
			return strings.TrimPrefix(refname, "refs/heads/"), nil
		}
	}
	return "", nil
}

// setMirrorHead 把 bare mirror 的 HEAD 指向上游默认分支。
func (m *Manager) setMirrorHead(ctx context.Context, path, branch string) error {
	if branch != "" {
		if _, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch); err == nil {
			if _, err := m.gitRun(ctx, nil, "-C", path, "symbolic-ref", "HEAD", "refs/heads/"+branch); err != nil {
				return err
			}
			return nil
		}
	}
	if _, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "rev-parse", "--verify", "--quiet", "HEAD"); err == nil {
		return nil
	}
	for _, cand := range []string{"main", "master"} {
		if _, err := m.gitRun(ctx, nil, "--no-optional-locks", "-C", path, "rev-parse", "--verify", "--quiet", "refs/heads/"+cand); err == nil {
			_, err := m.gitRun(ctx, nil, "-C", path, "symbolic-ref", "HEAD", "refs/heads/"+cand)
			return err
		}
	}
	return errors.New("cannot determine a default branch for mirror HEAD")
}

// gitRun 是对外部 git 命令的小封装（自动带上可选环境变量）。
func (m *Manager) gitRun(ctx context.Context, env map[string]string, args ...string) (cmdx.Result, error) {
	cmd := cmdx.Command{Name: "git", Args: args}
	if len(env) > 0 {
		setCommandEnv(&cmd, env)
	}
	return m.Runner.Run(ctx, cmd)
}
