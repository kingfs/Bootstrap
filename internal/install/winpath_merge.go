package install

import "strings"

// mergePathLists 按传入顺序合并多组 PATH 条目，去掉空项与重复项。
//
// 比较时忽略大小写并去掉尾部斜杠：Windows 的 PATH 不区分大小写，同一个目录
// 可能以 `C:\Tools` 和 `C:\Tools\` 两种形式出现（不同安装器写法不同）。
// 这样即使刷新后写回的 PATH 与原来不同，也不会因为重复条目无限膨胀。
func mergePathLists(lists ...[]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, list := range lists {
		for _, entry := range list {
			entry = strings.Trim(strings.TrimSpace(entry), `"`)
			if entry == "" {
				continue
			}
			key := strings.ToLower(strings.TrimRight(entry, `\/`))
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, entry)
		}
	}
	return out
}
