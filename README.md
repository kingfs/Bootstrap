# Bootstrap (`bs`)

个人开发环境重建工具：换一台新机器后，用几条命令把仓库、代理、shell 环境恢复成熟悉的样子。

- **一个二进制，不需要运行时**（Go 静态编译，`linux`/`macOS`/`Windows` × `amd64`/`arm64`）：
  不依赖 Python/Node，也不需要预先配 PATH；`bs repo` 系列要用 `git`，装工具时按清单调用
  各自的包管理器（apt/brew/cargo/npm…）——这些是**它替你调用的工具**，不是它的运行前提
- **不改你的 rc 文件内容**：只在 rc 里放一个可精确移除的"受管块"
- **先看后做**：所有会改动文件系统或外部状态的命令都支持 `--dry-run`
- **可脚本化**：`--json` 输出 + 明确区分的退出码

> 当前进度：M1（仓库拉取、代理、shell 集成、体检）、M2（工具清单 / 安装引擎，`bs tool`）、
> M3（新机器一把梭 `bs init`、自更新 `bs self-update`、交互式界面）已完成；
> M4 已完成（全局 `--timeout`、`tool install -i` 勾选、下载断点续传与缓存、`bs doctor --fix`、
> `config get|set|edit`、`tool upgrade --all`、`make lint`/`make vuln`/`make docker-matrix`/
> `make release-check` 发布彩排、GitHub 镜像前缀），现在在 M5 里继续按 stack 补清单。
> Windows 的 `base` 日常套装已补齐（多数走 winget，见下文），其余 stack 仍待补。

## 安装

```sh
# Linux / macOS
curl -fsSL https://raw.githubusercontent.com/kingfs/Bootstrap/main/scripts/install.sh | sh

# Windows (PowerShell)
irm https://raw.githubusercontent.com/kingfs/Bootstrap/main/scripts/install.ps1 | iex
```

安装脚本会从 GitHub Release 下载对应平台的归档，用 `checksums.txt` 校验 sha256 后再安装。
GitHub 拉不动时可以换成镜像/加速站（给前缀时要显式指定版本，不再有 `releases/latest` 可跟）：

```sh
sh scripts/install.sh --base-url https://mirror.example.com/bootstrap --version v0.1.0
BS_BASE_URL=https://mirror.example.com/bootstrap BS_VERSION=v0.1.0 sh scripts/install.sh
```

`bs` 自己的网络路径（按清单装 release 工具、`bs self-update`）同样可以换镜像前缀：
`BS_GITHUB_API`（API，默认 `https://api.github.com`）与 `BS_GITHUB_ASSET_BASE`
（产物与校验和，默认 `https://github.com`）。注意校验和与产物来自同一个前缀，
所以镜像必须完全可信——它有能力同时换掉两者。

少数仓库（例如 herdr）不在 Release 里发校验和文件，`bs` 会退回查询 GitHub API 的 asset
digest；匿名 API 只有 60 次/小时/IP，共享出口上容易用光。给了 `GITHUB_TOKEN`（或 `GH_TOKEN`）
就是 5000 次/小时；也可以 `--github-token <令牌>`、`--github-token-file <文件>`，或把令牌放进
`~/.github-token`（存在即自动读取）。优先级：`--github-token` > `--github-token-file` >
`GITHUB_TOKEN` > `GH_TOKEN` > `~/.github-token`。令牌只发给 GitHub 官方 API，配了镜像前缀时不发。

也可以直接下载归档，或从源码构建：

```sh
git clone https://github.com/kingfs/Bootstrap && cd Bootstrap
make build          # 产物在 bin/bs
make cross          # 交叉编译 6 个平台组合到 dist/
```

## 快速开始

新机器上先一把梭（认环境 → 配仓库根/Mirror 根/代理 → 选工具 → 装好）：

```sh
bs init                         # 交互式全屏向导：问仓库根目录、Mirror 根目录（可留空）、代理地址、装哪些工具，确认后安装
                                #（工具菜单里 Shift+Tab 返回上一级；Ctrl-C 取消）
                                # 收尾自动把受管块写进 rc，并提示 source 一下让它生效
bs init --dry-run               # 只看看会发生什么，一行都不写
bs init --yes                   # 全自动：默认套装 + 现有仓库根/Mirror 根/代理，一个问题都不问
bs init --profile base --yes    # 指定套装
bs init --profile base,golang --yes   # 一次选多个套装：取并集、同一个工具只装一次
bs init --missing-only --yes    # 只补当前缺的
bs init --no-tools --yes        # 只做准备（配置/仓库根/受管块），一个工具都不装
```

配置文件不存在时 `bs init` 会**直接生成默认配置**（不再多问一句）。
想知道"非交互式怎么跑"，`bs init --help` 的第一段就是它，关键只有一条：**加 `--yes`**。

日常则是这套循环：

