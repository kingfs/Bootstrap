package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kingfs/Bootstrap/internal/app"
	"github.com/kingfs/Bootstrap/internal/gitrepo"
	"github.com/kingfs/Bootstrap/internal/ui"
)

func (rt *Runtime) mirrorCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mirror",
		Short: "维护 bare mirror 仓库（备份/离线缓存上游全部分支与 LFS）",
		Long: `把仓库以 git clone --mirror 的 bare 形式镜像到 <mirror.root>：
  <mirror.root>/github.com/chaitin/agent-compose.git

与 bs repo get 的普通 clone 不同，mirror 没有工作区，同步时强制更新全部 refs
（分支、标签、notes、pull refs 等），上游删除/重命名的分支也会被删除。
目录名通常以 .git 结尾；mirror.root 默认是 /data/repos（可用 bs config set 或
bs init 修改）。

已有普通 clone 可以用 bs mirror convert 原地转换：移动 .git、改配置、只从上游
增量下载，然后删除源 clone。LFS 对象会通过 git lfs fetch --all 一并镜像。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(rt.mirrorGetCmd(), rt.mirrorSyncCmd(), rt.mirrorListCmd(), rt.mirrorScanCmd(), rt.mirrorConvertCmd(), rt.mirrorRootCmd())
	return cmd
}

// validateLFSFlag 拒绝拼错的 --lfs 值，而不是悄悄退回 auto。
func validateLFSFlag(v string) error {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "", "auto", "always", "never":
		return nil
	default:
		return usageErrf("--lfs 只能是 auto|always|never，收到 %q", v)
	}
}

func (rt *Runtime) mirrorGetCmd() *cobra.Command {
	opts := app.MirrorOptions{}
	var protocol string
	cmd := &cobra.Command{
		Use:   "get <repo>...",
		Short: "mirror clone 一个/多个仓库或 GitHub owner；已存在则从上游更新全部 refs",
		Long: `把仓库 bare mirror 到 <mirror.root>/<host>/<owner>/<repo>.git。

输入写法与 bs repo get 相同（URL、git@host:owner/repo.git、owner/repo、网页地址）。
单个仓库直接给仓库地址即可：https://github.com/kata-containers/repo_name。
也支持 GitHub 用户/组织地址（如 https://github.com/kata-containers 或裸 owner）：
先通过 GitHub API 列出其拥有的仓库，默认排除 fork，再逐个镜像（--include-forks 可纳入）。
地址是用户还是组织由 GitHub API 判定（/users/<owner> 返回的 type 字段）。
owner 展开需要访问 GitHub API；匿名配额 60 次/小时/IP，设置 GITHUB_TOKEN 或 GH_TOKEN
可提高到 5000 次/小时；也可以用 --github-token 直接给令牌，或 --github-token-file
指定文件（默认若存在 ~/.github-token 会自动读取）。私有仓库也需要令牌。
优先级：--github-token > --github-token-file > GITHUB_TOKEN > GH_TOKEN > ~/.github-token。
BS_GITHUB_API 镜像前缀同样生效（令牌不会发给镜像）。

目标不存在 → git clone --mirror；目标已是 bare mirror → fetch --prune 并更新 LFS；
目标存在但不是 bare mirror（例如普通 clone）→ 跳过并提示用 bs mirror convert，绝不覆盖。

