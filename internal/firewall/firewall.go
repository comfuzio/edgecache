// Package firewall decides, before anything else runs, whether a request may
// reach the site: Cloudflare-only mode, allow/deny lists, method, path and
// user-agent rules, and a per-IP rate limit. It also works out the real
// client IP, believing forwarding headers only from trusted proxies.
package firewall

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/comfuzio/edgecache/internal/config"
)

type Decision struct {
	Allowed       bool
	Status        int
	Reason        string
	ClientIP      netip.Addr
	Proto         string // "http" or "https", as the visitor used it
	ViaCloudflare bool
}

var reasons = []string{
	"bad_peer", "deny", "not_cloudflare", "not_allowed", "bad_host", "method",
	"uri_too_long", "bad_path", "blocked_path", "bad_bot", "rate_limit", "crowdsec", "appsec",
}

// Blocklist is an outside source of banned IPs (CrowdSec).
type Blocklist interface {
	Blocked(ip netip.Addr) bool
}

type Firewall struct {
	cfg         config.FirewallConfig
	allow, deny []netip.Prefix
	trusted     []netip.Prefix
	cf          *atomic.Pointer[[]netip.Prefix]
	hosts       map[string]bool
	methods     map[string]bool
	blockPaths  []string
	blockUAs    []string
	limiter     *limiter
	blocked     map[string]*atomic.Int64
	passed      atomic.Int64
	logOnly     bool
	logWindow   atomic.Int64
	logCount    atomic.Int64
	// refreshAlways: some site sharing these ranges is Cloudflare-only.
	refreshAlways atomic.Bool

	// External, if set, is checked right after the deny list. Set it before
	// serving; ShareRanges passes it on to site firewalls.
	External Blocklist

	// Logf receives "would block" lines in log mode.
	Logf         func(msg string, args ...any)
	cfRefreshURL [2]string
}

func New(cfg config.FirewallConfig, allowedHosts []string) (*Firewall, error) {
	f := &Firewall{
		cfg:          cfg,
		logOnly:      strings.EqualFold(cfg.Mode, "log"),
		hosts:        map[string]bool{},
		methods:      map[string]bool{},
		blocked:      map[string]*atomic.Int64{},
		cf:           new(atomic.Pointer[[]netip.Prefix]),
		cfRefreshURL: [2]string{"https://www.cloudflare.com/ips-v4", "https://www.cloudflare.com/ips-v6"},
	}
	var err error
	if f.allow, err = parsePrefixes(cfg.Allow); err != nil {
		return nil, fmt.Errorf("firewall.allow: %w", err)
	}
	if f.deny, err = parsePrefixes(cfg.Deny); err != nil {
		return nil, fmt.Errorf("firewall.deny: %w", err)
	}
	if f.trusted, err = parsePrefixes(cfg.TrustedProxies); err != nil {
		return nil, fmt.Errorf("firewall.trusted_proxies: %w", err)
	}
	cf, err := parsePrefixes(cloudflareDefault)
	if err != nil {
		return nil, err
	}
	f.cf.Store(&cf)
	for _, h := range allowedHosts {
		f.hosts[strings.ToLower(h)] = true
	}
	for _, m := range cfg.AllowMethods {
		f.methods[strings.ToUpper(m)] = true
	}
	for _, p := range cfg.BlockPaths {
		f.blockPaths = append(f.blockPaths, strings.ToLower(p))
	}
	for _, ua := range cfg.BlockUserAgents {
		f.blockUAs = append(f.blockUAs, strings.ToLower(ua))
	}
	if cfg.RateLimitRPS > 0 {
		f.limiter = newLimiter(cfg.RateLimitRPS, max(cfg.RateLimitBurst, 1))
	}
	for _, r := range reasons {
		f.blocked[r] = new(atomic.Int64)
	}
	return f, nil
}

// ShareRanges makes f use g's Cloudflare IP list, so one daily refresh (by
// g.Run) serves every site's firewall.
// It also shares g's outside blocklist.
func (f *Firewall) ShareRanges(g *Firewall) { f.cf, f.External = g.cf, g.External }

