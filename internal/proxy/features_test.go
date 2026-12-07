package proxy

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/crowdsec"
	"github.com/comfuzio/edgecache/internal/firewall"
)

// The E-Arena setup: browsers always revalidate, the edge keeps 60 s.
func TestEdgeOnlyTTL(t *testing.T) {
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
		w.Header().Set("X-Accel-Expires", "60")
		w.Header().Set("Surrogate-Control", "max-age=60")
		page(w, r)
	}, func(c *config.Config) { c.Cache.Aggressive = false })
	get(p, "/a")
	w := get(p, "/a")
	if w.Header().Get("X-Cache") != "HIT" || o.hits.Load() != 1 {
		t.Fatalf("not cached: %s, origin %d", w.Header().Get("X-Cache"), o.hits.Load())
	}
	if w.Header().Get("Cache-Control") != "public, max-age=0, must-revalidate" {
		t.Fatalf("browser Cache-Control changed: %q", w.Header().Get("Cache-Control"))
	}
	if w.Header().Get("X-Accel-Expires") != "" || w.Header().Get("Surrogate-Control") != "" {
		t.Fatal("edge-only headers leaked to the browser")
	}
	e := p.cache.Get("http://site.test/a")
	if ttl := e.TTL(); ttl != 60*time.Second {
		t.Fatalf("ttl %v", ttl)
	}
}

func TestEdgeTTLHeaders(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	cases := []struct {
		name     string
		hdr      map[string]string
		ttl      time.Duration
		explicit bool
		store    bool
	}{
		{"none", nil, 0, false, true},
		{"x-accel seconds", map[string]string{"X-Accel-Expires": "90"}, 90 * time.Second, true, true},
		{"x-accel zero", map[string]string{"X-Accel-Expires": "0"}, 0, true, false},
		{"x-accel at", map[string]string{"X-Accel-Expires": "@1000030"}, 30 * time.Second, true, true},
		{"x-accel past", map[string]string{"X-Accel-Expires": "@999999"}, -time.Second, true, false},
		{"surrogate wins", map[string]string{"Surrogate-Control": "max-age=10", "X-Accel-Expires": "90"}, 10 * time.Second, true, true},
		{"surrogate no-store", map[string]string{"Surrogate-Control": "no-store", "X-Accel-Expires": "90"}, 0, true, false},
		{"s-maxage", map[string]string{"Cache-Control": "public, max-age=0, s-maxage=120"}, 120 * time.Second, true, true},
		{"garbage", map[string]string{"X-Accel-Expires": "soon"}, 0, false, true},
	}
	for _, c := range cases {
		h := http.Header{}
		for k, v := range c.hdr {
			h.Set(k, v)
		}
		ttl, explicit, store := edgeTTL(h, parseCacheControl(h.Get("Cache-Control")), now)
		if ttl != c.ttl || explicit != c.explicit || store != c.store {
			t.Errorf("%s: got %v %v %v", c.name, ttl, explicit, store)
		}
	}
}

func TestXAccelExpiresZeroNotCachedEvenAggressive(t *testing.T) {
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Accel-Expires", "0")
		page(w, r)
	}, nil)
	get(p, "/a")
	get(p, "/a")
	if o.hits.Load() != 2 {
		t.Fatalf("X-Accel-Expires: 0 was cached (origin %d)", o.hits.Load())
	}
}

