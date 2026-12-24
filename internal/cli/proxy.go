package cli

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/kingfs/Bootstrap/internal/app"
	"github.com/kingfs/Bootstrap/internal/shellsnip"
	"github.com/kingfs/Bootstrap/pkg/proxyenv"
	"github.com/kingfs/Bootstrap/pkg/textwidth"
)

// inShellHook 报告这次调用是不是来自 rc 里的包装函数（tools/snippets/*/10-proxy.*）。
//
// 目前只有 `repo cd` / `repo get --cd` 这类需要 shell 消费 stdout 的命令会置位它：
// 是的话 stdout 可能只保留给 shell 解析（例如切目录标记），提示语要走 stderr 或省略。
func inShellHook() bool { return os.Getenv(shellsnip.HookEnv) == "1" }

// isCmdShell 报告 shell 名是不是 cmd.exe（含 cmd/batch/bat 这些别名）。
func isCmdShell(shell string) bool {
	name := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(shell)), ".exe")
	return name == "cmd" || name == "batch" || name == "bat"
}

func (rt *Runtime) proxyCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "proxy",
		Short: "管理代理 profile（默认选择与当前 shell 会话分开）",
		Long: `代理 profile 定义在配置文件的 proxy.profiles 下。

两层语义：
  * bs proxy use <profile>：设置“默认 profile”（持久化到配置），
    以后 startproxy 不带参数时用它；它不直接修改当前 shell；
  * shell 函数 startproxy / stopproxy：只把默认（或指定）profile 应用到当前终端，
    或者清除当前终端的代理变量。

子进程改不了父 shell 的环境变量，所以“当前 shell 生效”只由 shell 函数完成。
` + "`bs shell install`" + ` 会把这套函数写进 rc；新开的 shell 默认不注入代理，
除非显式执行 startproxy（或打开 shell.auto_proxy）。

bs 自己发起的网络操作（repo get、下载、安装等）只继承当前进程环境变量，
不会偷偷读取配置里的默认 profile：stopproxy 之后它们也回到直连。

不想碰当前 shell 的替代方案：` + "`bs proxy exec [--profile P] -- <cmd>`" + `（只给一条命令）、
` + "`eval \"$(bs proxy env [--profile P])\"`" + `（手动输出/应用环境变量）。`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	cmd.AddCommand(
		rt.proxyListCmd(),
		rt.proxyStatusCmd(),
		rt.proxyUseCmd(),
		rt.proxyEnvCmd(),
		rt.proxyExecCmd(),
		rt.proxyTestCmd(),
		rt.proxyAddCmd(),
	)
	return cmd
}

func (rt *Runtime) proxyListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "列出所有代理 profile",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			profiles, err := rt.app().ProxyProfiles()
			if err != nil {
				return failf("%v", err)
			}
			if rt.Opts.JSON {
				return rt.emit(profiles)
			}
			w := rt.newTable()
			fmt.Fprintln(w, " \tNAME\tHTTP\tHTTPS\tNO_PROXY")
			for _, p := range profiles {
				mark := " "
				if p.Active {
					mark = "*"
				}
				fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", mark, p.Name, orDash(p.HTTPProxy), orDash(p.HTTPSProxy), orDash(p.NoProxy))
			}
			if err := w.Flush(); err != nil {
				return err
			}
			if len(profiles) == 0 {
				fmt.Fprintln(rt.out(), "尚未配置任何 profile。可在配置文件 proxy.profiles 下添加，或运行 `bs proxy add <name> --http ...`。")
			}
			return nil
		},
	}
}

func (rt *Runtime) proxyStatusCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "显示当前生效的代理",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			summary, err := rt.app().ProxyStatus()
			if err != nil {
				return failf("%v", err)
			}
			if rt.Opts.JSON {
				return rt.emit(summary)
			}
			switch summary.Source {
			case "none":
				fmt.Fprintln(rt.out(), "未启用代理（没有默认 profile，环境变量里也没有代理）")
				fmt.Fprintln(rt.out(), "提示：`bs proxy use <profile>` 设置默认，`startproxy` 应用到当前终端。")
			default:
				name := summary.Active
				if name == "" {
					name = "(来自环境变量)"
				}
				fmt.Fprintf(rt.out(), "profile: %s\n来源:    %s\n", name, summary.Detail)
				if summary.HTTPProxy != "" {
					fmt.Fprintf(rt.out(), "http:    %s\n", summary.HTTPProxy)
				}
				if summary.HTTPSProxy != "" {
					fmt.Fprintf(rt.out(), "https:   %s\n", summary.HTTPSProxy)
				}
				if summary.NoProxy != "" {
					fmt.Fprintf(rt.out(), "no_proxy:%s\n", summary.NoProxy)
				}
			}
			// "shell 里已经存在的变量"只在排障时有价值（例如怀疑某个 rc 脚本抢先设了
			// 代理、覆盖了 bs 的输出），而它通常和上面的 profile 完全重复，默认就是噪音；
			// 要看加 -v（--json 里始终保留，脚本消费不受影响）。
			if len(summary.ShellEnv) > 0 && rt.Opts.Verbose > 0 {
				fmt.Fprintln(rt.out(), "\n当前 shell 已存在的代理变量:")
				w := rt.newTable()
				for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "http_proxy", "https_proxy", "no_proxy"} {
					if v, ok := summary.ShellEnv[k]; ok {
						fmt.Fprintf(w, "  %s\t%s\n", k, v)
					}
				}
				if err := w.Flush(); err != nil {
					return err
				}
			}
			return nil
		},
	}
}

