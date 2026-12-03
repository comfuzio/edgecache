package config

import (
	"testing"
	"time"
)

func TestExampleConfigLoads(t *testing.T) {
	c, err := Load("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	if !c.Cache.Enabled || c.Firewall.Mode != "enforce" || c.Cache.DefaultTTL.Duration != time.Minute {
		t.Fatalf("unexpected values: %+v", c)
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Setenv("EC_ORIGIN", "http://app:3000")
	t.Setenv("EC_CACHE", "false")
	t.Setenv("EC_FIREWALL_MODE", "LOG")
	t.Setenv("EC_FRAME_OPTIONS", "deny")
	t.Setenv("EC_BYPASS_PATHS", "/a, /b")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.Cache.Enabled || c.Firewall.Mode != "log" || c.FrameOptions != "DENY" || len(c.Cache.BypassPaths) != 2 {
		t.Fatalf("env not applied: cache=%v mode=%q frame=%q bypass=%v", c.Cache.Enabled, c.Firewall.Mode, c.FrameOptions, c.Cache.BypassPaths)
	}
}

func TestRejectsBadValues(t *testing.T) {
	t.Setenv("EC_ORIGIN", "http://app:3000")
	t.Setenv("EC_FIREWALL_MODE", "block-everything")
	if _, err := Load(""); err == nil {
		t.Fatal("bad firewall mode accepted")
	}
}
