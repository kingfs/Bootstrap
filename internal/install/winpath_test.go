package install

import (
	"reflect"
	"testing"
)

func TestMergePathListsDedupesAndKeepsOrder(t *testing.T) {
	got := mergePathLists(
		[]string{`C:\Tools`, `C:\Windows`},
		[]string{`c:\tools\`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`},
		[]string{"", "  C:\\Windows  "},
	)
	want := []string{`C:\Tools`, `C:\Windows`, `%LOCALAPPDATA%\Microsoft\WinGet\Links`}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("mergePathLists = %#v, want %#v", got, want)
	}
}

func TestIsWindowsPackageManager(t *testing.T) {
	for _, name := range []string{"winget", `C:\Program Files\WinGet\winget.exe`, "scoop.cmd", "choco"} {
		if !isWindowsPackageManager(name) {
			t.Errorf("%q 应当被识别为 Windows 包管理器", name)
		}
	}
	for _, name := range []string{"git", "g", "winget-install", "scoopx"} {
		if isWindowsPackageManager(name) {
			t.Errorf("%q 不该触发 Windows PATH 刷新", name)
		}
	}
}
