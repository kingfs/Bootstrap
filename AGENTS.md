# AGENTS.md —— 给 AI/协作者的工程约定

本文件是这份仓库的"施工图"。改代码前先读完本页与 [docs/design.md](docs/design.md) 的相关章节。

## 1. 这个项目是什么

`bs`（仓库名 Bootstrap）是维护者个人的开发环境重建工具：新机器上用它拉回仓库、
恢复代理与 shell 环境、按清单安装/更新工具链。
M1–M4 已完成（`bs init` 一把梭 + 自更新；以及 `--timeout`、`-i` 勾选、下载断点续传、
`bs doctor --fix`、`config get|set|edit`、`tool upgrade --all`、`make lint`/`make vuln`、
`make docker-matrix` 裸机矩阵、`make release-check` 发布彩排、GitHub 镜像前缀）。
现在处于 M5：按 stack 持续补清单；Windows 的 base 已补齐，其余 stack 与真机验证仍待补（见 §10）。

- 语言：Go（版本见 `go.mod`），命令框架 cobra + 配置 viper
- 支持平台：Linux / macOS / Windows；Linux 与 macOS 的 `amd64`、`arm64` 都必须可用
- 发布方式：只有 GitHub Release 二进制归档（`tar.gz` / Windows `zip`）+ `checksums.txt`，
  不做 deb/rpm/brew/scoop/winget（见设计文档 ADR-0008）

## 2. 分层与依赖方向

```
cmd/bs/main.go
   └── internal/cli        （只做参数解析、调用 app、渲染输出）
          └── internal/app （用例编排；不依赖 cobra，不直接打印）
                 └── internal/<domain>（config / state / proxy / shellsnip / gitrepo …）
                        └── pkg/*  （纯逻辑，可被任意层引用）
```

**硬性规则**

1. `internal/cli` 里不得出现业务逻辑、不得直接读写配置文件；需要新能力时先在 `internal/app` 加方法。
2. `internal/app` 不得导入 `cobra`、不得 `fmt.Println` 到终端；输出通过 `App.Out/Err` 注入的 writer。
3. `pkg/*` 必须满足三条才允许新增：**纯逻辑**、**可独立复用**、**不含本项目的业务词汇**
   （出现 `tool`/`manifest`/`proxy profile` 这类概念就说明它该放在 `internal/`）。
4. 依赖只能自上而下；同层可以互相引用，但要避免环。
5. 外部命令一律通过 `pkg/cmdx` 执行（自动获得超时、干跑、脱敏、日志、取消时杀掉整棵进程组）。

## 3. 常用命令

```sh
make build         # bin/bs
make test          # 单元测试
make race          # -race
make smoke         # 无副作用端到端冒烟（关键回归保护）
make pty           # 真 PTY 里验证交互式界面（勾选/取消/破坏性操作默认拒绝）
make check         # gofmt + vet + test + race（提交前必跑）
make lint          # golangci-lint 静态检查（需先 `make tools-lint`；刻意不进 check，但进 CI）
make vuln          # 依赖已知漏洞扫描（需联网查 vuln.go.dev；改动依赖后跑，也进 CI）
make coverage-check # 单元测试 + 覆盖率门禁（COVER_MIN，默认 70；进 CI）
make tools         # 装齐 lint/vuln/release 的二进制（版本固定在 Makefile 里）
make tools-lint / tools-vuln / tools-release   # 只装其中一组（CI 各门禁只装自己那份）
make cross         # 交叉编译 6 个平台组合
make e2e           # 真实下载安装（需要网络，不进 check）
make docker-matrix # 裸机行为矩阵：静态二进制丢进 ubuntu/debian 镜像跑（需 Docker + 拉镜像）
make docker-integration # 干净镜像 + 真网络：apt 路径、Release 下载+sha256、直链、代理全链路（需 Docker + 外网）
make snapshot      # goreleaser 本地打包快照（产物在 dist/）
make release-check # 发布流程彩排：打包后用 install.sh 从本地站点真装一遍（不碰 GitHub）
```

`make snapshot` / `make release-check` 需要 goreleaser（版本固定在 `make tools` 里），
它得 `go install` 编译一大棵依赖，装一次即可。

`make lint` / `make vuln` / `make coverage-check` **不进本地 `make check`**：前两个慢/要联网，
覆盖率门禁则希望"改代码时不必先补测试"——都不该拦住"本地能跑 check 就能提交"。
但它们在 **CI 里都是门禁**（`.github/workflows/ci.yaml` 的 `lint` / `vuln` / `coverage` 三个 job）：
推送或 PR 时必须绿；工具版本只有 Makefile 一处定义，CI 用 `make tools-lint` / `make tools-vuln`
装同一版。覆盖率阈值 `COVER_MIN` 只许往上抬（写这份时总覆盖率 75.4%）。

受限环境（`$HOME` 只读）下，先 `. scripts/devenv.sh`：它把 `GOPATH`/`GOCACHE` 指到仓库内 `.cache/`。

## 4. 测试要求（重要）

0. **交互式界面（huh）不能只靠单测**：它只在真终端里启动，而假终端会吞掉按键
   （bubbletea 会往终端发色彩/光标查询并等回应，`script` 这类假终端没人回应）。
   因此 `internal/ui` 的单测覆盖纯文本路径与选项映射，真界面用
   `make pty`（`scripts/pty-check.py`：扮演会回答查询的终端 + 按时间表送按键）验证。
1. **所有测试必须无副作用**：
   - 文件读写只用 `t.TempDir()`，绝不写真实 `$HOME`、`/etc`、注册表；
   - 不改真实 rc 文件（用 `--rc` / 注入路径）；
   - 单元测试与 `scripts/smoke.sh` 都不发网络请求（网络路径用 `--dry-run` 或假 Runner 覆盖）。
   - "FakeExecEnv"在本仓库的落地方式：
     `hostinfo.Env` / `config.EnvFunc`（注入环境）、`config.ResolvePathsWith`（注入 goos/home）、
     `gitrepo.Runner` 接口（假命令执行器）、`internal/cli` 进程内测试（`Runtime.Run` +
     临时 `BS_*_HOME` + 缓冲区输出）、`scripts/smoke.sh`（真实二进制 + 沙箱目录）。