// Block records a block decided outside Check (the AppSec WAF), honouring
// log mode: the returned decision may still be Allowed.
func (f *Firewall) Block(r *http.Request, d Decision, status int, reason string) Decision {
	if _, ok := f.blocked[reason]; !ok {
		reason = "deny"
	}
	f.passed.Add(-1) // Check already counted it as passed
	return f.block(r, d, status, reason)
}

// Prune forgets idle rate-limit buckets. Run does this for the firewall it
// runs; firewalls without their own Run need it called.
func (f *Firewall) Prune(now time.Time) {
	if f.limiter != nil {
		f.limiter.prune(now)
	}
}

// NeedsCloudflare makes Run refresh Cloudflare's IP list even when this
// firewall is not in Cloudflare-only mode itself (a site's is).
func (f *Firewall) NeedsCloudflare() { f.refreshAlways.Store(true) }

func (f *Firewall) block(r *http.Request, d Decision, status int, reason string) Decision {
	f.blocked[reason].Add(1)
	if f.logOnly {
		f.wouldBlock(r, d, status, reason)
		d.Allowed, d.Reason = true, "would_block:"+reason
		f.passed.Add(1)
		return d
	}
	d.Allowed, d.Status, d.Reason = false, status, reason
	return d
}

// wouldBlock logs a request that log mode let through, at most 20 a second
// so an attack cannot flood the logs.
func (f *Firewall) wouldBlock(r *http.Request, d Decision, status int, reason string) {
	if f.Logf == nil {
		return
	}
	now := time.Now().Unix()
	if w := f.logWindow.Load(); w != now && f.logWindow.CompareAndSwap(w, now) {
		f.logCount.Store(0)
	}
	if f.logCount.Add(1) > 20 {
		return
	}
	f.Logf("firewall would block", "reason", reason, "status", status, "ip", d.ClientIP.String(),
		"method", r.Method, "host", r.Host, "path", r.URL.Path, "ua", r.UserAgent())
}

// Check runs every rule in order, cheapest first.
func (f *Firewall) Check(r *http.Request) Decision {
	var d Decision
	ap, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return f.block(r, d, http.StatusForbidden, "bad_peer")
	}
	peer := ap.Addr().Unmap()
	d.ClientIP, d.Proto = peer, "http"
	if r.TLS != nil {
		d.Proto = "https"
	}

	cfPeer := contains(*f.cf.Load(), peer)
	switch {
	case cfPeer:
		d.ViaCloudflare = true
		if ip, err := netip.ParseAddr(strings.TrimSpace(r.Header.Get("CF-Connecting-IP"))); err == nil {
			d.ClientIP = ip.Unmap()
		}
		d.Proto = cfScheme(r, d.Proto)
	case contains(f.trusted, peer):
		d.ClientIP = f.fromXFF(r.Header.Values("X-Forwarded-For"), peer)
		if p := strings.ToLower(r.Header.Get("X-Forwarded-Proto")); p == "http" || p == "https" {
			d.Proto = p
		}
	}

	if contains(f.deny, d.ClientIP) || contains(f.deny, peer) {
		return f.block(r, d, http.StatusForbidden, "deny")
	}
	if f.External != nil && f.External.Blocked(d.ClientIP) {
		return f.block(r, d, http.StatusForbidden, "crowdsec")
	}
	if f.cfg.CloudflareOnly && !cfPeer {
		return f.block(r, d, http.StatusForbidden, "not_cloudflare")
	}
	if len(f.allow) > 0 && !contains(f.allow, d.ClientIP) {
		return f.block(r, d, http.StatusForbidden, "not_allowed")
	}
	if len(f.hosts) > 0 && !f.hosts[hostOnly(r.Host)] {
		return f.block(r, d, http.StatusMisdirectedRequest, "bad_host")
	}
	if len(f.methods) > 0 && !f.methods[r.Method] {
		return f.block(r, d, http.StatusMethodNotAllowed, "method")
	}
	if f.cfg.MaxURLLength > 0 && len(r.RequestURI) > f.cfg.MaxURLLength {
		return f.block(r, d, http.StatusRequestURITooLong, "uri_too_long")
	}
	if status, reason := f.checkPath(r.URL.Path); status != 0 {
		return f.block(r, d, status, reason)
	}
	if len(f.blockUAs) > 0 {
		ua := strings.ToLower(r.UserAgent())
		for _, b := range f.blockUAs {
			if strings.Contains(ua, b) {
				return f.block(r, d, http.StatusForbidden, "bad_bot")
			}
		}
	}
	if f.limiter != nil && !f.limiter.allow(d.ClientIP, time.Now()) {
		return f.block(r, d, http.StatusTooManyRequests, "rate_limit")
	}
	d.Allowed = true
	f.passed.Add(1)
	return d
}

