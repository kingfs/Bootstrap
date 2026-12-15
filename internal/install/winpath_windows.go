//go:build windows

package install

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// refreshWindowsPath 把注册表里的机器级/用户级 PATH 合并进当前进程。
//
// 为什么需要它：winget/scoop 等安装器修改的是注册表里的 PATH，当前进程继承的
// PATH 不会自动更新。bs 在安装后立即做复核，不刷新就会把刚装好的工具判成 missing；
// 下一条依赖它的命令（先装 git，再 clone）也会找不到。
//
// 只做合并、不删除当前进程已有的条目：bs 自己注入的临时目录（如测试用的假命令目录）
// 和 extra_path 不能因为刷新而消失。新条目追加在末尾，顺序稳定。
func refreshWindowsPath() {
	var lists [][]string
	lists = append(lists, filepath.SplitList(os.Getenv("PATH")))
	lists = append(lists, splitRegistryPath(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Environment`))
	lists = append(lists, splitRegistryPath(registry.CURRENT_USER, `Environment`))
	lists = append(lists, wellKnownWindowsPackageDirs())

	merged := mergePathLists(lists...)
	if len(merged) == 0 {
		return
	}
	newPath := strings.Join(merged, string(os.PathListSeparator))
	if newPath != os.Getenv("PATH") {
		_ = os.Setenv("PATH", newPath)
	}
}

// splitRegistryPath 读取某个注册表 Environment 键的 Path 值。
//
// GetStringValue 返回的是原始字符串，REG_EXPAND_SZ 里的 %LOCALAPPDATA% 这类引用
// 必须用 registry.ExpandString 展开，否则拼出来的目录名对不上。
func splitRegistryPath(root registry.Key, keyPath string) []string {
	k, err := registry.OpenKey(root, keyPath, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()
	value, typ, err := k.GetStringValue("Path")
	if err != nil || strings.TrimSpace(value) == "" {
		return nil
	}
	if typ == registry.EXPAND_SZ {
		if expanded, err := registry.ExpandString(value); err == nil {
			value = expanded
		}
	}
	return filepath.SplitList(value)
}

// wellKnownWindowsPackageDirs 兜底收几个包管理器自己的 bin 目录。
//
// winget 的可移植包把命令做成 Links 下的 shim，scoop/choco 也有各自的 shim 目录；
// 有些安装器不会立刻把这些目录写进注册表 PATH，只列在安装结果里。目录存在才加，
// 不存在的路径不污染 PATH。
func wellKnownWindowsPackageDirs() []string {
	home := os.Getenv("USERPROFILE")
	localAppData := os.Getenv("LOCALAPPDATA")
	if localAppData == "" && home != "" {
		localAppData = filepath.Join(home, "AppData", "Local")
	}
	programData := os.Getenv("ProgramData")
	if programData == "" {
		programData = `C:\ProgramData`
	}
	candidates := []string{
		filepath.Join(localAppData, "Microsoft", "WinGet", "Links"),
		filepath.Join(home, "scoop", "shims"),
		filepath.Join(programData, "chocolatey", "bin"),
	}
	out := make([]string, 0, len(candidates))
	for _, dir := range candidates {
		if dir == "" {
			continue
		}
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			out = append(out, dir)
		}
	}
	return out
}