// Language and analytics cookies keep pages cached; the session cookie
// (ea_sid) bypasses; the language cookie picks the cached version.
func TestVaryCookiesAndSessionBypass(t *testing.T) {
	var cookiesSeen atomic.Value
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		cookiesSeen.Store(r.Header.Get("Cookie"))
		lang := "el"
		if c, err := r.Cookie("lang"); err == nil {
			lang = c.Value
		}
		w.Header().Set("Content-Type", "text/html")
		w.Header().Set("Vary", "Accept-Encoding, Cookie")
		io.WriteString(w, "lang="+lang)
	}, func(c *config.Config) {
		c.Cache.SessionCookies = []string{"ea_sid"}
		c.Cache.VaryCookies = []string{"lang"}
	})
	body := func(w *httptest.ResponseRecorder) string { return w.Body.String() }

	if w := get(p, "/", "Cookie", "_ga=GA1.2.3; lang=en"); body(w) != "lang=en" || w.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("en miss: %q %s", body(w), w.Header().Get("X-Cache"))
	}
	if got := cookiesSeen.Load(); got != "lang=en" {
		t.Fatalf("origin got cookies %q, want only lang=en", got)
	}
	if w := get(p, "/", "Cookie", "lang=en; _gid=1"); body(w) != "lang=en" || w.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("en hit: %q %s", body(w), w.Header().Get("X-Cache"))
	}
	if w := get(p, "/"); body(w) != "lang=el" || w.Header().Get("X-Cache") != "MISS" {
		t.Fatalf("default: %q %s", body(w), w.Header().Get("X-Cache"))
	}
	if w := get(p, "/", "Cookie", "ea_sid=abc; lang=en"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("session cookie not bypassed: %s", w.Header().Get("X-Cache"))
	}
	if w := get(p, "/", "Cookie", "lang=<script>"); w.Header().Get("X-Cache") != "BYPASS" {
		t.Fatalf("odd vary value cached: %s", w.Header().Get("X-Cache"))
	}
	before := o.hits.Load()
	if n := p.PurgeURL(mustURL("http://site.test/")); n != 2 {
		t.Fatalf("purge removed %d entries, want 2 (default + en)", n)
	}
	get(p, "/", "Cookie", "lang=en")
	if o.hits.Load() != before+1 {
		t.Fatal("purged variant still served")
	}
}

// Without vary_cookies, Vary: Cookie still means "don't share".
func TestVaryCookieWithoutVaryCookiesNotCached(t *testing.T) {
	p, o := setup(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Vary", "Cookie")
		page(w, r)
	}, nil)
	get(p, "/a")
	get(p, "/a")
	if o.hits.Load() != 2 {
		t.Fatal("Vary: Cookie cached without vary_cookies")
	}
}

// Two domains on one origin keep separate copies.
func TestHostIsPartOfTheKey(t *testing.T) {
	p, _ := setup(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "host="+r.Host)
	}, func(c *config.Config) { c.AllowedHosts = []string{"e-arena.gr", "e-arena.eu"} })
	gr := getHost(p, "e-arena.gr", "/")
	eu := getHost(p, "e-arena.eu", "/")
	if gr.Body.String() != "host=e-arena.gr" || eu.Body.String() != "host=e-arena.eu" {
		t.Fatalf("hosts mixed: %q %q", gr.Body.String(), eu.Body.String())
	}
	if w := getHost(p, "e-arena.eu", "/"); w.Header().Get("X-Cache") != "HIT" || w.Body.String() != "host=e-arena.eu" {
		t.Fatalf("eu hit: %s %q", w.Header().Get("X-Cache"), w.Body.String())
	}
}

