package proxy

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/firewall"
)

// site is everything the request path needs to know about one website: its
// rules, its firewall, the RAM pool it stores pages in and its counters.
// Sites are immutable; a reload builds new ones and swaps the table.
type site struct {
	name     string
	hosts    []string
	origin   *url.URL
	cfg      config.CacheConfig
	fw       *firewall.Firewall
	store    *cache.Cache
	ownStore bool // store is this site's own pool, not the shared one
	memoryMB int
	stats    *Stats

	sessionCookies []string
	allowCookies   []string
	anyCookie      bool
	ignoreParams   []string
	bypassPaths    []string
	varyCookies    []string
	maxObject      int64
}

// table maps host names to sites. fallback serves hosts no site lists (nil
// means refuse them).
type table struct {
	exact    map[string]*site
	wildcard map[string]*site // "*.example.com" -> site
	sites    []*site
	fallback *site
	multi    bool
}

func (t *table) lookup(host string) *site {
	if t.multi {
		if s := t.exact[host]; s != nil {
			return s
		}
		for h := host; ; {
			_, rest, ok := strings.Cut(h, ".")
			if !ok || rest == "" {
				break
			}
			if s := t.wildcard["*."+rest]; s != nil {
				return s
			}
			h = rest
		}
	}
	return t.fallback
}

func (p *Proxy) newSite(name string, hosts []string, origin string, memoryMB int, cc config.CacheConfig, fw *firewall.Firewall, old map[string]*site) (*site, error) {
	s := &site{name: name, hosts: hosts, origin: p.origin, cfg: cc, fw: fw, store: p.cache, memoryMB: memoryMB, stats: new(Stats)}
	if origin != "" {
		u, err := url.Parse(origin)
		if err != nil {
			return nil, err
		}
		s.origin = u
	}
	maxObject := int64(cc.MaxObjectMB) << 20
	if memoryMB > 0 {
		s.ownStore = true
		if prev := old[name]; prev != nil && prev.ownStore && prev.memoryMB == memoryMB {
			s.store, s.stats = prev.store, prev.stats // keep the RAM and counters across reloads
		} else {
			s.store = cache.New(int64(memoryMB) << 20)
		}
		maxObject = min(maxObject, int64(memoryMB)<<20/4)
	} else if prev := old[name]; prev != nil && !prev.ownStore {
		s.stats = prev.stats
	}
	s.maxObject = maxObject
	for _, v := range cc.SessionCookies {
		s.sessionCookies = append(s.sessionCookies, strings.ToLower(v))
	}
	for _, v := range cc.AllowCookies {
		s.allowCookies = append(s.allowCookies, strings.ToLower(v))
	}
	s.anyCookie = cc.CookiePolicy == "any"
	for _, v := range cc.IgnoreQueryParams {
		s.ignoreParams = append(s.ignoreParams, strings.ToLower(v))
	}
	for _, v := range cc.BypassPaths {
		s.bypassPaths = append(s.bypassPaths, strings.ToLower(v))
	}
	for _, v := range cc.VaryCookies {
		if v = strings.TrimSpace(v); v != "" {
			s.varyCookies = append(s.varyCookies, v)
		}
	}
	return s, nil
}