func (f *Firewall) checkPath(path string) (int, string) {
	if !strings.HasPrefix(path, "/") || strings.ContainsRune(path, 0) {
		return http.StatusBadRequest, "bad_path"
	}
	lower := strings.ToLower(path)
	for _, seg := range strings.Split(lower, "/") {
		if seg == ".." {
			return http.StatusBadRequest, "bad_path"
		}
		if f.cfg.BlockDotfiles && len(seg) > 1 && seg[0] == '.' && seg != ".well-known" {
			// 404, not 403: do not confirm the file exists.
			return http.StatusNotFound, "blocked_path"
		}
	}
	for _, p := range f.blockPaths {
		if strings.HasPrefix(lower, p) {
			return http.StatusNotFound, "blocked_path"
		}
	}
	return 0, ""
}

// fromXFF walks X-Forwarded-For from the right and returns the first
// address that is not one of our trusted proxies: that is the client. Entries
// further left were written by the client and could be anything.
func (f *Firewall) fromXFF(values []string, peer netip.Addr) netip.Addr {
	var hops []string
	for _, v := range values {
		hops = append(hops, strings.Split(v, ",")...)
	}
	for i := len(hops) - 1; i >= 0; i-- {
		ip, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			return peer
		}
		ip = ip.Unmap()
		if !contains(f.trusted, ip) {
			return ip
		}
	}
	return peer
}

func cfScheme(r *http.Request, fallback string) string {
	var v struct {
		Scheme string `json:"scheme"`
	}
	if json.Unmarshal([]byte(r.Header.Get("CF-Visitor")), &v) == nil && (v.Scheme == "http" || v.Scheme == "https") {
		return v.Scheme
	}
	if p := strings.ToLower(r.Header.Get("X-Forwarded-Proto")); p == "http" || p == "https" {
		return p
	}
	return fallback
}

type Stats struct {
	Mode     string           `json:"mode"`
	Passed   int64            `json:"passed"`
	Blocked  map[string]int64 `json:"blocked"`
	CFRanges int              `json:"cloudflare_ranges"`
}

func (f *Firewall) Stats() Stats {
	s := Stats{Mode: map[bool]string{true: "log", false: "enforce"}[f.logOnly], Passed: f.passed.Load(), Blocked: map[string]int64{}, CFRanges: len(*f.cf.Load())}
	for k, v := range f.blocked {
		if n := v.Load(); n > 0 {
			s.Blocked[k] = n
		}
	}
	return s
}

// Run keeps background work going: pruning the rate limiter and, in
// Cloudflare-only mode, refreshing Cloudflare's IP list daily.
func (f *Firewall) Run(ctx context.Context, logf func(string, ...any)) {
	prune := time.NewTicker(time.Minute)
	defer prune.Stop()
	refresh := time.NewTicker(24 * time.Hour)
	defer refresh.Stop()
	needCF := func() bool { return f.cfg.CloudflareOnly || f.refreshAlways.Load() }
	if needCF() {
		f.refreshCloudflare(ctx, logf)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-prune.C:
			f.Prune(now)
		case <-refresh.C:
			if needCF() {
				f.refreshCloudflare(ctx, logf)
			}
		}
	}
}

func parsePrefixes(list []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(list))
	for _, s := range list {
		s = strings.TrimSpace(s)
		if s == "" {
			continue
		}
		if !strings.Contains(s, "/") {
			ip, err := netip.ParseAddr(s)
			if err != nil {
				return nil, err
			}
			out = append(out, netip.PrefixFrom(ip.Unmap(), ip.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			return nil, err
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

func contains(list []netip.Prefix, ip netip.Addr) bool {
	for _, p := range list {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

func hostOnly(h string) string {
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.ToLower(strings.TrimSuffix(h, "."))
}