func TestStaticDirs(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "img"), 0o755)
	os.WriteFile(filepath.Join(dir, "img", "a.png"), []byte("\x89PNG fake"), 0o644)
	outside := filepath.Join(filepath.Dir(dir), "secret.txt")
	os.WriteFile(outside, []byte("secret"), 0o644)
	t.Cleanup(func() { os.Remove(outside) })

	p, o := setup(t, page, func(c *config.Config) {
		c.StaticDirs = []config.StaticDir{{Prefix: "/uploads/", Dir: dir, Immutable: true}}
	})
	defer p.closeStatic()
	w := get(p, "/uploads/img/a.png")
	if w.Code != 200 || w.Body.String() != "\x89PNG fake" || w.Header().Get("X-Cache") != "LOCAL" {
		t.Fatalf("file: %d %q %s", w.Code, w.Body.String(), w.Header().Get("X-Cache"))
	}
	if cc := w.Header().Get("Cache-Control"); cc != "public, max-age=31536000, immutable" {
		t.Fatalf("cache-control %q", cc)
	}
	if ct := w.Header().Get("Content-Type"); ct != "image/png" {
		t.Fatalf("content-type %q", ct)
	}
	for _, path := range []string{"/uploads/img/", "/uploads/img", "/uploads/missing.png", "/uploads/../secret.txt", "/uploads/%2e%2e/secret.txt"} {
		// 404 here, or 400 from the firewall's path check (dot segments).
		if w := get(p, path); w.Code != 404 && w.Code != 400 {
			t.Errorf("%s: %d %q", path, w.Code, w.Body.String())
		}
	}
	r := httptest.NewRequest("POST", "http://site.test/uploads/img/a.png", strings.NewReader("x"))
	r.RemoteAddr = "192.0.2.10:5555"
	rec := httptest.NewRecorder()
	p.ServeHTTP(rec, r)
	if rec.Code != 405 {
		t.Fatalf("POST: %d", rec.Code)
	}
	if o.hits.Load() != 0 {
		t.Fatal("origin was asked for local files")
	}
	if w := get(p, "/uploads-not/x"); w.Header().Get("X-Cache") == "LOCAL" {
		t.Fatal("prefix matched a longer name")
	}
}

// Server-Sent Events go through unbuffered and outlive ReadTimeout.
func TestSSEStreamsAndOutlivesReadTimeout(t *testing.T) {
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-cache")
		rc := http.NewResponseController(w)
		for i := range 4 {
			fmt.Fprintf(w, "data: %d\n\n", i)
			rc.Flush()
			time.Sleep(250 * time.Millisecond)
		}
	}))
	defer origin.Close()
	for _, accept := range []string{"text/event-stream", "*/*"} { // pass-through, and the fetch path
		t.Run(accept, func(t *testing.T) {
			cfg := config.Defaults()
			cfg.Origin = origin.URL
			cfg.Firewall.RateLimitRPS = 0
			if err := cfg.Validate(); err != nil {
				t.Fatal(err)
			}
			fw, _ := firewall.New(cfg.Firewall, cfg.AllowedHosts)
			p, _ := New(cfg, cache.New(64<<20), fw, nil)
			srv := httptest.NewUnstartedServer(p)
			srv.Config.ReadTimeout = 300 * time.Millisecond
			srv.Start()
			defer srv.Close()

			req, _ := http.NewRequest("GET", srv.URL+"/events", nil)
			req.Header.Set("Accept", accept)
			start := time.Now()
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			br := bufio.NewReader(resp.Body)
			first, _ := br.ReadString('\n')
			if first != "data: 0\n" || time.Since(start) > 200*time.Millisecond {
				t.Fatalf("first event %q after %v (buffered?)", first, time.Since(start))
			}
			rest, err := io.ReadAll(br)
			if err != nil || !strings.Contains(string(rest), "data: 3") {
				t.Fatalf("stream cut: %q %v", rest, err)
			}
		})
	}
}

