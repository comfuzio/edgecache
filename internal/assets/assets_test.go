package assets

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
)

func newAssets(t *testing.T, facade bool) *Assets {
	t.Helper()
	cfg := config.Defaults().Assets
	cfg.Secret = "0123456789abcdef0123"
	cfg.YouTubeFacade = facade
	a, _, err := New(cfg, cache.New(64<<20))
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestOnlyAllowlistedHTTPS(t *testing.T) {
	a := newAssets(t, false)
	for raw, want := range map[string]bool{
		"https://i.ytimg.com/vi/abc/hqdefault.jpg": true,
		"https://p16-sign.tiktokcdn.com/x.jpeg":    true,
		"http://i.ytimg.com/vi/abc/hqdefault.jpg":  false,
		"https://evil.example/x.jpg":               false,
		"https://tiktokcdn.com.evil.example/x.jpg": false,
		"https://user:pw@i.ytimg.com/x.jpg":        false,
		"https://i.ytimg.com:8443/x.jpg":           false,
	} {
		if _, ok := a.URL(raw); ok != want {
			t.Errorf("URL(%q) ok=%v, want %v", raw, ok, want)
		}
	}
}

func TestTamperedSignatureRejected(t *testing.T) {
	a := newAssets(t, false)
	local, _ := a.URL("https://i.ytimg.com/vi/abc/hqdefault.jpg")
	other, _ := a.URL("https://i.ytimg.com/vi/zzz/hqdefault.jpg")
	// Signature of one URL with the payload of another.
	forged := local[:strings.LastIndex(local, "/")] + other[strings.LastIndex(other, "/"):]
	w := httptest.NewRecorder()
	a.ServeHTTP(w, httptest.NewRequest("GET", forged, nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("forged URL got %d", w.Code)
	}
}

func TestPublicIP(t *testing.T) {
	for s, want := range map[string]bool{
		"8.8.8.8": true, "2606:4700::1": true,
		"127.0.0.1": false, "10.1.2.3": false, "192.168.1.1": false, "169.254.169.254": false,
		"100.64.0.1": false, "::1": false, "fd00::1": false, "::ffff:127.0.0.1": false, "0.0.0.0": false,
	} {
		if PublicIP(netip.MustParseAddr(s)) != want {
			t.Errorf("PublicIP(%s) != %v", s, want)
		}
	}
}

func TestRewriteHTML(t *testing.T) {
	a := newAssets(t, false)
	in := `<p>x</p><img class="a" src="https://i.ytimg.com/vi/abc/hqdefault.jpg" alt="">` +
		`<img src="https://evil.example/x.jpg">` +
		`<source srcset="https://pbs.twimg.com/a.jpg 1x, https://pbs.twimg.com/b.jpg 2x">` +
		`<script src="https://i.ytimg.com/x.js"></script>`
	out := string(a.RewriteHTML([]byte(in)))
	if strings.Contains(out, `src="https://i.ytimg.com/vi/abc`) || !strings.Contains(out, `src="/_ec/x/`) {
		t.Fatalf("allowlisted img not rewritten: %s", out)
	}
	if !strings.Contains(out, "https://evil.example/x.jpg") {
		t.Fatal("non-allowlisted img was rewritten")
	}
	if strings.Contains(out, "pbs.twimg.com/a.jpg") || !strings.Contains(out, " 2x") {
		t.Fatalf("srcset not rewritten: %s", out)
	}
	if !strings.Contains(out, `<script src="https://i.ytimg.com/x.js">`) {
		t.Fatal("script tag must never be touched")
	}
}

func TestYouTubeFacade(t *testing.T) {
	a := newAssets(t, true)
	in := `<html><body><iframe width="560" height="315" src="https://www.youtube.com/embed/dQw4w9WgXcQ?si=x" allowfullscreen></iframe></body></html>`
	out := string(a.RewriteHTML([]byte(in)))
	if !strings.Contains(out, `class="ec-yt"`) || !strings.Contains(out, "<template><iframe") ||
		!strings.Contains(out, `<script src="/_ec/yt.js" defer></script></body>`) || !strings.Contains(out, `src="/_ec/x/`) {
		t.Fatalf("facade not applied: %s", out)
	}
}