```sh
bs config init                  # 生成默认配置（含本地/公司代理 profile 示例）
bs shell install                # 在 rc 里装受管块：startproxy/stopproxy、repo cd + PATH 装配
bs completion install           # 让 bs 自己的补全在新 shell 生效（复用同一个受管块）
bs doctor                       # 看看环境还缺什么
bs doctor --fix                 # 缺什么顺手补上（配置 / 仓库根 / 受管块；--dry-run 可先看）

bs proxy use local              # 设置默认代理 profile（持久化；当前终端生效用 startproxy）
bs repo get kingfs/Bootstrap    # 克隆或更新到 ~/src/github.com/kingfs/Bootstrap
bs mirror get kingfs/Bootstrap  # bare mirror 到 <mirror.root>/github.com/kingfs/Bootstrap.git（默认 /data/repos）

bs tool list                    # 看清单里哪些装了、哪些缺（实时探测）
bs tool plan --profile golang   # 先看要做什么
bs tool install --profile golang  # 再动手（含依赖，按拓扑序）

bs self-update                  # 把 bs 自己更新到最新发布版（sha256 校验）
```

## 命令一览

### 开荒与自更新（`bs init` / `bs self-update`）

| 命令 | 说明 |
| --- | --- |
| `bs init` | 新机器一把梭：打印环境概览 → **全屏向导**依次问仓库根目录、Mirror 根目录（可留空，默认 `/data/repos`）、代理地址、装哪些工具（套装 / 只补缺失 / 手工勾选 / 先不装）→ 确认 → 安装 → 把 shell 受管块写进 rc（不再多问，收尾只提示 `source` 一下生效）。「选套装」支持多选，同一个工具只出现一次；在「选套装」「手工挑选」里按 **Shift+Tab** 可退回上一级菜单（纯文本界面按 `b`），选错了不必 Ctrl-C 重跑 |
| `bs init --yes` | 全自动：不提问、不再确认（仓库根/Mirror 根/代理/工具都按配置来）。非交互环境下这是"必须"的那一条 |
| `bs init --profile P[,Q]` / `--tools a,b` / `--missing-only` | 明确"装什么"，不再问选择（三者互斥）；`--profile` 可重复，多个套装取并集 |
| `bs init --no-tools` | 只做准备：生成配置、建仓库根、装 shell 受管块，**一个工具都不装**（不想让 init 顺手装一堆软件时用；之后随时 `bs tool install`） |
| `bs init --with-shell` / `--no-shell` | 收尾要不要写 shell 受管块（默认就写；`--no-shell` 明确不碰，`--with-shell` 用于非交互环境明确授权） |
| `bs self-update` | 下载最新发布版、校验 sha256、自检新二进制能跑、备份旧文件后原地替换 |
| `bs self-update --check` | 只查有没有新版本（不下载、不改动） |
| `bs self-update --version vX.Y.Z` / `--force` / `--repo owner/repo` | 指定版本 / 同版本重装 / 换 release 来源 |

`bs init` 的安全约定：配置文件不存在时直接生成默认配置（这一步不需要 `--yes`）；
`--dry-run` 一个字节都不写；非交互环境（管道/CI/`--json`）没有 `--yes` 就以退出码 5 拒绝
（这时也会**跳过** shell 受管块、不擅自改别人的 rc，并提示加 `--yes`）；
确认框里按回车＝拒绝；Ctrl-C 取消＝什么都没做（退出码 0）；
容器里没有 `$SHELL` 时会从 `/etc/passwd`、父进程名推断，实在认不出来就跳过 shell 集成并给出提示。
`bs self-update` 在替换前会**先跑一遍新二进制的 `version`**，跑不起来就保留旧的。

### 仓库（`bs repo`）

把仓库统一放到 `<repo.root>/<host>/<owner>/<repo>`（默认 `~/src`，Windows 为 `%USERPROFILE%\src`）。

| 命令 | 说明 |
| --- | --- |
| `bs repo get <repo>...` | 克隆或更新；已存在则 `git pull`。目标目录非空且**不是** git 仓库时只 `skip` 并提示，绝不覆盖你已有的内容 |
| `bs repo get --root DIR` / `--protocol https\|ssh` / `--depth N` / `--ref R` / `--autostash` | 换仓库根目录 / 换克隆协议 / 浅克隆 / 显式指定分支或 tag / pull 前自动 stash |
| `bs repo get <repo> --cd` | 克隆/更新完成后**直接切换**到该仓库目录（默认不切换；只能给一个仓库，需要 rc 里的受管块） |
| `bs repo list` | 只读索引，列出仓库的分支、默认分支和来源 |
| `bs repo scan` | 按站点层数扫描主检出，重建根目录下的 `.bootstrap/repos.db` SQLite 索引（不含 worktree/submodule） |
| `bs repo cd <repo>` | 切换到仓库目录；装了 shell 受管块时直接生效，没装时只输出路径，可用 `cd "$(bs repo cd <repo>)"` |
| `bs repo sync [-j N] [--root DIR] [--autostash]` | 并发更新 hosts 允许的仓库；脏工作区默认跳过 |
| `bs repo merge --to DIR --from DIR... [--depth N] [--force] [--keep-backup] [--prune-empty]` | 把副根目录下的仓库迁移到主根目录；同一相对路径冲突时保留 HEAD 提交更新的一侧，删除较旧的一侧 |
| `bs repo root` | 打印仓库根目录及其来源 |

