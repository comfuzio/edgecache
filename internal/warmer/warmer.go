// Package warmer fills the cache before visitors ask: it crawls the site's
// sitemaps on start and on an interval, and keeps popular pages fresh by
// refreshing them just before they expire.
package warmer

import (
	"context"
	"encoding/xml"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/proxy"
)

var ErrBusy = errors.New("a warm-up is already running")

type RunInfo struct {
	Started  time.Time `json:"started"`
	Duration string    `json:"duration"`
	URLs     int       `json:"urls"`
	Warmed   int       `json:"warmed"`
	Errors   int       `json:"errors"`
}

type Warmer struct {
	cfg     config.WarmConfig
	p       *proxy.Proxy
	scheme  string
	hosts   []string // public host names to warm, each from its own sitemaps
	log     *slog.Logger
	running atomic.Bool
	last    atomic.Pointer[RunInfo]
}

func New(cfg *config.Config, p *proxy.Proxy, log *slog.Logger) *Warmer {
	wc := cfg.Warm
	if !cfg.Cache.Enabled {
		wc.Enabled, wc.RefreshAhead = false, false // nothing to warm in pass-through mode
	}
	hosts := wc.Hosts
	if len(hosts) == 0 {
		hosts = []string{cfg.SiteHost}
	}
	return &Warmer{cfg: wc, p: p, scheme: cfg.SiteScheme, hosts: hosts, log: log}
}

func (w *Warmer) Last() *RunInfo { return w.last.Load() }

func (w *Warmer) Run(ctx context.Context) {
	refresh := time.NewTicker(10 * time.Second)
	defer refresh.Stop()
	crawl := time.NewTicker(w.cfg.Interval.Duration)
	defer crawl.Stop()
	if w.cfg.Enabled {
		go func() {
			select {
			case <-ctx.Done():
			case <-time.After(2 * time.Second): // let the origin settle
				w.warmLogged(ctx)
			}
		}()
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-refresh.C:
			if w.cfg.RefreshAhead {
				w.p.RefreshAhead(ctx, w.cfg.Concurrency)
			}
		case <-crawl.C:
			if w.cfg.Enabled {
				go w.warmLogged(ctx)
			}
		}
	}
}

func (w *Warmer) warmLogged(ctx context.Context) {
	info, err := w.WarmNow(ctx)
	if err != nil && !errors.Is(err, ErrBusy) {
		w.log.Warn("warm-up failed", "err", err)
		return
	}
	if info != nil {
		w.log.Info("warm-up done", "urls", info.URLs, "warmed", info.Warmed, "errors", info.Errors, "took", info.Duration)
	}
}

type job struct{ host, pq string }

// WarmNow crawls every host's sitemaps and puts every listed page in RAM.
func (w *Warmer) WarmNow(ctx context.Context) (*RunInfo, error) {
	if !w.running.CompareAndSwap(false, true) {
		return nil, ErrBusy
	}
	defer w.running.Store(false)
	info := &RunInfo{Started: time.Now()}

	var all []job
	for _, h := range w.hosts {
		for _, pq := range w.collect(ctx, h) {
			all = append(all, job{h, pq})
		}
	}
	info.URLs = len(all)
	var warmed, failed atomic.Int64
	jobs := make(chan job)
	var wg sync.WaitGroup
	for range w.cfg.Concurrency {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range jobs {
				if err := w.p.Prefetch(w.scheme, j.host, j.pq); err != nil {
					failed.Add(1)
				} else {
					warmed.Add(1)
				}
			}
		}()
	}
	for _, j := range all {
		select {
		case jobs <- j:
		case <-ctx.Done():
		}
		if ctx.Err() != nil {
			break
		}
	}
	close(jobs)
	wg.Wait()
	info.Warmed, info.Errors = int(warmed.Load()), int(failed.Load())
	info.Duration = time.Since(info.Started).Round(time.Millisecond).String()
	w.last.Store(info)
	return info, ctx.Err()
}

type sitemapDoc struct {
	URLs []struct {
		Loc string `xml:"loc"`
	} `xml:"url"`
	Sitemaps []struct {
		Loc string `xml:"loc"`
	} `xml:"sitemap"`
}

// collect reads the sitemaps (following sitemap indexes two levels deep) and
// returns paths on host, home page first. The sitemaps are asked for with
// host as the Host header, so a site that answers several domains lists each
// domain's own pages.
func (w *Warmer) collect(ctx context.Context, host string) []string {
	seen := map[string]bool{"/": true}
	out := []string{"/"}
	visited := map[string]bool{}
	var walk func(pq string, depth int)
	walk = func(pq string, depth int) {
		if depth > 2 || visited[pq] || len(out) >= w.cfg.MaxURLs || ctx.Err() != nil {
			return
		}
		visited[pq] = true
		body, err := w.p.OriginGet(ctx, host, pq, 50<<20)
		if err != nil {
			w.log.Warn("sitemap fetch failed", "host", host, "path", pq, "err", err)
			return
		}
		var doc sitemapDoc
		if err := xml.Unmarshal(body, &doc); err != nil {
			w.log.Warn("sitemap parse failed", "host", host, "path", pq, "err", err)
			return
		}
		for _, u := range doc.URLs {
			if p, ok := localPath(u.Loc, host); ok && !seen[p] && len(out) < w.cfg.MaxURLs {
				seen[p] = true
				out = append(out, p)
			}
		}
		for _, s := range doc.Sitemaps {
			if p, ok := localPath(s.Loc, host); ok {
				walk(p, depth+1)
			}
		}
	}
	for _, s := range w.cfg.Sitemaps {
		walk(s, 0)
	}
	return out
}

// localPath turns a sitemap <loc> into a path on host; URLs of other hosts
// (bar the www. twin) are skipped.
func localPath(loc, host string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(loc))
	if err != nil {
		return "", false
	}
	if u.Host != "" {
		h := strings.ToLower(u.Hostname())
		if h != host && h != "www."+host && "www."+h != host {
			return "", false
		}
	}
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery != "" {
		p += "?" + u.RawQuery
	}
	return p, true
}
