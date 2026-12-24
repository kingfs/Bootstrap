#!/usr/bin/env bash
#
# 无副作用冒烟测试。
#
# 原则：所有读写都发生在临时沙箱目录里，绝不触碰开发者真实的 ${HOME}、rc 文件或系统目录；
# 不发起任何网络请求（网络相关路径一律用 --dry-run 覆盖）。
#
# 用法：
#   scripts/smoke.sh              # 自动构建并测试
#   BS_BIN=./bin/bs scripts/smoke.sh
#
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BIN="${BS_BIN:-$ROOT/bin/bs}"
VERBOSE="${VERBOSE:-0}"

WORK="${BS_SMOKE_DIR:-$ROOT/.cache/smoke}"
rm -rf "$WORK"
mkdir -p "$WORK/home" "$WORK/config" "$WORK/state" "$WORK/cache"

# 记录真实环境，结束后校验没有被改动。
REAL_HOME="${HOME:-}"
REAL_RC_STATE=""
for f in "$REAL_HOME/.bashrc" "$REAL_HOME/.zshrc" "$REAL_HOME/.bash_profile"; do
  [ -f "$f" ] && REAL_RC_STATE="$REAL_RC_STATE$(shasum -a 256 "$f" 2>/dev/null || sha256sum "$f" 2>/dev/null)$(printf '\n')"
done

if [ ! -x "$BIN" ]; then
  echo "==> 构建 $BIN"
  ( cd "$ROOT" && . scripts/devenv.sh && mkdir -p bin && go build -o bin/bs ./cmd/bs )
fi

# 沙箱环境：把 HOME 与所有 bs 目录都指向临时目录。
export HOME="$WORK/home"
export BS_CONFIG_HOME="$WORK/config"
export BS_STATE_HOME="$WORK/state"
export BS_CACHE_HOME="$WORK/cache"
export NO_COLOR=1
unset HTTP_PROXY HTTPS_PROXY ALL_PROXY http_proxy https_proxy all_proxy no_proxy NO_PROXY 2>/dev/null || true

pass=0
fail=0
step() { printf '\n\033[1m== %s\033[0m\n' "$1"; }
ok()   { pass=$((pass+1)); printf '  \033[32mok\033[0m   %s\n' "$1"; }
bad()  { fail=$((fail+1)); printf '  \033[31mFAIL\033[0m %s\n' "$1"; }

# assert_contains <描述> <期望子串> <实际文本>
assert_contains() {
  if printf '%s' "$3" | grep -qF -- "$2"; then ok "$1"; else
    bad "$1"; printf '       期望包含: %s\n       实际: %s\n' "$2" "$(printf '%s' "$3" | head -5)"
  fi
}
# assert_not_contains <描述> <禁止子串> <实际文本>
assert_not_contains() {
  if printf '%s' "$3" | grep -qF -- "$2"; then
    bad "$1"; printf '       不应包含: %s\n' "$2"
  else ok "$1"; fi
}
assert_eq() {
  if [ "$2" = "$3" ]; then ok "$1"; else bad "$1"; printf '       期望: %s\n       实际: %s\n' "$2" "$3"; fi
}
assert_missing() {
  if [ -e "$2" ]; then bad "$1（不应存在的路径: $2）"; else ok "$1"; fi
}
assert_exists() {
  if [ -e "$2" ]; then ok "$1"; else bad "$1（缺少路径: $2）"; fi
}

step "版本与路径"
out="$("$BIN" version)"
assert_contains "bs version 输出" "bs " "$out"
out="$("$BIN" version --json)"
assert_contains "bs version --json 机器可读" '"go_version"' "$out"
out="$("$BIN" config path)"
assert_contains "config path 使用沙箱目录" "$WORK/config" "$out"

step "配置初始化与校验"
out="$("$BIN" config init)"
assert_contains "生成默认配置" "已生成" "$out"
assert_exists "配置文件存在" "$WORK/config/config.yaml"
before="$(stat -c %Y "$WORK/config/config.yaml" 2>/dev/null || stat -f %m "$WORK/config/config.yaml")"
sleep 1
out="$("$BIN" config init)"
assert_contains "重复 init 不覆盖" "已存在" "$out"
after="$(stat -c %Y "$WORK/config/config.yaml" 2>/dev/null || stat -f %m "$WORK/config/config.yaml")"
assert_eq "重复 init 未修改文件" "$before" "$after"
out="$("$BIN" config validate)"
assert_contains "默认配置合法" "配置合法" "$out"

# 时限：默认配置里 timeouts 全为空（＝各环节用内置默认值），
# 写错了要在 validate 阶段一次性报出来，而不是等某条命令跑到一半。
grep -q "^timeouts:" "$WORK/config/config.yaml" && ok "默认配置包含 timeouts 段" || bad "默认配置缺少 timeouts 段"
cat > "$WORK/badtimeouts.yaml" <<'EOF'
version: 1
log: {level: error}
timeouts:
  global: 5
EOF
code=0; out="$("$BIN" --config "$WORK/badtimeouts.yaml" config validate 2>&1)" || code=$?
assert_eq "非法时限退出码 4" "4" "$code"
assert_contains "非法时限指明字段" "timeouts.global" "$out"
assert_contains "非法时限给出示例" "10m" "$out"

step "代理 profile"
cat > "$WORK/config/config.yaml" <<'EOF'
version: 1
log:
  level: info
  color: never
repo:
  root: ~/src
proxy:
  default_profile: local
  profiles:
    local:
      http_proxy: http://127.0.0.1:7890
      https_proxy: http://127.0.0.1:7890
      no_proxy: 127.0.0.1,localhost,10.0.0.0/8
    corp:
      http_proxy: http://proxy.example.com:8123
      https_proxy: http://proxy.example.com:8123
      no_proxy: 127.0.0.1,localhost,.example.com
    secret:
      http_proxy: http://user:pw@proxy.example:8080
      https_proxy: http://user:pw@proxy.example:8080
tool:
  extra_path:
    - ~/.local/bin