`repo cd` 与 `repo get --cd` 能"改当前目录"，靠的是 rc 受管块里与二进制同名的包装函数：
子进程改不了父 shell 的当前目录（和 `startproxy` 改不了父 shell 的环境变量是同一件事）。
装了受管块后新开的 shell 自动具备这个能力；当前 shell 需要重新 `source` 一下 rc
（或执行 `bs shell install` 后重开）。没装受管块时 `repo cd` 仍只打印路径并提示，
`repo get --cd` 会把目标目录写在 stderr 上，克隆/更新本身照常完成。

`repo get` 会把每次克隆/更新（**包括**因脏工作区、游离 HEAD、缺少 upstream 而跳过 pull
的那些）立即写进索引，所以拉完就能 `repo list` / `repo cd`，不必先 `repo scan`。
`repo cd` 接受与 `repo get` 一样的写法（URL、`git@host:owner/repo.git`、`owner/repo`、
带 `/tree/<branch>` 的网页地址），也接受索引里的 slug、目录名和本地路径。

`repo list` / `repo cd` 只读 `<repo.root>/.bootstrap/repos.db`，索引缺失时提示先执行
`bs repo scan`，不会自动遍历目录。列表是扫描时的快照，不表示实时工作区状态。
`scan` 不联网、不按 `repo.hosts` 过滤：把仓库根目录的一级子目录当站点，
普通站点只认 `<host>/*/*/.git`（`repo.scan.depth`，默认 2），
支持多级子组的站点（`repo.scan.subgroup_hosts`，默认只有 `gitlab.com`）
逐层探测到 `<host>/*/*/*/*/.git`（`repo.scan.subgroup_depth`，默认 4）。
只有 `.git` **目录**才算主检出，因此 **worktree 与 submodule 一律不进索引**——
worktree 分支经常被清理、submodule 以父仓库为准；遇到检出也不再往里扫，
所以子模块、`vendor/` 里的独立 clone、工具缓存 checkout 都不会冒出来。
代价是布局之外的东西扫不到：`<host>/<repo>` 这种少了 owner 的克隆、
`--separate-git-dir` 生成的 `.git` 文件检出，以及没列进 `subgroup_hosts` 的自建站点深层子组。
跳过 `.git`、`.bootstrap` 内部，不跟随目录符号链接。
扫描取消或目录不可读时保留旧索引；`--dry-run` 不写索引。

`repo sync` 只对所有远端均在 `repo.hosts` 中的仓库执行 fetch/pull；未知主机仍可扫描、列出，
到相应网络环境后把主机加入 `repo.hosts` 再同步。显式 `repo get <url>` 不受此批量白名单限制。
GitLab 的 `group/subgroup/project` 会按原层级落盘，网页地址使用 `/-/tree/<branch>` 分隔。

分支名无需是 main/master：新 clone 采用远端 HEAD；已有仓库 fetch 后 pull **当前分支的 upstream**，
不会切换分支，也不会将默认分支合并到功能分支。detached HEAD 或缺少 upstream 时只 fetch 并提示跳过。
`DEFAULT` 列来自本地 `origin/HEAD`（可能过期或缺失），可用 `git remote set-head origin -a` 刷新；
需要更新本地主分支时先切换到该分支。`repo sync` 用同一套发现逻辑，因此只更新主检出，
worktree 目录不会被 fetch/pull（它们的对象都在主仓库里）。

`repo merge` 用于把历史上散落在多个根目录下的仓库收敛到一个主根目录。`--to` 是主根目录，
`--from` 可重复；`--depth` 是仓库相对根目录的层级数（默认 2，即 `<root>/<group>/<repo>`；
如果根目录是 `~/src` 这种包含 `<host>` 的父目录，用 `--depth 3`）。它按相对路径对比两边：
目标不存在就迁移；两边都有仓库时比较 HEAD 提交时间（相同则比较所有 ref 的最新提交时间，
再相同保留主路径），保留更新的一侧、删除较旧的一侧。删除前会检查较旧一侧是否有未提交改动、
stash、linked worktree，以及是否有较新一侧没有的本地分支/标签；任何一项存在都只报告冲突，
不删除（`--force` 可覆盖未提交改动与唯一提交，但 linked worktree 必须先用
`git worktree remove` 处理）。`--dry-run` 只读地计算计划（会运行 `git log`/`git status`
等只读命令），不移动、不删除、不写索引；真正执行前会要求确认（非交互环境需要 `--yes`）。
迁移后更新主/副根目录下的 `.bootstrap/repos.db` 索引（主索引不存在时，只要本次有迁移结果
就会创建）；索引写失败只警告，可用 `bs --repo-root <主根目录> repo scan` 重建。
`--prune-empty` 只清理副根目录下的空子目录，**不会删除副根目录本身**。
迁移前请先退出正在使用这些仓库的 shell/IDE（POSIX 上 `rename` 会成功，但已打开的
cwd 会指向旧路径；Windows 上文件被占用时可能直接失败）。
跨文件系统（`rename` 返回 `EXDEV`）不支持自动迁移，会明确报错。

