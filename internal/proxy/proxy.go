// Package proxy is the request path: firewall, then RAM cache, then origin.
//
// Pages are fetched for the cache as an anonymous visitor: no cookies and only
// a few safe headers are sent, so one visitor can never poison the copy
// another visitor gets (no unkeyed-header cache poisoning), and private pages
// never end up shared.
package proxy

import (
	"context"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/comfuzio/edgecache/internal/assets"
	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
	"github.com/comfuzio/edgecache/internal/flight"
)

type Stats struct {
	Hits         atomic.Int64
	Misses       atomic.Int64
	Stale        atomic.Int64
	StaleError   atomic.Int64
	Bypass       atomic.Int64
	Uncacheable  atomic.Int64
	OriginErrors atomic.Int64
	Refreshes    atomic.Int64
	UnknownHost  atomic.Int64
}

// Counter getters, so a request can count in its site and in the totals.
func cHits(s *Stats) *atomic.Int64         { return &s.Hits }
func cMisses(s *Stats) *atomic.Int64       { return &s.Misses }
func cStale(s *Stats) *atomic.Int64        { return &s.Stale }
func cStaleError(s *Stats) *atomic.Int64   { return &s.StaleError }
func cBypass(s *Stats) *atomic.Int64       { return &s.Bypass }
func cUncacheable(s *Stats) *atomic.Int64  { return &s.Uncacheable }
func cOriginErrors(s *Stats) *atomic.Int64 { return &s.OriginErrors }
func cRefreshes(s *Stats) *atomic.Int64    { return &s.Refreshes }

type Proxy struct {
	cfg       *config.Config
	origin    *url.URL
	cache     *cache.Cache // the shared RAM pool
	fw        *firewall.Firewall
	assets    *assets.Assets
	transport *http.Transport
	client    *http.Client
	rp        *httputil.ReverseProxy
	flights   flight.Group[*fetched]
	backoff   sync.Map // cache key -> time.Time before which the origin is not asked again
	sites     atomic.Pointer[table]
	Stats     Stats

	maxBody int64
}

func (p *Proxy) count(s *site, c func(*Stats) *atomic.Int64) {
	c(&p.Stats).Add(1)
	if s != nil {
		c(s.stats).Add(1)
	}
}

// fetched is one origin answer, shared by every request that waited on it.
type fetched struct {
	entry     *cache.Entry // the buffered response
	cacheable bool
	// Responses too big for RAM are not buffered: the request that fetched
	// them streams stream (after prefix); the others go to the origin themselves.
	stream *http.Response
	prefix []byte
}

type decisionKey struct{}
type siteKey struct{}

// New builds the proxy. c is the shared RAM pool and fw the main firewall:
// in single-site mode they serve the site; in multi-site mode they serve
// sites without a pool of their own and hosts no site lists.
func New(cfg *config.Config, c *cache.Cache, fw *firewall.Firewall, as *assets.Assets) (*Proxy, error) {
	origin, err := url.Parse(cfg.Origin)
	if err != nil {
		return nil, err
	}
	p := &Proxy{
		cfg: cfg, origin: origin, cache: c, fw: fw, assets: as,
		maxBody: int64(cfg.MaxBodyMB) << 20,
	}
	t, err := p.buildTable(cfg, nil)
	if err != nil {
		return nil, err
	}
	p.sites.Store(t)
	p.transport = &http.Transport{
		Proxy:                 nil,
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          1024,
		MaxIdleConnsPerHost:   256,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: cfg.OriginTimeout.Duration,
	}
	p.client = &http.Client{
		Transport: p.transport,
		// Redirects are answers to cache, not to follow.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	p.rp = &httputil.ReverseProxy{
		Rewrite:   p.rewritePass,
		Transport: p.transport,
		ModifyResponse: func(resp *http.Response) error {
			resp.Header.Set("X-Cache", "BYPASS")
			p.addSecurityHeaders(resp.Header)
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			s, _ := r.Context().Value(siteKey{}).(*site)
			p.count(s, cOriginErrors)
			http.Error(w, "Bad Gateway", http.StatusBadGateway)
		},
	}
	return p, nil
}

