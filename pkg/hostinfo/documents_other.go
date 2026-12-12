//go:build !windows

package hostinfo

// windowsDocumentsDir 只在 Windows 上有真实实现；其它平台由 DocumentsDir
// 直接退回 <home>/Documents。
func windowsDocumentsDir(string) string { return "" }