**首次连接一台没见过的 SSH 主机不会再卡住**：clone/更新前会按 SSH 约定把该主机的主机公钥
（`ssh-keyscan`）追加进 `~/.ssh/known_hosts`，于是 ssh 不会停在
`Are you sure you want to continue connecting?` 上等输入（那个提示走 `/dev/tty`，
而 bs 把子进程 stderr 收进了缓冲区，看起来就是"长时间没有反应"）。
内网常见的 `url.<base>.insteadOf`（粘的是 https 地址、git 实际走 ssh）同样会被识别——
判断依据是 git 自己算出来的最终地址，不是输入的协议。只**追加**、绝不改写你已有的条目；
`--dry-run` 一个字节都不写；不想要这个行为就设 `repo.trust_new_ssh_host_key: false`。

"不覆盖"是刻意的：**没有** `--force` 这类"绕过护栏"的开关——要往那个目录克隆，先自己把它腾空。

`<repo>` 支持任意常见写法，都会被归一化：

```
https://github.com/kingfs/Bootstrap          → ~/src/github.com/kingfs/Bootstrap
git@github.com:kingfs/Bootstrap.git          → 同上（保留 ssh 协议）
kingfs/Bootstrap                             → 同上（默认 host 来自配置）
https://github.com/kingfs/Bootstrap/tree/dev/internal/foo
                                             → 识别出 ref=dev、子路径 internal/foo（目录仍按仓库根算）
```

常用参数：`--protocol https|ssh`、`--depth N`、`--ref <分支>`、`--autostash`、`--dry-run`。

### bare mirror（`bs mirror`）

把仓库以 `git clone --mirror` 的 bare 形式放到 `<mirror.root>/<host>/<owner>/<repo>.git`
（`mirror.root` 默认 `/data/repos`，支持 `BS_MIRROR_ROOT` 与 `--mirror-root`，`bs init` 里也可选配）。
它**没有工作区**，只用于持续同步上游做备份/离线缓存：同步时强制更新全部分支、标签等 refs，
上游删除或强推的分支会被覆盖/清理；LFS 对象也会一并抓下来。

| 命令 | 说明 |
| --- | --- |
| `bs mirror get <repo>... [--root DIR] [--protocol https\|ssh] [--lfs auto\|always\|never] [--include-forks]` | 目标不存在 → `git clone --mirror`；已是 bare mirror → `fetch --prune` 并更新 LFS；目标存在但不是 bare mirror（如普通 clone）→ 跳过并提示用 `convert`，绝不覆盖；成功后写入 `mirrors.db`。输入也可以是 GitHub 用户/组织（如 `https://github.com/kata-containers` 或裸 owner）：经 GitHub API 列出其拥有的仓库，默认**排除 fork**，再逐个镜像；`--include-forks` 才纳入 |
| `bs mirror sync [-j N] [--root DIR] [--lfs ...]` | 按站点层数扫描 `mirror.root`，并发 `fetch --prune origin +refs/*:refs/*`；只同步 origin 在 `repo.hosts` 白名单里的 mirror，单仓库失败不中断整体；同步后刷新 `mirrors.db` |
| `bs mirror convert <path>... [--force] [--dry-run] [--root DIR]` | 把已有普通 clone（单个仓库或 group 目录）原地转换成 bare mirror，默认**移动 `.git` 并删除源 clone**，不重新下载已有对象；目标已是 bare mirror 时改为先更新目标再删源；转换后 origin 指回上游，后续可 `mirror sync`；成功后会写 `mirrors.db` 并从 `repos.db` 移除旧条目 |
| `bs mirror scan [--dry-run]` | 按站点层数扫描 `mirror.root` 下的 bare mirror，重建 `<mirror.root>/.bootstrap/mirrors.db`（与 `repo scan` 对称） |
| `bs mirror list [--json]` | 从 `mirrors.db` 列出 mirror 的路径、origin、默认分支与 ref 数（不联网、不扫描目录；索引缺失时提示先 `mirror scan`） |
| `bs mirror root` | 打印 mirror 根目录及其来源 |

`mirror.lfs`：`auto`（默认，有 `git-lfs` 时抓全部 LFS）| `always`（没装 `git-lfs` 直接失败）|
`never`（只镜像 Git 对象）。`auto` 下仓库确实引用 LFS 却没装 `git-lfs` 时会报失败，不会假装完整；
LFS 对象存放在 `<mirror>/lfs/objects/`，同步用 `git lfs fetch --all origin`（不做 prune）。

owner 展开说明：只支持 `github.com` 的用户/组织（GitLab 多级 namespace 与 `owner/repo`
无法离线区分，不猜）。地址是 user 还是 org 由 GitHub API 判定（`/users/<owner>` 返回的
`type` 字段）；单个仓库直接给仓库地址即可（`https://github.com/kata-containers/repo_name`）。
展开时调用 GitHub API（复用 `BS_GITHUB_API` 镜像前缀；匿名配额 60 次/小时/IP，令牌来源见上，
带令牌为 5000 次/小时，私有仓库也需要令牌），按仓库的 `fork` 字段过滤 fork。重复输入同一
仓库会去重；owner 下单个仓库失败不阻断其余仓库，部分失败退出码 3。`mirror sync` 不会发现
org 新增仓库，需要再次运行 `mirror get <owner>`（或把 `bs mirror get <owner>` 放进定时任务）；
已从 org 移除的本地 mirror 不会被自动删除。`--dry-run` 仍会做只读的 API 列表请求，但不 clone、
不写目录、不写 `mirrors.db`。

