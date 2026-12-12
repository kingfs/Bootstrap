package hostinfo

import "github.com/kingfs/Bootstrap/pkg/fsx"

// DocumentsDir 返回**目标平台**上"文档"目录的路径。
//
// Windows 的 PowerShell profile 就放在它下面，而它不能直接拼 `~/Documents`：
// Windows 的"文档"是已知文件夹，用户或 OneDrive 可以把它重定向到别的盘
// （维护者机器上实测是 `D:\我的文档`）。PowerShell 计算 `$PROFILE` 时用的
// 正是这个目录，拼错就会把受管块写进一个永远不会被加载的文件里。
//
// goos 是目标平台（未必是宿主），路径拼接一律走 fsx.JoinFor 而不是 filepath.Join：
// 后者按宿主选分隔符，跨平台断言会在 Windows CI 上翻车（AGENTS.md §5）。
func DocumentsDir(goos, home string) string {
	if goos == "windows" {
		if d := windowsDocumentsDir(home); d != "" {
			return d
		}
	}
	return fsx.JoinFor(goos, home, "Documents")
}
