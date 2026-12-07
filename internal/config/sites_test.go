package config

import (
	"os"
	"path/filepath"
	"testing"
)

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSitesTurnOnHostingDefaults(t *testing.T) {
	sites := writeFile(t, "sites.json", `{"sites": [
		{"name": "shop", "hosts": ["Shop.Test", "www.shop.test"], "origin": "http://10.0.0.2:7080", "memory_mb": 32,
		 "cache": {"aggressive": true}, "firewall": {"cloudflare_only": true}}
	]}`)
	main := writeFile(t, "config.json", `{"origin": "http://10.0.0.1:7080", "sites_file": "`+filepath.ToSlash(sites)+`",
		"sites": [{"hosts": ["blog.test"]}]}`)
	c, err := Load(main)
	if err != nil {
		t.Fatal(err)
	}
	if c.Cache.Aggressive || c.Cache.CookiePolicy != "any" || c.Warm.Enabled || c.AllowedHosts != nil || c.UnknownHosts != "pass" {
		t.Fatalf("hosting defaults not applied: aggressive=%v cookies=%q warm=%v allowed=%v unknown=%q",
			c.Cache.Aggressive, c.Cache.CookiePolicy, c.Warm.Enabled, c.AllowedHosts, c.UnknownHosts)
	}
	rs, err := c.ResolveSites()
	if err != nil || len(rs) != 2 {
		t.Fatalf("resolve: %v, %d sites", err, len(rs))
	}
	blog, shop := rs[0], rs[1]
	if blog.Name != "blog.test" || blog.Cache.Aggressive || blog.Firewall.CloudflareOnly {
		t.Fatalf("blog: %+v", blog)
	}
	if shop.Hosts[0] != "shop.test" || !shop.Cache.Aggressive || !shop.Firewall.CloudflareOnly || shop.MemoryMB != 32 {
		t.Fatalf("shop overrides not applied: %+v", shop)
	}
	// A site's settings must not share memory with the server-wide ones.
	shop.Cache.BypassPaths[0] = "/changed"
	if c.Cache.BypassPaths[0] == "/changed" || blog.Cache.BypassPaths[0] == "/changed" {
		t.Fatal("sites share slices with the server-wide settings")
	}
}

func TestExampleSitesFileLoads(t *testing.T) {
	t.Setenv("EC_ORIGIN", "http://app:3000")
	t.Setenv("EC_SITES_FILE", "../../sites.example.json")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if rs, err := c.ResolveSites(); err != nil || len(rs) != 3 || c.Cache.Aggressive {
		t.Fatalf("example sites: %v, %d sites, aggressive=%v", err, len(rs), c.Cache.Aggressive)
	}
}

func TestExplicitSettingsBeatHostingDefaults(t *testing.T) {
	main := writeFile(t, "config.json", `{"origin": "http://app", "cache": {"aggressive": true, "cookie_policy": "session"},
		"sites": [{"hosts": ["a.test"]}]}`)
	c, err := Load(main)
	if err != nil {
		t.Fatal(err)
	}
	if !c.Cache.Aggressive || c.Cache.CookiePolicy != "session" {
		t.Fatalf("explicit settings lost: aggressive=%v cookies=%q", c.Cache.Aggressive, c.Cache.CookiePolicy)
	}
}

func TestSingleSiteKeepsItsDefaults(t *testing.T) {
	t.Setenv("EC_ORIGIN", "http://app:3000")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if c.MultiSite() || !c.Cache.Aggressive || c.Cache.CookiePolicy != "session" {
		t.Fatalf("single-site defaults changed: multi=%v aggressive=%v cookies=%q", c.MultiSite(), c.Cache.Aggressive, c.Cache.CookiePolicy)
	}
}

func TestBadSitesRejected(t *testing.T) {
	for name, sites := range map[string]string{
		"typo":           `[{"hosts": ["a.test"], "cache": {"agressive": true}}]`,
		"duplicate host": `[{"hosts": ["a.test"]}, {"hosts": ["A.test"]}]`,
		"duplicate name": `[{"name": "x", "hosts": ["a.test"]}, {"name": "x", "hosts": ["b.test"]}]`,
		"no hosts":       `[{"name": "x"}]`,
		"bad wildcard":   `[{"hosts": ["shop*.test"]}]`,
		"bad origin":     `[{"hosts": ["a.test"], "origin": "ftp://x"}]`,
		"tiny pool":      `[{"hosts": ["a.test"], "memory_mb": 4}]`,
		"bad mode":       `[{"hosts": ["a.test"], "firewall": {"mode": "maybe"}}]`,
		"bad policy":     `[{"hosts": ["a.test"], "cache": {"cookie_policy": "some"}}]`,
	} {
		main := writeFile(t, "config.json", `{"origin": "http://app", "sites": `+sites+`}`)
		if _, err := Load(main); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	main := writeFile(t, "config.json", `{"origin": "http://app", "unknown_hosts": "drop", "sites": [{"hosts": ["a.test"]}]}`)
	if _, err := Load(main); err == nil {
		t.Error("bad unknown_hosts accepted")
	}
	bad := writeFile(t, "sites.json", `{"sites": [{"hosts": ["a.test"], "memroy_mb": 64}]}`)
	main = writeFile(t, "config.json", `{"origin": "http://app", "sites_file": "`+filepath.ToSlash(bad)+`"}`)
	if _, err := Load(main); err == nil {
		t.Error("typo in the sites file accepted")
	}
}