LFS：mirror.lfs=auto（默认）时若 PATH 上有 git-lfs，会在 fetch 后执行
git lfs fetch --all origin；仓库用到 LFS 但没装 git-lfs 会报失败而不是假装完整。
本命令不写 repo 索引（mirror 没有工作区，也不需要 cd）。
owner 展开后单个仓库失败不阻断其它仓库，部分失败退出码 3；mirror sync 不会自动发现
org 新增仓库，需要再次运行 mirror get <owner>。`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateLFSFlag(opts.LFS); err != nil {
				return err
			}
			opts.Protocol = protocol
			results, err := rt.app().MirrorGet(cmd.Context(), args, opts)
			renderMirrorResults(rt, results)
			if err != nil {
				ok := 0
				for _, r := range results {
					if r.Status != "failed" {
						ok++
					}
				}
				if ok == 0 {
					return coded(ExitFail, err)
				}
				return coded(ExitPartial, err)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.Root, "root", "", "mirror 根目录（默认取配置 mirror.root）")
	cmd.Flags().StringVar(&protocol, "protocol", "", "clone 协议：https|ssh（默认取 repo.clone.protocol）")
	cmd.Flags().StringVar(&opts.LFS, "lfs", "", "LFS 策略：auto|always|never（默认取配置 mirror.lfs）")
	cmd.Flags().BoolVar(&opts.IncludeForks, "include-forks", false, "owner 展开时也镜像 fork 仓库（默认排除）")
	return cmd
}

func (rt *Runtime) mirrorSyncCmd() *cobra.Command {
	var jobs int
	opts := app.MirrorOptions{}
	cmd := &cobra.Command{
		Use:   "sync",
		Short: "并发更新 mirror.root 下的全部 mirror（fetch --prune + LFS）",
		Long: `按 <host>/<owner>/<repo>.git 的站点层数规则发现 mirror.root 下的 bare mirror，