EOF
out="$("$BIN" proxy list)"
assert_contains "proxy list 列出 local" "local" "$out"
assert_contains "proxy list 列出 corp" "corp" "$out"
out="$("$BIN" proxy status)"
assert_contains "默认 profile 生效" "config profile local" "$out"
out="$("$BIN" proxy use corp 2>"$WORK/proxy-use.err")"
assert_eq "设置默认 profile 只输出一行" "默认代理 profile 已设为：corp（当前终端生效请运行 startproxy）" "$out"
assert_eq "use 不再打印 shell hook 提示" "" "$(cat "$WORK/proxy-use.err")"
# shell 里已有的代理变量默认不罗列（看着像噪音），-v 才展开。
out="$(HTTP_PROXY=http://smoke-shell.invalid:1 "$BIN" proxy status)"
assert_not_contains "status 默认不列 shell 里的代理变量" "当前 shell 已存在的代理变量" "$out"
out="$(HTTP_PROXY=http://smoke-shell.invalid:1 "$BIN" proxy status -v)"
assert_contains "status -v 才列 shell 里的代理变量" "http://smoke-shell.invalid:1" "$out"
out="$("$BIN" proxy env)"
assert_contains "env 输出 export" "export HTTP_PROXY='http://proxy.example.com:8123'" "$out"
out="$("$BIN" proxy env)"
assert_contains "env 同时输出小写变量" "export http_proxy=" "$out"
out="$("$BIN" proxy status)"
"$BIN" proxy use secret >/dev/null 2>&1
assert_contains "凭据被脱敏" "***@proxy.example:8080" "$("$BIN" proxy status)"
assert_not_contains "凭据未泄漏" "user:pw" "$out"
out="$("$BIN" proxy env --off)"
assert_contains "off 输出清除语句" "unset HTTP_PROXY" "$out"
out="$("$BIN" proxy env --shell fish --profile local)"
assert_contains "fish 渲染" "set -gx HTTP_PROXY" "$out"
out="$("$BIN" proxy env --shell json --profile local)"
assert_contains "json 渲染" '"HTTPS_PROXY"' "$out"
out="$("$BIN" proxy add smoke --http http://127.0.0.1:7890 --https http://127.0.0.1:7890)"
assert_contains "proxy add 默认写入配置" "已写入" "$out"
assert_contains "proxy add 写入配置文件" "http_proxy: http://127.0.0.1:7890" "$(cat "$WORK/config/config.yaml")"
out="$("$BIN" proxy add smoke-preview --http http://127.0.0.1:7890 --https http://127.0.0.1:7890 --dry-run)"
assert_contains "proxy add --dry-run 只打印片段" "http_proxy: http://127.0.0.1:7890" "$out"
assert_not_contains "proxy add --dry-run 不写配置" "smoke-preview" "$(cat "$WORK/config/config.yaml")"

step "shell 片段与受管块"
printf '# 用户自己的配置\nexport EDITOR=vim\n' > "$WORK/home/.bashrc"
REAL_RC_BEFORE="$(cat "$WORK/home/.bashrc")"
out="$("$BIN" shell init bash)"
assert_contains "shell init 含包装函数" "command bs \"\$@\"" "$out"
assert_contains "包装函数只对被拦截的调用置位 hook" "BS_SHELL_HOOK=1 command bs" "$out"
assert_contains "shell init 含 startproxy" "startproxy()" "$out"
out="$("$BIN" shell init bash)"
assert_contains "shell init 含 stopproxy" "stopproxy()" "$out"
assert_contains "startproxy 调底层 env 渲染" "command bs proxy env" "$out"
assert_not_contains "shell init 不再拦截代理命令" "proxy.on" "$out"
out="$(PATH="$(dirname "$BIN"):$PATH" bash -c 'eval "$(bs shell init bash)" >/dev/null; startproxy; printf "%s" "${HTTPS_PROXY:-}"')"
assert_contains "startproxy 实际导出默认 profile" "proxy.example:8080" "$out"
out="$(PATH="$(dirname "$BIN"):$PATH" bash -c 'eval "$(bs shell init bash)" >/dev/null; export HTTPS_PROXY=leak; stopproxy; printf "%s" "${HTTPS_PROXY:-}"')"
assert_eq "stopproxy 实际清除当前 shell 变量" "" "$out"
out="$(PATH="$(dirname "$BIN"):$PATH" bash -c 'eval "$(bs shell init bash)" >/dev/null; startproxy corp; printf "%s" "${HTTPS_PROXY:-}"')"
assert_contains "startproxy <profile> 临时指定 profile" "proxy.example.com:8123" "$out"
"$BIN" shell install --shell bash --rc "$WORK/home/.bashrc" >/dev/null
out="$(cat "$WORK/home/.bashrc")"
assert_contains "受管块起始标记" "# >>> bootstrap (managed by 'bs shell install') >>>" "$out"
assert_contains "受管块 eval 行" 'eval "$(bs shell init bash)"' "$out"
assert_contains "用户原有内容保留" "export EDITOR=vim" "$out"
assert_eq "受管块只有一份" "1" "$(grep -c '>>> bootstrap' "$WORK/home/.bashrc")"
before="$(stat -c %Y "$WORK/home/.bashrc" 2>/dev/null || stat -f %m "$WORK/home/.bashrc")"
sleep 1
out="$("$BIN" shell install --shell bash --rc "$WORK/home/.bashrc")"
assert_contains "重复 install 幂等" "已是最新" "$out"
after="$(stat -c %Y "$WORK/home/.bashrc" 2>/dev/null || stat -f %m "$WORK/home/.bashrc")"
assert_eq "重复 install 未修改文件" "$before" "$after"
out="$("$BIN" shell status --shell bash --rc "$WORK/home/.bashrc")"
assert_contains "status 报告已安装" "已安装且为最新" "$out"
out="$("$BIN" shell uninstall --shell bash --rc "$WORK/home/.bashrc")"
assert_contains "uninstall 移除受管块" "已从" "$out"
out="$(cat "$WORK/home/.bashrc")"
assert_eq "uninstall 后内容与原始一致" "$REAL_RC_BEFORE" "$out"
assert_not_contains "uninstall 后无标记" ">>> bootstrap" "$out"

step "PATH 装配"
out="$("$BIN" env path)"
assert_contains "env path 输出 PATH export" "export PATH=" "$out"
assert_contains "env path 包含 extra_path" ".local/bin" "$out"
out="$("$BIN" env path --shell fish)"
assert_contains "fish PATH 渲染" "set -gx PATH" "$out"
out="$("$BIN" env show)"
assert_contains "env show 列出条目" "tool.extra_path" "$out"
out="$("$BIN" env export)"
assert_contains "env export 同时含 PATH 与代理" "export PATH=" "$out"

