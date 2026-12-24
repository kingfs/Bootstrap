# 配置参考

`bs` 的配置是单个 YAML 文件。本文档列出**全部**字段、默认值与语义。
字段定义见 `internal/config/types.go`，默认值见 `Defaults()`，校验规则见 `internal/config/validate.go`，
装载与合并见 `internal/config/load.go`。

## 1. 文件位置与优先级

查找顺序（后面的覆盖前面的）：

| 层 | Linux | macOS | Windows |
| --- | --- | --- | --- |
| 1. 内置默认值 | 编译进二进制（`config.Defaults()`） | 同左 | 同左 |
| 2. 系统级 | `/etc/bootstrap/config.yaml` | `/Library/Application Support/Bootstrap/config.yaml` | `%ProgramData%\Bootstrap\config.yaml` |
| 3. 用户级 | `$XDG_CONFIG_HOME/bootstrap/config.yaml`（默认 `~/.config/bootstrap/config.yaml`） | 同左（ADR-0001：与 Linux 统一） | `%AppData%\bootstrap\config.yaml` |
| 4. 项目级 | `$PWD/.bootstrap.yaml`（存在才生效） | 同左 | 同左 |
| 5. 环境变量 | 见下表（**固定映射表**，不是全量 `BS_*`） | 同左 | 同左 |
| 6. 命令行 flag | `--repo-root`、`--log-level`、`--no-color` 等在装载后覆盖 | 同左 | 同左 |

- 第 2–4 层用 viper 的 `MergeInConfig` 逐层合并，**不存在的文件直接跳过**（没有系统级配置也不会报错）。
- 目录可用 `BS_CONFIG_HOME` / `BS_STATE_HOME` / `BS_CACHE_HOME` 整体重定向
  （用于测试与多环境隔离；`bs config path` 会打印实际路径与来源）。
- `--config <文件>` 跳过上面第 2–4 层，只读指定文件（文件不存在直接报错）。
- `bs config show` 看合并结果；`bs config validate` 校验；`bs config init` 生成模板（已存在不覆盖）。

### 环境变量

下表是**映射到配置字段**的变量（`internal/config/load.go` 的 `envBindings`）；
之所以不用 viper 的 `AutomaticEnv`，是因为它在 `Unmarshal` 路径上行为不可靠，
显式绑定让"支持哪些变量"一眼可查、可测试。

| 变量 | 对应字段 | 备注 |
| --- | --- | --- |
| `BS_CONFIG_HOME` / `BS_STATE_HOME` / `BS_CACHE_HOME` | 目录重定向（不写入配置） | |
| `BS_LOG_LEVEL` | `log.level` | |
| `BS_LOG_COLOR` | `log.color` | |
| `NO_COLOR` | `log.color: never` | **只要变量被设置**（哪怕是空值）就生效，且优先于配置文件 |
| `BS_REPO_ROOT` | `repo.root` | |
| `BS_MIRROR_ROOT` | `mirror.root` | |
| `BS_REPO_DEFAULT_HOST` | `repo.default_host` | |
| `BS_REPO_CLONE_PROTOCOL` | `repo.clone.protocol` | |
| `BS_REPO_PULL_STRATEGY` | `repo.pull.strategy` | |
| `BS_PROXY_PROFILE` / `BS_PROXY_DEFAULT_PROFILE` | `proxy.default_profile` | 两个名字等价 |
| `BS_TOOL_PROFILE` | `tool.default_profile` | |
| `BS_MANIFEST_BUILTIN` | `tool.manifest.builtin` | |
| `BS_SHELL_SNIPPETS_DIR` | `shell.snippets_dir` | |

此外还有几个**不落配置**的变量（都是"这一次运行"的临时覆盖，刻意不给配置文件对应项）：