并发执行 git -C <path> fetch --prune origin +refs/*:refs/*；随后按 mirror.lfs 更新 LFS。

只同步 origin 主机在 repo.hosts 白名单里的 mirror（与 bs repo sync 一致）；单仓库失败
不中断整体，结果里逐条列出，部分失败用退出码 3。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := validateLFSFlag(opts.LFS); err != nil {
				return err
			}
			views, err := rt.app().MirrorSync(cmd.Context(), jobs, opts)
			if err != nil {
				if errors.Is(err, gitrepo.ErrNoRoot) {
					return preconditionErrf("%v（先运行 `bs mirror get <owner/repo>` 或 `bs mirror convert <path>`）", err)
				}
				return failf("%v", err)
			}
			if len(views) == 0 {
				fmt.Fprintln(rt.out(), "没有需要更新的 mirror")
				return nil
			}
			renderMirrorStatuses(rt, views)
			failed, ok := 0, 0
			for _, v := range views {
				if v.Action == "failed" {
					failed++
					continue
				}
				ok++
			}
			if failed > 0 {
				return coded(batchExitCode2(ok, failed), fmt.Errorf("有 %d 个 mirror 更新失败", failed))
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&jobs, "jobs", "j", 0, "并发度（默认取配置 repo.sync.jobs）")
	cmd.Flags().StringVar(&opts.Root, "root", "", "mirror 根目录")
	cmd.Flags().StringVar(&opts.LFS, "lfs", "", "LFS 策略：auto|always|never（默认取配置 mirror.lfs）")
	return cmd
}

func (rt *Runtime) mirrorListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "从 mirrors.db 列出 bare mirror（不联网、不扫描目录）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			views, root, err := rt.app().MirrorList(cmd.Context())
			if err != nil {
				if errors.Is(err, gitrepo.ErrNoMirrorIndex) {
					return preconditionErrf("%v", err)
				}
				return failf("%v", err)
			}
			if rt.Opts.JSON {
				return rt.emit(map[string]any{"root": root, "mirrors": views})
			}
			if len(views) == 0 {
				fmt.Fprintf(rt.out(), "%s 下暂未发现 mirror 仓库\n", root)
				return nil
			}
			w := rt.newTable()
			fmt.Fprintln(w, "PATH\tORIGIN\tDEFAULT\tREFS")
			for _, v := range views {
				fmt.Fprintf(w, "%s\t%s\t%s\t%d\n", v.Path, orDash(v.Origin), orDash(v.DefaultBranch), v.Refs)
			}
			return w.Flush()
		},
	}
}

func (rt *Runtime) mirrorScanCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "scan",
		Short: "按站点层数扫描 bare mirror，重建 SQLite 索引（mirrors.db）",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			views, root, err := rt.app().MirrorScan(cmd.Context())
			if err != nil {
				if errors.Is(err, gitrepo.ErrNoRoot) {
					return preconditionErrf("%v（先运行 `bs mirror get <owner/repo>` 或 `bs mirror convert <path>`）", err)
				}
				return failf("%v", err)
			}
			if rt.Opts.JSON {
				return rt.emit(map[string]any{"root": root, "count": len(views), "dry_run": rt.Opts.DryRun})
			}
			if rt.Opts.DryRun {
				fmt.Fprintf(rt.out(), "dry-run：发现 %d 个 mirror，未写入索引\n", len(views))
			} else {
				fmt.Fprintf(rt.out(), "已扫描 %d 个 mirror，索引已更新\n", len(views))
			}
			return nil
		},
	}
}

func (rt *Runtime) mirrorRootCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "root",
		Short: "打印 mirror 根目录及其来源",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			root, source := rt.app().MirrorRoot()
			if rt.Opts.JSON {
				return rt.emit(map[string]string{"root": root, "source": source})
			}
			fmt.Fprintf(rt.out(), "%s\t(%s)\n", root, source)
			return nil
		},
	}
}

func (rt *Runtime) mirrorConvertCmd() *cobra.Command {
	opts := app.MirrorConvertOptions{}
	cmd := &cobra.Command{
		Use:   "convert <path>...",
		Short: "把已有普通 clone（单个仓库或 group）原地转换为 bare mirror 并删除源 clone",
		Long: `把已有的普通 git clone 转换成 <mirror.root>/<host>/<owner>/<repo>.git。

参数可以是：
  - 一个仓库路径（目录内有 .git 目录）；
  - 一个 group 目录（例如 ~/src/github.com/chaitin）：递归找到其中的主检出逐个转换。
    遇到仓库、worktree/submodule 或 bare mirror 就停止下钻，不跟随符号链接。

转换做什么：
  1. 从源仓库的 origin 推导 mirror 目标；origin 必须是可联网的上游地址；
  2. 只读检查源是否有未提交改动/未跟踪文件、stash、未推送提交（不含上游标签指向的
     分支外历史）；默认只报告并跳过，在最后汇总所有未执行的仓库。本地新建/改动的标签
     会在执行时与上游核对，不一致同样拒绝。加 --force 才会丢弃这些本地内容继续转换；
  3. 把源仓库的 .git 直接移动到 mirror 目标（同文件系统时零复制；不重新下载对象），
     改成 bare + mirror refspec，origin 指回上游，然后 fetch --prune 做少量增量更新；
     一并抓取全部 LFS 对象（mirror.lfs）；
  4. 成功后删除源工作目录（默认，不保留两份）；目标已存在为 bare mirror 时先更新
     该 mirror（fetch --prune + LFS）再删源，最终只保留目标 mirror。
  linked worktree 永远不转换（移动 .git 会让其它 worktree 失效），需先 git worktree remove。
  源与 mirror.root 必须在同一文件系统（跨盘移动会失败，不会偷偷复制一份）。

--dry-run 只做本地只读检查：不联网、不移动、不删除、不写索引。
真正执行前会要求确认（非交互环境必须加 --yes；任何环境加 --yes/-y 可直接跳过确认执行）。
正常成功只打印一行结论；被跳过/冲突/失败时才展开原因与本地内容，-v 可看完整表格。`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := validateLFSFlag(opts.LFS); err != nil {
				return err
			}
			plan, err := rt.app().MirrorConvertPlan(cmd.Context(), args, opts)
			if err != nil {
				return preconditionErrf("%v", err)
			}
			if rt.Opts.DryRun {
				return renderMirrorConvertReport(rt, plan)
			}
			toConvert := 0
			for _, e := range plan.Entries {
				if e.Plan.Action == gitrepo.MirrorConvertConvert {
					toConvert++
				}
			}
			if toConvert == 0 {
				if rerr := renderMirrorConvertReport(rt, plan); rerr != nil {
					return rerr
				}
				if plan.UnresolvedCount() > 0 {
					return coded(ExitPartial, fmt.Errorf("有 %d 个仓库未转换", plan.UnresolvedCount()))
				}
				return nil
			}
			prompt := fmt.Sprintf("即将把 %d 个仓库转换为 bare mirror 并删除源 clone", toConvert)
			if opts.Force {
				prompt += "（--force 会丢弃本地改动/未推送提交）"
			}
			prompt += "，继续？"
			if err := rt.confirmDestructive(prompt); err != nil {
				if errors.Is(err, ui.ErrCancelled) {
					return nil
				}
				return err
			}
			report, applyErr := rt.app().MirrorConvertApply(cmd.Context(), plan, opts)
			if rerr := renderMirrorConvertReport(rt, report); rerr != nil {
				return rerr
			}
			if applyErr != nil {
				if report.ConvertedCount() > 0 {
					return coded(ExitPartial, applyErr)
				}
				return coded(ExitFail, applyErr)
			}
			if report.UnresolvedCount() > 0 {
				return coded(ExitPartial, fmt.Errorf("有 %d 个仓库未转换", report.UnresolvedCount()))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&opts.Root, "root", "", "mirror 根目录（默认取配置 mirror.root）")
	cmd.Flags().BoolVar(&opts.Force, "force", false, "丢弃源仓库的未提交改动、stash、未推送提交与本地独占标签后继续转换")
	cmd.Flags().StringVar(&opts.LFS, "lfs", "", "LFS 策略：auto|always|never（默认取配置 mirror.lfs）")
	return cmd
}

func renderMirrorResults(rt *Runtime, results []app.MirrorGetResult) {
	if rt.Opts.JSON {
		_ = rt.emit(results)
		return
	}
	tw := newTableWriter(rt.out())
	for _, r := range results {
		status := r.Status
		if status == "" {
			status = r.Action
		}
		label := r.Path
		if label == "" {
			label = r.Input
		}
		fmt.Fprintf(tw, "%-8s %s\n", status, label)
		if rt.Opts.Verbose > 0 || status == "failed" || status == "skipped" || status == "planned" {
			fmt.Fprintf(tw, "\t%s\n", r.Message)
			if status != "skipped" {
				for _, c := range r.Commands {
					fmt.Fprintf(tw, "\t$ %s\n", c)
				}
			}
		}
		if r.Note != "" {
			fmt.Fprintf(tw, "\t%s\n", r.Note)
		}
	}
	_ = tw.Flush()
}

func renderMirrorStatuses(rt *Runtime, views []app.MirrorStatusView) {
	if rt.Opts.JSON {
		_ = rt.emit(views)
		return
	}
	w := rt.newTable()
	fmt.Fprintln(w, "ACTION\tPATH\tMESSAGE")
	for _, v := range views {
		fmt.Fprintf(w, "%s\t%s\t%s\n", orDash(v.Action), v.Path, v.Message)
	}
	_ = w.Flush()
}

func renderMirrorConvertReport(rt *Runtime, report gitrepo.MirrorConvertReport) error {
	if rt.Opts.JSON {
		return rt.emit(report)
	}
	if len(report.Entries) == 0 {
		fmt.Fprintln(rt.out(), "没有发现可转换的仓库")
		return nil
	}

	verbose := rt.Opts.Verbose > 0
	var pending []gitrepo.MirrorConvertResult
	for _, e := range report.Entries {
		switch e.Status {
		case "skipped", "conflict", "failed":
			pending = append(pending, e)
		}
	}

	if verbose {
		// -v：保留完整表格，便于逐个仓库排查计划与原因。
		w := rt.newTable()
		fmt.Fprintln(w, "STATUS\tSOURCE\tTARGET\tREASON")
		for _, e := range report.Entries {
			reason := e.Message
			if reason == "" {
				reason = e.Plan.Reason
			}
			target := e.Plan.Target
			if target == "" {
				target = "-"
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", e.Status, e.Plan.Source, target, reason)
		}
		if err := w.Flush(); err != nil {
			return err
		}
	} else {
		// 正常成功只给一行结论；完整表格留给 -v 或出错时的明细。
		printMirrorConvertGroup(rt, report.Entries, "converted", "已转换")
		printMirrorConvertGroup(rt, report.Entries, "planned", "计划转换")
	}

	// 未执行的仓库是真正需要用户处理的信息：原因与本地内容都放出来，方便判断
	// 是加 --force 丢弃，还是先手工处理。
	if len(pending) > 0 {
		fmt.Fprintf(rt.out(), "\n未执行的仓库（%d 个）：\n", len(pending))
		for _, e := range pending {
			msg := e.Message
			if msg == "" {
				msg = e.Plan.Reason
			}
			fmt.Fprintf(rt.out(), "  - [%s] %s：%s\n", e.Status, e.Plan.Source, msg)
		}
		hasForceable := false
		for _, e := range pending {
			if e.Plan.Action == gitrepo.MirrorConvertSkip && len(e.Plan.Issues) > 0 {
				hasForceable = true
			}
		}
		if hasForceable && !rt.Opts.DryRun {
			fmt.Fprintln(rt.out(), "确认本地改动/未推送提交可以丢弃后，可加 --force 重新执行。")
		}
	}

	// 本地内容明细只在需要时展开：出错的仓库、--force 丢弃了内容的仓库（这是不可逆
	// 操作的证据），以及 -v 下的全部仓库。正常转换成功且没有丢弃任何内容的仓库不刷屏。
	for _, e := range report.Entries {
		show := verbose || e.Plan.Forced
		switch e.Status {
		case "skipped", "conflict", "failed":
			show = true
		}
		if !show {
			continue
		}
		if len(e.Plan.StatusLines) == 0 && len(e.Plan.UnpushedLog) == 0 && len(e.Plan.StashLines) == 0 {
			continue
		}
		fmt.Fprintf(rt.out(), "\n%s 的本地内容：\n", e.Plan.Source)
		if len(e.Plan.StatusLines) > 0 {
			fmt.Fprintf(rt.out(), "  工作区改动/未跟踪文件（%d 项，最多显示 %d 条）：\n", len(e.Plan.StatusLines), len(e.Plan.StatusLines))
			for _, line := range e.Plan.StatusLines {
				fmt.Fprintf(rt.out(), "    %s\n", line)
			}
		}
		if len(e.Plan.StashLines) > 0 {
			fmt.Fprintln(rt.out(), "  stash：")
			for _, line := range e.Plan.StashLines {
				fmt.Fprintf(rt.out(), "    %s\n", line)
			}
		}
		if len(e.Plan.UnpushedLog) > 0 {
			fmt.Fprintf(rt.out(), "  未推送提交（共 %d 个，最多显示最近 %d 条）：\n", e.Plan.Unpushed, len(e.Plan.UnpushedLog))
			for _, line := range e.Plan.UnpushedLog {
				fmt.Fprintf(rt.out(), "    %s\n", line)
			}
		}
	}

	counts := map[string]int{}
	for _, e := range report.Entries {
		counts[e.Status]++
	}
	var parts []string
	for _, kv := range []struct {
		status string
		label  string
	}{
		{"converted", "已转换"}, {"planned", "计划转换"}, {"skipped", "跳过"},
		{"conflict", "冲突"}, {"failed", "失败"},
	} {
		if counts[kv.status] > 0 {
			parts = append(parts, fmt.Sprintf("%s %d", kv.label, counts[kv.status]))
		}
	}
	// 全部成功时上面的一行结论已经说明数量；只有出错或 -v 才再打汇总。
	if verbose || len(pending) > 0 {
		fmt.Fprintf(rt.out(), "\n汇总：%s\n", strings.Join(parts, "，"))
	}
	if report.DryRun {
		fmt.Fprintln(rt.out(), "dry-run：未移动、未删除、未写索引。")
	}
	for _, warning := range report.IndexWarnings {
		fmt.Fprintf(rt.errOut(), "警告：%s\n", warning)
	}
	return nil
}

// printMirrorConvertGroup 把同一状态的仓库合并成一行结论；多个时才逐行列出源与目标。
func printMirrorConvertGroup(rt *Runtime, entries []gitrepo.MirrorConvertResult, status, label string) {
	var group []gitrepo.MirrorConvertResult
	forced := false
	for _, e := range entries {
		if e.Status != status {
			continue
		}
		group = append(group, e)
		if e.Plan.Forced {
			forced = true
		}
	}
	if len(group) == 0 {
		return
	}
	note := ""
	if forced {
		note = "（--force 将丢弃本地改动/未推送提交）"
		if status == "converted" {
			note = "（--force 已丢弃本地改动/未推送提交）"
		}
	}
	if len(group) == 1 {
		e := group[0]
		fmt.Fprintf(rt.out(), "%s 1 个仓库%s：%s → %s\n", label, note, e.Plan.Source, orDash(e.Plan.Target))
		return
	}
	fmt.Fprintf(rt.out(), "%s %d 个仓库%s：\n", label, len(group), note)
	for _, e := range group {
		fmt.Fprintf(rt.out(), "  %s → %s\n", e.Plan.Source, orDash(e.Plan.Target))
	}
}