step "仓库计划（dry-run，无网络无写入）"
out="$("$BIN" repo root)"
assert_contains "repo root 默认 ~/src" "$WORK/home/src" "$out"
# 根目录不存在时，sync 应报告"前置条件"（退出码 4）并指向下一步，而不是一般失败
set +e
out="$("$BIN" repo sync 2>&1)"
code=$?
set -e
assert_eq "repo sync 缺根目录退出码为 4" "4" "$code"
assert_contains "repo sync 提示下一步" "bs repo get" "$out"

out="$("$BIN" repo get kingfs/Bootstrap --dry-run 2>&1)"
assert_contains "dry-run 显示 clone" "github.com/kingfs/Bootstrap" "$out"
assert_contains "dry-run 打印将执行的命令" "git clone" "$out"
assert_contains "dry-run 状态为 planned 而非 cloned" "planned" "$out"
assert_missing "dry-run 不创建目录" "$WORK/home/src"
out="$("$BIN" repo get kingfs/Bootstrap --dry-run --ref develop --depth 1 2>&1)"
assert_contains "dry-run 支持 --ref" "--branch develop" "$out"
out="$("$BIN" repo list)"
assert_contains "空根目录不报错" "暂未发现仓库" "$out"

# scan 的发现规则：只认 .git 目录（主检出）；worktree/submodule 的 .git 是 gitdir 文件，
# 既不进索引也不再往下扫。这里用假目录/假 gitdir 文件构造，不依赖 git 与网络；
# 站点名刻意用独立命名空间，避免和后面"被掐断的 clone"那步的路径撞车。
SCANROOT="$WORK/home/src/scanfx.test/team"
mkdir -p "$SCANROOT/primary/.git/worktrees/pr1" "$SCANROOT/second/.git"
# worktree 与 submodule 都可能以"同级目录"的形式出现（用户在仓库旁开的 worktree 就是这样）
mkdir -p "$SCANROOT/primary-wt" "$SCANROOT/legacy-sub"
printf 'gitdir: %s\n' "$SCANROOT/primary/.git/worktrees/pr1" > "$SCANROOT/primary-wt/.git"
printf 'gitdir: %s\n' "$SCANROOT/primary/.git/modules/legacy-sub" > "$SCANROOT/legacy-sub/.git"
out="$("$BIN" repo scan)"
assert_contains "scan 只收录主检出" "已扫描 2 个仓库" "$out"
out="$("$BIN" repo list)"
assert_contains "scan 收录主检出" "$SCANROOT/primary" "$out"
assert_not_contains "worktree 不进索引" "primary-wt" "$out"
assert_not_contains "submodule 不进索引" "legacy-sub" "$out"

# cd 必须接受与 get 相同的写法（用户刚 get 完手里就是那条 URL）。
out="$("$BIN" repo cd scanfx.test/team/primary)"
assert_contains "repo cd 接受 host/owner/repo" "$SCANROOT/primary" "$out"
out="$("$BIN" repo cd primary)"
assert_contains "repo cd 接受目录名" "$SCANROOT/primary" "$out"
code=0; out="$("$BIN" repo cd nope.test/team/missing 2>&1)" || code=$?
assert_eq "repo cd 未找到退出码 1" "1" "$code"
assert_contains "repo cd 未找到给出下一步" "bs repo get" "$out"

# get 成功后立刻写索引：这里用一个假 git 把已有仓库判成"脏工作区 → 跳过 pull"，
# 仓库仍然在本地，索引里就必须有它——否则紧接着的 cd 会报"未在索引中找到"。
GETBIN="$WORK/getbin"
mkdir -p "$GETBIN"
cat > "$GETBIN/git" <<'EOF'
#!/bin/sh
case "$*" in
  *"status --porcelain"*) echo " M main.go" ;;
esac
exit 0
EOF
chmod +x "$GETBIN/git"
DIRTYREPO="$WORK/home/src/getfx.test/team/dirty"
mkdir -p "$DIRTYREPO/.git"
code=0; out="$(PATH="$GETBIN:$PATH" "$BIN" repo get getfx.test/team/dirty 2>&1)" || code=$?
assert_eq "脏工作区上 get 不算失败" "0" "$code"
assert_contains "脏工作区上 get 说明跳过原因" "未提交改动" "$out"
out="$("$BIN" repo cd getfx.test/team/dirty)"
assert_contains "get 后无需 scan 即可 cd" "$DIRTYREPO" "$out"

# 包装函数（受管块里与二进制同名的 bs 函数）必须真的能改当前 shell 的目录——
# 子进程改不了父 shell 的 cwd，这是 `repo cd` / `repo get --cd` 唯一的实现方式。
# 这里用真的 bash 加载 `bs shell init bash` 的输出，再在子 shell 里观察 pwd。
BINDIR="$WORK/bin"
mkdir -p "$BINDIR"
ln -sf "$(cd "$(dirname "$BIN")" && pwd)/$(basename "$BIN")" "$BINDIR/bs"
SNIPPET="$("$BIN" shell init bash)"
out="$(SNIPPET="$SNIPPET" PATH="$BINDIR:$PATH" bash -c '
  eval "$SNIPPET"
  cd /
  bs repo cd scanfx.test/team/primary
  pwd
')"
assert_contains "包装函数让 repo cd 真正切换目录" "$SCANROOT/primary" "$out"

# get --cd：stdout 只留目标路径（被包装函数消费），表格必须走 stderr。
CDERR="$WORK/repo-cd.err"
out="$(SNIPPET="$SNIPPET" PATH="$GETBIN:$BINDIR:$PATH" CDERR="$CDERR" bash -c '
  eval "$SNIPPET"
  cd /
  bs repo get getfx.test/team/dirty --cd 2>"$CDERR"
  pwd
')"
assert_contains "包装函数让 get --cd 真正切换目录" "$DIRTYREPO" "$out"
assert_contains "get --cd 的人读输出走 stderr" "未提交改动" "$(cat "$CDERR")"

# 没装包装函数时（直接跑真二进制）不能假装切换成功，必须说清原因与下一步。
code=0; out="$(PATH="$GETBIN:$PATH" "$BIN" repo get getfx.test/team/dirty --cd 2>&1)" || code=$?
assert_eq "没装包装函数时 --cd 仍成功" "0" "$code"
assert_contains "没装包装函数时 --cd 说明原因" "bs shell install" "$out"