func (p *Proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := hostOnly(r.Host)
	s := p.sites.Load().lookup(host)
	if s == nil {
		p.Stats.UnknownHost.Add(1)
		http.Error(w, http.StatusText(http.StatusMisdirectedRequest), http.StatusMisdirectedRequest)
		return
	}
	d := s.fw.Check(r)
	if !d.Allowed {
		http.Error(w, http.StatusText(d.Status), d.Status)
		return
	}
	if p.assets != nil && strings.HasPrefix(r.URL.Path, "/_ec/") {
		p.assets.ServeHTTP(w, r)
		return
	}
	ctx := context.WithValue(r.Context(), decisionKey{}, d)
	r = r.WithContext(context.WithValue(ctx, siteKey{}, s))
	if !s.cfg.Enabled || s.bypassReason(r) != "" {
		p.count(s, cBypass)
		p.pass(w, r)
		return
	}

	pq := normalizePath(r.URL, s.ignoreParams)
	key := d.Proto + "://" + host + pq
	now := time.Now()

	stale := s.store.Get(key)
	if stale != nil {
		switch {
		case now.Before(stale.FreshUntil):
			stale.Hit()
			p.count(s, cHits)
			cache.Write(w, r, stale, "HIT")
			return
		case now.Before(stale.StaleUntil):
			stale.Hit()
			p.count(s, cStale)
			p.revalidate(s, d.Proto, host, pq)
			cache.Write(w, r, stale, "STALE")
			return
		case now.Before(stale.ErrorUntil) && p.inBackoff(key, now):
			// The origin just failed for this page: don't ask again yet.
			p.count(s, cStaleError)
			cache.Write(w, r, stale, "STALE-ERROR")
			return
		}
	}

	f, err, leader := p.flights.Do(key, func() (*fetched, error) {
		f, err := p.fetch(s, d.Proto, host, pq, r.Header, d.ClientIP.String())
		p.noteResult(key, f, err)
		return f, err
	})
	if (err != nil || (f.entry != nil && f.entry.Status >= 500)) && stale != nil && now.Before(stale.ErrorUntil) {
		if err == nil && f.stream != nil && leader {
			f.stream.Body.Close()
		}
		p.count(s, cStaleError)
		cache.Write(w, r, stale, "STALE-ERROR")
		return
	}
	switch {
	case err != nil:
		p.count(s, cOriginErrors)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
	case f.stream != nil:
		p.count(s, cUncacheable)
		if leader {
			p.streamLarge(w, r, f)
		} else {
			p.pass(w, r)
		}
	case f.cacheable:
		p.count(s, cMisses)
		cache.Write(w, r, f.entry, "MISS")
	case leader:
		// Not shareable (Set-Cookie, private...): only the request that
		// fetched it may have it.
		p.count(s, cUncacheable)
		cache.Write(w, r, f.entry, "UNCACHEABLE")
	default:
		p.count(s, cUncacheable)
		p.pass(w, r)
	}
}

// fetch asks the origin for a page as an anonymous visitor and stores the
// answer when it may be shared.
func (p *Proxy) fetch(s *site, scheme, host, pq string, client http.Header, clientIP string) (*fetched, error) {
	// The timeout covers headers and buffered bodies; a large file that is
	// streamed on gets no deadline (the timer is stopped), so slow downloads
	// are not cut off.
	ctx, cancel := context.WithCancel(context.Background())
	timer := time.AfterFunc(p.cfg.OriginTimeout.Duration, cancel)
	target := strings.TrimRight(s.origin.String(), "/") + pq
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		cancel()
		return nil, err
	}
	if p.cfg.PreserveHost {
		req.Host = host
	}
	for _, h := range []string{"Accept", "Accept-Language", "User-Agent"} {
		if v := client.Get(h); v != "" {
			req.Header.Set(h, v)
		}
	}
	if req.Header.Get("User-Agent") == "" {
		req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; EdgeCache/0.1)")
	}
	req.Header.Set("X-Forwarded-Proto", scheme)
	req.Header.Set("X-Forwarded-Host", host)
	if clientIP != "" {
		req.Header.Set("X-Forwarded-For", clientIP)
		req.Header.Set("X-Real-IP", clientIP)
	}
	req.Header.Set("X-EdgeCache", "fetch")

	resp, err := p.client.Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	cacheable, ttl := responsePolicy(&s.cfg, resp, pq)
	if resp.ContentLength > s.maxObject {
		timer.Stop()
		resp.Body = cancelOnClose{resp.Body, cancel}
		return &fetched{stream: resp}, nil
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, s.maxObject+1))
	if err != nil {
		resp.Body.Close()
		cancel()
		return nil, err
	}
	if int64(len(body)) > s.maxObject {
		timer.Stop()
		resp.Body = cancelOnClose{resp.Body, cancel}
		return &fetched{stream: resp, prefix: body}, nil
	}
	timer.Stop()
	resp.Body.Close()
	cancel()

	e := p.buildEntry(s, scheme, host, pq, resp, body, cacheable, ttl)
	key := scheme + "://" + host + pq
	if cacheable {
		s.store.Set(e)
	} else if resp.StatusCode < 500 {
		s.store.Delete(key) // the page stopped being cacheable
	}
	return &fetched{entry: e, cacheable: cacheable}, nil
}

var hopHeaders = []string{
	"Connection", "Keep-Alive", "Proxy-Connection", "Proxy-Authenticate", "Proxy-Authorization",
	"Te", "Trailer", "Transfer-Encoding", "Upgrade", "Content-Length", "Date", "Age",
}