| 变量 | 作用 | 备注 |
| --- | --- | --- |
| `BS_TIMEOUT` / `BS_TIMEOUT_COMMAND` / `BS_TIMEOUT_DOWNLOAD` | 覆盖超时 | 见 §6 |
| `BS_REPO` | 覆盖自更新/发布用的仓库（`owner/repo`） | 默认 `kingfs/Bootstrap`；fork 自测用 |
| `BS_GITHUB_API` | 覆盖 GitHub API 前缀 | 默认 `https://api.github.com`；镜像/加速站 |
| `BS_GITHUB_ASSET_BASE` | 覆盖产物与校验和的下载前缀 | 默认 `https://github.com`；镜像/加速站 |
| `GITHUB_TOKEN` / `GH_TOKEN` | GitHub API 令牌（可选） | 只影响 API 配额：匿名 60 次/小时/IP，带令牌 5000 次/小时；只发给 GitHub 官方 API，配了 `BS_GITHUB_API` 时不发；优先级低于显式 CLI 参数、高于 `~/.github-token` |

`BS_GITHUB_*` 作用于**所有**从 GitHub Release 下载的路径（按清单装 release 工具、`bs self-update`）。
注意它们同时决定产物与 `checksums.txt` 的来源，因此镜像必须完全可信（见 design §16）。

`GITHUB_TOKEN` 用在"上游不发校验和文件、引擎退回查 Release asset digest"（见 tool-schema §7）
以及 `bs mirror get <GitHub owner>` 列仓库时：共享出口 IP（公司 NAT、云主机）上匿名配额很容易
用光，带上令牌就不会再撞 403；列私有仓库也必须带令牌。`BS_GITHUB_API` 镜像前缀同样作用于
owner 的仓库列表请求。

GitHub API 令牌的完整来源与优先级：

1. `--github-token <令牌>`（命令行直接给；会出现在 shell 历史/进程参数里，长期使用建议用文件或环境变量）
2. `--github-token-file <路径>`（支持 `~` 展开；文件必须存在、非空且只含单个令牌）
3. `GITHUB_TOKEN`
4. `GH_TOKEN`
5. `~/.github-token`（默认路径；不存在时静默忽略，存在但不可读/内容非法时告警后忽略，不影响不联网命令）

`--github-token` 与 `--github-token-file` 不能同时使用。令牌只发给 GitHub 官方 API，
`BS_GITHUB_API` 指向镜像时不发（见 design §16）。

## 2. 顶层字段

```yaml
version: 1        # 配置格式版本，目前只能为 1（0 会被补成 1）
log: {...}
repo: {...}
mirror: {...}
proxy: {...}
tool: {...}
shell: {...}
ui: {...}
timeouts: {...}
```

`bs config validate` 的校验面：`version`、`log.level`、`log.color`、`repo.layout`（必须含
`{{.Repo}}` 且能渲染）、`mirror.layout`（同样必须含 `{{.Repo}}` 且能渲染）、`mirror.lfs`
（`auto|always|never`）、`repo.clone.protocol`、`repo.pull.strategy`、`repo.clone.depth >= 0`、
`repo.sync.jobs >= 1`、`repo.scan.depth >= 1`、`repo.scan.subgroup_depth >= repo.scan.depth`、
`repo.scan.subgroup_hosts` 无空项、`repo.hosts` 无空项、`proxy.default_profile` 必须存在于 `proxy.profiles`、
每个 profile 至少一个非空代理地址且 URL 合法（`http`/`https`/`socks5(h)`/`socks4`）、
`tool.allow_system_for` 与 `tool.managers` 的键值非空、`ui.progress`、
`timeouts.*` 必须是带单位的正数时长（`30s`/`10m`/`1h`；写 `300` 会报错，因为不同环节的裸数字含义不同）。
校验失败会**一次报出全部问题**（`errors.Join`），不会改一个跑一次。

### `log`

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `level` | `debug\|info\|warn\|error` | `info` | 日志级别；`-v` 临时提升为 debug、`-vv` 为 trace |
| `color` | `auto\|always\|never` | `auto` | 彩色输出；`NO_COLOR` 存在时强制 `never` |

### `repo`

仓库统一放在 `<root>/<layout>`。`root` 在配置里默认是**空**，真正的默认值在运行时解析
（`bs repo root` 会告诉你用了哪个，以及来源）：