step "仓库合并（repo merge）"
MERGETO="$WORK/merge/primary"
MERGEFROM="$WORK/merge/secondary"
MERGESRC="$MERGEFROM/github.com/team/repo"
mkdir -p "$MERGESRC/.git"
printf 'from\n' > "$MERGESRC/README.md"
out="$("$BIN" repo merge --to "$MERGETO" --from "$MERGEFROM" --depth 3 --dry-run 2>&1)"
assert_contains "merge dry-run 显示迁移计划" "move" "$out"
assert_contains "merge dry-run 列出源仓库" "$MERGESRC" "$out"
assert_missing "merge dry-run 不创建目标" "$MERGETO"
out="$("$BIN" repo merge --to "$MERGETO" --from "$MERGEFROM" --depth 3 --yes 2>&1)"
assert_contains "merge 执行迁移" "moved" "$out"
assert_contains "merge 后目标内容正确" "from" "$(cat "$MERGETO/github.com/team/repo/README.md")"
assert_missing "merge 后源仓库不存在" "$MERGESRC"

step "工具清单与安装计划"
out="$("$BIN" tool manifest validate 2>&1)"
assert_contains "内置清单通过校验" "清单校验通过" "$out"
out="$("$BIN" tool manifest validate --os darwin 2>&1)"
assert_contains "macOS 清单通过校验" "清单校验通过" "$out"
out="$("$BIN" tool manifest validate --os windows 2>&1)"
assert_contains "Windows 清单通过校验" "清单校验通过" "$out"
out="$("$BIN" tool manifest path)"
assert_contains "清单来源含内置 common.yaml" "common.yaml" "$out"
out="$("$BIN" tool list --no-probe)"
assert_contains "列表含 git" "git" "$out"
assert_contains "列表含 uv" "uv" "$out"
assert_contains "列表含 profile 里的 rustup" "rustup" "$out"
# nvm 用 verify.file 探测：这条只做 LookPath/文件判断，不会执行任何命令
out="$("$BIN" tool info nvm --json)"
assert_contains "tool info 输出单个对象" '"id": "nvm"' "$out"
out="$("$BIN" tool search ripgrep)"
assert_contains "搜索命中 ripgrep" "ripgrep" "$out"
assert_not_contains "搜索结果排除无关条目" "tmux" "$out"

# 计划与干跑必须是只读的：看得到步骤，且磁盘上不留任何东西。
out="$("$BIN" tool plan --profile golang --dry-run 2>&1)"
assert_contains "计划包含 go 版本管理器 g" "g" "$out"
assert_contains "计划说明不会执行" "只展示计划" "$out"

# 多个套装取并集并去重：golang extends base，同一个工具只能出现一次。
# 这里用 JSON 数一遍 tool_id，避免被人看的表格排版干扰。
out="$("$BIN" tool plan --profile base --profile golang --dry-run --json 2>/dev/null)"
# 每个 Step 的 detection 里也有一个 tool_id，所以数 Step 独有的 name 字段更准确。
count="$(printf '%s' "$out" | grep -oF '"name": "g (Go version manager)"' | wc -l | tr -d ' ' || true)"
assert_eq "多套装并集里 g 只出现一次" "1" "$count"
out="$("$BIN" tool plan --profile base,golang --dry-run 2>&1)"
assert_contains "逗号分隔的多套装同样可用" "只展示计划" "$out"

# 选择条件写错必须是用法错误（退出码 2），而不是含含糊糊的 1
# （set -e 下必须先吞掉非 0 状态，否则脚本自己就退出了）
code=0; out="$("$BIN" tool plan --profile nosuch 2>&1)" || code=$?
assert_eq "未知 profile 退出码 2" "2" "$code"
assert_contains "未知 profile 提示可用值" "not found" "$out"

# manifest show 不带 --json 也要有输出（曾静默返回 0）
out="$("$BIN" tool manifest show git 2>&1)"
assert_contains "manifest show 默认输出 YAML" "id: git" "$out"

# 方法链全不可用时，install 不能返回 0（fnm 只有 brew/cargo/release，沙箱里都没装）
code=0; out="$(env PATH=/usr/bin:/bin "$BIN" tool install fnm --yes 2>&1)" || code=$?
assert_eq "方法链全不可用退出码 4" "4" "$code"
assert_contains "方法链全不可用给出原因" "no usable install method" "$out"
assert_missing "计划不创建安装目标" "$WORK/home/.local/bin/g"
assert_missing "计划不创建 go install 目录" "$WORK/home/go"
out="$("$BIN" tool install --profile golang --dry-run 2>&1)"
assert_not_contains "干跑不执行安装命令" "正在安装" "$out"

# -i（交互勾选）在非交互环境里必须明确拒绝（退出码 5），不能静默退化成"全都装"
code=0; out="$("$BIN" tool install -i --dry-run 2>&1)" || code=$?
assert_eq "-i 非交互退出码 5" "5" "$code"
assert_contains "-i 非交互提示需要终端" "需要终端" "$out"
# -i 与点名工具同时给是用法错误（退出码 2），避免"我点名的被勾掉了"
code=0; out="$("$BIN" tool install -i ripgrep 2>&1)" || code=$?
assert_eq "-i 与工具名冲突退出码 2" "2" "$code"
assert_contains "-i 与工具名冲突说清原因" "不能与显式工具名同时使用" "$out"

# 下载缓存是"跨次运行稳定"的目录，但计划/干跑都不该把它建出来（dry-run 零写入）。
assert_missing "tool plan 不创建下载缓存" "$WORK/cache/downloads"
out="$("$BIN" tool plan --profile base --dry-run 2>&1 || true)"
assert_missing "tool plan --dry-run 不创建下载缓存" "$WORK/cache/downloads"

step "配置读写（bs config get|set|keys）"
# 单独一个沙箱：这一节会改配置，不能影响后面各节的断言。
CFGHOME="$WORK/cfghome"
mkdir -p "$CFGHOME"
cfgenv() {
  env HOME="$CFGHOME" BS_CONFIG_HOME="$CFGHOME/.config/bootstrap" \
      BS_STATE_HOME="$CFGHOME/.local/state/bootstrap" BS_CACHE_HOME="$CFGHOME/.cache/bootstrap" \
      NO_COLOR=1 "$@"
}
out="$(cfgenv "$BIN" config init)"
assert_contains "配置节：先生成默认配置" "已生成" "$out"
out="$(cfgenv "$BIN" config get ui.confirm)"
assert_eq "config get 标量" "true" "$out"
out="$(cfgenv "$BIN" config get repo.root)"
assert_contains "config get 显示运行时自动检测的仓库根" "$CFGHOME/src" "$out"
out="$(cfgenv "$BIN" config get repo.hosts)"
assert_contains "config get 列表输出 YAML" "- github.com" "$out"
out="$(cfgenv "$BIN" config keys)"
assert_contains "config keys 列出可写键" "timeouts.download" "$out"