mirror 索引与 `repos.db` 对称，放在 `<mirror.root>/.bootstrap/mirrors.db`：
`mirror get`/`convert`/`sync` 会自动更新条目，`mirror scan` 负责全量重建，
`mirror list` 只读索引、不扫描目录。索引缺失时 `mirror list` 会提示先执行 `bs mirror scan`。

`bs mirror convert` 的安全约定：

- 参数可以是单个 clone 目录，也可以是 group（例如 `~/src/github.com/chaitin`）：递归发现其下
  主检出逐个转换；遇到仓库/worktree/bare mirror 就停止下钻，不跟随符号链接。
- 源 clone 有**未提交改动/未跟踪文件、stash 或未推送提交**时，默认只出报告（列出工作区状态与
  未推送提交的 `git log`）并在最后汇总所有未执行的仓库，不移动、不删除；确认可以丢弃后加 `--force` 重跑。
  未推送提交按本地分支/当前 HEAD 对比 origin 远端分支统计；上游标签即使指向不在远端分支历史里的
  提交也不算未推送。本地新建或改动的标签会在执行转换时与上游核对，不一致时同样拒绝（`--force` 才丢弃）。
- 正常转换成功只打印一行结论；被跳过/冲突/失败的仓库才列出原因与本地内容，`-v` 可看逐仓库完整表格。
- 目标已存在且是 bare mirror → **先更新该 mirror，再删除源 clone**（最终只保留目标 mirror）；
  目标 mirror 的 origin 必须与源指向同一个仓库，否则按冲突拒绝；目标是其它目录/文件 → 冲突，不覆盖。
- linked worktree 永远拒绝（先 `git worktree remove`）；源与 `mirror.root` 必须在同一文件系统
  （直接 `rename` 源 `.git`，跨盘不会偷偷复制或重新下载）。转换成功后删除源工作目录；
  源 clone 若登记在 `repo.root` 的索引里，会顺手移除旧条目（索引写失败只警告）。
- 浅克隆源会在转换时 `fetch --unshallow` 补全历史；partial clone（`--filter`）缺对象，会直接
  拒绝并提示先补全或重新 clone。
- `--dry-run` 只做本地只读检查：**不联网**、不移动/删除、不写索引；真正执行前会要求确认，
  非交互环境需要 `--yes`；任何环境加 `--yes`/`-y` 可直接跳过确认。有跳过/冲突/失败时退出码为 3。

### 代理（`bs proxy` 与 shell 函数）

两层语义，别混：

- **默认 profile**：`bs proxy use <name>` 持久化到配置；它只决定“以后 startproxy 用哪个”，不修改当前 shell。
- **当前 shell**：只有 shell 函数 `startproxy` / `stopproxy` 会改当前终端的 `HTTP(S)_PROXY`。
  `bs` 自己发起的网络操作（repo get、下载、安装等）只继承当前进程环境变量，不再偷偷读默认 profile。

| 命令 | 说明 |
| --- | --- |
| `bs proxy list` | 列出所有 profile（`*` 标记默认 profile） |
| `bs proxy status` | 默认 profile / 环境变量来源、地址（凭据脱敏）；`-v` 才附上 shell 里已有的代理变量 |
| `bs proxy use <name>` | 设置默认 profile（持久化）；不直接修改当前 shell |
| `bs proxy env [--profile P] [--off] [--shell S]` | 底层渲染：输出设置/清除代理变量的 shell 语句供 `eval`；默认取 `proxy.default_profile` |
| `bs proxy exec [--profile P] -- <cmd>` | 在带代理的子进程里执行命令（不依赖 rc；省略 `--profile` 用默认 profile，都没有则继承环境变量） |
| `bs proxy test [url]` | 分别测试直连与走代理的连通性（"直连"不读环境里的代理变量，两行都会标出实际打到哪儿） |
| `bs proxy add <name> --http ...` | 新增 profile（默认写入配置；`--dry-run` 只打印片段） |
| `startproxy [profile]` | 当前 shell 应用默认 profile；带参数只在本 shell 临时使用指定 profile（不改默认） |
| `stopproxy` | 清除当前 shell 的代理变量（不改默认 profile） |

> 子进程无法修改父 shell 的环境变量，所以“当前 shell 生效”只由 shell 函数完成：
> `bs shell install` 把 `startproxy` / `stopproxy` 写进 rc。新开的 shell 默认不注入代理，
> 除非显式执行 `startproxy`（或打开 `shell.auto_proxy`）。不想动 rc 就用
> `bs proxy exec -- <cmd>`、`bs shell [--profile P]`，或手动 `eval "$(bs proxy env)"`。

代理 profile 定义在配置文件里；`proxy.default_profile` 只表示“默认选哪个档案”。
`bs` 自己是否走代理取决于当前 shell 有没有代理环境变量：