// buildTable turns a config into a site table. old is the table being
// replaced (nil at start): sites that keep their name and RAM budget keep
// their cached pages and counters.
func (p *Proxy) buildTable(cfg *config.Config, old *table) (*table, error) {
	prev := map[string]*site{}
	if old != nil {
		for _, s := range old.sites {
			prev[s.name] = s
		}
		if old.fallback != nil {
			prev[old.fallback.name] = old.fallback
		}
	}
	t := &table{exact: map[string]*site{}, wildcard: map[string]*site{}, multi: cfg.MultiSite()}
	if !t.multi {
		// One site that answers for every allowed host, behind the main firewall.
		s, err := p.newSite(cfg.SiteHost, cfg.AllowedHosts, "", 0, cfg.Cache, p.fw, prev)
		if err != nil {
			return nil, err
		}
		t.fallback = s
		t.sites = []*site{s}
		return t, nil
	}
	resolved, err := cfg.ResolveSites()
	if err != nil {
		return nil, err
	}
	for _, r := range resolved {
		fw, err := firewall.New(r.Firewall, nil)
		if err != nil {
			return nil, fmt.Errorf("site %q: %w", r.Name, err)
		}
		fw.ShareRanges(p.fw)
		fw.Logf = p.fw.Logf
		if r.Firewall.CloudflareOnly {
			p.fw.NeedsCloudflare()
		}
		s, err := p.newSite(r.Name, r.Hosts, r.Origin, r.MemoryMB, r.Cache, fw, prev)
		if err != nil {
			return nil, fmt.Errorf("site %q: %w", r.Name, err)
		}
		for _, h := range r.Hosts {
			if strings.HasPrefix(h, "*.") {
				t.wildcard[h] = s
			} else {
				t.exact[h] = s
			}
		}
		t.sites = append(t.sites, s)
	}
	if cfg.UnknownHosts == "pass" {
		cc := cfg.Cache
		cc.Enabled = false // never cache a host nobody configured
		s, err := p.newSite("_unknown", nil, "", 0, cc, p.fw, prev)
		if err != nil {
			return nil, err
		}
		t.fallback = s
	}
	return t, nil
}

// Reload swaps in the sites and per-site rules of a new config. Listen
// addresses, the admin token, assets, warming and the server-wide firewall
// keep their start-up values. Hosts that no longer belong to a site are
// purged from the shared pool.
func (p *Proxy) Reload(cfg *config.Config) error {
	if cfg.MultiSite() != p.sites.Load().multi {
		return fmt.Errorf("switching between single-site and multi-site mode needs a restart")
	}
	old := p.sites.Load()
	t, err := p.buildTable(cfg, old)
	if err != nil {
		return err
	}
	p.sites.Store(t)
	for _, s := range old.sites {
		for _, h := range s.hosts {
			if ns := t.lookup(h); ns == nil || ns.name != s.name || ns.store != s.store {
				p.purgeHost(s.store, h)
			}
		}
	}
	return nil
}

func (p *Proxy) purgeHost(store *cache.Cache, host string) {
	if strings.HasPrefix(host, "*.") {
		suffix := host[1:] // ".example.com"
		store.DeleteFunc(func(e *cache.Entry) bool { return strings.HasSuffix(e.Host, suffix) })
		return
	}
	for _, scheme := range []string{"http://", "https://"} {
		store.DeletePrefix(scheme + host + "/")
	}
}

// stores returns every RAM pool in use: the shared one first.
func (p *Proxy) stores() []*cache.Cache {
	out := []*cache.Cache{p.cache}
	for _, s := range p.sites.Load().sites {
		if s.ownStore {
			out = append(out, s.store)
		}
	}
	return out
}

// storeFor returns the pool a host's pages live in.
func (p *Proxy) storeFor(host string) *cache.Cache {
	if s := p.sites.Load().lookup(host); s != nil {
		return s.store
	}
	return p.cache
}

// Range calls fn for every cached entry in every pool.
func (p *Proxy) Range(fn func(*cache.Entry) bool) {
	stop := false
	for _, c := range p.stores() {
		c.Range(func(e *cache.Entry) bool {
			if !fn(e) {
				stop = true
			}
			return !stop
		})
		if stop {
			return
		}
	}
}

// PurgePrefix removes every entry whose key starts with prefix ("" = all),
// from every pool.
func (p *Proxy) PurgePrefix(prefix string) int {
	n := 0
	for _, c := range p.stores() {
		n += c.DeletePrefix(prefix)
	}
	return n
}