# 拼错的键要给出候选，而不是只说"不认识"
code=0; out="$(cfgenv "$BIN" config get ui.confrim 2>&1)" || code=$?
if [ "$code" -ne 0 ]; then ok "未知键退出码非 0（${code}）"; else bad "未知键返回了 0"; fi
assert_contains "未知键给出候选" "ui.confirm" "$out"

# 类型由默认配置推断：写错类型必须**在写入前**被拦住
CFGFILE="$CFGHOME/.config/bootstrap/config.yaml"
before="$(cat "$CFGFILE")"
code=0; out="$(cfgenv "$BIN" config set repo.clone.depth deep 2>&1)" || code=$?
if [ "$code" -ne 0 ]; then ok "非法值退出码非 0（${code}）"; else bad "非法值返回了 0"; fi
assert_contains "非法值说明期望类型" "期望整数" "$out"
assert_eq "非法值不改动配置文件" "$before" "$(cat "$CFGFILE")"

# 正常写入：注释与顺序都保留
out="$(cfgenv "$BIN" config set log.level debug)"
assert_contains "写入回显键与值" "已写入 log.level = debug" "$out"
assert_contains "写入留下备份" "备份：" "$out"
assert_contains "配置文件仍带说明头" "Bootstrap (bs) 配置文件" "$(cat "$CFGFILE")"
assert_eq "写入后生效" "debug" "$(cfgenv "$BIN" config get log.level)"
out="$(cfgenv "$BIN" config set ui.confirm false)"
out="$(cfgenv "$BIN" config get ui.confirm)"
assert_eq "写入布尔值" "false" "$out"

# 干跑零写入
before="$(cat "$CFGFILE")"
out="$(cfgenv "$BIN" config set log.level warn --dry-run)"
assert_contains "set 干跑标注" "[dry-run]" "$out"
assert_eq "set 干跑不写文件" "$before" "$(cat "$CFGFILE")"

# unset 回到默认值
out="$(cfgenv "$BIN" config set ui.confirm --unset)"
assert_contains "unset 报告删除" "已删除 ui.confirm" "$out"
assert_eq "unset 后回到默认值" "true" "$(cfgenv "$BIN" config get ui.confirm)"

# 用假编辑器验证 edit 的正反两条路：合法修改通过校验，写坏了报错但**不回滚**用户的手改
cat > "$WORK/editor-ok.sh" <<'SH'
#!/bin/sh
printf 'version: 1\nlog:\n  level: warn\n' > "$1"
SH
cat > "$WORK/editor-bad.sh" <<'SH'
#!/bin/sh
printf 'version: 1\nlog:\n  level: bogus\n' > "$1"
SH
chmod +x "$WORK/editor-ok.sh" "$WORK/editor-bad.sh"
out="$(cfgenv env EDITOR="$WORK/editor-ok.sh" "$BIN" --interactive config edit 2>&1)"
assert_contains "config edit 合法修改通过校验" "配置合法" "$out"
assert_contains "config edit 之前留了备份" "改前备份" "$out"
code=0; out="$(cfgenv env EDITOR="$WORK/editor-bad.sh" "$BIN" --interactive config edit 2>&1)" || code=$?
assert_eq "config edit 校验失败退出码 4" "4" "$code"
assert_contains "config edit 指明配置问题" "log.level" "$out"
assert_contains "config edit 不回滚用户的手改" "level: bogus" "$(cat "$CFGFILE")"

# 没有终端时拒绝跑编辑器，而且不留下任何痕迹
EDITORHOME="$WORK/editorhome"
mkdir -p "$EDITORHOME"
code=0; out="$(env HOME="$EDITORHOME" BS_CONFIG_HOME="$EDITORHOME/.config/bootstrap" \
    BS_STATE_HOME="$EDITORHOME/.local/state/bootstrap" BS_CACHE_HOME="$EDITORHOME/.cache/bootstrap" \
    NO_COLOR=1 "$BIN" config edit 2>&1)" || code=$?
assert_eq "config edit 非交互退出码 5" "5" "$code"
assert_missing "被拒绝的 config edit 不生成配置" "$EDITORHOME/.config/bootstrap/config.yaml"

step "清单：M5 按 stack 补齐的条目"
out="$("$BIN" tool list --stack java)"
assert_contains "java 栈有 JDK" "openjdk" "$out"
assert_contains "java 栈有 Maven" "maven" "$out"
out="$("$BIN" tool list --stack cpp)"
for t in ccache clang-format clangd meson mold; do
  assert_contains "cpp 栈有 $t" "$t" "$out"
done
out="$("$BIN" tool list --stack containers)"
for t in podman skopeo dive lazydocker hadolint; do
  assert_contains "containers 栈有 $t" "$t" "$out"
done
out="$("$BIN" tool list --stack agent)"
for t in gemini-cli qwen-code opencode crush aider; do
  assert_contains "agent 栈有 $t" "$t" "$out"
done
# profile 引用必须闭合（清单校验会一次性报出缺失的 id / extends / stack 拼写）
out="$("$BIN" tool manifest validate --os linux)"
assert_contains "新增条目后 linux 清单仍合法" "清单校验通过" "$out"
out="$("$BIN" tool manifest validate --os darwin)"
assert_contains "新增条目后 darwin 清单仍合法" "清单校验通过" "$out"
# 离线预览要能看到新 profile 的解析结果（不发网络、不执行）
out="$("$BIN" tool plan --profile java 2>&1)"
assert_contains "java profile 能预览" "maven" "$out"
out="$("$BIN" tool plan --profile rust-dev 2>&1)"
assert_contains "rust-dev profile 能预览" "cargo-nextest" "$out"
out="$("$BIN" tool plan --profile containers 2>&1)"
assert_contains "containers profile 里的 release 条目能预览" "lazydocker" "$out"
# 直链模式（params.url）：kubectl 版本来自 stable.txt，gradle 是整包 + 软链
out="$("$BIN" tool plan --profile infra 2>&1)"
assert_contains "infra profile 含 kubectl（直链）" "kubectl" "$out"
out="$("$BIN" tool plan --profile java 2>&1)"
assert_contains "java profile 含 gradle（直链整包）" "gradle" "$out"
# PATH 必须清空：CI 的 runner（ubuntu/macOS 都是）预装了 kubectl，
# 那样计划会显示"已安装/跳过"，占位版本压根不出现——这条断言测的是"不联网解析版本"，
# 不该被宿主装了什么左右。
mkdir -p "$WORK/empty-path"
out="$(env PATH="$WORK/empty-path" "$BIN" tool plan kubectl --dry-run 2>&1)"
assert_contains "直链干跑显示占位版本（不联网解析）" "<latest>" "$out"