2. **`--dry-run` 必须真的什么都不做**：任何新增的破坏性操作都要先过 `Runner.DryRun`，
   并补一条"执行后目标路径不存在"的断言（参考 `internal/gitrepo/manager_test.go`、
   `pkg/cmdx/cmdx_test.go`）。
3. 幂等操作要断言"第二次执行不修改文件"（比较 mtime），参考 `internal/state/state_test.go`、
   `pkg/fsx/fsx_test.go`。
   另有一条**只有干净系统才暴露**的测试轴：`scripts/docker-check.sh` 在 ubuntu/debian 最小镜像里
   以 `--network none` 跑一遍新机器流程（没有 git/curl/go，PATH 与环境变量全清）。
   改动"缺命令时怎么办""是否偷偷依赖宿主环境"这类逻辑后跑 `make docker-matrix`。
   另一条只有**真网络**才暴露的测试轴是 `scripts/docker-integration.sh`（`make docker-integration`）：
   在干净镜像里真装（apt 系统包、GitHub Release + sha256、`params.url` 直链）并验证**代理全链路**——
   用"把代理指向黑洞（`http://127.0.0.1:9`）必须失败"做反向对照，证明 bs 自己发起的下载真的走了代理，
   而不是拿"下载成功"当证据。容器里 github.com 直连不通，所以走代理的下载都排在代理配置之后。
   它慢、要外网、会真下几十 MB，因此**不进 `make check`**；代理地址用 `BS_PROXY_URL` 覆盖
   （**必须自己给**，公开仓库不内置任何内网地址；给空串则跳过代理阶段）。
4. 涉及删改用户文件的逻辑，必须有一条"用户文件内容未被破坏"的测试。
5. 提交前跑 `make check` 与 `make smoke`；两者都绿才算完成。
   动了 `go.mod` / 依赖，或准备发版时，再跑一遍 `make vuln`（需联网）。

## 5. 代码风格

- 注释用中文，解释**为什么**这么做，而不是复述代码；对外可见的类型/函数都要有注释。
- 错误消息用英文短句（便于搜索），面向用户的提示可以用中文。
- 错误要带上下文，返回时用 `fmt.Errorf("...: %w", err)`；退出码映射集中在 `internal/cli/exit.go`。
- 平台相关分支尽量收敛到 `pkg/hostinfo`（探测）或 `internal/config/paths.go`（目录策略），
  不要在业务代码里散落 `runtime.GOOS` 判断。
- **显式接收 `goos` 的函数，路径拼接必须用 `fsx.JoinFor(goos, …)`**，不能用 `filepath.Join`：
  后者按**当前宿主**选分隔符，于是"算 Windows 的 rc 文件"在 Linux 上会得到 `\home\k\.bashrc`
  这种只在维护者机器上"看起来对"的结果（CI 第一次跑就抓住了一批）。同理，
  判断归档条目/远端路径是否绝对要用 `path.IsAbs` 而不是 `filepath.IsAbs`
  （Windows 上 `filepath.IsAbs("/abs/x")` 是 false，恶意压缩包会被放行）。
- 测试里断言路径、权限位、假命令时，先问一句"这条断言在另一个平台上还成立吗"：
  宿主语义（`ExpandPath`、权限位）按宿主算，目标平台语义（配置目录、rc 文件）按目标算，
  只有 POSIX 才有前提的（符号链接需特权、无可执行位的文件不算命令）就 `t.Skip` 并写清理由。
- 新增外部依赖前先看有没有标准库/已有依赖能覆盖；引入后跑 `go mod tidy` 并确认 `// indirect` 标记正确。

## 6. 新增能力的落点

| 要加的东西 | 放哪里 |
| --- | --- |
| 新的 CLI 子命令 | `internal/cli/<域>.go` + `internal/app/<域>.go` |
| 配置文件的"按行修改"（get/set 一类） | `internal/config/edit.go` 的 `yaml.Node` 路径操作 + `internal/app/configedit.go` 的用例（写前备份、写后校验、失败还原） |
| 新的纯算法（解析/比较/渲染） | `pkg/<名字>`，附表驱动测试 |
| 新的外部工具调用 | 通过 `pkg/cmdx`；只读探测走 `LookPath`/`RunCapture` |
| 新的持久化状态字段 | `internal/state`，并保证内容不变时不写盘 |
| 新的平台差异 | `pkg/hostinfo` 或 `internal/config/paths.go` |
| 新的交互式提问（勾选/确认/输入） | `internal/ui` 的 `Prompter`（**只有这个包能 import huh**，纯文本实现必须同步可用） |
| 新的内置 shell 片段 | `tools/snippets/<posix|fish|pwsh>/NN-名字.{sh,fish,ps1}` |
| 新的内置工具清单条目 | `tools/{common,linux,darwin}.yaml`（字段说明见 `docs/tool-schema.md`） |
| 新的工具套装（profile） | 跨平台的写 `tools/profiles.yaml`，有平台差异的写 `tools/<os>.yaml` |
| 新的安装方式（`via`） | `internal/install/` 里新增 Installer 并注册到 `NewRegistry`，同时补 `docs/tool-schema.md §7` |

### 内置 shell 片段约定

- 文件名前缀是两位数字，决定加载顺序（`10-`、`20-`、`90-`）。
- 用户片段放在 `<config>/shell/<family>/`，**同名文件整体覆盖内置片段**。
- 片段会被 `bs shell init <shell>` 内联进 rc 的受管块，因此：
  - 不要依赖其它片段的执行顺序以外的假设；
  - 保持幂等（每次开 shell 都会执行）；
  - 只读探测要 `command -v` 判空，别让 shell 报错。