```yaml
proxy:
  default_profile: local          # 可选：bs proxy use <名字> 会改它
  profiles:
    local:
      http_proxy: http://127.0.0.1:7890
      https_proxy: http://127.0.0.1:7890
      no_proxy: 127.0.0.1,localhost,10.0.0.0/8,.example.com
    corp:                           # 公司/内网代理：按自己的地址改
      http_proxy: http://proxy.example.com:8123
      https_proxy: http://proxy.example.com:8123
      no_proxy: 127.0.0.1,localhost,.example.com,.example.cn
```

日常切换：

```sh
bs proxy use local   # 改默认档案（持久）
startproxy           # 把默认档案应用到当前终端
startproxy corp      # 只在本终端临时用 corp（默认不变）
stopproxy            # 清掉本终端的代理变量
```

#### Windows

`bs shell install` 一次即可把 `startproxy` / `stopproxy` 装进 PowerShell profile；
之后直接用这两个函数。受管块写到哪个 profile 按宿主 shell 判定——Windows PowerShell 5.x 用
`<文档>\WindowsPowerShell\...`，pwsh 7+ 用 `<文档>\PowerShell\...`；
"文档"被 OneDrive/用户重定向到别的盘（如 `D:\我的文档`）时也认得出。

cmd.exe 没有 rc 文件，装不了函数。让**当前窗口**应用默认 profile 用：

```
for /f "delims=" %i in ('bs proxy env --shell cmd') do @%i
```

写进 `.cmd` 文件时把 `%i` 改成 `%%i`；清除则把命令换成 `bs proxy env --off --shell cmd`。
只给一条命令加代理仍可用 `bs proxy exec -- <命令>`（不需要任何 shell 集成）。

### shell（`bs shell`）

| 命令 | 说明 |
| --- | --- |
| `bs shell install [--shell S] [--rc FILE]` | 幂等写入受管块（写前备份，`--dry-run` 可预览） |
| `bs shell uninstall` | 精确移除受管块，块外内容字节级不变 |
| `bs shell status` | 受管块是否安装、是否与当前版本一致 |
| `bs shell init [shell]` | 输出受管块内容（供 rc 里 `eval`） |
| `bs shell snippet list\|path\|new` | 查看/新增 shell 片段（用户片段可覆盖内置） |
| `bs shell [--profile P]` | 打开已装配环境的子 shell，完全不碰 rc |

受管块长这样，升级 `bs` 即自动获得新片段：

```sh
# >>> bootstrap (managed by 'bs shell install') >>>
eval "$(bs shell init bash)"
# <<< bootstrap <<<
```

> 补全也在这一块里，**不会**多出第二个受管块：`bs completion install` 打开配置里的
> `shell.completion` 开关后，`bs shell init` 现算的内容末尾就会多一段"加载 bs 补全"。
> 所以升级 `bs`、改了补全脚本都无需重跑安装命令；`bs shell uninstall` 也能一次清干净。

### 补全（`bs completion`）

| 命令 | 说明 |
| --- | --- |
| `bs completion install [shell]` | 打开 `shell.completion` + 幂等写入 rc 受管块（写前都备份，`--dry-run` 只预览）；rc 位置自动探测，可用 `--shell`/`--rc` 覆盖 |
| `bs completion bash\|zsh\|fish\|powershell` | 只打印 cobra 生成的补全脚本，自己接管：`bs completion zsh > "${fpath[1]}/_bs"` |

### 环境（`bs env`）

| 命令 | 说明 |
| --- | --- |
| `bs env show` | 将加入 PATH 的目录及来源、当前代理状态 |
| `bs env path` | 输出 PATH 装配语句（供 `eval`，幂等） |
| `bs env export` | 输出 PATH + 代理的完整语句 |

### 工具（`bs tool`）

工具清单是**声明式 YAML**：每个条目说清"怎么判断装没装"（`verify`）和"按优先级排列的安装方式"（`install`）。
`bs` 严格按清单里的书写顺序选第一个可用方式，不在代码里硬编码偏好。

| 命令 | 说明 |
| --- | --- |
| `bs tool list` | 列出工具及状态（`installed`/`outdated`/`missing`/`unknown`；`--outdated` 只看落后的） |
| `bs tool search <关键词>` | 按名字/描述/标签搜索 |
| `bs tool info <工具>` | 单个工具的详情、方式链（哪个可用、哪个会选中）与依赖 |
| `bs tool plan [...]` | 只打印将要执行的步骤，不安装也不升级（离线预览，不解析"最新版本"）。注意探测会跑工具自己的版本命令（如 `go version`），那种命令可能有自己的副作用 |
| `bs tool install [...]` | 安装（幂等：已装的跳过；依赖按拓扑序自动补齐） |
| `bs tool install -i [...]` | 先探测再用交互界面勾选要处理的工具（`-i` 对 `upgrade`/`uninstall` 同样有效） |
| `bs tool upgrade [...]` | 更新（交给各自的包管理器/版本管理器） |
| `bs tool upgrade --all` | 把清单里所有已安装的工具过一遍升级（系统包管理器按设计不动，列为"跳过"；没有可做的也不算失败） |
| `bs tool uninstall [...]` | 卸载（包管理器走自己的卸载命令，`via: release` 删掉 bs 装出去的文件与软链；整包解压型会明确报「不支持」并给出要手工删的目录） |
| `bs tool manifest path\|validate\|show\|diff` | 清单来自哪里、是否写错、合并后长什么样 |