step "装完立刻可见（探测缓存要跟着更新）"
# 计划阶段的探测会把"还没装"写进 probe.json；如果装完不更新缓存，
# 接下来一整个 TTL 周期里 `tool list --installed` 都会显示 missing。
# 这里用一个假的 uv 来"安装"：uv tool install <pkg> 会在 ~/.local/bin 放一个二进制。
CACHEHOME="$WORK/cachehome"
mkdir -p "$CACHEHOME/bin" "$CACHEHOME/.local/bin"
cat > "$CACHEHOME/bin/uv" <<'FAKEUV'
#!/bin/sh
# 只认 `uv tool install <pkg>`：把 <pkg> 变成一个会打印版本的假二进制。
mkdir -p "$HOME/.local/bin"
case "$1 $2" in
  "tool install")
    cat > "$HOME/.local/bin/$3" <<'INNER'
#!/bin/sh
echo "ruff 99.0.0"
INNER
    chmod +x "$HOME/.local/bin/$3"
    ;;
  "tool uninstall")
    rm -f "$HOME/.local/bin/$3"
    ;;
esac
exit 0
FAKEUV
chmod +x "$CACHEHOME/bin/uv"
upenv() { env HOME="$CACHEHOME" PATH="$CACHEHOME/bin:/usr/bin:/bin" NO_COLOR=1 "$@"; }
out="$(upenv "$BIN" tool install ruff --via uvpm --yes 2>&1)"
assert_contains "用假的 uv 装 ruff" "完成" "$out"
out="$(upenv "$BIN" tool list --installed)"
assert_contains "装完不带 --refresh 也能看到 ruff" "ruff" "$out"
assert_contains "装完看到的是刚装上的版本" "99.0.0" "$out"
# 反向：卸载后不能还留着"已安装"（release 装不了卸载，所以走 manager 的 uninstall 路径）
out="$(upenv "$BIN" tool uninstall ruff --via uvpm --yes 2>&1)"
assert_contains "卸载走的是 uvpm" "uvpm" "$out"
out="$(upenv "$BIN" tool list --installed)"
assert_not_contains "卸完立刻就不再显示 ruff" "ruff" "$out"

step "GitHub 镜像前缀（不联网，只验接线）"
# 两个变量都要真的被用上：把前缀指到一个必然连不上的本地端口，
# 报错里出现的是**镜像地址**而不是 api.github.com，说明接线通了（不产生外网请求）。
code=0
out="$(env BS_GITHUB_API="http://127.0.0.1:1/api" BS_GITHUB_ASSET_BASE="http://127.0.0.1:1/gh" \
  "$BIN" self-update --check 2>&1)" || code=$?
if [ "$code" -ne 0 ]; then ok "镜像不可用时明确失败（退出码 ${code}）"; else bad "镜像不可用却成功了"; fi
assert_contains "自更新走的是 BS_GITHUB_API 指的前缀" "127.0.0.1:1" "$out"
assert_not_contains "没有偷偷去连 api.github.com" "api.github.com" "$out"
# 只给 ASSET_BASE：API 保持默认，不许"给了下载前缀就把 API 也指过去"。
# 这条**由单测锁定**：internal/app 的 TestApplyGitHubMirror 直接断言 APIBaseURL 仍是默认值。
# 这里曾经再断言一次"self-update --check 的报错里出现 api.github.com"，那有两个毛病：
# 它真的发了一次外网请求（冒烟测试的规矩是不联网），而且依赖"仓库还没有 Release"这个状态
# ——v0.1.0 一发布，--check 就会成功返回，那条断言就随仓库状态漂移了。

step "工具升级（--all）"
# 造一台"装了旧版 go"的机器：verify.min_version 要求 1.22，假二进制报 1.20.1。
# PATH 收敛成"假 bin + /usr/bin:/bin"，让候选集合稳定；探测全是本地命令，不发网络。
UPHOME="$WORK/uphome"
FAKEBIN="$WORK/fakebin"
mkdir -p "$UPHOME" "$FAKEBIN"
printf '#!/bin/sh\necho "go version go1.20.1 linux/amd64"\n' > "$FAKEBIN/go"
# 版本管理器 g 也要在 PATH 里：否则 golang 的 manager 方式不可用，只剩 apt，
# 而 apt 的"升级"按设计是 unsupported（§7.6）——那样这条断言测的就不是升级计划了。
printf '#!/bin/sh\necho "1.8.0"\n' > "$FAKEBIN/g"
# 一个 release 方式的可升级工具（Linux 上它的首选就是 release）：验证批量升级
# 会把 release 类工具真的排进计划，而不是只在列表里显示 outdated。
printf '#!/bin/sh\necho "Version: 0.1.0"\n' > "$FAKEBIN/lazydocker"
chmod +x "$FAKEBIN/go" "$FAKEBIN/g" "$FAKEBIN/lazydocker"
upenv() {
  env HOME="$UPHOME" BS_CONFIG_HOME="$UPHOME/.config/bootstrap" \
      BS_STATE_HOME="$UPHOME/.local/state/bootstrap" BS_CACHE_HOME="$UPHOME/.cache/bootstrap" \
      PATH="$FAKEBIN:/usr/bin:/bin" NO_COLOR=1 "$@"
}
out="$(upenv "$BIN" tool list --outdated)"
assert_contains "--outdated 挑出版本落后的工具" "golang" "$out"
assert_contains "--outdated 说明差距" "1.20.1" "$out"
# --all 走的是"已安装"集合（含 outdated，也含本来就新的），做的是升级计划
out="$(upenv "$BIN" tool upgrade --all --dry-run 2>&1)"
# 两个代表：golang 走版本管理器（manager:g），lazydocker 走 release。
assert_contains "upgrade --all 把 manager 类工具排进计划" "golang" "$out"
assert_contains "upgrade --all 把 release 类工具排进计划" "lazydocker" "$out"
assert_contains "upgrade --all 标注干跑" "dry-run" "$out"
assert_contains "upgrade --all 说明跳过的部分" "跳过" "$out"
# 系统包管理器管理的那些（apt/dnf…）按设计不升级：列为跳过，不算失败
UPHOME_EMPTY="$WORK/upempty"
mkdir -p "$UPHOME_EMPTY" "$WORK/empty-path"
code=0
out="$(env HOME="$UPHOME_EMPTY" BS_CONFIG_HOME="$UPHOME_EMPTY/.config/bootstrap" \
    BS_STATE_HOME="$UPHOME_EMPTY/.local/state/bootstrap" BS_CACHE_HOME="$UPHOME_EMPTY/.cache/bootstrap" \
    PATH="$WORK/empty-path" NO_COLOR=1 "$BIN" tool upgrade --all 2>&1)" || code=$?