- **`pwsh/` 下的片段与所有 pwsh 渲染内容必须只含 ASCII**（注释也用英文）：
  Windows PowerShell 5.1 用 OEM 代码页（中文 Windows 是 936）解码原生命令输出，
  而 `bs shell init pwsh` 的内容正是经 `| Out-String | Invoke-Expression` 回到
  PowerShell 的。UTF-8 中文注释被 936 解码后字节错位，会**吞掉行尾换行**、把下一行
  代码并进注释，于是 profile 报 `Unexpected token '}'`（真机复现过，用户开窗即报错）。
  中文说明写在 Go 注释与 docs/design.md；`AutoProxyContent`/`CompletionContent`/
  `Set.Render` 的 pwsh 分支同样如此，`app.ShellInit` 的渲染头也走
  `shellsnip.ToASCII`（配置目录本身可能带中文）。回归测试：
  `TestPwshShellInitIsASCII`、`TestPwshGeneratedContentIsASCII`。

## 7. 代理与 shell 集成的既有决策（不要推翻）

- 子进程**不能**修改父 shell 的环境变量，也**不能**修改父 shell 的当前目录。代理相关分工：
  - `bs proxy use <profile>` 只改配置里的 `proxy.default_profile`（持久化），不改当前 shell；
  - shell 函数 `startproxy [profile]` / `stopproxy` 只改当前 shell（调用 `bs proxy env` 并 eval）；
  - `bs` 自己发起的网络操作**只继承当前进程环境变量**，不再从配置默认 profile 自动注入；
  - 不要恢复 `bs proxy on` / `bs proxy off`、state 里的 proxy mode/active、或 `proxy.auto_apply` /
    `proxy.override_existing`：这些都会把“默认选择”和“当前 shell 开关”变成互相覆盖的两层。
- `tools/snippets/*/10-proxy.*` 里的同名 `bs` 包装函数现在只拦截 `bs repo cd`、`bs repo get --cd`
  （不再拦截任何 `bs proxy ...` 子命令），其余子命令直通。`BS_SHELL_HOOK` 只与目录切换有关；
  `repo get --cd` 的约定：只在真的该切换时往 stdout 写一行"标记+目标目录"，且 `BS_SHELL_HOOK`
  置位时把表格改走 stderr；默认不切换，只允许单个仓库，与 `--json` 互斥。
- rc 里只允许出现一个受管块，标记固定为：
  ```
  # >>> bootstrap (managed by 'bs shell install') >>>
  ...
  # <<< bootstrap <<<
  ```
  块外内容必须字节级不变；`Upsert`/`Remove` 的行为由 `internal/shellsnip` 的单测锁定。
- 补全**复用这同一个受管块**（ADR-0016）：`bs completion install [shell]` 只做"把 `shell.completion`
  置真 + 确保受管块最新"两件事，补全片段由 `bs shell init` 现算，rc 里不会出现第二组标记。
  开关默认关（与 `auto_proxy` 同理：不擅自改变每个新 shell 的行为）。
- `bs proxy env [--profile P] [--off]` 是纯渲染：默认 profile 为空时（或 `--off`）输出清除语句；
  不存在 `--apply` / state apply 路径。`startproxy` 无参用 `proxy.default_profile`，带参数只对
  当前 shell 临时用指定 profile，不改默认。`stopproxy` 等价于 eval `bs proxy env --off`。
- 包装函数只对**被拦截的那一次调用**置位 `BS_SHELL_HOOK=1`（常量 `shellsnip.HookEnv`，
  片段里硬编码了同名变量）；目前只有 repo 目录切换使用它。`startproxy`/`stopproxy`
  不依赖 `BS_SHELL_HOOK`。改 `internal/cli/proxy.go` 或三个 `10-proxy.*` 片段时要同步测试。
- 凭据只能在日志/输出里以 `***` 出现（`proxyenv.MaskProxyURL`、`cmdx.Runner.Redact`）。
- `bs proxy test` 的"直连"必须**真的直连**：用 `&http.Transport{}`（`Proxy` 为 nil），
  不要用 `http.Client{}`——nil Transport 会落到会读 `HTTP(S)_PROXY` 的 `http.DefaultTransport`，
  于是 shell 里一有代理，"直连失败"就会把代理的问题（证书/认证）说成线路不通。
  注意 Go 的 `ProxyFromEnvironment` 对**回环地址**一律不走代理，所以这条性质的回归测试
  必须把目标绑在非回环地址上，否则改成错的实现也照样通过（`internal/app/proxy_test.go`
  的 `newLocalServer`）。证书类错误统一过 `pkg/httpx` 的 `TLSHint`，别在两处各写一套提示。

## 8. 安全红线

1. **绝不删除或覆盖用户已有内容**：目标目录非空且不是 git 仓库时，`bs repo get` 只 `skip` 并提示。
2. 修改用户文件（rc、配置文件）之前先备份（`fsx.BackupFile`），并优先用 `AtomicWriteFile`。
3. 下载内容必须校验 sha256；校验文件拿不到就中止（见 `scripts/install.sh`）。
   校验**永远覆盖整份文件**（续传时也一样），因此"续传"不会成为绕过校验的后门。
   归档/脚本下载到 `<cache>/downloads`（跨次运行稳定，这样才能续传与复用），
   断线时半成品 `.<名字>.<url 指纹>.part` 留在原处供下次带 `Range` 续下；
   两条硬规矩：**服务端忽略 Range（回 200）必须整体重下**（否则文件里会混两段内容）、
   **校验失败必须删掉半成品**（否则下次续传永远对不上）。缓存条目 30 天未用会在
   下次下载前清掉，`--dry-run` 不清理任何东西。