func (p *Proxy) buildEntry(s *site, scheme, host, pq string, resp *http.Response, body []byte, cacheable bool, ttl time.Duration) *cache.Entry {
	h := resp.Header.Clone()
	for _, f := range h.Values("Connection") {
		for _, name := range strings.Split(f, ",") {
			h.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range hopHeaders {
		h.Del(name)
	}
	p.addSecurityHeaders(h)
	now := time.Now()
	e := &cache.Entry{
		Key: scheme + "://" + host + pq, Scheme: scheme, Host: host, PathQuery: pq,
		Status: resp.StatusCode, Header: h, Body: body, StoredAt: now,
	}
	if !cacheable {
		return e
	}
	h.Del("Set-Cookie")
	h.Del("ETag")
	ct := h.Get("Content-Type")
	if p.assets != nil && p.assets.RewriteEnabled() && isHTML(ct) && h.Get("Content-Encoding") == "" {
		e.Body = p.assets.RewriteHTML(body)
	}
	if h.Get("Content-Encoding") == "" && cache.Compressible(ct) {
		e.Gzip = cache.Compress(e.Body)
	}
	e.ETag = cache.ETagFor(e.Body)
	e.FreshUntil = now.Add(ttl)
	e.StaleUntil = e.FreshUntil.Add(s.cfg.StaleWhileRevalidate.Duration)
	e.ErrorUntil = e.FreshUntil.Add(s.cfg.StaleIfError.Duration)
	return e
}

func isHTML(ct string) bool {
	mt, _, _ := mime.ParseMediaType(ct)
	return mt == "text/html" || mt == "application/xhtml+xml"
}

func (p *Proxy) addSecurityHeaders(h http.Header) {
	if !p.cfg.SecurityHeaders {
		return
	}
	if h.Get("X-Content-Type-Options") == "" {
		h.Set("X-Content-Type-Options", "nosniff")
	}
	if h.Get("Referrer-Policy") == "" {
		h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
	}
	if p.cfg.FrameOptions != "" && h.Get("X-Frame-Options") == "" && !strings.Contains(h.Get("Content-Security-Policy"), "frame-ancestors") {
		h.Set("X-Frame-Options", p.cfg.FrameOptions)
	}
}

// failBackoff is how long a page whose origin fetch failed (error or 5xx) is
// left alone: it keeps being served from cache and the origin is not asked
// again for it. Without this, every visitor of a stale page during an outage
// would fire another request at the struggling origin.
const failBackoff = 5 * time.Second

var errBackoff = errors.New("origin failed recently for this page; backing off")

func (p *Proxy) inBackoff(key string, now time.Time) bool {
	v, ok := p.backoff.Load(key)
	return ok && now.Before(v.(time.Time))
}

func (p *Proxy) noteResult(key string, f *fetched, err error) {
	if err != nil || (f.entry != nil && f.entry.Status >= 500) {
		p.backoff.Store(key, time.Now().Add(failBackoff))
		return
	}
	p.backoff.Delete(key)
}

// sweepBackoff forgets expired back-offs so the map cannot grow without bound.
func (p *Proxy) sweepBackoff(now time.Time) {
	p.backoff.Range(func(k, v any) bool {
		if !now.Before(v.(time.Time)) {
			p.backoff.Delete(k)
		}
		return true
	})
}

// revalidate refreshes a key in the background unless that is already
// running or the origin failed for it moments ago.
func (p *Proxy) revalidate(s *site, scheme, host, pq string) {
	key := scheme + "://" + host + pq
	if p.flights.InFlight(key) || p.inBackoff(key, time.Now()) {
		return
	}
	go p.refresh(s, scheme, host, pq)
}

func (p *Proxy) refresh(s *site, scheme, host, pq string) error {
	key := scheme + "://" + host + pq
	if p.inBackoff(key, time.Now()) {
		return errBackoff
	}
	f, err, leader := p.flights.Do(key, func() (*fetched, error) {
		f, err := p.fetch(s, scheme, host, pq, http.Header{}, "")
		p.noteResult(key, f, err)
		return f, err
	})
	if err != nil {
		p.count(s, cOriginErrors)
		return err
	}
	if f.stream != nil && leader {
		f.stream.Body.Close()
	}
	p.count(s, cRefreshes)
	return nil
}

// Prefetch puts a page in RAM unless a fresh copy is already there. The warmer
// calls it so pages are ready before anyone asks.
func (p *Proxy) Prefetch(scheme, host, pq string) error {
	s := p.sites.Load().lookup(hostOnly(host))
	if s == nil || !s.cfg.Enabled {
		return nil
	}
	u, err := url.ParseRequestURI(pq)
	if err != nil {
		return err
	}
	pq = normalizePath(u, s.ignoreParams)
	if e := s.store.Get(scheme + "://" + host + pq); e != nil && time.Now().Before(e.FreshUntil) {
		return nil
	}
	return p.refresh(s, scheme, host, pq)
}

// RefreshAhead re-fetches pages that were read since they were stored and
// are in the last quarter of their freshness, so popular pages never expire
// in front of a visitor. Pages nobody reads drop out of this on their own.
func (p *Proxy) RefreshAhead(ctx context.Context, workers int) int {
	now := time.Now()
	p.sweepBackoff(now)
	t := p.sites.Load()
	type job struct {
		s *site
		e *cache.Entry
	}
	var due []job
	p.Range(func(e *cache.Entry) bool {
		if e.Host == "" || e.Hits() == 0 || !now.Before(e.StaleUntil) {
			return true
		}
		if now.After(e.FreshUntil.Add(-e.TTL() / 4)) {
			if s := t.lookup(e.Host); s != nil && s.cfg.Enabled {
				due = append(due, job{s, e})
			}
		}
		return true
	})
	sem := make(chan struct{}, max(workers, 1))
	var wg sync.WaitGroup
	for _, j := range due {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			p.refresh(j.s, j.e.Scheme, j.e.Host, j.e.PathQuery)
		}()
	}
	wg.Wait()
	return len(due)
}

// Run does the proxy's background housekeeping until ctx ends: pruning the
// rate limiters of every site's firewall.
func (p *Proxy) Run(ctx context.Context) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			p.pruneLimiters(now)
		}
	}
}