assert_eq "没装任何工具时 upgrade --all 退出码 0" "0" "$code"
assert_contains "没装任何工具时说明原因" "没有已安装的工具" "$out"
code=0; out="$(upenv "$BIN" tool upgrade --all golang 2>&1)" || code=$?
assert_eq "upgrade --all 与工具名冲突退出码 2" "2" "$code"

step "体检"
set +e
out="$("$BIN" doctor)"
code=$?
set -e
assert_contains "doctor 输出平台信息" "platform" "$out"
assert_contains "doctor 检查 git" "git" "$out"
if [ "$code" -eq 0 ] || [ "$code" -eq 4 ]; then ok "doctor 退出码合理（${code}）"; else bad "doctor 退出码异常：$code"; fi

step "体检修复（bs doctor --fix）"
# 用一个全新的沙箱 HOME：doctor --fix 会建配置/仓库根/rc 受管块，必须与前面的断言互不干扰。
FIXHOME="$WORK/fixhome"
mkdir -p "$FIXHOME"
printf '# 我自己的 rc\n' > "$FIXHOME/.bashrc"
fixenv() {
  env HOME="$FIXHOME" BS_CONFIG_HOME="$FIXHOME/.config/bootstrap" \
      BS_STATE_HOME="$FIXHOME/.local/state/bootstrap" BS_CACHE_HOME="$FIXHOME/.cache/bootstrap" \
      NO_COLOR=1 "$@"
}
# 没同意：退出码 5，且一个文件都不许建
code=0; out="$(fixenv "$BIN" doctor --fix 2>&1)" || code=$?
assert_eq "doctor --fix 缺 --yes 退出码 5" "5" "$code"
assert_missing "没同意不生成配置" "$FIXHOME/.config/bootstrap/config.yaml"
assert_missing "没同意不建仓库根" "$FIXHOME/src"
assert_eq "没同意不改 rc 内容" "# 我自己的 rc" "$(cat "$FIXHOME/.bashrc")"

# 干跑：列计划、不动手
out="$(fixenv "$BIN" doctor --fix --dry-run 2>&1)"
assert_contains "doctor --fix 干跑列出计划" "可自动修复" "$out"
assert_contains "doctor --fix 干跑标注不执行" "不会被执行" "$out"
assert_missing "doctor --fix 干跑不生成配置" "$FIXHOME/.config/bootstrap/config.yaml"

# 真修：配置 + 仓库根 + rc 受管块，且原有 rc 内容保留、留下备份
code=0; out="$(fixenv "$BIN" doctor --fix --yes 2>&1)" || code=$?
assert_eq "doctor --fix --yes 退出码 0" "0" "$code"
assert_exists "doctor --fix 生成配置" "$FIXHOME/.config/bootstrap/config.yaml"
assert_exists "doctor --fix 建仓库根" "$FIXHOME/src"
assert_contains "doctor --fix 保留原有 rc" "# 我自己的 rc" "$(cat "$FIXHOME/.bashrc")"
assert_contains "doctor --fix 写入受管块" ">>> bootstrap" "$(cat "$FIXHOME/.bashrc")"
if ls "$FIXHOME"/.bashrc.bs-backup.* >/dev/null 2>&1; then ok "doctor --fix 留下 rc 备份"; else bad "doctor --fix 没有备份 rc"; fi
assert_contains "doctor --fix 复查受管块为 ok" "已安装且为最新" "$out"

step "新机器一把梭（bs init）"
# 干跑必须是只读的：计划要看得到，但一个文件都不能落。
out="$("$BIN" init --dry-run --yes --tools ripgrep 2>&1)"
assert_contains "init 干跑展示环境概览" "系统" "$out"
assert_contains "init 干跑标注不会执行" "dry-run" "$out"
assert_contains "init 干跑列出待处理工具" "ripgrep" "$out"
# 配置缺失时，干跑要"报告会生成"但**不**真的生成。
out="$(BS_CONFIG_HOME="$WORK/freshcfg" "$BIN" init --dry-run --yes --tools ripgrep 2>&1)"
assert_contains "init 干跑说明会生成配置文件" "会生成配置文件" "$out"
assert_missing "init 干跑不真的生成配置" "$WORK/freshcfg/config.yaml"
assert_missing "init 干跑不装东西" "$WORK/home/.local/bin/ripgrep"
assert_missing "init 干跑不碰 rc" "$WORK/home/.bashrc.init-test"

# --no-tools：只做准备（生成配置），一个工具都不装——不想让 init 顺手装一堆软件时用
code=0; out="$(BS_CONFIG_HOME="$WORK/notoolscfg" "$BIN" init --no-tools --yes --no-shell 2>&1)" || code=$?
assert_eq "init --no-tools 退出码 0" "0" "$code"
assert_contains "init --no-tools 说明跳过了工具安装" "已跳过工具安装" "$out"
assert_contains "init --no-tools 指出想装时敲什么" "bs tool install" "$out"
assert_exists "init --no-tools 仍然生成配置" "$WORK/notoolscfg/config.yaml"
assert_missing "init --no-tools 一个工具都不装" "$WORK/home/.local/bin/ripgrep"
code=0; out="$("$BIN" init --no-tools --tools ripgrep --yes 2>&1)" || code=$?
assert_eq "init --no-tools 与 --tools 互斥" "2" "$code"