4. `bs doctor` **默认只读**：不创建目录、不写配置、不发网络请求；`--fix` 才动手，而且只修
   "结论明确、修法唯一"的问题（生成配置、建仓库根、装 shell 受管块），走 `confirmDestructive`
   那套同意规则并支持 `--dry-run`。**只读**那部分的细则：网络检查只放在 `bs proxy test`。
   唯一的写动作是"目录可写性探测"——在最近的已存在祖先目录里创建并立刻删除一个临时文件。
   另外它**不执行** `go version`：Go 工具链会借此往 `~/.config/go/telemetry` 写计数文件
   （`GOTELEMETRY=off` / `GOTELEMETRYDIR` 都拦不住），这与"只读"冲突。
5. 新增破坏性命令时，必须在 `--dry-run` 下走通，并在 README/`--help` 里说明。
6. **破坏性操作必须先拿到明确同意**（`internal/cli` 的 `confirmDestructive`）：
   交互终端问一句（默认拒绝），非交互（管道/CI/`--json`/`--non-interactive`）**绝不阻塞**，
   没有 `--yes` 就以退出码 5 结束。新增这类命令时照抄 `bs tool install` 的做法。

## 9. 提交与文档

- 提交信息用 `feat:` / `fix:` / `docs:` / `build:` / `test:` / `refactor:` 前缀，正文写清动机与影响。
- 改动了 CLI 表面（命令、参数、退出码）→ 同步更新 `README.md`。
- 改动了架构、分层或关键决策 → 同步更新 `docs/design.md`（必要时追加 ADR）。
- 新增/修改配置字段 → 同步更新 `docs/configuration.md`。
- 改动清单字段或 `via` 参数 → 同步更新 `docs/tool-schema.md`（清单作者看的唯一权威说明）。

### 写工具清单的硬纪律（M2 起）

1. **优先交给已有的包管理器**：能 `brew`/`apt`/`npm`/`cargo`/`uv` 装，就别下官方二进制。
2. **`via: release` 只在仓库确实发布校验和时使用**（实测：voidint/g 用 `sha256sum.txt`、
   lazygit 用 `checksums.txt`、k9s 用 `checksums.sha256`、uv/ruff/ripgrep 每个产物配 `<asset>.sha256`；
   fnm/bat/fzf 的 tar 包**没有**校验和）。拿不到校验和就中止，因此这类工具走管理器。
   有了 `params.checksum_url`（ADR-0018）后，"确实发布校验和"不再限于 Release 文件：上游把哈希
   发在别处（JSON 清单、官网）时用 `checksum_url` 指过去，`#/…` 写 RFC 6901 JSON Pointer，
   例如 herdr 的 `https://herdr.dev/latest.json#/releases/{{version}}/sha256/<os>-<arch>`。
   最后一个来源是**不可变 release 的 GitHub API asset digest**（`digest: sha256:<hex>`，ADR-0017）：
   上游只发裸二进制、不发任何校验和文件时它是同一性质的真校验，引擎自动回退、清单无需声明；
   非不可变 release 没有这个字段，行为与以前一致。但它要打 API，而**匿名配额只有 60 次/小时/IP**
   （共享出口很容易用光，实测撞过 403），所以能用 `checksum_url` 就别依赖它，`GITHUB_TOKEN`/`GH_TOKEN`
   只是把配额提到 5000 次/小时（令牌只发给 GitHub 官方 API，配了 `BS_GITHUB_API` 时不发）。
   产物不在 GitHub Release 上时用**直链模式**（`params.url` + `<url>.sha256`/`.sha256sum`），
   校验和同样是硬要求；细节见 `docs/tool-schema.md` 的"直链模式"。
   内置清单里**不使用** `via: script`（官方脚本没有稳定哈希，用 `insecure` 等于放弃校验）。
3. **不静默提权**：系统包管理器会被护栏拦住（默认只允许 `devdep`/`service`/`cli`），
   确实需要时显式写 `params.allow_system: true` 并在注释里说明理由。
4. **平台差异用 `when` 表达，不要复制 id**；只有"整个工具只属于某个系统"才写进 `<os>.yaml`。
5. **改完必须校验**：`bs tool manifest validate`（含 `--os linux|darwin|windows` 交叉校验），
   再 `bs tool plan` 看实际会选哪个方式。清单字段见 `docs/tool-schema.md`。
6. **"名字类"参数可以引用 `{{versions.*}}`**，但只限 `version`/`package`/`formula`/`cask`/
   `crate`/`module`/`id`/`python`/`version_source`/`source`/`repo`（引擎会提前展开）；
   `asset`/`url`/`checksum_file`/`checksum_url`/`sha256`/`dest`/`build` 里的 `{{version}}`
   由 installer 在版本确定后渲染，这两类不能混用——写错了 `bs tool plan` 里会直接看到字面量 `{{...}}`。

## 10. 已知未完成项

- **Windows 工具清单仍在补**：`base` 日常套装的 14 个工具已在 Windows 上可用
  （13 个补了 `winget` 方法，`tree` 用系统自带的 `tree.com`；`tmux`/`htop`/`ncdu` 在工具层用
  `when: {os: [linux, darwin]}` 明确标为不适用），但其余 stack 仍待补。跨平台条目要声明
  Windows 时用 `when: {os: [..., windows]}` + 单独的 `via` 方法；`g`/`golang` 走的是
  `via: release`：zip 里是 `g.exe` 而清单写 `binary: g`（`FindBinary` 会再试
  `<name>.exe`），装到 `~/.g/bin`，PATH 收 `~/.g/bin` 与 `~/.g/go/bin`（g 的 Go 在
  `~/.g/go` 这个 junction 后面）。`bs tool plan g golang` 在 Windows 上是验证这条路的最快方式。
  **Windows 真机上的 `bs init`/winget 安装还没有端到端验证**；改动清单后至少跑
  `bs tool manifest validate --os windows`，并记得用户在真机上验证。
