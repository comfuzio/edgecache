package proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
)

type origin struct {
	hits    atomic.Int64
	handler http.HandlerFunc
	srv     *httptest.Server
}

func setup(t *testing.T, h http.HandlerFunc, mut func(*config.Config)) (*Proxy, *origin) {
	t.Helper()
	o := &origin{handler: h}
	o.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		o.hits.Add(1)
		o.handler(w, r)
	}))
	t.Cleanup(o.srv.Close)
	cfg := config.Defaults()
	cfg.Origin = o.srv.URL
	cfg.Firewall.RateLimitRPS = 0
	if mut != nil {
		mut(cfg)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	fw, err := firewall.New(cfg.Firewall, cfg.AllowedHosts)
	if err != nil {
		t.Fatal(err)
	}
	p, err := New(cfg, cache.New(64<<20), fw, nil)
	if err != nil {
		t.Fatal(err)
	}
	return p, o
}

func get(p *Proxy, path string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", "http://site.test"+path, nil)
	r.RemoteAddr = "192.0.2.10:5555"
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	return w
}

func page(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	io.WriteString(w, "<html><body>"+strings.Repeat("news ", 500)+"</body></html>")
}

func TestMissThenHit(t *testing.T) {
	p, o := setup(t, page, nil)
	if w := get(p, "/a"); w.Header().Get("X-Cache") != "MISS" || w.Code != 200 {
		t.Fatalf("first: %d %s", w.Code, w.Header().Get("X-Cache"))
	}
	w := get(p, "/a", "Accept-Encoding", "gzip")
	if w.Header().Get("X-Cache") != "HIT" || w.Header().Get("Content-Encoding") != "gzip" {
		t.Fatalf("second: %s %s", w.Header().Get("X-Cache"), w.Header().Get("Content-Encoding"))
	}
	if o.hits.Load() != 1 {
		t.Fatalf("origin hit %d times", o.hits.Load())
	}
}

func TestTrackingParamsShareEntryAndReloadCannotBust(t *testing.T) {
	p, o := setup(t, page, nil)
	get(p, "/a?b=2&a=1")
	get(p, "/a?a=1&b=2&utm_source=fb&fbclid=xyz")
	get(p, "/a?a=1&b=2", "Cache-Control", "no-cache", "Pragma", "no-cache")
	if o.hits.Load() != 1 {
		t.Fatalf("origin hit %d times, want 1", o.hits.Load())
	}
}

func TestSessionCookieBypasses(t *testing.T) {
	var sawCookie atomic.Bool
	p, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie("ea_sid"); err == nil {
			sawCookie.Store(true)
		}
		page(w, r)
	}, nil)
	get(p, "/a")
	w := get(p, "/a", "Cookie", "ea_sid=secret")
	if w.Header().Get("X-Cache") != "BYPASS" || !sawCookie.Load() {
		t.Fatalf("logged-in request not passed through: %s", w.Header().Get("X-Cache"))
	}
}

func TestCookiesNeverSentWhenFetchingForCache(t *testing.T) {
	var gotCookie atomic.Bool
	p, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Cookie") != "" {
			gotCookie.Store(true)
		}
		page(w, r)
	}, nil)
	get(p, "/a", "Cookie", "_ga=GA1.2.3; theme=dark")
	if gotCookie.Load() {
		t.Fatal("cookies leaked into a shared fetch")
	}
}

func TestSetCookieNotCachedNorShared(t *testing.T) {
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		http.SetCookie(w, &http.Cookie{Name: "csrf", Value: "per-user"})
		page(w, r)
	}, nil)
	w1 := get(p, "/a")
	w2 := get(p, "/a")
	if w1.Header().Get("Set-Cookie") == "" || w2.Header().Get("X-Cache") == "HIT" || o.hits.Load() != 2 {
		t.Fatalf("Set-Cookie response was cached: %s / hits %d", w2.Header().Get("X-Cache"), o.hits.Load())
	}
}

func TestPrivateAndVaryNotCached(t *testing.T) {
	for name, set := range map[string]func(http.Header){
		"private":  func(h http.Header) { h.Set("Cache-Control", "private, max-age=60") },
		"no-store": func(h http.Header) { h.Set("Cache-Control", "no-store") },
		"vary":     func(h http.Header) { h.Set("Vary", "Cookie") },
	} {
		p, o := setup(t, func(w http.ResponseWriter, r *http.Request) { set(w.Header()); page(w, r) }, nil)
		get(p, "/a")
		get(p, "/a")
		if o.hits.Load() != 2 {
			t.Errorf("%s: origin hit %d times, want 2", name, o.hits.Load())
		}
	}
}

func TestAggressiveOverridesNoCache(t *testing.T) {
	h := func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, max-age=0")
		page(w, r)
	}
	p, o := setup(t, h, nil)
	get(p, "/a")
	get(p, "/a")
	if o.hits.Load() != 1 {
		t.Fatalf("aggressive: origin hit %d times", o.hits.Load())
	}
	p, o = setup(t, h, func(c *config.Config) { c.Cache.Aggressive = false })
	get(p, "/a")
	get(p, "/a")
	if o.hits.Load() != 2 {
		t.Fatalf("polite: origin hit %d times", o.hits.Load())
	}
}

