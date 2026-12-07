package warmer

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
	"github.com/comfuzio/edgecache/internal/proxy"
)

// One origin, two domains: each domain's sitemap lists its own pages, and
// each is warmed under its own host.
func TestWarmsEveryHostFromItsOwnSitemap(t *testing.T) {
	var mu sync.Mutex
	var fetched []string
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/sitemap.xml" {
			io.WriteString(w, `<urlset><url><loc>https://`+r.Host+`/news/`+strings.TrimSuffix(r.Host, ".test")+`</loc></url>`+
				`<url><loc>https://elsewhere.test/x</loc></url></urlset>`)
			return
		}
		mu.Lock()
		fetched = append(fetched, r.Host+r.URL.Path)
		mu.Unlock()
		io.WriteString(w, "page")
	}))
	defer origin.Close()

	cfg := config.Defaults()
	cfg.Origin = origin.URL
	cfg.SiteHost = "gr.test"
	cfg.Warm.Hosts = []string{"gr.test", "eu.test"}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	fw, _ := firewall.New(cfg.Firewall, nil)
	p, err := proxy.New(cfg, cache.New(64<<20), fw, nil)
	if err != nil {
		t.Fatal(err)
	}
	w := New(cfg, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	info, err := w.WarmNow(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(fetched)
	want := "eu.test/,eu.test/news/eu,gr.test/,gr.test/news/gr"
	if got := strings.Join(fetched, ","); got != want || info.URLs != 4 || info.Warmed != 4 {
		t.Fatalf("fetched %s (urls %d warmed %d), want %s", got, info.URLs, info.Warmed, want)
	}
}
