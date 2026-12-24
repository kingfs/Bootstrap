package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/kingfs/Bootstrap/pkg/fsx"
)

// defaultGitHubTokenFile 是 home 下的默认令牌文件名。
const defaultGitHubTokenFile = ".github-token"

// GitHubToken 返回环境变量里的 GitHub API 令牌（GITHUB_TOKEN > GH_TOKEN）。
//
// 只查环境；文件与 CLI 覆盖由 App.githubToken 统一合并。保留这个导出函数，
// 方便只关心环境变量的调用方/测试使用。
func GitHubToken() string {
	for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

// ResolveGitHubToken 应用 CLI 显式指定的令牌来源。
//
// token 与 tokenFile 互斥（同时给是用法错误）。两者都为空时进入自动模式：
// 每次使用 GitHub API 时按 GITHUB_TOKEN > GH_TOKEN > ~/.github-token 解析。
// 显式 tokenFile 必须存在、非空且只含单个令牌；默认的 ~/.github-token 在
// 自动模式里按"可选"处理（不存在静默忽略，损坏则告警后忽略），避免一个坏文件
// 把不联网的命令也弄失败。
func (a *App) ResolveGitHubToken(token, tokenFile string) error {
	token = strings.TrimSpace(token)
	tokenFile = strings.TrimSpace(tokenFile)
	if token != "" && tokenFile != "" {
		return errors.New("github token string and token file cannot be used together")
	}
	switch {
	case token != "":
		a.githubTokenOverride = token
		a.githubTokenOverrideSet = true
	case tokenFile != "":
		path := fsx.ExpandPath(tokenFile, a.Paths.HomeDir)
		data, err := os.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read GitHub token file %s: %w", path, err)
		}
		tok, perr := parseGitHubTokenFile(data)
		if perr != nil {
			return fmt.Errorf("GitHub token file %s: %w", path, perr)
		}
		a.githubTokenOverride = tok
		a.githubTokenOverrideSet = true
	default:
		a.githubTokenOverride = ""
		a.githubTokenOverrideSet = false
	}
	return nil
}

// githubToken 返回本次运行使用的 GitHub API 令牌。
//
// 优先级：显式（--github-token / --github-token-file）> GITHUB_TOKEN > GH_TOKEN >
// ~/.github-token。默认文件只在确实需要令牌时读取；令牌只由 ghrelease.AttachToken
// 挂给 GitHub 官方 API，配了 BS_GITHUB_API 镜像时不会发送。
func (a *App) githubToken() string {
	if a.githubTokenOverrideSet {
		return a.githubTokenOverride
	}
	if tok := GitHubToken(); tok != "" {
		return tok
	}
	if a.Paths.HomeDir == "" {
		return ""
	}
	path := filepath.Join(a.Paths.HomeDir, defaultGitHubTokenFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			a.warnGitHubToken("read GitHub token file %s: %v", path, err)
		}
		return ""
	}
	tok, perr := parseGitHubTokenFile(data)
	if perr != nil {
		a.warnGitHubToken("ignore GitHub token file %s: %v", path, perr)
		return ""
	}
	return tok
}

func (a *App) warnGitHubToken(format string, args ...any) {
	if a.Log == nil {
		return
	}
	a.Log.Warn(fmt.Sprintf(format, args...))
}

// parseGitHubTokenFile 读取单行令牌，允许首尾空白/换行（编辑器常见）。
func parseGitHubTokenFile(data []byte) (string, error) {
	tok := strings.TrimSpace(string(data))
	if tok == "" {
		return "", errors.New("file is empty")
	}
	if strings.ContainsAny(tok, " \t\r\n") {
		return "", errors.New("file must contain a single token without whitespace")
	}
	return tok, nil
}