- Linux/macOS：`~/src`（若该目录已存在，来源标注为 auto-detected）；
- Windows：`D:\src`（存在时优先）→ 否则 `%USERPROFILE%\src`。

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `root` | 路径 | 空 → 运行时 `~/src` | 支持 `~` 与环境变量（装载时展开） |
| `layout` | 模板 | `{{.Host}}/{{.Owner}}/{{.Repo}}` | 可用字段：`.Host` `.Owner` `.Repo` `.Ref` `.SubPath`；必须含 `{{.Repo}}`，且不允许 `..` 越界 |
| `default_host` | 字符串 | `github.com` | 输入 `owner/repo` 时补全的 host |
| `hosts` | 字符串数组 | github/gitlab/gitee/codeberg/bitbucket | 已知 host 列表（用于识别输入形式） |
| `trust_new_ssh_host_key` | 布尔 | `true` | 首次连接某台 SSH 主机时，按 SSH 约定把它的主机公钥（`ssh-keyscan`）**追加**进 `~/.ssh/known_hosts`，免得 ssh 的交互式确认把 `bs repo get`/`repo sync` 卡住；用户没有自定义 ssh 命令时还会给 git 加 `StrictHostKeyChecking=accept-new` 兜底。关掉就完全回到"由 ssh 自己提示"（ADR-0019） |
| `clone.protocol` | `https\|ssh` | `https` | 克隆协议；输入本身是 `git@host:...` 时保留 ssh |
| `clone.depth` | 整数 | `0` | `0` 表示完整克隆 |
| `clone.extra_args` | 字符串数组 | `[]` | 追加到 `git clone` 的参数 |
| `pull.strategy` | `ff-only\|rebase\|merge` | `ff-only` | 对应 `git pull --ff-only/--rebase/--merge` |
| `pull.autostash` | 布尔 | `false` | pull 前自动 `stash` 并在结束后 `pop` |
| `pull.prune` | 布尔 | `true` | fetch 时加 `--prune` |
| `sync.jobs` | 整数 | `4` | `bs repo sync` 的并发度 |
| `scan.depth` | 整数 | `2` | 普通站点下 `*` 的个数：`2` = `<host>/*/*/.git`。布局里没有 host 时改成 `1` |
| `scan.subgroup_hosts` | 字符串数组 | `[gitlab.com]` | 支持多级子组的站点；会从 `depth` 逐层探到 `subgroup_depth`。内网自建服务（如 `git.in.chaitin.net`）必须自己列进来，否则它的三四级子组仓库扫不到 |
| `scan.subgroup_depth` | 整数 | `4` | 上述站点的最大 `*` 个数（须 ≥ `scan.depth`）：`4` = `<host>/*/*/*/*/.git` |

> 脏工作区（有未提交改动）默认**跳过** pull，只提示；需要自动处理就开 `pull.autostash`，
> 或临时用 `bs repo get --autostash` / `bs repo sync --autostash`。

> `repo.scan.*` 决定 `bs repo scan` / `bs repo sync` / `bs doctor` 怎么找仓库，是同一个实现：
> 只有 `.git` **目录**才算主检出，worktree 与 submodule 都不进索引；遇到检出不再往里扫，
> 所以仓库内部的 `vendor/`、子模块、工具缓存 checkout 都不会出现。
> 例如把内网 GitLab 加进来：
>
> ```yaml
> repo:
>   scan:
>     subgroup_hosts: ["gitlab.com", "git.in.chaitin.net"]
> ```

### `mirror`

bare mirror（`bs mirror`）的配置。`mirror.root` 默认 `/data/repos`；新建的 mirror 目录形如
`<mirror.root>/<host>/<owner>/<repo>.git`，没有工作区，只用于同步上游做备份/缓存。

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `root` | 路径 | `/data/repos` | mirror 根目录；支持 `~` 展开、`BS_MIRROR_ROOT` 环境变量、`--mirror-root` 全局覆盖，`bs init` 向导里可改（可留空沿用当前值；已安装环境直接改配置即可） |
| `layout` | 模板 | `{{.Host}}/{{.Owner}}/{{.Repo}}.git` | 与 `repo.layout` 同样的字段（`.Host` `.Owner` `.Repo` `.Ref` `.SubPath`）；必须含 `{{.Repo}}`，不允许 `..` 越界；目录名惯例以 `.git` 结尾 |
| `lfs` | `auto\|always\|never` | `auto` | `auto`：有 `git-lfs` 就 `git lfs fetch --all origin`，仓库有 LFS 却没装 `git-lfs` 则失败；`always`：没装 `git-lfs` 直接失败；`never`：只镜像 Git 对象 |