func (rt *Runtime) proxyUseCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "use <profile>",
		Short: "设置默认代理 profile（持久化）",
		Long: `把配置里的 proxy.default_profile 设为指定 profile。

它只改“默认选择”：以后 startproxy 不带参数时用它，bs proxy env / status 也以它为准。
它**不修改当前 shell 的环境变量**；当前终端要立刻生效，运行：

  startproxy            # 应用默认 profile 到当前 shell
  startproxy <profile>  # 只在当前 shell 临时使用另一个 profile（不改默认）

查看可用 profile：bs proxy list。`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			res, err := rt.app().ProxyUse(cmd.Context(), args[0])
			if err != nil {
				return preconditionErr(err)
			}
			if rt.Opts.JSON {
				return rt.emit(map[string]any{"active": res.Name, "source": res.Source})
			}
			fmt.Fprintf(rt.out(), "默认代理 profile 已设为：%s（当前终端生效请运行 startproxy）\n", res.Name)
			return nil
		},
	}
}

func (rt *Runtime) proxyEnvCmd() *cobra.Command {
	var (
		shell   string
		profile string
		apply   bool // 旧版 rc 里的 shell 函数仍会传 --apply，保留兼容别名
		off     bool
	)
	cmd := &cobra.Command{
		Use:   "env",
		Short: "输出设置/清除代理环境变量的 shell 语句（供 eval 使用）",
		Long: `把代理环境变量渲染成 shell 语句输出到 stdout，例如：

  eval "$(bs proxy env)"             # 应用默认 profile
  bs proxy env --profile corp        # 只看某个 profile 的语句
  bs proxy env --off                 # 清除代理变量

这是底层渲染命令（shell 函数 startproxy/stopproxy 也调用它）；
它不读写任何状态，也不直接修改当前 shell。`,
		Args:         cobra.NoArgs,
		Annotations:  map[string]string{AnnotationTolerateConfigErrors: "true"},
		SilenceUsage: true,
		RunE: func(_ *cobra.Command, _ []string) error {
			sh := shell
			if sh == "" {
				sh = rt.detectedShell()
			}
			// 非法 --shell 属于用法错误（退出码 2），必须在渲染前判定。
			if _, err := proxyenv.NormalizeShell(sh); err != nil {
				return usageErr(err)
			}
			var text string
			var err error
			if off {
				text, err = rt.app().RenderProxyOff(sh)
			} else {
				text, err = rt.app().RenderProxyEnv(profile, sh)
			}
			if err != nil {
				return failf("%v", err)
			}
			if text != "" {
				fmt.Fprint(rt.out(), text)
				if text[len(text)-1] != '\n' {
					fmt.Fprintln(rt.out())
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&shell, "shell", "", "目标 shell：bash|zsh|fish|pwsh|cmd|dotenv|json")
	cmd.Flags().StringVar(&profile, "profile", "", "指定 profile（默认取 proxy.default_profile）")
	cmd.Flags().BoolVar(&off, "off", false, "输出清除代理变量的语句")
	// 兼容升级二进制但尚未 source rc 的终端：旧版 bs shell init 生成的包装函数
	// 会在 `bs proxy use` 之后追加 `eval "$(command bs proxy env --apply)"`。
	// 新版语义里 apply 就是默认行为，这里接受并忽略它，避免旧函数报 unknown flag。
	cmd.Flags().BoolVar(&apply, "apply", false, "兼容旧版 shell 片段（已弃用，无额外作用）")
	_ = cmd.Flags().MarkHidden("apply")
	return cmd
}

func (rt *Runtime) proxyExecCmd() *cobra.Command {
	var profile string
	cmd := &cobra.Command{
		Use:   "exec [--profile P] -- <command> [args...]",
		Short: "在带代理的子进程里执行命令",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			code, err := rt.app().ProxyExec(cmd.Context(), profile, args)
			if err != nil {
				return failf("%v", err)
			}
			if code != 0 {
				return coded(code, fmt.Errorf("命令退出码 %d", code))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&profile, "profile", "", "使用指定 profile（默认取 proxy.default_profile；都没有则继承环境变量）")
	cmd.Flags().SetInterspersed(false)
	return cmd
}

func (rt *Runtime) proxyTestCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test [url]",
		Short: "分别测试直连与走代理的连通性（会发起真实网络请求）",
		Long: `分别测试直连与走代理的连通性（各发一个 HEAD 请求）。

"直连"这一列**不走任何代理**：shell 里的 HTTP(S)_PROXY 对它无效，所以它回答的是
"这条线路本身通不通"。"代理(...)"那一列走默认 profile（括号里是来源名，
env 表示沿用环境变量），末尾用"（经 <地址>）"标出实际打到的上游。

两列对照才有意义：只有直连失败 → 线路/证书问题；只有代理失败 → 代理本身不可用。
证书类失败（x509）会补一句补系统 CA 的提示，更细的诊断见 ` + "`bs doctor`" + `。`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := ""
			if len(args) == 1 {
				target = args[0]
			}
			res, err := rt.app().ProxyTest(cmd.Context(), target)
			if err != nil {
				return failf("%v", err)
			}
			if rt.Opts.JSON {
				return rt.emit(res)
			}
			fmt.Fprintf(rt.out(), "目标: %s\n", res.Target)
			printAttempt(rt, "直连(不走代理)", "", res.Direct)
			printAttempt(rt, "代理("+orDash(res.Profile)+")", res.ProxyURL, res.Proxied)
			return nil
		},
	}
}

// attemptColWidth 是两行标签的对齐列宽（按显示宽度算，见 printAttempt）。
const attemptColWidth = 16

// printAttempt 打印一次连接尝试；via 非空时把"实际打到哪儿"附在后面。
//
// 标签列按**显示宽度**补齐而不是 %-16s：后者数的是字节，CJK 一个字三字节，
// 于是"直连(不走代理)"与"代理(env)"会错开好几列。
func printAttempt(rt *Runtime, label, via string, a app.TestAttempt) {
	note := ""
	if via != "" {
		note = "（经 " + via + "）"
	}
	pad := attemptColWidth - textwidth.Width(label)
	if pad < 0 {
		pad = 0
	}
	col := label + strings.Repeat(" ", pad)
	switch {
	case a.OK:
		fmt.Fprintf(rt.out(), "%s ok   %s%s\n", col, a.Latency, note)
	default:
		fmt.Fprintf(rt.out(), "%s 失败 %s%s\n", col, a.Error, note)
	}
}

func (rt *Runtime) proxyAddCmd() *cobra.Command {
	var httpProxy, httpsProxy, noProxy string
	cmd := &cobra.Command{
		Use:   "add <name>",
		Short: "新增一个代理 profile（默认写入配置）",
		Long: `新增代理 profile。

		默认直接合并进用户配置文件（写前自动备份）。--dry-run 只打印将写入的 YAML 片段。`,
		Args: cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			res, err := rt.app().ProxyAdd(args[0], httpProxy, httpsProxy, noProxy, !rt.Opts.DryRun)
			if err != nil {
				return usageErr(err)
			}
			if rt.Opts.JSON {
				return rt.emit(res)
			}
			if res.Written {
				fmt.Fprintf(rt.out(), "已写入 %s\n", res.File)
				return nil
			}
			if res.File != "" {
				fmt.Fprintf(rt.out(), "[dry-run] 将写入 %s，片段如下：\n", res.File)
			} else {
				// 用 YAML 注释而不是说明段落：用户可以直接把整段复制进配置文件。
				fmt.Fprintf(rt.out(), "# 粘到 %s 的 proxy.profiles 下\n", rt.app().Paths.ConfigFile())
			}
			fmt.Fprint(rt.out(), res.Snippet)
			return nil
		},
	}
	cmd.Flags().StringVar(&httpProxy, "http", "", "http_proxy 值，如 http://127.0.0.1:7890")
	cmd.Flags().StringVar(&httpsProxy, "https", "", "https_proxy 值（通常与 --http 相同）")
	cmd.Flags().StringVar(&noProxy, "no-proxy", "", "no_proxy 值（逗号分隔）")
	return cmd
}

func (rt *Runtime) detectedShell() string {
	if rt.app() != nil && rt.app().Platform.Shell != "" {
		return rt.app().Platform.Shell
	}
	return "bash"
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}