// OriginGet fetches a raw document (a sitemap) from the origin, uncached.
func (p *Proxy) OriginGet(ctx context.Context, host, pq string, limit int64) ([]byte, error) {
	origin := p.origin
	if s := p.sites.Load().lookup(hostOnly(host)); s != nil {
		origin = s.origin
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(origin.String(), "/")+pq, nil)
	if err != nil {
		return nil, err
	}
	if p.cfg.PreserveHost {
		req.Host = host
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; EdgeCache-Warmer/0.1)")
	req.Header.Set("X-Forwarded-Proto", p.cfg.SiteScheme)
	resp, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("origin answered " + resp.Status)
	}
	return io.ReadAll(io.LimitReader(resp.Body, limit))
}

// KeyFor returns the cache key a URL is stored under.
func (p *Proxy) KeyFor(u *url.URL) string {
	host := hostOnly(u.Host)
	var ignore []string
	if s := p.sites.Load().lookup(host); s != nil {
		ignore = s.ignoreParams
	}
	return u.Scheme + "://" + host + normalizePath(u, ignore)
}

func (p *Proxy) pass(w http.ResponseWriter, r *http.Request) {
	if p.maxBody > 0 {
		if r.ContentLength > p.maxBody {
			http.Error(w, "Request Entity Too Large", http.StatusRequestEntityTooLarge)
			return
		}
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, p.maxBody)
		}
	}
	p.rp.ServeHTTP(w, r)
}

// rewritePass prepares a pass-through request. Forwarding headers from the
// visitor are replaced with ones we checked, so the origin cannot be fooled
// about the client IP.
func (p *Proxy) rewritePass(pr *httputil.ProxyRequest) {
	origin := p.origin
	if s, _ := pr.In.Context().Value(siteKey{}).(*site); s != nil {
		origin = s.origin
	}
	pr.SetURL(origin)
	if p.cfg.PreserveHost {
		pr.Out.Host = pr.In.Host
	}
	d, _ := pr.In.Context().Value(decisionKey{}).(firewall.Decision)
	for _, h := range []string{"CF-Connecting-IP", "True-Client-IP", "X-Real-IP", "X-Client-IP", "Forwarded"} {
		pr.Out.Header.Del(h)
	}
	ip := d.ClientIP.String()
	pr.Out.Header.Set("X-Forwarded-For", ip)
	pr.Out.Header.Set("X-Real-IP", ip)
	if d.ViaCloudflare {
		pr.Out.Header.Set("CF-Connecting-IP", ip)
	}
	pr.Out.Header.Set("X-Forwarded-Proto", d.Proto)
	pr.Out.Header.Set("X-Forwarded-Host", pr.In.Host)
}

func (p *Proxy) streamLarge(w http.ResponseWriter, r *http.Request, f *fetched) {
	defer f.stream.Body.Close()
	h := w.Header()
	for k, vs := range f.stream.Header {
		h[k] = vs
	}
	for _, name := range hopHeaders[:len(hopHeaders)-3] { // keep Content-Length, Date, Age
		h.Del(name)
	}
	h.Set("X-Cache", "BYPASS")
	p.addSecurityHeaders(h)
	w.WriteHeader(f.stream.StatusCode)
	if r.Method == http.MethodHead {
		return
	}
	w.Write(f.prefix)
	io.Copy(w, f.stream.Body)
}

type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}