选择方式（`plan`/`install`/`upgrade`/`uninstall` 通用）：`--profile`、`--stack`、`--kind`、`--tag`、`--missing`，
以及位置参数指定的工具 id 或 `前缀/*`。`--profile` 可以重复（也可写成 `--profile base,golang`）：
多个套装取**并集**，同一个工具只进一次候选/计划；`--stack`/`--kind`/`--tag`/`--missing` 是在这个集合上继续筛选。
交互式「按套装」同样支持多选。`--via <方式>` 强制某一种方式（**只约束显式点名的工具**，依赖仍按自己的清单解析）。

只勾一个工具时，bs 会把它缺的那个命令对应的工具一并装上：`bs tool install gopls` 会自动带出
`golang`，机器上连 Go 都没有时再带出 `g`（只在同一个 stack 内这样推断；跨 stack 的需求由清单的
`depends_on` 显式声明）。

```sh
bs tool list --missing                 # 这台机器上还缺什么
bs tool install --profile golang        # 装整套：g → golang → gopls/dlv/staticcheck
bs tool install --profile base --profile golang   # 两个套装取并集；重复命中的工具只装一次
bs tool install -i                      # 先问"想怎么选"：按套装（可整套装安装）/按技术栈/全部/只补缺失
bs tool install -i --stack base         # 已经用参数圈定范围时直接进勾选器（先问默认勾哪些：缺失的 / 一个都不勾）
bs tool uninstall -i                    # 反过来，从已装的中勾着卸载
bs tool install uv --via brew           # 只对 uv 强制用 brew
bs tool plan --tag monitor --json       # 计划也能机读（没有可做的事也会给一份计划文档）
```

常用 profile：`base`（日常 CLI）、`golang`、`nodejs`、`python`、`rust`、`rust-dev`、`java`、`cpp`、
`containers`、`infra`、`agent`、`full`、`managers`（只装全部版本管理器）。
另有四个**按需套装**（都不在 `base`/`full` 里，想用才装）：`search`（bat / fd / ag）、
`diff`（delta / difftastic）、`monitor`（bottom / macmon / witr）、`extras`（hyperfine / ctop /
goaccess / netdata / osquery / duckdb / clickhouse / herdr / codebase-memory-mcp）。
用 `bs tool manifest show` 查看当前平台实际有哪些。

Windows 的 `base` 日常套装已经可用：`git`/`jq`/`ripgrep`/`fzf`/`zoxide`/`btop`/`duf`/`direnv`/
`shellcheck`/`git-delta`/`neovim`/`lazygit`/`httpie` 走 winget，`tree` 直接用系统自带；
`tmux`/`htop`/`ncdu` 没有原生 Windows 版，在 Windows 上会明确标为"不适用"，不会带着空方式链出现。
这些 winget 安装方式需要有 winget（Windows 10/11 自带的 App Installer 通常已提供）。
winget 安装通常只更新注册表里的 PATH：`bs` 会在自己的进程内刷新它，保证安装后复核和同一次
运行里的后续步骤能找到新命令；但已经打开的终端需要重开（或手动刷新 PATH）才能直接敲新命令。

清单来源（后者覆盖前者，同名 id 按字段合并）：

```
二进制内置 tools/{common,<os>}.yaml + profiles.yaml   # 随 bs 发布，换机器不用同步文件
<config>/tools/*.yaml                                 # 你的覆盖层，支持 `+install` / `+tags` 追加
```

跨平台校验清单（在 Linux 上检查 macOS/Windows 的清单）：

```sh
bs tool manifest validate --os darwin
```

字段速查见 [docs/tool-schema.md](docs/tool-schema.md)。

### 配置与体检

| 命令 | 说明 |
| --- | --- |
| `bs config path` | 各配置/状态目录的实际路径 |
| `bs config show` | 合并后的生效配置 |
| `bs config validate` | 校验配置（一次性列出全部问题） |
| `bs config init [--force]` | 生成默认配置（已存在不覆盖） |
| `bs config get <键>` | 打印某个键的**生效值**（`-v` 还会说明它来自哪个文件；列表/映射输出 YAML） |
| `bs config set <键> <值>` | 改用户级配置里的一个键：只改那一行（注释与顺序保留）、写前备份、写后校验，不合法自动还原；键名写错会直接拒绝（退出码 2，`bs config keys` 看全部可用键），`--unset` 删除 |
| `bs config keys` | 列出可用的键路径（`get`/`set` 的拼写参考） |
| `bs config edit` | 用 `$EDITOR` 打开用户级配置，退出后立刻校验（需要终端） |
| `bs doctor` | 只读体检：平台、配置、目录权限、git/curl、包管理器、代理、PATH、仓库根、工具清单、受管块 |
| `bs doctor --fix` | 顺手修掉能安全自动修的问题：生成配置、建仓库根、装 shell 受管块（写前备份；先给计划再问一句） |
| `bs version` | 版本信息（`--json` 可脚本消费） |
| `bs completion install [shell]` | 自动装补全（打开 `shell.completion` + 写 rc 受管块，详见上文"补全"一节） |
| `bs completion bash\|zsh\|fish\|powershell` | 只输出补全脚本（`bs completion zsh > "${fpath[1]}/_bs"`） |

