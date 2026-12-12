//go:build windows

package hostinfo

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

// parentExecutableName 返回父进程的可执行文件名（例如 cmd.exe、powershell.exe）。
//
// 为什么要走系统 API：Windows 上没有"我当前在哪个 shell 里"的可靠环境变量——
// `PSModulePath` 是**机器级**的，cmd.exe 里照样有；只看它会把 cmd 用户误判成
// PowerShell 用户，于是 `bs proxy env` 渲染出 `$env:FOO = '...'` 这种 cmd 根本
// 执行不了的语句。父进程名是当下事实，与 Linux 上读 /proc 的父进程名同一思路。
//
// 拿不到（父进程已退出、权限不够、不是 Windows 常见 shell）时返回空串，
// 由调用方退回环境变量启发式——绝不猜一个可能错的。
func parentExecutableName() string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(os.Getppid()))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)

	// 1024 而不是 MAX_PATH(260)：长路径（\\?\ 或开了 LongPathsEnabled）的
	// 镜像路径可能超过 260 个字符，缓冲区太小会直接失败、退化成"父进程未知"。
	buf := make([]uint16, 1024)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:size]))
}