- **Windows 的 shell 判定只看父进程名**（`pkg/hostinfo` 的 `detectWindowsShell`）：`PSModulePath`
  是机器级变量，cmd 里也有，用它判断会让 cmd 拿到 `$env:FOO = ...` 这种执行不了的语句。
  `powershell`（5.x）与 `pwsh`（7+）必须分开：rc 分别在 `<文档>\WindowsPowerShell` 与
  `<文档>\PowerShell`；"文档"是可能被重定向的已知文件夹，`pkg/hostinfo.DocumentsDir` 只在
  `home` 等于当前登录用户家目录时才读注册表——**别去掉这道闸门**，否则单测/smoke 会写到
  真实用户的 profile 里。改这块时 Windows 真机上半分钟就能验：
  `cmd /c "bin\bs.exe proxy env --shell cmd"` 应当是 `set "..."`，PowerShell 里应当是 `$env:... = ...`。
- **cmd.exe 没有 rc 文件**：没有 `startproxy`/`stopproxy` 函数可装；文档给出的手动形式是
  `for /f "delims=" %i in ('bs proxy env --shell cmd') do @%i`（清除用 `--off`，写进 `.cmd`
  文件时把 `%i` 改成 `%%i`）。别试图给 cmd 装包装函数；能生效的只有这一行或 `bs proxy exec`。
- `tools/common.yaml` 里两个**故意留着的缺口**（别当成漏写，见 design §6.4）：
  `rust-analyzer` 在 Ubuntu/Debian 上暂无方式（官方 Release 不发布校验和，也不能用
  `via: release`；那边先用 `rustup component add rust-analyzer`）；`kustomize` 的 tag 带前缀
  （`kustomize/v5.8.3`）且校验和是共享的 `checksums.txt`，得先有 `trimprefix` 过滤器与
  "同目录校验和"支持。`kubectl`/`helm`/`gradle` 已用直链模式（`params.url`）解决。
- 新增/修改清单条目时，**包名与资产名必须实测**（apt/Arch/Fedora 的包名、brew formula、
  npm/crates/PyPI 包名、GitHub Release 资产名与校验和文件、归档有没有外层目录），
  不要照抄记忆里的名字——design §6.4 记了这一轮用到的查询手段。
- Windows 的 `repo.root` 默认值仍待细化（设计文档 §18.3）。
- **`verify` 支持多条规则、按 `when` 挑一条**（`VerifySet`/`VerifyRule`，见 docs/tool-schema.md §3.1）：
  动机是 Ubuntu 把 `bat`/`fd` 的二进制改成了 `batcat`/`fdfind`——同一个 id 在不同发行版上
  探测命令不同（下面那条"等需求明确"已经落地）。三条硬约定：单条规则的写法与行为**不变**；
  **多条时只有最后一条可以不写 `when`（兜底），前面的必须写**（校验期强制，否则要么某些机器
  挑不出规则，要么后面的规则永远匹配不到）；`Tool.Verify` 仍是"本机适用的那一条"，
  由 `App.LoadedManifest` 里的 `ResolveVerify` 统一挑好，下游谁都不用自己解析。
  踩过的坑：`LoadedManifest` 必须**先挂缓存再解析**——`installEnv()→extraPathDirs()→PathEntries()`
  会回头读清单，直接写 `a.loaded = Load(...).ResolveVerify(...)` 会无限递归（`tool list` 卡死）。
  另外 `VerifySet.UnmarshalYAML` 是自己挡未知字段的（`Node.Decode` 会新建解码器，看不到外层的
  `KnownFields`），加/删 `verify` 字段时这两处要一起改。
- **按需套装 `search` / `diff` / `monitor` / `extras`**：动机是"常用，但没必要塞进 base"——
  `bs init` 一把梭已经 70+ 个工具。`monitor` 因为 macmon 只支持 Apple Silicon 而**分平台**
  写在 `linux.yaml`（bottom/witr）与 `darwin.yaml`（+macmon）里：profile 引用的 id 必须在本平台
  清单里存在，`bs tool manifest validate` 会查这一点，所以不能只写一份。
  这一批新条目里有几个**如实留着的缺口**（别当成漏写，`tool plan` 会明确报 "no usable install
  method"，与 `rust-analyzer` 同样处理）：`duckdb` / `osquery`（Ubuntu/Debian 的稳定版都没打包
  ——Debian sid 的 duckdb 要 glibc ≥ 2.43，noble 上用不了；官方 apt 仓又不在 `via: apt` 的支持
  范围内；上游 Release 实测不发任何校验和，PyPI 的 duckdb 只有 Python 模块没有 CLI）；
  `clickhouse` 在发行版里只有 2018 年的 18.16（上游 `.tgz` 只配 sha512，引擎只认 sha256，
  所以 release 走不通）。`herdr` 曾经也是缺口（只有 brew），现在**已经补上**：上游 Release 没有
  校验和文件，但它在 `https://herdr.dev/latest.json` 里公布每个平台的 sha256（官方 `install.sh`
  就这么校验），清单因此用 `params.checksum_url` + JSON Pointer 取哈希（ADR-0018），
  这条路完全不碰 GitHub API；API 的 asset digest 仍留在链尾兜底（ADR-0017），
  brew 仍排在前面的偏好位；官方 `install.sh` 属于 `via: script`，仍然不用。
  另外 `bat`/`fd` 那种"按 `distro` 挑 verify 规则"有个已知边角：
  在 Ubuntu 上若用 **cargo/brew** 装出的是 `bat`/`fd`（没有 `batcat`/`fdfind`），探测会误报
  missing——现有 schema 表达不了"哪个命令在 PATH 里就用哪个"。