全局参数里有两个和"等多久"有关：`--timeout 30s` 给整条命令设总时限（到点连子进程一起停掉），
配置文件 `timeouts.command`/`download` 则用来放宽单个命令与下载的默认时限（10m / 15m）。

## 退出码

| 码 | 含义 |
| --- | --- |
| 0 | 成功 |
| 1 | 一般失败 |
| 2 | 用法错误（未知命令/参数非法） |
| 3 | 部分成功（批量操作中有失败项） |
| 4 | 前置条件不满足（配置缺失/非法、体检失败） |
| 5 | 需要交互但当前非交互 |

交互约定：安装/升级/卸载这类会改动系统或用户目录的操作，执行前会要求确认。

- 终端里：打印计划后问一句，按钮上写着"继续 / 取消"，**回车＝取消**（默认拒绝）；
- 在真终端上，多选/单选/确认用交互式界面（方向键、空格勾选、`y`/`n`、回车提交），
  想用朴素问答就加 `--plain-ui`；`--interactive` 可强制开启提问，`--non-interactive` 强制关闭；
- 工具勾选列表里 **`ctrl+a` 全选/全不选切换、`ctrl+x` 一键全不选**（纯文本界面用 `a` / `n`）；
  不想默认全装就选"一个都不勾"，再空格挑必要的几个：`bs init` 的"手工挑选"与
  `bs tool install -i` 进列表前会先问一句"先勾上哪些"（缺失的默认勾 / 一个都不勾）；
- `bs tool install -i` **不带范围参数**时会先问一句"想怎么选工具？"：按套装（套装可多选，
  可以整套装直接装，也可以只在并集里挑几个）/ 按技术栈勾选 / 全部工具里勾选 / 只补缺失的。
  已经写了 `--profile`/`--stack`/`--kind`/`--tag`/`--missing` 就直接进勾选器，不再多问一层
  （`upgrade`/`uninstall` 的默认勾选规则不同，也保持原来的扁平勾选）；
- 取消（Ctrl-C，或回答 no）不是失败：退出码 0 + "未做任何修改"；
- 非交互（管道、CI、`--json`、`--non-interactive`）**绝不阻塞等待输入**：
  没有 `--yes` 就直接以退出码 5 结束，并提示加 `--yes`；
- `--dry-run` 在打印计划后就结束，连确认都不会问。

## 配置文件

默认位置（可用 `BS_CONFIG_HOME` 重定向，便于测试与多环境隔离）：

| 平台 | 路径 |
| --- | --- |
| Linux | `$XDG_CONFIG_HOME/bootstrap`（默认 `~/.config/bootstrap`） |
| macOS | `~/.config/bootstrap` |
| Windows | `%AppData%\bootstrap` |

优先级（后者覆盖前者）：

```
内置默认值 < 系统级 < 用户级 < 项目级(.bootstrap.yaml) < BS_* 环境变量 < 命令行 flag
```

下载缓存放在 `BS_CACHE_HOME`（默认 `~/.cache/bootstrap/downloads`）：断线可以接着下，
同一个归档校验和一致时直接复用；删掉它只会让下次重新下载，不影响任何状态。

常用环境变量：`BS_CONFIG_HOME`、`BS_STATE_HOME`、`BS_CACHE_HOME`、`BS_REPO_ROOT`、
`BS_PROXY_PROFILE`、`BS_LOG_LEVEL`、`BS_TIMEOUT`（整条命令的总时限）、`NO_COLOR`。完整字段见
[docs/configuration.md](docs/configuration.md)。

## 开发

```sh
make build        # 构建 bin/bs
make test         # 单元测试
make race         # 单元测试（-race）
make smoke        # 无副作用端到端冒烟测试（沙箱目录，不碰真实 HOME，不发网络请求）
make check        # gofmt + vet + test + race（提交前必跑）
make lint         # golangci-lint（需先 make tools-lint；刻意不进 check，慢，但进 CI）
make vuln         # 依赖已知漏洞扫描（需联网；改动依赖或发版前跑，也进 CI）
make coverage-check # 覆盖率门禁（阈值 COVER_MIN；掉下来要么补测试要么说明例外）
make tools        # 装齐 lint/vuln/release 的二进制（版本固定在 Makefile 里）
make tools-lint   # 只装其中一组：tools-lint / tools-vuln / tools-release
make pty          # 在真 PTY 里验证交互式界面（勾选/取消/默认拒绝）
make e2e          # 真实下载安装验证（**需要网络**，产物只落在 .cache/e2e）
make docker-matrix # 在 ubuntu/debian 裸镜像里跑"新机器"流程（需 Docker；容器内 --network none）
make cross        # 交叉编译 6 个平台
```

架构与协作约定见 [AGENTS.md](AGENTS.md)，设计文档见 [docs/design.md](docs/design.md)。

## 许可证

[MIT](LICENSE)。
