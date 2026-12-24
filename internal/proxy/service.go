// Package proxy 解析"默认代理/环境里已有代理是什么"，供 status/test/exec 使用。
//
// 两条来源（优先级从高到低）：
//  1. 配置里的 proxy.default_profile（由 `bs proxy use <name>` 设置）
//  2. 进程环境里已有的 HTTP_PROXY / HTTPS_PROXY（即当前 shell 的 startproxy 结果）
//
// bs 自己发起的网络操作不读这里：它们直接继承当前进程环境变量，
// 这样 stopproxy 清掉 shell 环境变量后，bs 也不会偷偷继续走代理。
package proxy

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/kingfs/Bootstrap/internal/config"
	"github.com/kingfs/Bootstrap/pkg/proxyenv"
)

// Source 标识代理设置的来源。
type Source string

// 代理来源枚举。
const (
	SourceNone   Source = "none"
	SourceConfig Source = "config"
	SourceEnv    Source = "env"
)

// Resolution 是一次"当前代理是什么"的完整回答。
type Resolution struct {
	Name    string
	Profile proxyenv.Profile
	Source  Source
	// Detail 说明具体来自哪个 profile 或哪些环境变量，用于 status/doctor 展示。
	Detail string
}

// Enabled 报告当前是否真的启用了代理。
func (r Resolution) Enabled() bool { return !r.Profile.IsZero() }

// Service 解析代理配置。
type Service struct {
	cfg *config.Config
	// Getenv 便于测试注入；为空时使用 os.Getenv。
	Getenv func(string) string
}

// NewService 构造代理服务。
func NewService(cfg *config.Config) *Service {
	return &Service{cfg: cfg, Getenv: os.Getenv}
}

func (s *Service) getenv(key string) string {
	if s.Getenv == nil {
		return os.Getenv(key)
	}
	return s.Getenv(key)
}

// Names 返回全部已配置的 profile 名（排序后）。
func (s *Service) Names() []string {
	names := make([]string, 0, len(s.cfg.Proxy.Profiles))
	for name := range s.cfg.Proxy.Profiles {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Lookup 按名字取 profile。
func (s *Service) Lookup(name string) (proxyenv.Profile, error) {
	p, ok := s.cfg.Proxy.Profiles[name]
	if !ok {
		return proxyenv.Profile{}, fmt.Errorf("proxy profile %q not found (available: %s)",
			name, strings.Join(s.Names(), ", "))
	}
	p.Name = name
	return p, nil
}

// Active 解析当前默认代理：配置里的 default_profile，否则退回环境变量。
func (s *Service) Active() (Resolution, error) {
	name := strings.TrimSpace(s.cfg.Proxy.DefaultProfile)
	if name != "" {
		p, err := s.Lookup(name)
		if err != nil {
			return Resolution{}, err
		}
		return Resolution{Name: name, Profile: p, Source: SourceConfig, Detail: "config profile " + name}, nil
	}

	// 退化到进程环境。
	p := proxyenv.Profile{
		HTTPProxy:  firstEnv(s.getenv, "HTTP_PROXY", "http_proxy"),
		HTTPSProxy: firstEnv(s.getenv, "HTTPS_PROXY", "https_proxy"),
		NoProxy:    firstEnv(s.getenv, "NO_PROXY", "no_proxy"),
		AllProxy:   firstEnv(s.getenv, "ALL_PROXY", "all_proxy"),
	}
	if p.IsZero() {
		return Resolution{Source: SourceNone, Detail: "no proxy configured"}, nil
	}
	return Resolution{Name: "env", Profile: p, Source: SourceEnv, Detail: "inherited from environment"}, nil
}

// Masked 返回用于展示的脱敏 profile（保留 host:port，隐去凭据）。
func Masked(p proxyenv.Profile) proxyenv.Profile {
	return proxyenv.Profile{
		Name:       p.Name,
		HTTPProxy:  proxyenv.MaskProxyURL(p.HTTPProxy),
		HTTPSProxy: proxyenv.MaskProxyURL(p.HTTPSProxy),
		AllProxy:   proxyenv.MaskProxyURL(p.AllProxy),
		NoProxy:    p.NoProxy,
	}
}

func firstEnv(getenv func(string) string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(getenv(k)); v != "" {
			return v
		}
	}
	return ""
}