- **例行日志不能进用户可见输出**：`internal/cli` 的 logger 按 `--log-level` > `-v` > 配置
  `log.level` 决定级别（新机器上配置默认就是 `info`）；引擎每一步都会发生的那几条日志
  （`apply`/`installed`/`extracted`/`removed`/干跑命令）一律记在 **Debug** 上——安装进度由
  `ui.progress` 的进度行与结果表负责。新增"每个工具都会打一次"的日志时用 Debug，用 Info 就会以
  `time=… level=INFO msg=…` 的形式插进用户可见输出（新机器上实测反馈过）。
- **依赖推断**（`internal/install/providers.go`，动机与算法见 design §7.2 末）：只勾 `gopls` 时
  自动补 `golang`、再补 `g`。两条边界别拆：只在 `op == install` 时推断（卸载/升级不能因为
  "恰好缺某个命令"多卸多升），只认**同一个 stack** 的提供者（跨 stack 要清单里显式写
  `depends_on`，否则会为了 `fnm` 把整条 Rust 工具链拉进来）；推断出的依赖边只影响本次计划，
  不写回清单文件。
- **g 的 Go 在 `~/.g/go/bin`**（`~/.g/go` 是指向当前版本的软链；`~/.g/versions/current/bin`
  是想当然写错的）：`app.extraPathDirs` 与 `install.OSEnv.searchDirs` 必须一致；`install.OSEnv.Run`
  还要用同一套规则把命令名解析成绝对路径，否则"本次运行里刚装出来的管理器/runtime"
  （`g install` 之后紧接着 `gopls` 的 `go install`）跑不起来。
- `bs tool install -i` 的"想怎么选工具？"菜单（`app.PickToolsScoped`）：按套装（套装可多选，
  整套装安装 / 组内勾选）、按技术栈、全部、只补缺失。**只在"安装"且没给
  `--profile/--stack/--kind/--tag/--missing` 时出现**——已经圈定范围还多问一层是噪音；
  `upgrade`/`uninstall` 的默认勾选规则不同，也保持原来的扁平勾选器。子菜单都支持"返回上一步"
  （`ui.ErrBack`），选错不必 Ctrl-C 重跑整条命令。**`--profile` 可重复/逗号分隔，多个套装取并集
  并按 id 去重；同一个工具无论被几个套装（含 extends）命中，只进候选和计划一次**；其它维度
  （`--stack`/`--kind`/`--tag`/`--missing`）仍是在这个并集上继续筛选。改这块别只测单套装，
  至少测一次 `base` + `golang`（golang extends base）这种重叠组合，防止去重逻辑回退。
- `via: release` 的卸载只覆盖"单个可执行文件 + 清单里的软链"：`params.extract: true`（整包解压型，
  如 uv/gradle）与含 `{{version}}` 的 dest/binary/软链路径会明确报「不支持」并给出要手工删的目录。
  根治要记录"安装时写了哪些文件"（design §18.3）；在那之前**不要**为了让某条清单能卸载而递归删目录。
- 全新最小镜像（`ubuntu:24.04` docker 镜像）**没有系统 CA 证书**：所有 HTTPS 都会失败在 x509 上。
  `bs doctor` 因此有一条 `ca certs`（`pkg/hostinfo` 探测，含 `SSL_CERT_FILE`/`SSL_CERT_DIR`），
  `httpx` 也会在 x509 错误上补一句英文 hint；但**装系统包不是 bs 的事**（doctor 只给命令）。
  改动下载错误处理时别把这层提示弄丢。
- 交互式取消只认 **Ctrl-C**：huh 的 ESC 在可过滤列表里用于"退出过滤/清空输入"，
  不会取消整个表单（纯文本路径按 `q` 取消）。非 TTY（管道/CI）一律走纯文本或直接拒绝。
- **"返回上一步"是 `ui.ErrBack`，不是取消**：`bs init` 的"想怎么装？"下面挂着两个子菜单
  （选套装 / 手工挑选），子菜单里按 **Shift+Tab**（纯文本 `b`）返回 `ErrBack`，调用方回到上一问
  重问（`chooseInitTools` 的循环）；`ErrCancelled` 则是"中止，未做任何修改"，两者别混。
  键位用 Shift+Tab 是因为 huh 在单字段表单里把 `Prev` 置成 disabled（现成的空位），
  而 ESC/← 各有用途（清过滤 / 上一条）。实现还是 `tea.WithFilter`：拦到键就返回 `tea.QuitMsg{}`
  收工，huh 不会置 aborted，`Form.Run()` 正常返回后由 `runForm` 翻成 `ErrBack`；
  提示写在字段说明里（huh 不会把 disabled 的 Prev 画进帮助行）。
  **只在上面真有菜单可回的地方开 `Back`**，否则用户按下去只能得到一句"回不去了"。
  改这块跑 `make pty`：里面有一条"手工挑选 → Shift+Tab → 改选先不装"的回归。
- **"全不选"是我们自己接管的 `ctrl+x`，别指望 huh 的 ctrl+a**：huh 的
  `setSelectAllHelp` 只在"已经全选"时才启用 SelectNone，而工具列表默认是"缺失项勾了一部分"
  的部分选中态——第一下 ctrl+a 只会变成全选，想清空得按两下，用户实测反馈"没法取消全选"。
  所以 `huhPrompter.form()` 的 `tea.WithFilter` 里多拦一个 `ctrl+x`（`huhSelectNoneKey`）：
  先把绑定值置空、再用 `field.Options(...)` 按"全部未勾选"重建同一批选项（走的是 huh 的公开
  API，内部状态与访问器保持一致），然后把原消息转发给 huh 触发重绘。两个键位都写在字段说明里
  （`huhSelectHint`），因为 huh 的帮助行同一时刻只画得出一个绑定。纯文本界面用 `n`/`none`。
  另外 `app.PickOptions.AskDefault` 会在进列表前问一句"先勾上哪些"（缺失的默认勾 / 一个都不勾），
  `bs init` 的手工挑选与 `tool install -i` 都开了它；**新增交互式勾选入口时别把它当成必答项写死**，
  没有这一问的地方（如 upgrade/uninstall）照样能靠 ctrl+x 清空。改这块跑 `make pty`：
  里面有一条"ctrl+x 清空 → 直接回车必须报至少选 1 个 → 空格勾回一个再提交"的回归。
