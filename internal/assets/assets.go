// Package assets keeps copies of third-party images (YouTube and TikTok
// thumbnails, social-media CDN pictures) in our RAM and serves them from our
// own domain under /_ec/x/, so visitors' browsers stop pulling them from
// outside.
//
// It is built so it can never be used as an open proxy:
//   - every URL is HMAC-signed by us when we rewrite the page; unsigned or
//     altered URLs get 403;
//   - only https hosts on the allowlist, only image types on the allowlist;
//   - the dialer refuses private, loopback and link-local addresses after DNS
//     resolution, so DNS rebinding cannot reach internal services (SSRF);
//   - redirects are re-checked against the same rules;
//   - stored responses carry a sandbox CSP and nosniff, and SVG is off by
//     default, so a hostile image cannot run script on our origin.
package assets

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/config"
	"github.com/comfuzio/edgecache/internal/flight"
)

const (
	Prefix     = "/_ec/x/"
	ScriptPath = "/_ec/yt.js"
	keyPrefix  = "x|"
)

//go:embed yt.js
var ytScript []byte

type Assets struct {
	secret   []byte
	hosts    []string
	types    map[string]bool
	ttl      time.Duration
	maxObj   int64
	rewrite  bool
	ytFacade bool
	cache    *cache.Cache
	client   *http.Client
	flights  flight.Group[*cache.Entry]

	hits, misses, rejected, errors atomic.Int64
}

// New builds the asset proxy. generated is true when no secret was set and a
// random one was made (signed URLs then change on restart).
func New(cfg config.AssetsConfig, c *cache.Cache) (a *Assets, generated bool, err error) {
	a = &Assets{
		types:    map[string]bool{},
		ttl:      cfg.TTL.Duration,
		maxObj:   int64(cfg.MaxObjectMB) << 20,
		rewrite:  cfg.RewriteHTML,
		ytFacade: cfg.YouTubeFacade,
		cache:    c,
	}
	if cfg.Secret != "" {
		if len(cfg.Secret) < 16 {
			return nil, false, errors.New("assets.secret must be at least 16 characters")
		}
		a.secret = []byte(cfg.Secret)
	} else {
		a.secret = make([]byte, 32)
		rand.Read(a.secret)
		generated = true
	}
	for _, h := range cfg.Hosts {
		a.hosts = append(a.hosts, strings.ToLower(strings.TrimSpace(h)))
	}
	for _, t := range cfg.Types {
		a.types[strings.ToLower(t)] = true
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second, Control: refusePrivate}
	a.client = &http.Client{
		Timeout: 20 * time.Second,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           dialer.DialContext,
			ForceAttemptHTTP2:     true,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 10 * time.Second,
			MaxIdleConnsPerHost:   32,
			IdleConnTimeout:       90 * time.Second,
		},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errors.New("too many redirects")
			}
			if !a.allowedURL(req.URL) {
				return errors.New("redirect to a host that is not allowed")
			}
			return nil
		},
	}
	return a, generated, nil
}

func (a *Assets) RewriteEnabled() bool { return a.rewrite || a.ytFacade }

func (a *Assets) hostAllowed(h string) bool {
	h = strings.ToLower(h)
	for _, p := range a.hosts {
		if suffix, ok := strings.CutPrefix(p, "*"); ok {
			if strings.HasSuffix(h, suffix) && len(h) > len(suffix) {
				return true
			}
		} else if h == p {
			return true
		}
	}
	return false
}

func (a *Assets) allowedURL(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && a.hostAllowed(u.Hostname())
}

func (a *Assets) sign(raw string) string {
	m := hmac.New(sha256.New, a.secret)
	m.Write([]byte(raw))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:18])
}

// URL returns our local path for raw, and false when raw is not allowed.
func (a *Assets) URL(raw string) (string, bool) {
	u, err := url.Parse(raw)
	if err != nil || !a.allowedURL(u) {
		return "", false
	}
	return Prefix + a.sign(raw) + "/" + base64.RawURLEncoding.EncodeToString([]byte(raw)), true
}

