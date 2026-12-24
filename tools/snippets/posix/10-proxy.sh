# ─── 代理与仓库：让需要改当前 shell 的命令真正生效 ──────────────────────────
#
# 子进程无法修改父 shell 的环境变量，也无法修改父 shell 的当前目录（POSIX 硬约束），
# 所以这里用一个与二进制同名的 shell 函数做中转——nvm / direnv / zoxide / conda
# 都是同样的做法。只拦截下面两条目录切换命令，其余子命令原样直通真二进制：
#
#   repo cd <repo>     把真二进制输出的路径 cd 过去
#   repo get ... --cd  执行完 get 后切到它输出的路径（认带专用标记的那一行）
#
# 代理只由下面两个用户函数 startproxy / stopproxy 管当前 shell；
# `bs proxy use` 只改默认配置，不假装能改父 shell。
#
# BS_SHELL_HOOK=1 只作用于被拦截的这一次调用：真二进制据此知道"stdout 会被 shell
# 函数消费"，于是 `repo get --cd` 把表格改写到 stderr，stdout 只留"标记+目标路径"
# （见 internal/shellsnip.HookEnv）。

bs() {
  case "${1:-}.${2:-}" in
    repo.cd)
      # 只在 `bs repo cd <一个仓库>` 时接管；--help 之类保持真二进制的行为。
      if [ "$#" -eq 3 ] && [ "${3#-}" = "${3}" ]; then
        _bs_repo_dir=$(BS_SHELL_HOOK=1 command bs repo cd "${3}") || return $?
        cd -- "${_bs_repo_dir}"
      else
        command bs "$@"
      fi
      ;;
    repo.get)
      _bs_repo_cd=0
      _bs_repo_help=0
      for _bs_repo_arg in "$@"; do
        case "${_bs_repo_arg}" in
          --cd|--cd=true) _bs_repo_cd=1 ;;
          -h|--help) _bs_repo_help=1 ;;
          --) break ;;
        esac
      done
      if [ "${_bs_repo_cd}" = 1 ] && [ "${_bs_repo_help}" = 0 ]; then
        _bs_repo_out=$(BS_SHELL_HOOK=1 command bs "$@")
        _bs_repo_code=$?
        # 失败时把可能存在的输出原样还给用户，绝不 cd。
        if [ "${_bs_repo_code}" -ne 0 ]; then
          [ -z "${_bs_repo_out}" ] || printf '%s\n' "${_bs_repo_out}"
          return "${_bs_repo_code}"
        fi
        case "${_bs_repo_out}" in
          __bs_cd__:*)
            cd -- "${_bs_repo_out#__bs_cd__:}"
            ;;
          ?*)
            # 没带标记说明这不是"切目录"的输出（例如误判到了 -- 之后的仓库名），
            # 原样打印，别把它丢掉、更别拿它当目录。
            printf '%s\n' "${_bs_repo_out}"
            ;;
        esac
      else
        command bs "$@"
      fi
      ;;
    *)
      command bs "$@"
      ;;
  esac
}

# startproxy 把代理应用到当前 shell：不带参数用配置里的默认 profile，
# 带参数只在本 shell 临时使用指定 profile（不改默认选择）。
# 公司/个人专属的别名（例如把某个内网 profile 包成自己的函数）请放**用户片段**——
# <config>/shell/posix/10-proxy.sh 同名会整体覆盖本文件，不必改仓库里的这份。
startproxy() {
  if [ "$#" -gt 1 ]; then
    printf '用法：startproxy [profile]\n' >&2
    return 2
  fi
  if [ "$#" -eq 1 ]; then
    _bs_proxy_out=$(command bs proxy env --profile "$1" --shell "${BS_SHELL:-bash}") || return $?
  else
    _bs_proxy_out=$(command bs proxy env --shell "${BS_SHELL:-bash}") || return $?
  fi
  eval "${_bs_proxy_out}"
}
stopproxy() { eval "$(command bs proxy env --off --shell "${BS_SHELL:-bash}")"; }
