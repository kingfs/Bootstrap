package proxy

import (
	"strings"
	"testing"

	"github.com/kingfs/Bootstrap/internal/config"
	"github.com/kingfs/Bootstrap/pkg/proxyenv"
)

func testConfig() *config.Config {
	cfg := config.Defaults()
	cfg.Proxy.DefaultProfile = "local"
	cfg.Proxy.Profiles = map[string]proxyenv.Profile{
		"local": {
			HTTPProxy:  "http://127.0.0.1:7890",
			HTTPSProxy: "http://127.0.0.1:7890",
			NoProxy:    "127.0.0.1,localhost",
		},
		"corp": {
			HTTPProxy:  "http://user:pw@proxy.corp:8123",
			HTTPSProxy: "http://user:pw@proxy.corp:8123",
		},
	}
	return &cfg
}

func TestActiveUsesDefaultProfile(t *testing.T) {
	svc := NewService(testConfig())
	res, err := svc.Active()
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if res.Name != "local" || res.Source != SourceConfig {
		t.Errorf("Active = %+v, want local/config", res)
	}
	if !res.Enabled() {
		t.Error("profile with proxies should be Enabled")
	}
}

func TestActiveFallsBackToEnvironment(t *testing.T) {
	cfg := testConfig()
	cfg.Proxy.DefaultProfile = ""
	svc := NewService(cfg)
	svc.Getenv = func(k string) string {
		switch k {
		case "HTTPS_PROXY":
			return "http://env-proxy:8080"
		case "NO_PROXY":
			return "localhost"
		}
		return ""
	}
	res, err := svc.Active()
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if res.Source != SourceEnv || res.Profile.HTTPSProxy != "http://env-proxy:8080" {
		t.Errorf("Active = %+v, want env fallback", res)
	}
	if res.Name != "env" {
		t.Errorf("Name = %q, want env", res.Name)
	}
}

func TestActiveWithoutDefaultOrEnvIsDisabled(t *testing.T) {
	cfg := testConfig()
	cfg.Proxy.DefaultProfile = ""
	svc := NewService(cfg)
	svc.Getenv = func(string) string { return "" }
	res, err := svc.Active()
	if err != nil {
		t.Fatalf("Active: %v", err)
	}
	if res.Enabled() || res.Source != SourceNone {
		t.Errorf("Active = %+v, want none", res)
	}
}

func TestLookupAndNames(t *testing.T) {
	svc := NewService(testConfig())
	names := svc.Names()
	if len(names) != 2 || names[0] != "corp" || names[1] != "local" {
		t.Errorf("Names = %v, want sorted [corp local]", names)
	}
	p, err := svc.Lookup("corp")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if p.Name != "corp" {
		t.Errorf("Lookup should fill Name, got %q", p.Name)
	}
	if _, err := svc.Lookup("nope"); err == nil {
		t.Error("Lookup of unknown profile should fail")
	} else if !strings.Contains(err.Error(), "available") {
		t.Errorf("error should list available profiles: %v", err)
	}
}

func TestMaskedHidesCredentials(t *testing.T) {
	p, err := NewService(testConfig()).Lookup("corp")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	masked := Masked(p)
	if strings.Contains(masked.HTTPProxy, "user:pw") {
		t.Errorf("credentials leaked: %s", masked.HTTPProxy)
	}
	if !strings.Contains(masked.HTTPProxy, "***@proxy.corp:8123") {
		t.Errorf("masked value = %q, want host preserved", masked.HTTPProxy)
	}
}