// PurgeURL removes one page: its http and https copies and every version
// kept for vary cookies.
func (p *Proxy) PurgeURL(u *url.URL) int {
	n := 0
	s := p.sites.Load().lookup(hostOnly(u.Host))
	store := p.cache
	if s != nil {
		store = s.store
	}
	v := *u
	for _, scheme := range []string{"https", "http"} {
		v.Scheme = scheme
		key := p.KeyFor(&v)
		if store.Delete(key) {
			n++
		}
		if s != nil && len(s.varyCookies) > 0 {
			n += store.DeletePrefix(key + "#")
		}
	}
	return n
}

// CacheStats adds up every pool.
func (p *Proxy) CacheStats() cache.Stats {
	var out cache.Stats
	for _, c := range p.stores() {
		s := c.Stats()
		out.Entries += s.Entries
		out.UsedBytes += s.UsedBytes
		out.MaxBytes += s.MaxBytes
		out.Evictions += s.Evictions
	}
	return out
}

// FirewallStats adds up every site's firewall (and the main one).
func (p *Proxy) FirewallStats() firewall.Stats {
	out := p.fw.Stats()
	t := p.sites.Load()
	if !t.multi {
		return out
	}
	for _, s := range t.sites {
		fs := s.fw.Stats()
		out.Passed += fs.Passed
		for k, v := range fs.Blocked {
			out.Blocked[k] += v
		}
	}
	return out
}

// SiteStats is one site's part of /stats.
type SiteStats struct {
	Hosts    []string       `json:"hosts"`
	Pool     string         `json:"pool"`
	Cache    *cache.Stats   `json:"cache,omitempty"`
	Caching  bool           `json:"caching"`
	Requests map[string]any `json:"requests"`
	Firewall firewall.Stats `json:"firewall"`
	Rules    map[string]any `json:"rules"`
}

// SitesStats reports each site (multi-site mode only; nil otherwise).
func (p *Proxy) SitesStats() map[string]SiteStats {
	t := p.sites.Load()
	if !t.multi {
		return nil
	}
	out := map[string]SiteStats{}
	all := t.sites
	if t.fallback != nil {
		all = append(all[:len(all):len(all)], t.fallback)
	}
	for _, s := range all {
		st := SiteStats{
			Hosts: s.hosts, Pool: "shared", Caching: s.cfg.Enabled,
			Requests: s.stats.Map(), Firewall: s.fw.Stats(),
			Rules: map[string]any{
				"aggressive": s.cfg.Aggressive, "cookie_policy": s.cfg.CookiePolicy,
				"default_ttl": s.cfg.DefaultTTL.String(), "firewall_mode": s.fw.Stats().Mode,
				"origin": s.origin.String(),
			},
		}
		if s.ownStore {
			cs := s.store.Stats()
			st.Pool, st.Cache = fmt.Sprintf("own (%d MB)", s.memoryMB), &cs
		}
		out[s.name] = st
	}
	return out
}

// Map is the counters as JSON-friendly values.
func (s *Stats) Map() map[string]any {
	hits, stale, misses := s.Hits.Load(), s.Stale.Load(), s.Misses.Load()
	ratio := 0.0
	if total := hits + stale + misses; total > 0 {
		ratio = float64(hits+stale) / float64(total)
	}
	return map[string]any{
		"hit": hits, "stale": stale, "miss": misses, "hit_ratio": ratio,
		"stale_on_error": s.StaleError.Load(), "bypass": s.Bypass.Load(),
		"uncacheable": s.Uncacheable.Load(), "origin_errors": s.OriginErrors.Load(),
		"background_refreshes": s.Refreshes.Load(), "unknown_host": s.UnknownHost.Load(),
	}
}

// pruneLimiters forgets idle rate-limit buckets of every site's firewall
// (the main firewall prunes its own).
func (p *Proxy) pruneLimiters(now time.Time) {
	t := p.sites.Load()
	if !t.multi {
		return
	}
	for _, s := range t.sites {
		s.fw.Prune(now)
	}
}