# 非交互 + 没有 --yes：必须拒绝（退出码 5），绝不能阻塞等输入
code=0; out="$("$BIN" init 2>&1)" || code=$?
assert_eq "init 缺 --yes 退出码 5" "5" "$code"
assert_contains "init 缺 --yes 提示怎么办" "--yes" "$out"
code=0; out="$("$BIN" init --tools ripgrep 2>&1)" || code=$?
assert_eq "init 指定工具仍需 --yes" "5" "$code"

# 矛盾参数属于用法错误
code=0; out="$("$BIN" init --with-shell --no-shell 2>&1)" || code=$?
assert_eq "init 矛盾参数退出码 2" "2" "$code"
code=0; out="$("$BIN" init --missing-only --profile golang 2>&1)" || code=$?
assert_eq "init 互斥选择退出码 2" "2" "$code"

step "自更新（bs self-update）"
# 不联网也必须先要同意：非交互 + 没有 --yes → 退出码 5，且一个请求都不发
code=0; out="$("$BIN" self-update 2>&1)" || code=$?
assert_eq "self-update 缺 --yes 退出码 5" "5" "$code"
assert_contains "self-update 缺 --yes 提示怎么办" "--yes" "$out"
assert_contains "self-update 帮助说明校验策略" "sha256" "$("$BIN" self-update --help)"

step "总时限（--timeout）"
# 用一个"慢命令"验证超时真的会掐断：这里借用 PATH 里的假 git（sleep 很久）。
FAKEBIN="$WORK/slowbin"
mkdir -p "$FAKEBIN"
cat > "$FAKEBIN/git" <<'EOF'
#!/bin/sh
sleep 30 & sleep 30
EOF
chmod +x "$FAKEBIN/git"
start=$(date +%s)
code=0; out="$(PATH="$FAKEBIN:$PATH" "$BIN" --timeout 500ms repo get kingfs/Bootstrap 2>&1)" || code=$?
elapsed=$(( $(date +%s) - start ))
assert_eq "--timeout 掐断后退出码 1" "1" "$code"
assert_contains "--timeout 说清是总时限" "超过总时限" "$out"
assert_contains "--timeout 报出生效的时长" "500ms" "$out"
if [ "$elapsed" -le 5 ]; then ok "超时后立即返回（${elapsed}s）"; else bad "超时后拖了 ${elapsed}s：进程树没停掉"; fi
assert_missing "被掐断的 clone 不留半个仓库" "$WORK/home/src/github.com/kingfs/Bootstrap"

step "补全脚本"
# cobra 自带补全，但要确认四种 shell 都真能产出脚本（不是空输出、不是报错）。
for sh in bash zsh fish powershell; do
  out="$("$BIN" completion "$sh" 2>&1)" || { bad "completion $sh 执行失败"; continue; }
  if [ -n "$out" ]; then ok "completion $sh 有输出（$(printf '%s' "$out" | wc -l) 行）"; else bad "completion $sh 输出为空"; fi
done
out="$("$BIN" completion zsh 2>&1)"
assert_contains "zsh 补全以 compdef 开头" "compdef _bs bs" "$out"

# 帮助里要说清"两种用法"并给出 install 入口（用户实测反馈：生成完不知道下一步该干什么）。
out="$("$BIN" completion --help 2>&1)"
assert_contains "completion 帮助含 install 用法" "bs completion install" "$out"
assert_contains "completion 帮助提到 shell.completion" "shell.completion" "$out"
out="$("$BIN" completion bash --help 2>&1)"
assert_contains "shell 子命令帮助指向 install" "bs completion install <shell>" "$out"

# install：dry-run 不落盘 → 真装（配置开关 + rc 受管块）→ 重复执行幂等。
COMP_RC="$WORK/home/.completion-rc"
"$BIN" completion install bash --rc "$COMP_RC" --dry-run >/dev/null
assert_missing "completion install --dry-run 不创建 rc" "$COMP_RC"
assert_eq "dry-run 未打开 shell.completion" "false" "$("$BIN" config get shell.completion)"
out="$("$BIN" completion install bash --rc "$COMP_RC" 2>/dev/null)"
assert_contains "install 汇报打开了开关" "shell.completion" "$out"
assert_eq "install 后 shell.completion 为 true" "true" "$("$BIN" config get shell.completion)"
out="$(cat "$COMP_RC")"
assert_contains "补全复用同一个受管块" "# >>> bootstrap (managed by 'bs shell install') >>>" "$out"
assert_eq "补全没有多写第二个受管块" "1" "$(grep -c '>>> bootstrap' "$COMP_RC")"
out="$("$BIN" shell init bash)"
assert_contains "shell init 渲染补全片段" "bs completion bash" "$out"
before="$(stat -c %Y "$COMP_RC" 2>/dev/null || stat -f %m "$COMP_RC")"
sleep 1
out="$("$BIN" completion install bash --rc "$COMP_RC" 2>/dev/null)"
assert_contains "重复 install 幂等（开关）" "已是 true" "$out"
assert_contains "重复 install 幂等（受管块）" "已是最新" "$out"
after="$(stat -c %Y "$COMP_RC" 2>/dev/null || stat -f %m "$COMP_RC")"
assert_eq "重复 install 未修改 rc" "$before" "$after"

step "退出码约定"
set +e
"$BIN" definitely-not-a-command >/dev/null 2>&1
code=$?
set -e
assert_eq "未知命令退出码为 2" "2" "$code"
set +e
"$BIN" --config "$WORK/missing.yaml" doctor >/dev/null 2>&1
code=$?
set -e
assert_eq "配置缺失退出码为 4" "4" "$code"
set +e
"$BIN" proxy env --shell nonsense >/dev/null 2>&1
code=$?
set -e
assert_eq "非法 --shell 退出码为 2" "2" "$code"

step "无副作用校验"
REAL_RC_AFTER=""
for f in "$REAL_HOME/.bashrc" "$REAL_HOME/.zshrc" "$REAL_HOME/.bash_profile"; do
  [ -f "$f" ] && REAL_RC_AFTER="$REAL_RC_AFTER$(shasum -a 256 "$f" 2>/dev/null || sha256sum "$f" 2>/dev/null)$(printf '\n')"
done
assert_eq "真实 rc 文件未被修改" "$REAL_RC_STATE" "$REAL_RC_AFTER"

printf '\n\033[1m结果：%d 通过，%d 失败\033[0m\n' "$pass" "$fail"
if [ "$fail" -gt 0 ]; then
  exit 1
fi
echo "沙箱目录：${WORK}（可安全删除）"
