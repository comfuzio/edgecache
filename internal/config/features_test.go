package config

import (
	"strings"
	"testing"
	"time"
)

func TestEArenaEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("EC_ORIGIN", "http://app:4321")
	t.Setenv("EC_SITE_HOST", "e-arena.gr")
	t.Setenv("EC_ALLOWED_HOSTS", "e-arena.gr,www.e-arena.gr,e-arena.eu,www.e-arena.eu")
	t.Setenv("EC_SESSION_COOKIES", "ea_sid")
	t.Setenv("EC_VARY_COOKIES", "lang")
	t.Setenv("EC_WARM_HOSTS", "e-arena.gr, E-Arena.eu")
	t.Setenv("EC_STATIC_DIRS", "/uploads/="+dir)
	t.Setenv("EC_CROWDSEC_LAPI_URL", "http://crowdsec:8080")
	t.Setenv("EC_CROWDSEC_API_KEY", "k")
	t.Setenv("EC_CROWDSEC_APPSEC_URL", "http://crowdsec:7422/")
	c, err := Load("")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(c.Cache.VaryCookies, ",") != "lang" || strings.Join(c.Cache.SessionCookies, ",") != "ea_sid" {
		t.Fatalf("cookies %v %v", c.Cache.VaryCookies, c.Cache.SessionCookies)
	}
	if strings.Join(c.Warm.Hosts, ",") != "e-arena.gr,e-arena.eu" {
		t.Fatalf("warm hosts %v", c.Warm.Hosts)
	}
	if len(c.StaticDirs) != 1 || c.StaticDirs[0].Prefix != "/uploads/" || !c.StaticDirs[0].Immutable || c.StaticDirs[0].MaxAge.Duration != 365*24*time.Hour {
		t.Fatalf("static dirs %+v", c.StaticDirs)
	}
	cs := c.CrowdSec
	if cs.Interval.Duration != 10*time.Second || cs.AppSecMode != "origin" || cs.AppSecTimeout.Duration != time.Second || cs.AppSecMaxBodyKB != 64 {
		t.Fatalf("crowdsec %+v", cs)
	}
	if c.BadURLStatus != 404 {
		t.Fatalf("bad_url_status %d", c.BadURLStatus)
	}
}

func TestNewSettingsValidation(t *testing.T) {
	base := func() *Config {
		c := Defaults()
		c.Origin = "http://app:3000"
		return c
	}
	for name, mut := range map[string]func(*Config){
		"crowdsec without key": func(c *Config) { c.CrowdSec.LAPIURL = "http://cs:8080" },
		"crowdsec bad url":     func(c *Config) { c.CrowdSec.LAPIURL, c.CrowdSec.APIKey = "cs:8080", "k" },
		"appsec bad mode": func(c *Config) {
			c.CrowdSec.AppSecURL, c.CrowdSec.APIKey, c.CrowdSec.AppSecMode = "http://cs:7422", "k", "some"
		},
		"static missing folder": func(c *Config) { c.StaticDirs = []StaticDir{{Prefix: "/u/", Dir: "/does/not/exist"}} },
		"static bad prefix":     func(c *Config) { c.StaticDirs = []StaticDir{{Prefix: "u", Dir: t.TempDir()}} },
		"bad url status 500":    func(c *Config) { c.BadURLStatus = 500 },
	} {
		c := base()
		mut(c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	c := base()
	c.StaticDirs = []StaticDir{{Prefix: "/media", Dir: t.TempDir()}}
	c.BadURLStatus = 0
	if err := c.Validate(); err != nil || c.StaticDirs[0].Prefix != "/media/" {
		t.Fatalf("%v %q", err, c.StaticDirs[0].Prefix)
	}
}
