package proxy

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
)

// namedOrigin answers every page with its own name, so a test can tell which
// origin a response came from.
func namedOrigin(t *testing.T, name string, cc string) (*httptest.Server, *atomic.Int64) {
	t.Helper()
	hits := new(atomic.Int64)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "text/html")
		if cc != "" {
			w.Header().Set("Cache-Control", cc)
		}
		io.WriteString(w, name+" "+r.Host+" "+r.URL.Path)
	}))
	t.Cleanup(srv.Close)
	return srv, hits
}

// multiConfig builds a multi-site config the way Load does: hosting defaults
// first, then the sites.
func multiConfig(t *testing.T, defaultOrigin string, sitesJSON string, mut func(*config.Config)) *config.Config {
	t.Helper()
	cfg := config.Defaults()
	cfg.Cache.Aggressive = false
	cfg.Cache.CookiePolicy = "any"
	cfg.Warm.Enabled = false
	cfg.Origin = defaultOrigin
	cfg.Firewall.RateLimitRPS = 0
	if err := json.Unmarshal([]byte(sitesJSON), &cfg.Sites); err != nil {
		t.Fatal(err)
	}
	if mut != nil {
		mut(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	return cfg
}

func newProxy(t *testing.T, cfg *config.Config) *Proxy {
	t.Helper()
	fw, err := firewall.New(cfg.Firewall, cfg.AllowedHosts)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(cfg, cache.New(64<<20), fw, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func getHost(p *Proxy, host, path string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "http://"+host+path, nil)
	r.RemoteAddr = "192.0.2.10:5555"
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func TestSitesAreIsolated(t *testing.T) {
	a, aHits := namedOrigin(t, "A", "max-age=60")
	b, bHits := namedOrigin(t, "B", "max-age=60")
	def, _ := namedOrigin(t, "DEFAULT", "max-age=60")
	cfg := multiConfig(t, def.URL, `[
		{"name": "a", "hosts": ["a.test", "www.a.test"], "origin": "`+a.URL+`", "memory_mb": 16},
		{"name": "b", "hosts": ["b.test"], "origin": "`+b.URL+`"}
	]`, nil)
	p := newProxy(t, cfg)

	for range 2 {
		if w := getHost(p, "a.test", "/x"); !strings.HasPrefix(w.Body.String(), "A a.test") {
			t.Fatalf("a.test got %q", w.Body.String())
		}
		if w := getHost(p, "b.test", "/x"); !strings.HasPrefix(w.Body.String(), "B b.test") {
			t.Fatalf("b.test got %q", w.Body.String())
		}
	}
	if aHits.Load() != 1 || bHits.Load() != 1 {
		t.Fatalf("origins hit a=%d b=%d, want 1 each", aHits.Load(), bHits.Load())
	}
	// a has its own pool: its page is there, not in the shared one.
	sa := p.sites.Load().lookup("a.test")
	if sa.store == p.cache || sa.store.Get("http://a.test/x") == nil || p.cache.Get("http://a.test/x") != nil {
		t.Fatal("site a's page is not in its own pool")
	}
	if p.cache.Get("http://b.test/x") == nil {
		t.Fatal("site b's page is not in the shared pool")
	}
	st := p.SitesStats()
	if st["a"].Requests["hit"].(int64) != 1 || st["b"].Requests["miss"].(int64) != 1 {
		t.Fatalf("per-site stats wrong: %+v", st)
	}
	// Purging a URL finds the right pool.
	if n := p.PurgeURL(mustURL("https://a.test/x")); n != 1 {
		t.Fatalf("purged %d", n)
	}
}

func mustURL(s string) *url.URL {
	u, err := url.Parse(s)
	if err != nil {
		panic(err)
	}
	return u
}

func TestUnknownHosts(t *testing.T) {
	def, defHits := namedOrigin(t, "DEFAULT", "max-age=60")
	a, _ := namedOrigin(t, "A", "max-age=60")
	sites := `[{"hosts": ["a.test"], "origin": "` + a.URL + `"}]`

	p := newProxy(t, multiConfig(t, def.URL, sites, nil))
	for range 2 {
		w := getHost(p, "other.test", "/")
		if w.Code != 200 || w.Header().Get("X-Cache") != "BYPASS" || !strings.HasPrefix(w.Body.String(), "DEFAULT") {
			t.Fatalf("unknown host: %d %s %q", w.Code, w.Header().Get("X-Cache"), w.Body.String())
		}
	}
	if defHits.Load() != 2 {
		t.Fatalf("unknown host was cached: origin hit %d times", defHits.Load())
	}

	p = newProxy(t, multiConfig(t, def.URL, sites, func(c *config.Config) { c.UnknownHosts = "reject" }))
	if w := getHost(p, "other.test", "/"); w.Code != http.StatusMisdirectedRequest {
		t.Fatalf("reject mode answered %d", w.Code)
	}
	if w := getHost(p, "a.test", "/"); w.Code != 200 {
		t.Fatalf("known host answered %d", w.Code)
	}
}

func TestWildcardHosts(t *testing.T) {
	def, _ := namedOrigin(t, "DEFAULT", "")
	a, _ := namedOrigin(t, "A", "")
	p := newProxy(t, multiConfig(t, def.URL, `[{"name":"a","hosts":["*.a.test"],"origin":"`+a.URL+`"}]`, nil))
	tbl := p.sites.Load()
	for host, want := range map[string]string{"shop.a.test": "a", "x.y.a.test": "a", "a.test": "_unknown", "a.test.evil": "_unknown"} {
		if got := tbl.lookup(host).name; got != want {
			t.Errorf("%s -> %s, want %s", host, got, want)
		}
	}
}

func TestCookiePolicyAny(t *testing.T) {
	def, _ := namedOrigin(t, "DEFAULT", "max-age=60")
	p := newProxy(t, multiConfig(t, def.URL, `[{"hosts":["a.test"]}]`, nil))

	// A cookie with a name nobody could list (Joomla uses a random hash).
	if w := getHost(p, "a.test", "/p", "Cookie", "9f86d081884c7d659a2feaa0c55ad015=abc"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("unknown cookie: %s", w.Header().Get("X-Cache"))
	}
	// Analytics and consent cookies do not stop caching.
	getHost(p, "a.test", "/p", "Cookie", "_ga=GA1.2.3; cookieyes-consent=yes")
	if w := getHost(p, "a.test", "/p", "Cookie", "_ga=GA1.2.3"); w.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("analytics cookie: %s", w.Header().Get("X-Cache"))
	}
	// A session cookie still bypasses even when it looks like an allowed one.
	if w := getHost(p, "a.test", "/p", "Cookie", "_ga_session=1"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("session-like cookie: %s", w.Header().Get("X-Cache"))
	}
}

func TestPerSiteCacheRules(t *testing.T) {
	def, _ := namedOrigin(t, "DEFAULT", "")
	a, _ := namedOrigin(t, "A", "no-cache")
	b, _ := namedOrigin(t, "B", "no-cache")
	p := newProxy(t, multiConfig(t, def.URL, `[
		{"name":"a","hosts":["a.test"],"origin":"`+a.URL+`"},
		{"name":"b","hosts":["b.test"],"origin":"`+b.URL+`","cache":{"aggressive":true,"bypass_paths":["/private"]}}
	]`, nil))

	// Hosting default: no-cache is respected.
	getHost(p, "a.test", "/n")
	if w := getHost(p, "a.test", "/n"); w.Header().Get("X-Cache") != "UNCACHEABLE" {
		t.Fatalf("a: %s", w.Header().Get("X-Cache"))
	}
	// b opted into aggressive mode.
	getHost(p, "b.test", "/n")
	if w := getHost(p, "b.test", "/n"); w.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("b: %s", w.Header().Get("X-Cache"))
	}
	// b's bypass_paths replaced the defaults, a kept them.
	if w := getHost(p, "b.test", "/private/x"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("b /private: %s", w.Header().Get("X-Cache"))
	}
	if w := getHost(p, "a.test", "/wp-admin/"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("a /wp-admin: %s", w.Header().Get("X-Cache"))
	}
}

func TestPerSiteFirewall(t *testing.T) {
	def, _ := namedOrigin(t, "DEFAULT", "max-age=60")
	p := newProxy(t, multiConfig(t, def.URL, `[
		{"name":"a","hosts":["a.test"],"firewall":{"deny":["192.0.2.10"]}},
		{"name":"b","hosts":["b.test"],"firewall":{"rate_limit_rps":0.001,"rate_limit_burst":2}},
		{"name":"c","hosts":["c.test"],"firewall":{"rate_limit_rps":0.001,"rate_limit_burst":2}}
	]`, nil))

	if w := getHost(p, "a.test", "/"); w.Code != 403 {
		t.Fatalf("a: denied IP got %d", w.Code)
	}
	for i, want := range []int{200, 200, 429} {
		if w := getHost(p, "b.test", "/"); w.Code != want {
			t.Fatalf("b request %d: %d, want %d", i, w.Code, want)
		}
	}
	// The same visitor has a separate budget on another site.
	if w := getHost(p, "c.test", "/"); w.Code != 200 {
		t.Fatalf("c after b was limited: %d", w.Code)
	}
	if fs := p.FirewallStats(); fs.Blocked["deny"] != 1 || fs.Blocked["rate_limit"] != 1 {
		t.Fatalf("firewall totals: %+v", fs.Blocked)
	}
}

func TestReloadUnderTraffic(t *testing.T) {
	def, _ := namedOrigin(t, "DEFAULT", "max-age=1")
	sites := []string{
		`[{"name":"a","hosts":["a.test"],"memory_mb":16},{"name":"b","hosts":["b.test"]}]`,
		`[{"name":"a","hosts":["a.test"],"memory_mb":32},{"name":"c","hosts":["b.test","c.test"],"firewall":{"mode":"log"}}]`,
	}
	p := newProxy(t, multiConfig(t, def.URL, sites[0], nil))
	stop := make(chan struct{})
	done := make(chan struct{})
	for g := range 8 {
		go func() {
			defer func() { done <- struct{}{} }()
			hosts := []string{"a.test", "b.test", "c.test", "x.test"}
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				w := getHost(p, hosts[(g+i)%len(hosts)], "/p"+string(rune('a'+i%5)))
				if w.Code != 200 {
					t.Errorf("status %d during reload", w.Code)
					return
				}
				p.Range(func(*cache.Entry) bool { return true })
				_ = p.SitesStats()
			}
		}()
	}
	for i := range 40 {
		if err := p.Reload(multiConfig(t, def.URL, sites[i%2], nil)); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	for range 8 {
		<-done
	}
}

func TestKillSwitchBeatsSiteOverride(t *testing.T) {
	def, hits := namedOrigin(t, "DEFAULT", "max-age=60")
	p := newProxy(t, multiConfig(t, def.URL, `[{"hosts":["a.test"],"cache":{"enabled":true}}]`,
		func(c *config.Config) { c.Cache.Enabled = false }))
	getHost(p, "a.test", "/")
	if w := getHost(p, "a.test", "/"); w.Header().Get("X-Cache") != "BYPASS" || hits.Load() != 2 {
		t.Fatalf("cache ran with the kill switch on: %s, %d origin hits", w.Header().Get("X-Cache"), hits.Load())
	}
}

func TestReloadKeepsCacheAndPurgesRemovedHosts(t *testing.T) {
	def, _ := namedOrigin(t, "DEFAULT", "max-age=60")
	a, aHits := namedOrigin(t, "A", "max-age=60")
	b, _ := namedOrigin(t, "B", "max-age=60")
	sites := `[
		{"name":"a","hosts":["a.test"],"origin":"` + a.URL + `","memory_mb":16},
		{"name":"b","hosts":["b.test"],"origin":"` + b.URL + `"}`
	p := newProxy(t, multiConfig(t, def.URL, sites+`]`, nil))
	getHost(p, "a.test", "/k")
	getHost(p, "b.test", "/k")

	// Reload: a unchanged, b removed, c added.
	c, _ := namedOrigin(t, "C", "max-age=60")
	next := multiConfig(t, def.URL, `[
		{"name":"a","hosts":["a.test"],"origin":"`+a.URL+`","memory_mb":16},
		{"name":"c","hosts":["c.test"],"origin":"`+c.URL+`"}]`, nil)
	if err := p.Reload(next); err != nil {
		t.Fatal(err)
	}
	if w := getHost(p, "a.test", "/k"); w.Header().Get("X-Cache") != "HIT" || aHits.Load() != 1 {
		t.Fatalf("a lost its cache on reload: %s", w.Header().Get("X-Cache"))
	}
	if p.cache.Get("http://b.test/k") != nil {
		t.Fatal("removed host b.test is still cached")
	}
	if w := getHost(p, "b.test", "/k"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("removed host is not treated as unknown: %s", w.Header().Get("X-Cache"))
	}
	if w := getHost(p, "c.test", "/k"); !strings.HasPrefix(w.Body.String(), "C") {
		t.Fatalf("added site not served: %q", w.Body.String())
	}

	// A bad config is refused and the running one kept.
	bad := *next
	bad.Sites = append([]config.Site{}, next.Sites...)
	bad.Sites[0].Cache = json.RawMessage(`{"agressive": true}`)
	if err := p.Reload(&bad); err == nil {
		t.Fatal("typo in a site's settings was accepted")
	}
	if w := getHost(p, "a.test", "/k"); w.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("failed reload changed the running config: %s", w.Header().Get("X-Cache"))
	}
}