`bs mirror get`/`sync` 复用 `repo.default_host`、`repo.clone.protocol`、`repo.hosts`（`mirror sync`
的联网白名单）与 `repo.trust_new_ssh_host_key`；`mirror.root` 建议不要放在 `repo.root` 里面，
避免两类扫描互相干扰。`mirror.layout` 决定 `mirror get`/`convert` 的落盘位置，`mirror sync/list`
按站点层数（`repo.scan.*`）发现 bare mirror，不依赖模板逐段逆推。
`mirror.root` 的默认 `/data/repos` 是面向 Linux 维护者机器的约定；Windows 或没有 `/data` 的机器在
`bs init` 里改掉，或执行 `bs config set mirror.root D:/repos`。

### `proxy`

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `default_profile` | 字符串 | 空（不设置默认） | 默认选中的 profile；`bs proxy use <名字>` 修改它，`startproxy` 不带参数时用它；`bs` 自己发起的网络操作不读它（只继承当前 shell 环境变量）；必须存在于 `profiles` |
| `profiles.<名字>.http_proxy` | URL | — | 支持 `http`/`https`/`socks5(h)`/`socks4` |
| `profiles.<名字>.https_proxy` | URL | — | 通常与 `http_proxy` 相同 |
| `profiles.<名字>.all_proxy` | URL | — | 可选 |
| `profiles.<名字>.no_proxy` | 字符串 | — | 逗号分隔；直连的域名/IP 段 |

profile 至少要有一个非空代理地址，否则配置校验失败。

代理只有两层：**默认 profile** 存在配置的 `proxy.default_profile`（`bs proxy use` 修改），
**当前 shell 的环境变量**由 `startproxy` / `stopproxy` 显式设置或清除。它们不共用 state，
`bs` 自己的网络操作也只继承当前进程环境变量，因此 `stopproxy` 之后 bs 也不会继续走代理。
子进程改不了父 shell 的环境变量，所以壳层函数由 `tools/snippets/*/10-proxy.*` 提供（ADR-0007）。

### `tool`

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `manifest.builtin` | 布尔 | `true` | 是否加载内置清单（随二进制发布，`go:embed`） |
| `manifest.user_dirs` | 路径数组 | 空 → 运行时等价 `[<config>/tools]` | 用户清单目录，按文件名排序，后覆盖前（另见 `BS_MANIFEST_BUILTIN`） |
| `default_profile` | 字符串 | `base` | 不给工具名、也不给选择条件时 `bs tool install` 用的套装 |
| `default_via` | 字符串数组 | `[]`（空） | 只取**第一个**元素作为强制安装方式；留空即"按清单书写顺序" |
| `allow_system_for` | `kind` 数组 | `[devdep, service, cli]` | 允许动用系统包管理器的工具类型（`apt`/`dnf`/`pacman`/`winget`…） |
| `managers.<技术栈>` | 字符串 | `golang: g`、`nodejs: fnm`、`python: uv`、`rust: rustup`、`universal: mise` | 各栈的版本管理器；`via: manager` 缺 `params.manager` 时用它落地 |
| `versions.<名字>` | 字符串 | `golang: latest`、`nodejs: latest`、`python: "3.12"`、`rust: stable` | 清单模板 `{{versions.<名字>}}` 的取值；想可复现就写死具体版本 |
| `extra_path` | 路径数组 | `[~/.local/bin, ~/go/bin]` | 额外前置到 PATH 的目录（`bs env path`）；装载时展开 `~` |

**这里没有 `tool.fallback`**：失败后是否自动换用后面的安装方式由**运行时**决定（ADR-0013）——
`--fallback` / `--no-fallback` 显式指定优先，否则在交互式终端默认开、在非交互/CI/`--json`
默认关。详见 [design.md](./design.md) §7.2。