func (a *Assets) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.Error(w, "Method Not Allowed", http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == ScriptPath {
		h := w.Header()
		h.Set("Content-Type", "text/javascript; charset=utf-8")
		h.Set("Cache-Control", "public, max-age=86400")
		h.Set("X-Content-Type-Options", "nosniff")
		w.Write(ytScript)
		return
	}
	rest, ok := strings.CutPrefix(r.URL.Path, Prefix)
	sig, enc, ok2 := strings.Cut(rest, "/")
	if !ok || !ok2 {
		http.NotFound(w, r)
		return
	}
	rawBytes, err := base64.RawURLEncoding.DecodeString(enc)
	raw := string(rawBytes)
	if err != nil || subtle.ConstantTimeCompare([]byte(sig), []byte(a.sign(raw))) != 1 {
		a.rejected.Add(1)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}
	u, err := url.Parse(raw)
	if err != nil || !a.allowedURL(u) {
		a.rejected.Add(1)
		http.Error(w, "Forbidden", http.StatusForbidden)
		return
	}

	key := keyPrefix + raw
	now := time.Now()
	stale := a.cache.Get(key)
	if stale != nil && now.Before(stale.FreshUntil) {
		stale.Hit()
		a.hits.Add(1)
		cache.Write(w, r, stale, "HIT")
		return
	}
	e, err, _ := a.flights.Do(key, func() (*cache.Entry, error) { return a.fetch(u, key) })
	if err != nil {
		if stale != nil && now.Before(stale.ErrorUntil) {
			cache.Write(w, r, stale, "STALE-ERROR")
			return
		}
		a.errors.Add(1)
		http.Error(w, "Bad Gateway", http.StatusBadGateway)
		return
	}
	a.misses.Add(1)
	cache.Write(w, r, e, "MISS")
}

func (a *Assets) fetch(u *url.URL, key string) (*cache.Entry, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (compatible; EdgeCache/0.1)")
	req.Header.Set("Accept", "image/webp,image/*;q=0.8")
	resp, err := a.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	now := time.Now()
	h := http.Header{}
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'; sandbox")
	h.Set("Cross-Origin-Resource-Policy", "same-site")

	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		// Remember missing images briefly so a broken embed cannot hammer the CDN.
		h.Set("Cache-Control", "public, max-age=300")
		e := &cache.Entry{Key: key, Status: http.StatusNotFound, Header: h, StoredAt: now,
			FreshUntil: now.Add(5 * time.Minute), StaleUntil: now.Add(5 * time.Minute), ErrorUntil: now.Add(5 * time.Minute)}
		a.cache.Set(e)
		return e, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	mt, _, _ := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if !a.types[strings.ToLower(mt)] {
		return nil, fmt.Errorf("content type %q not allowed", mt)
	}
	if resp.ContentLength > a.maxObj {
		return nil, errors.New("too large")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, a.maxObj+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > a.maxObj {
		return nil, errors.New("too large")
	}
	h.Set("Content-Type", mt)
	h.Set("Cache-Control", "public, max-age="+strconv.Itoa(int(a.ttl.Seconds())))
	if lm := resp.Header.Get("Last-Modified"); lm != "" {
		h.Set("Last-Modified", lm)
	}
	e := &cache.Entry{
		Key: key, Status: http.StatusOK, Header: h, Body: body, ETag: cache.ETagFor(body),
		StoredAt: now, FreshUntil: now.Add(a.ttl), StaleUntil: now.Add(2 * a.ttl), ErrorUntil: now.Add(4 * a.ttl),
	}
	a.cache.Set(e)
	return e, nil
}

type Stats struct {
	Hits     int64 `json:"hits"`
	Misses   int64 `json:"misses"`
	Rejected int64 `json:"rejected"`
	Errors   int64 `json:"errors"`
}

func (a *Assets) Stats() Stats {
	return Stats{a.hits.Load(), a.misses.Load(), a.rejected.Load(), a.errors.Load()}
}

var errBlockedAddr = errors.New("refusing to connect to a non-public address")

// refusePrivate runs after DNS resolution, on the exact address about to be
// dialled.
func refusePrivate(network, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	if !PublicIP(ip) {
		return errBlockedAddr
	}
	return nil
}

var nonPublic = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{
		"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "192.0.2.0/24", "198.18.0.0/15",
		"198.51.100.0/24", "203.0.113.0/24", "240.0.0.0/4", "64:ff9b::/96", "64:ff9b:1::/48",
		"2001:db8::/32", "2002::/16",
	} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

func PublicIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsUnspecified() ||
		ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return false
	}
	for _, p := range nonPublic {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}