- 交互式界面**统一走备用屏幕**（huh 的 `tea.WithAltScreen()`，见 `internal/ui/huh.go` 的 `form()`）：
  表单铺满整屏、退出后终端恢复原样。注意 `WithProgramOptions` 是**替换**而非追加，
  必须排在 `WithInput`/`WithOutput` 之前。
- **huh 的 `Height(n)` 是整段字段的高度**，不是"列表能看到几行"：
  `viewport = n − 标题行数 − 说明行数`（见 huh 的 `updateViewportHeight`）。
  给 4 个选项写 `Height(4)`，第 4 个就被挤出可视区、要滚动才够得着（用户实测反馈）。
  `internal/ui` 的 `listHeight` 因此分两种：列表放得下就**不设 Height**（huh 按内容精确撑开，
  一行不多一行不少），放不下才 `终端高 − 标题/说明折行 − 4`（`chromeRows` 按显示宽度算，
  CJK 用 `pkg/textwidth`；留 4 行给 huh 多画的那行空行、帮助行和一点余量）。
- **列表高度必须跟着终端窗口走**：huh 自己会按 `WindowSizeMsg` 重排宽度与分组高度
  （它从不清 `f.width`/`f.height`，`Form.Update` 里那两个 `if == 0` 分支其实每次都进），
  但 `Select/MultiSelect.Height()` 是我们在**表单启动之前**按当时终端算死的常量——
  于是用户把窗口拉大后依然只看到原来那么多行。所以 `huhPrompter.form()` 挂了
  `tea.WithFilter`，在消息进 `Form.Update` 之前用新尺寸重算（`listField.resize`）；
  过滤器的返回值不变，huh 的语义一点没动。改这块必须跑 `make pty`，
  里面有一条 `--resize` 回归断言（24 行终端看不见、拉到 100 行才露出来的那一条；
  标记工具与行数要跟着清单长度调——清单涨到 90+ 个工具时就踩过一次）。
- `scripts/pty-check.py` 会先把伪终端设成 `--cols × --rows`（默认 100×30）再 exec：
  0×0 的终端里 huh 会把整段表单渲染成空、只剩帮助行，于是"选项看不看得见"这类回归
  根本测不出来（改窗口尺寸的坑就是这么发现的）。它还支持 `--resize COLSxROWS`
  （配合 `--resize-after`）在运行中改窗口尺寸并送 SIGWINCH，用来验证"跟着终端重排"。
- 容器里常常没有 `$SHELL`（`docker run -it ubuntu bash` 就是）：`hostinfo.detectShell`
  依次退回 shell 自身环境变量、`/etc/passwd` 的登录 shell、父进程名（`/proc`）；
  **都拿不到就返回空串**，调用方必须当成"没有 shell 可集成"处理（`bs init` 会跳过并提示），
  绝不猜一个再去写人家的 rc。改动这段除了单测还要跑 `make docker-matrix`。
- `bs init` 的向导只问三件事（仓库根目录/代理地址/装哪些工具，见 ADR-0015），
  配置文件缺失时**直接生成、不再询问**；`--yes` 是"全自动"（连选什么都不问）。
  改这条链路时注意：`Auto` 与 `AssumeYes` 是两件事——前者管"问不问选择"，
  后者管"要不要确认"，非交互环境仍然必须 `--yes`（AGENTS §8.6）。
- **收尾的 shell 受管块默认就写，不再问一句**（ADR-0015 第⑦条）：有终端或 `--yes` 就直接
  `ShellInstall`，`--no-shell`/`--with-shell` 是显式开关，`--dry-run` 一行不碰；
  唯一"不写"的自动场景是**非交互又没有 `--yes`**（没人能点头就不擅自改别人的 rc，
  跳过时置 `ShellNeedsConsent`，收尾提示加 `--yes` 即可）。成功后只打两行
  ——"已把 bs 受管块写进 `~/.bashrc`" + "执行 `source ~/.bashrc` 立刻生效"——
  备份路径、`（shell=bash）` 这类内部细节不打印（用户实测反馈："其他多余的内容不需要打印"）；
  已是最新时只说一句"未改动"。"PATH 可能要 `eval "$(bs env path)"`"那句只在 **rc 没动**时出现。
  改这块跑 `make pty`：最后一条用例不带 `--dry-run`（`--fresh` 起干净沙箱），
  断言这两行必须在输出里；老版本会弹确认框、回车＝拒绝，于是它必红。
- 交互式界面的按键行为**无法在单测里验证**（需要真 PTY，见 §4 第 0 条），
  改动 `internal/ui` 后除了 `make check` 还要跑 `make pty`。
- 探测（`tool list`/`plan`/`init`）会执行清单里的 `verify.command`，而**工具自己的命令可能有副作用**：
  Go 1.26 上 `go version` 会往 `~/.config/go/telemetry` 写计数文件，`GOTELEMETRY=off` /
  `GOTELEMETRYDIR` 实测都拦不住（`go env GOTELEMETRY` 仍报 `local`）。所以：`bs doctor` 干脆
  不跑 `go version`（§8.4），`tool plan` 的提示语说的是"不安装或升级"，而不是"绝对不执行任何东西"；
  探测结果有 TTL 缓存，正常使用不会反复触发。
- 探测缓存（`<cache>/probe.json`）：计划阶段的探测会写缓存，因此 `Engine.Apply` 每执行完一步
  都要刷新缓存（install/upgrade 用刚探测到的结果 Merge，uninstall 无条件按 id 失效，
  见 design §6.5）。改"装完/卸完立刻可见"这类行为时，注意 `Step.Detection` 里可能还是
  **计划阶段**的结果，别直接 Merge。