// CrowdSec: a banned IP is refused by the firewall; AppSec blocks a bad
// request and fails open when it is down.
func TestCrowdSec(t *testing.T) {
	var appsecDown atomic.Bool
	var appsecSaw atomic.Value
	lapi := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Api-Key") != "k" && r.Header.Get("X-Crowdsec-Appsec-Api-Key") != "k" {
			w.WriteHeader(403)
			return
		}
		switch r.URL.Path {
		case "/v1/decisions/stream":
			json.NewEncoder(w).Encode(map[string]any{"new": []map[string]string{
				{"duration": "1h", "scope": "Ip", "type": "ban", "value": "203.0.113.5"},
				{"duration": "1h", "scope": "Range", "type": "ban", "value": "198.51.100.0/24"},
			}, "deleted": nil})
		default:
			// AppSec
			if appsecDown.Load() {
				w.WriteHeader(500)
				return
			}
			appsecSaw.Store(r.Method + " " + r.Header.Get("X-Crowdsec-Appsec-Uri") + " " + r.Header.Get("X-Crowdsec-Appsec-Ip"))
			if strings.Contains(r.Header.Get("X-Crowdsec-Appsec-Uri"), "union") {
				w.WriteHeader(403)
				io.WriteString(w, `{"action":"ban","http_status":403}`)
				return
			}
			io.WriteString(w, `{"action":"allow"}`)
		}
	}))
	defer lapi.Close()

	cs := crowdsec.New(config.CrowdSecConfig{
		LAPIURL: lapi.URL, APIKey: "k", AppSecURL: lapi.URL + "/", AppSecMode: "origin",
		AppSecTimeout: config.Duration{Duration: time.Second}, AppSecMaxBodyKB: 64,
	})
	if err := cs.Pull(t.Context()); err != nil {
		t.Fatal(err)
	}
	p, o := setup(t, page, nil)
	p.fw.External = cs
	p.sites.Load().fallback.fw.External = cs
	p.CrowdSec = cs

	at := func(ip, path string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://site.test"+path, nil)
		r.RemoteAddr = ip + ":5555"
		w := httptest.NewRecorder()
		p.ServeHTTP(w, r)
		return w
	}
	if w := at("203.0.113.5", "/"); w.Code != 403 {
		t.Fatalf("banned IP: %d", w.Code)
	}
	if w := at("198.51.100.77", "/"); w.Code != 403 {
		t.Fatalf("banned range: %d", w.Code)
	}
	if w := at("192.0.2.1", "/?q=1+union+select"); w.Code != 403 {
		t.Fatalf("appsec did not block: %d", w.Code)
	}
	if got, _ := appsecSaw.Load().(string); got != "GET /?q=1+union+select 192.0.2.1" {
		t.Fatalf("appsec saw %q", got)
	}
	if w := at("192.0.2.1", "/ok"); w.Code != 200 {
		t.Fatalf("clean request: %d", w.Code)
	}
	appsecSaw.Store("")
	if w := at("192.0.2.1", "/ok"); w.Code != 200 || w.Header().Get("X-Cache") != "HIT" {
		t.Fatalf("hit: %d", w.Code)
	}
	if got, _ := appsecSaw.Load().(string); got != "" {
		t.Fatal("appsec_mode origin checked a cache hit")
	}
	appsecDown.Store(true)
	if w := at("192.0.2.1", "/new?q=union"); w.Code != 200 {
		t.Fatalf("appsec down did not fail open: %d", w.Code)
	}
	// A POST body reaches AppSec and still reaches the origin whole.
	appsecDown.Store(false)
	var originBody atomic.Value
	o.handler = func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		originBody.Store(string(b))
	}
	r := httptest.NewRequest("POST", "http://site.test/api/comment", strings.NewReader("hello world"))
	r.RemoteAddr = "192.0.2.1:5555"
	w := httptest.NewRecorder()
	p.ServeHTTP(w, r)
	if w.Code != 200 || originBody.Load() != "hello world" {
		t.Fatalf("POST: %d, origin got %q", w.Code, originBody.Load())
	}
	if got, _ := appsecSaw.Load().(string); !strings.HasPrefix(got, "POST ") {
		t.Fatalf("appsec saw %q", got)
	}
	st := cs.Stats()
	if st.BannedIPs != 1 || st.BannedRanges != 1 || st.AppSecBlocks != 1 || st.AppSecErrors != 1 {
		t.Fatalf("stats %+v", st)
	}
	if !cs.Blocked(netip.MustParseAddr("::ffff:203.0.113.5")) {
		t.Fatal("v4-mapped address not matched")
	}
}