`extra_path` 之外，`bs env path` 还会收进清单里各工具声明的 `path_dirs`；
而探测（`LookPath`）在配置之外还会看 `~/bin`、`~/.g/bin` 与 `~/.g/go/bin`（g 的 Go 工具链）。

### `shell`

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `snippets_dir` | 路径 | `<config>/shell` | 用户片段目录，按 `posix/`、`fish/`、`pwsh/` 分；同名**整体覆盖**内置片段 |
| `rc_files.<shell>` | 路径 | 自动探测 | 指定某个 shell 的 rc 文件（如 `zsh: ~/.zshrc`），优先于自动探测 |
| `auto_path` | 布尔 | `true` | 关掉则 `bs shell init` 不渲染 `20-path.*` 片段（自己管 PATH 的场景） |
| `auto_proxy` | 布尔 | `false` | 打开则每个新 shell 启动时自动应用默认 proxy profile（没有默认则跳过） |
| `completion` | 布尔 | `false` | 打开则 `bs shell init` 在末尾追加"加载 bs 补全"片段；正规入口是 `bs completion install [shell]` |

`auto_path` / `auto_proxy` / `completion` 只影响 `bs shell init` 渲染的内容，**不写进 rc 文件**——受管块
永远只有 `eval "$(bs shell init <shell>)"` 一行，所以改完配置立刻生效（重开 shell 或重新 `eval` 一次）。
`auto_proxy` 默认关是刻意的：它会让每个新 shell 都按默认 profile 导出代理变量，而不是只在显式运行 `startproxy` 时生效。
`completion` 默认关同理：不在用户没要求时给每个新 shell 加一次 bs 调用。

`completion` 打开的片段按**具体 shell** 生成（bash 与 zsh 同属 posix 家族，补全脚本却不同）：
bash 会先判 `$BASH_VERSION`（dash/ksh 下不会误跑 bash 脚本）；zsh 在缺 `compdef` 时补一次
`compinit -C`；fish 走 `bs completion fish | source`；pwsh 走 `Invoke-Expression`。
`bs completion install` 会替你把这个开关写好并顺手装受管块，一般不必手改这一项。