- **Windows 的覆盖边界**（CI 的 windows-latest 已跑通单测与 `scripts/smoke.ps1`，但仍有洞）：
  - `internal/cli` 里需要"假管理器把新命令装出来并 chmod +x"的那组 `bs init` 用例在 Windows 上
    `t.Skip`（假管理器是 POSIX 脚本）——真机上的 `bs init` 行为还没被验证过。
  - `internal/detect` 的目录 provides 回退在 Windows 上只补 `.exe`，npm 那种 `.cmd` shim
    识别不了（可能把已装的工具报成 missing）。
  - 假命令在 Windows 上只能写成 `.cmd`（`writeFakeCmd` / `pkg/cmdx` 的测试已这么做）；
    但"裸命令名 + 设置了 `cmd.Dir`"时 Go 的解析路径与 PATH 查找不同，
    需要真机调试，别在本地靠猜改这部分断言。
  - `scripts/smoke.ps1` 的断言数远少于 `smoke.sh`；Windows 的 `base` 工具虽已补清单，但
    还没有真机安装测试，改动 `install/osenv.go` 的 Windows PATH 刷新逻辑时尤其要真机验。
  - `install.OSEnv.Run` 在 Windows 上跑完 `winget`/`scoop`/`choco` 后会调用
    `refreshWindowsPath`（读机器级/用户级注册表 PATH 并合并到当前进程，另补 winget Links、
    scoop shims、choco bin）。**不要删掉它**：不刷新的话安装后的复核会把刚装好的工具判成
    missing；也不要简单地用注册表 PATH 整个替换当前 PATH，bs 自己的临时目录/extra_path 会丢。
- **macOS 的 `/bin/bash` 是 3.2**：脚本里变量展开必须写 `${var}`，不能 `$var` 紧跟非 ASCII 字符
  （`$code）` 会被当成变量名，报 `unbound variable`）。CI 的 ubuntu 用 bash 5 看不出来。
- **发布前跑 `make release-check`**（`scripts/release-check.sh`）：它不碰 GitHub，把 `dist/` 摆成
  `<base>/<tag>/…` 用本地 HTTP 服务冒充下载站，让 `scripts/install.sh` 真装一遍；再用
  `BS_GITHUB_API`/`BS_GITHUB_ASSET_BASE` 把**自更新**指向同一套本地站点（现场编译一个更高版本
  发上去），验"更新成功 + 旧版本留备份"与"篡改归档 / 缺 checksums.txt / 版本不存在"三条失败路径
  必须中止、且当前二进制一动不动、不多留备份。
  产物比源码旧时脚本会 `warn`（改了代码忘了重打包会给出假结论）；`dist/` 里归档带的
  `scripts/install.sh` 必须与仓库字节一致，否则直接判失败。
  改 `scripts/install.sh`、`.goreleaser.yaml`（产物名/归档内容）或安装目录策略后必须跑它。
  注意 `make snapshot` 会 `--clean` 整个 `dist/`，`make cross` 的产物随之消失
  （`make docker-matrix` 依赖 `cross`，会自动重建）。
- 真实下载/安装的验证脚本是 `scripts/e2e-install.sh`（`make e2e`，需要网络，不进 `make smoke`）；
  它的离线替身是 `internal/install/artifacts_e2e_test.go`（httptest 冒充 GitHub +
  真 httpx + 真解压），改 release 路径时优先扩充这条测试。
- GitHub 镜像前缀（`BS_GITHUB_API` / `BS_GITHUB_ASSET_BASE`，见 `internal/app/applyGitHubMirror`）
  只认环境变量、不落配置，`app.New` 里统一应用一次；它们同时决定产物与 `checksums.txt` 的来源，
  **等于把 GitHub 的信任转交给镜像**（design §16 第 7 条）。改动下载路径时别绕过
  `pkg/ghrelease` 自己拼 github.com，否则镜像和彩排都会漏掉这条路径。
- 代理环境变量的语义：`bs` 自身网络操作与子进程**直接继承当前进程环境变量**（`httpx.New(..., nil)`、
  `cmdx.Runner` 默认继承 `os.Environ`），不再有 `NetworkEnv` 注入层。`startproxy`/`stopproxy`
  改的是当前 shell，因此同时控制 shell 与 bs 子进程；`bs proxy exec` 是显式一次性覆盖。
  改动这块务必跑 `internal/proxy`、`internal/app/proxy_test.go` 与相关 smoke。
- `make e2e` 走网络，**默认依赖 `build`**（脚本自己不做构建）；它会在沙箱里真下载
  release 归档并校验 sha256，因此既能验证网络路径，也最容易暴露清单里的
  `strip_components`/asset 名写错。
- `make docker-matrix` **依赖 `cross` 而不是 `build`**：本地 build 是动态链接的，
  容器里可能因 libc 版本而失败，而发布产物正是 cross 那一份（`CGO_ENABLED=0`）。
  容器内 `--network none`：所以"在裸机上能跑"这件事不是靠网络蒙混的。
- **cobra 的补全命令在构造时就抓走了 writer**：`InitDefaultCompletionCmd()` 内部有
  `out := c.OutOrStdout()`（闭包捕获），所以 `newRootCmd` 里必须**先** `cmd.SetOut/SetErr`、
  **后**调用它——否则 `bs completion <shell>` 的脚本会写到 `os.Stdout`，
  进程内测试（`Runtime.Run` + 缓冲区）拿到空输出，`--json`/重定向也会失效。
  同理，`__complete` 这条隐藏命令在 `Execute` 时才挂上命令树，拿不到注解，
  它在 `rt.init` 里只能按名字识别为"容忍配置损坏"（否则配置写坏一次，Tab 补全就整个不工作）。