func TestCoalescing(t *testing.T) {
	release := make(chan struct{})
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) { <-release; page(w, r) }, nil)
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() { defer wg.Done(); get(p, "/hot") }()
	}
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()
	if o.hits.Load() != 1 {
		t.Fatalf("origin hit %d times for 50 concurrent visitors", o.hits.Load())
	}
}

func TestStaleWhileRevalidateAndStaleIfError(t *testing.T) {
	var down atomic.Bool
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "boom", 500)
			return
		}
		w.Header().Set("Cache-Control", "max-age=1")
		page(w, r)
	}, func(c *config.Config) { c.Cache.StaleWhileRevalidate.Duration = time.Hour })
	get(p, "/a")
	time.Sleep(1100 * time.Millisecond)
	if w := get(p, "/a"); w.Header().Get("X-Cache") != "STALE" {
		t.Fatalf("want STALE, got %s", w.Header().Get("X-Cache"))
	}
	waitFor(t, func() bool { return o.hits.Load() == 2 && p.Stats.Refreshes.Load() == 1 })

	// Origin goes down and the copy expires past its stale window.
	down.Store(true)
	p.cache.Range(func(e *cache.Entry) bool {
		e.FreshUntil, e.StaleUntil = time.Now().Add(-time.Second), time.Now().Add(-time.Second)
		return true
	})
	if w := get(p, "/a"); w.Header().Get("X-Cache") != "STALE-ERROR" || w.Code != 200 {
		t.Fatalf("want STALE-ERROR 200, got %d %s", w.Code, w.Header().Get("X-Cache"))
	}
}

func TestCacheDisabledPassesEverything(t *testing.T) {
	p, o := setup(t, page, func(c *config.Config) { c.Cache.Enabled = false })
	for range 3 {
		if w := get(p, "/a"); w.Header().Get("X-Cache") != "BYPASS" {
			t.Fatalf("got %s with cache disabled", w.Header().Get("X-Cache"))
		}
	}
	if o.hits.Load() != 3 {
		t.Fatalf("origin hit %d times, want 3", o.hits.Load())
	}
}

func TestFrameOptionsOnlyWhenConfigured(t *testing.T) {
	p, _ := setup(t, page, nil)
	if v := get(p, "/a").Header().Get("X-Frame-Options"); v != "" {
		t.Fatalf("X-Frame-Options %q added by default", v)
	}
	p, _ = setup(t, page, func(c *config.Config) { c.FrameOptions = "DENY" })
	if v := get(p, "/a").Header().Get("X-Frame-Options"); v != "DENY" {
		t.Fatalf("X-Frame-Options %q, want DENY", v)
	}
}

func TestOutageDoesNotHammerOrigin(t *testing.T) {
	var down atomic.Bool
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			http.Error(w, "down", http.StatusServiceUnavailable)
			return
		}
		page(w, r)
	}, nil)
	get(p, "/a")
	down.Store(true)
	o.hits.Store(0)
	for _, stillStale := range []bool{true, false} {
		// Expire the copy: first within the stale window, then past it.
		p.cache.Range(func(e *cache.Entry) bool {
			e.FreshUntil = time.Now().Add(-time.Second)
			if !stillStale {
				e.StaleUntil = time.Now().Add(-time.Second)
			}
			return true
		})
		for range 200 {
			if w := get(p, "/a"); w.Code != 200 {
				t.Fatalf("visitor got %d during outage", w.Code)
			}
		}
		time.Sleep(50 * time.Millisecond) // let background revalidation finish
	}
	if n := o.hits.Load(); n != 1 {
		t.Fatalf("down origin got %d requests from 400 visitors, want 1", n)
	}
}

func TestPassThroughSetsVerifiedClientIP(t *testing.T) {
	var xff, cf string
	var mu sync.Mutex
	p, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		xff, cf = r.Header.Get("X-Forwarded-For"), r.Header.Get("CF-Connecting-IP")
		mu.Unlock()
	}, nil)
	r := httptest.NewRequest("POST", "http://site.test/api/x", strings.NewReader("{}"))
	r.RemoteAddr = "192.0.2.10:5555"
	r.Header.Set("X-Forwarded-For", "1.2.3.4")
	r.Header.Set("CF-Connecting-IP", "1.2.3.4")
	p.ServeHTTP(httptest.NewRecorder(), r)
	mu.Lock()
	defer mu.Unlock()
	if xff != "192.0.2.10" || cf != "" {
		t.Fatalf("origin saw XFF=%q CF=%q", xff, cf)
	}
}

func TestPrefetchMakesFirstVisitAHit(t *testing.T) {
	p, o := setup(t, page, nil)
	if err := p.Prefetch("http", "site.test", "/warm?utm_source=x"); err != nil {
		t.Fatal(err)
	}
	if w := get(p, "/warm"); w.Header().Get("X-Cache") != "HIT" || o.hits.Load() != 1 {
		t.Fatalf("got %s with %d origin hits", w.Header().Get("X-Cache"), o.hits.Load())
	}
}

func TestKeyFor(t *testing.T) {
	p, _ := setup(t, page, nil)
	u, _ := url.Parse("https://Site.Test/a?utm_campaign=x&b=1")
	if k := p.KeyFor(u); k != "https://site.test/a?b=1" {
		t.Fatalf("key %q", k)
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	for range 100 {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("condition not met")
}