rc 文件自动探测规则：`bash` → `~/.bashrc`（macOS 优先 `~/.bash_profile`）；
`zsh` → `$ZDOTDIR/.zshrc` 或 `~/.zshrc`；`fish` → `~/.config/fish/conf.d/bootstrap.fish`；
`pwsh`（PowerShell 7+）→ `~/.config/powershell/Microsoft.PowerShell_profile.ps1`，
Windows 上是 `<文档>\PowerShell\Microsoft.PowerShell_profile.ps1`；
`powershell`（Windows PowerShell 5.x）→ Windows 上是 `<文档>\WindowsPowerShell\Microsoft.PowerShell_profile.ps1`。
"文档"是 Windows 的已知文件夹，可能被用户/OneDrive 重定向到别的盘（例如 `D:\我的文档`）：
bs 只在 `home` 确实是当前登录用户的家目录时才读注册表里的真实位置，测试/沙箱一律退回
`<home>\Documents`。`cmd.exe` 没有 rc 文件，不支持受管块；cmd 里的代理见
[README 的代理一节](../README.md#代理bs-proxy)。

Windows 上"当前 shell 是 cmd 还是 PowerShell"由**父进程名**判定（`cmd.exe` /
`powershell.exe` / `pwsh.exe` / Git Bash 的 `bash.exe`），而不是看 `PSModulePath`
之类的环境变量——`PSModulePath` 是机器级变量，cmd 里同样非空。父进程名拿不到时才退回
`BS_SHELL`（片段会设置它），最后才按"有没有 PowerShell 痕迹"兜底。

**pwsh 片段（含你自己放在 `<config>/shell/pwsh/` 里的）请只用 ASCII。**
Windows PowerShell 5.1 用 OEM 代码页（中文 Windows 是 936）解码原生命令输出，
而 `bs shell init pwsh` 的内容正是经 `| Out-String | Invoke-Expression` 回到 PowerShell 的：
UTF-8 中文注释的字节错位会**吞掉行尾换行**、把下一行代码并进注释，于是整份 profile 报
`Unexpected token '}'`、开窗即报错。仓库内置的 pwsh 片段因此把注释写成英文；
需要中文说明的写在这里或 design.md 里。PowerShell 7+ 没有这个问题，但同一份内容两边共用，
所以统一按 ASCII 来。

### `ui`

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `confirm` | 布尔 | `true` | 置 `false` 时，**交互会话里**不再问"继续？"（非交互环境仍需 `--yes`，否则退出码 5） |
| `progress` | `auto\|plain\|off` | `auto` | 安装过程中的逐步骤进度：`auto` 只在交互终端打；`plain` 总是打；`off` 从不打 |

### `timeouts`

| 字段 | 类型 | 默认 | 说明 |
| --- | --- | --- | --- |
| `global` | 时长 | 空（不限） | **整条命令**的总时限：到点后连子进程一起停掉（可用 `--timeout` 临时覆盖） |
| `command` | 时长 | 空（10m） | 单个外部命令（git / go / apt / cargo…）的时限 |
| `probe` | 时长 | 空（5s） | 单次版本探测的时限 |
| `lookup` | 时长 | 空（60s） | 查"最新 tag / 校验和文件"这类元数据请求的时限 |
| `download` | 时长 | 空（15m） | 单个归档下载的时限 |

```yaml
timeouts:
  command: 30m      # 在慢机器上编译/装依赖超过 10 分钟时调大
  download: 30m     # 限速代理下下载大归档
  # global: 1h      # 整条命令的上限；不建议常设，容易把"慢"误判成"坏"
```

留空＝用该环节的内置默认值。配置里的 `global` 会被命令行 `--timeout` 覆盖，
其余四项也可以用环境变量临时改：`BS_TIMEOUT`（总时限）、`BS_TIMEOUT_COMMAND`、
`BS_TIMEOUT_PROBE`、`BS_TIMEOUT_LOOKUP`、`BS_TIMEOUT_DOWNLOAD`。

> 超时不是"某一步失败"：bs 会明说"超过总时限（…）已中止"，并且**不会回滚**已经完成的步骤
>（重跑即可，安装类操作是幂等的）。因此 `--timeout` 适合放在脚本/CI 里兜底，而不是日常随手设。

## 3. 完整示例

```yaml
version: 1

log:
  level: info
  color: auto

repo:
  layout: "{{.Host}}/{{.Owner}}/{{.Repo}}"
  default_host: github.com
  clone:
    protocol: https
    depth: 0
  pull:
    strategy: ff-only
    autostash: false
    prune: true
  sync:
    jobs: 4
  scan:
    depth: 2
    subgroup_hosts: ["gitlab.com"]
    subgroup_depth: 4

mirror:
  root: /data/repos
  layout: "{{.Host}}/{{.Owner}}/{{.Repo}}.git"
  lfs: auto

proxy:
  default_profile: local
  profiles:
    local:
      http_proxy: http://127.0.0.1:7890
      https_proxy: http://127.0.0.1:7890
      no_proxy: 127.0.0.1,localhost,10.0.0.0/8,192.168.0.0/16,.example.com,.example.cn
    corp:
      http_proxy: http://proxy.example.com:8123
      https_proxy: http://proxy.example.com:8123
      no_proxy: 127.0.0.1,localhost,10.0.0.0/8,192.168.0.0/16,.example.com,.example.cn

tool:
  default_profile: base
  managers:
    golang: g
    nodejs: fnm
    python: uv
    rust: rustup
    universal: mise
  versions:
    golang: "1.24.1"     # 想可复现就写死；latest 需要联网解析
    nodejs: lts
    python: "3.12"
    rust: stable
  extra_path:
    - ~/.local/bin
    - ~/go/bin

shell:
  auto_path: true
  auto_proxy: false
  completion: false

ui:
  confirm: true
  progress: auto

timeouts:
  command: 30m
  download: 30m
```

## 4. 用命令行改配置

不必手改 YAML——`bs config` 有一组"只动该动的地方"的子命令（详见设计文档 §5.3）：

```sh
bs config keys                  # 列出全部可用键路径（get/set 的拼写参考）
bs config get repo.root -v      # 读**生效值**，并说明它来自哪个文件
bs config get repo.hosts        # 列表/映射按 YAML 输出
bs config set log.level debug   # 只改这一行：注释、键顺序、其它内容都保留
bs config set repo.hosts '["github.com", "gitlab.com"]'   # 列表写 YAML/JSON
bs config set ui.confirm --unset    # 删掉该键 → 回到"由默认值/上层配置决定"
bs config edit                  # 用 $EDITOR 打开（退出后立刻校验；需要终端）
```

几条定死的规矩：

- **只写用户级配置文件**（`<config>/config.yaml`）。系统级要 root、项目级属于某个仓库、
  环境变量是临时覆盖——在那些地方"帮忙"写值，只会制造下次找不到原因的状态。
- **类型由内置默认配置推断**：`ui.confirm` 只收 true/false、`repo.clone.depth` 只收整数，
  写错在落盘**之前**就报错。
- **写前备份、写后校验**：不合法会把原内容放回去（错误里写明"已还原"），
  绝不会出现"改完 `bs` 起不来"。备份路径会打印出来（`<文件>.bs-backup.<时间戳>`）。
- `--dry-run` 仍然零写入，连"顺手生成一份默认配置"都不做。

## 5. 常见问题

**改了配置但 `bs` 没生效？**
`bs config show` 看合并结果，`bs config path` 看实际读了哪些文件（项目级 `.bootstrap.yaml`
经常是"意外覆盖"的来源）；`bs config get <键> -v` 能直接指出某个值来自哪个文件。

**缓存目录里有什么？能删吗？**
`<cache>/downloads/` 是下载缓存：归档/安装脚本落在这里，断线时留着 `.<名字>.<指纹>.part`
供下次续传，校验和一致的已下载文件会被直接复用。**可以随时整个删掉**——最坏结果只是下次
重新下载；30 天没用过的条目也会在下次下载前自动清理。探测结果缓存在同目录的 `probe.json`，
带 10 分钟 TTL，删掉同样无害。

**配置写错了会不会导致 shell 起不来？**
不会。`bs shell init` / `bs env path` / `bs proxy env` 在配置解析失败时会退化为内置默认值，
并只在 stderr 打印一条警告——这几个命令每次开 shell 都会执行，必须保证不阻断登录。
其它命令则会直接报错并给出退出码 1（配置问题不静默）。

**`bs proxy use` 和 `startproxy` 有什么区别？**
`bs proxy use <profile>` 只改配置里的默认 profile（持久化，以后 `startproxy` 不带参数时用它），
不修改当前 shell；`startproxy [profile]` 只把代理变量应用到当前 shell（带 profile 时只对本次 shell 生效，
不改默认）；`stopproxy` 只清除当前 shell 的代理变量。`bs` 自己发起的网络操作继承当前 shell 环境变量，
没有隐藏的“默认代理开关”。

**`tool.versions` 与 `tool.managers` 是什么关系？**
`managers` 决定"谁来装"，`versions` 决定"装哪个版本"。清单里写
`params: {action: install, version: "{{versions.golang}}"}`，两者配合起来就能做到
"把 nodejs 从 fnm 换成 nvm、版本从 latest 换成 20.11.1"都只改配置、不动清单。

> 说明：`{{versions.*}}` 由引擎在选用方法前展开（"名字类"参数，见
> [tool-schema.md](./tool-schema.md) §6），因此 `bs tool plan`/`--dry-run` 里看到的是
> 真实版本号（例如 `g install 1.24.1`），而不是模板字面量。

### 仓库主机与子组

`repo.hosts` 限制 `repo sync` 的联网范围；所有远端均匹配（主机名忽略大小写）才执行同步，
任一未知主机则跳过整个仓库。空列表不允许任何远端主机。它不限制离线 `repo scan/list`，
也不限制显式 `repo get <url>`。例如私网主机 `git.yongzhen.wang` 可先扫描入库，
回到可访问的网络后再加入 hosts。GitLab 自建主机同样需要显式加入。

默认 layout 中 `.Owner` 可以是 `group/subgroup` 等多级 namespace，无需为 GitLab 更换模板。
