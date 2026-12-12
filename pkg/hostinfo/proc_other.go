//go:build !windows

package hostinfo

// parentExecutableName 只在 Windows 上有意义：其余平台的 shell 探测走
// $SHELL、/etc/passwd 与 /proc（见 detectShell 的非 Windows 分支）。
func parentExecutableName() string { return "" }
