//go:build windows

package hostinfo

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// windowsDocumentsDir 从注册表读"文档"已知文件夹的真实位置。
//
// 用 `HKCU\...\Explorer\User Shell Folders\Personal` 而不是 SHGetKnownFolderPath：
// 前者不需要额外的 COM/unsafe 封装，且它的值就是 Explorer/PowerShell 用的那份
// （可能带 %USERPROFILE% 之类的可展开变量，所以要 ExpandString 一次）。
//
// 只在 home **就是这个登录用户的家目录**时才信注册表：单测与 smoke 会把
// HOME/USERPROFILE 指到临时沙箱，那时必须退回 `<home>\Documents`——否则测试
// 会按注册表写到真实用户的 profile 里（这是绝对不允许的副作用）。
// 判断用注册表里的 USERPROFILE（不受环境变量覆盖影响）。
func windowsDocumentsDir(home string) string {
	if home == "" || !isCurrentUserProfile(home) {
		return ""
	}
	key, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`,
		registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer key.Close()

	raw, _, err := key.GetStringValue("Personal")
	if err != nil {
		return ""
	}
	if expanded, err := registry.ExpandString(raw); err == nil {
		raw = expanded
	}
	if raw == "" || !filepath.IsAbs(raw) {
		return ""
	}
	return filepath.Clean(raw)
}

// isCurrentUserProfile 报告 home 是不是当前登录用户真实的家目录。
//
// `HKCU\Volatile Environment\USERPROFILE` 是登录时由系统写入的，进程内
// 改 USERPROFILE/HOME 都影响不到它——正好用来区分"真实运行"与"沙箱"。
func isCurrentUserProfile(home string) bool {
	key, err := registry.OpenKey(registry.CURRENT_USER, `Volatile Environment`, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer key.Close()
	real, _, err := key.GetStringValue("USERPROFILE")
	if err != nil || real == "" {
		return false
	}
	return strings.EqualFold(filepath.Clean(real), filepath.Clean(home))
}
