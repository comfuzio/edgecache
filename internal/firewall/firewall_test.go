package firewall

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/comfuzio/edgecache/internal/config"
)

func newFW(t *testing.T, mut func(*config.FirewallConfig), hosts ...string) *Firewall {
	t.Helper()
	cfg := config.Defaults().Firewall
	cfg.RateLimitRPS = 0
	if mut != nil {
		mut(&cfg)
	}
	f, err := New(cfg, hosts)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func req(peer, path string) *http.Request {
	r := httptest.NewRequest("GET", path, nil)
	r.RemoteAddr = peer
	return r
}

func TestCloudflareOnly(t *testing.T) {
	f := newFW(t, func(c *config.FirewallConfig) { c.CloudflareOnly = true })

	if d := f.Check(req("203.0.113.9:5000", "/")); d.Allowed || d.Reason != "not_cloudflare" {
		t.Fatalf("direct hit allowed: %+v", d)
	}
	r := req("173.245.48.10:443", "/")
	r.Header.Set("CF-Connecting-IP", "198.51.100.7")
	r.Header.Set("CF-Visitor", `{"scheme":"https"}`)
	d := f.Check(r)
	if !d.Allowed || d.ClientIP.String() != "198.51.100.7" || d.Proto != "https" || !d.ViaCloudflare {
		t.Fatalf("cloudflare request: %+v", d)
	}
}

func TestSpoofedHeadersIgnoredFromUntrustedPeer(t *testing.T) {
	f := newFW(t, nil)
	r := req("203.0.113.9:5000", "/")
	r.Header.Set("CF-Connecting-IP", "1.1.1.1")
	r.Header.Set("X-Forwarded-For", "1.1.1.1")
	if d := f.Check(r); d.ClientIP.String() != "203.0.113.9" {
		t.Fatalf("spoofed client IP believed: %s", d.ClientIP)
	}
}

func TestTrustedProxyXFF(t *testing.T) {
	f := newFW(t, func(c *config.FirewallConfig) { c.TrustedProxies = []string{"10.0.0.0/8"} })
	r := req("10.0.0.2:1234", "/")
	r.Header.Set("X-Forwarded-For", "6.6.6.6, 198.51.100.4, 10.0.0.9")
	if d := f.Check(r); d.ClientIP.String() != "198.51.100.4" {
		t.Fatalf("got %s, want the rightmost untrusted hop", d.ClientIP)
	}
}

func TestDenyAndAllow(t *testing.T) {
	f := newFW(t, func(c *config.FirewallConfig) {
		c.Deny = []string{"198.51.100.0/24"}
		c.Allow = []string{"198.51.0.0/16"}
	})
	if f.Check(req("198.51.100.1:1", "/")).Allowed {
		t.Fatal("denied range got in")
	}
	if !f.Check(req("198.51.7.1:1", "/")).Allowed {
		t.Fatal("allowed range was blocked")
	}
	if f.Check(req("192.0.2.1:1", "/")).Allowed {
		t.Fatal("client outside allow list got in")
	}
}

func TestPathRules(t *testing.T) {
	f := newFW(t, nil)
	for path, want := range map[string]bool{
		"/":                             true,
		"/.well-known/acme-challenge/x": true,
		"/.env":                         false,
		"/app/.git/config":              false,
		"/wp-config.php":                false,
		"/news/article-1":               true,
	} {
		if got := f.Check(req("192.0.2.1:1", path)).Allowed; got != want {
			t.Errorf("%s allowed=%v, want %v", path, got, want)
		}
	}
}

func TestBadHostAndBot(t *testing.T) {
	f := newFW(t, nil, "e-arena.gr")
	r := req("192.0.2.1:1", "/")
	r.Host = "evil.example"
	if d := f.Check(r); d.Status != http.StatusMisdirectedRequest {
		t.Fatalf("foreign host: %+v", d)
	}
	r = req("192.0.2.1:1", "/")
	r.Host = "e-arena.gr"
	r.Header.Set("User-Agent", "sqlmap/1.7")
	if f.Check(r).Allowed {
		t.Fatal("scanner user agent allowed")
	}
}

func TestLogModeOnlyLogs(t *testing.T) {
	f := newFW(t, func(c *config.FirewallConfig) { c.Mode, c.CloudflareOnly = "log", true })
	var logged int
	f.Logf = func(string, ...any) { logged++ }
	for range 100 {
		if d := f.Check(req("203.0.113.9:5000", "/.env")); !d.Allowed {
			t.Fatalf("log mode blocked: %+v", d)
		}
	}
	if s := f.Stats(); s.Mode != "log" || s.Blocked["not_cloudflare"] != 100 {
		t.Fatalf("would-block not counted: %+v", s)
	}
	// Capped at 20 a second; the loop may straddle one second boundary.
	if logged < 20 || logged > 40 {
		t.Fatalf("logged %d lines for 100 blocks, want the per-second cap", logged)
	}
}

func TestRateLimit(t *testing.T) {
	f := newFW(t, func(c *config.FirewallConfig) { c.RateLimitRPS, c.RateLimitBurst = 1, 3 })
	ok := 0
	for range 10 {
		if f.Check(req("192.0.2.1:1", "/")).Allowed {
			ok++
		}
	}
	if ok != 3 {
		t.Fatalf("%d requests passed, want burst of 3", ok)
	}
	if !f.Check(req("192.0.2.2:1", "/")).Allowed {
		t.Fatal("other client limited")
	}
}
