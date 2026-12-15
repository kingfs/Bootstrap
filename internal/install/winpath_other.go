//go:build !windows

package install

// refreshWindowsPath 只在 Windows 上有意义；其它平台是空操作，保持调用点跨平台一致。
func refreshWindowsPath() {}
