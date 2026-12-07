package proxy

import (
	"net/http"
	"net/url"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/comfuzio/edgecache/internal/config"
)

var cacheableStatus = map[int]bool{
	200: true, 203: true, 204: true, 300: true, 301: true, 308: true, 404: true, 410: true,
}

var staticExt = map[string]bool{
	".css": true, ".js": true, ".mjs": true, ".map": true,
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".avif": true,
	".svg": true, ".ico": true, ".bmp": true,
	".woff": true, ".woff2": true, ".ttf": true, ".otf": true, ".eot": true,
	".mp4": true, ".webm": true, ".mp3": true, ".ogg": true, ".wav": true,
	".pdf": true, ".zip": true, ".wasm": true, ".txt": true, ".xml": true,
}

// bypassReason says why a request must go straight to the origin, or "".
// Client Cache-Control headers are ignored on purpose: otherwise anyone could
// skip the cache (and load the origin) by pressing reload.
func (p *site) bypassReason(r *http.Request) string {
	switch {
	case r.Method != http.MethodGet && r.Method != http.MethodHead:
		return "method"
	case r.Header.Get("Authorization") != "":
		return "auth"
	case r.Header.Get("Range") != "":
		return "range"
	case r.Header.Get("Upgrade") != "":
		return "upgrade"
	case strings.Contains(strings.ToLower(r.Header.Get("Accept")), "text/event-stream"):
		return "stream" // Server-Sent Events: live and per visitor
	}
	lp := strings.ToLower(r.URL.Path)
	for _, b := range p.bypassPaths {
		if strings.HasPrefix(lp, b) {
			return "path"
		}
	}
	for _, c := range r.Cookies() {
		if p.isVaryCookie(c.Name) {
			continue // part of the cache key, not a reason to skip the cache
		}
		name := strings.ToLower(c.Name)
		for _, s := range p.sessionCookies {
			if strings.Contains(name, s) {
				return "session"
			}
		}
		// cookie_policy "any": a cookie we cannot tell apart from a login
		// is treated as one.
		if p.anyCookie && !ignored(name, p.allowCookies) {
			return "cookie"
		}
	}
	return ""
}

// normalizePath builds the cache key's path+query: tracking parameters are
// dropped and the rest sorted, so ?b=2&a=1&utm_source=x and ?a=1&b=2 share
// one entry.
func normalizePath(u *url.URL, ignore []string) string {
	p := u.EscapedPath()
	if p == "" {
		p = "/"
	}
	if u.RawQuery == "" {
		return p
	}
	type kv struct{ name, raw string }
	var keep []kv
	for _, part := range strings.Split(u.RawQuery, "&") {
		if part == "" {
			continue
		}
		rawName, _, _ := strings.Cut(part, "=")
		name, err := url.QueryUnescape(rawName)
		if err != nil {
			name = rawName
		}
		if ignored(strings.ToLower(name), ignore) {
			continue
		}
		keep = append(keep, kv{name, part})
	}
	if len(keep) == 0 {
		return p
	}
	sort.SliceStable(keep, func(i, j int) bool { return keep[i].name < keep[j].name })
	var b strings.Builder
	b.WriteString(p)
	for i, k := range keep {
		if i == 0 {
			b.WriteByte('?')
		} else {
			b.WriteByte('&')
		}
		b.WriteString(k.raw)
	}
	return b.String()
}

func ignored(name string, patterns []string) bool {
	for _, pat := range patterns {
		if prefix, ok := strings.CutSuffix(pat, "*"); ok {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		} else if name == pat {
			return true
		}
	}
	return false
}

// responsePolicy decides whether an origin response may be shared from the
// cache, and for how long. Never cached, whatever the mode: Set-Cookie,
// private, no-store, Vary on anything but Accept-Encoding.
//
// The shared-cache lifetime can be set apart from the browser's, in this
// order: Surrogate-Control max-age, X-Accel-Expires (nginx), s-maxage. Any
// of them wins over max-age, no-cache and must-revalidate, which are then
// left for browsers: "Cache-Control: public, max-age=0, must-revalidate" with
// "X-Accel-Expires: 60" keeps the page here for 60 s while browsers always
// revalidate.
func responsePolicy(cfg *config.CacheConfig, resp *http.Response, pathQuery string) (bool, time.Duration) {
	if !cacheableStatus[resp.StatusCode] {
		return false, 0
	}
	if len(resp.Header.Values("Set-Cookie")) > 0 {
		return false, 0
	}
	for _, v := range resp.Header.Values("Vary") {
		for _, tok := range strings.Split(v, ",") {
			tok = strings.ToLower(strings.TrimSpace(tok))
			if tok == "" || tok == "accept-encoding" {
				continue
			}
			// Vary: Cookie is safe when the key holds the only cookies the
			// origin ever sees from us (cache.vary_cookies).
			if tok == "cookie" && len(cfg.VaryCookies) > 0 {
				continue
			}
			return false, 0
		}
	}
	cc := parseCacheControl(resp.Header.Get("Cache-Control"))
	if _, ok := cc["private"]; ok {
		return false, 0
	}
	if _, ok := cc["no-store"]; ok {
		return false, 0
	}

	ttl, explicit, store := edgeTTL(resp.Header, cc, time.Now())
	if !store {
		return false, 0
	}
	if !explicit {
		if v, ok := cc["max-age"]; ok {
			ttl, explicit = seconds(v), true
		}
		_, noCache := cc["no-cache"]
		if noCache || (explicit && ttl <= 0) {
			if !cfg.Aggressive {
				return false, 0
			}
			explicit = false
		}
	}
	if !explicit {
		ttl = cfg.DefaultTTL.Duration
		if isStatic(pathQuery, resp.Header.Get("Content-Type")) {
			ttl = cfg.StaticTTL.Duration
		}
	}
	if resp.StatusCode == 404 || resp.StatusCode == 410 {
		ttl = min(ttl, cfg.NegativeTTL.Duration)
	}
	return ttl > 0, ttl
}

// edgeTTL reads the shared-cache lifetime the origin set apart from the
// browser one. explicit is false when none is given; store is false when the
// origin forbids shared caching (Surrogate-Control: no-store,
// X-Accel-Expires: 0).
func edgeTTL(h http.Header, cc map[string]string, now time.Time) (ttl time.Duration, explicit, store bool) {
	if v := h.Get("Surrogate-Control"); v != "" {
		sc := parseCacheControl(v)
		if _, ok := sc["no-store"]; ok {
			return 0, true, false
		}
		if v, ok := sc["max-age"]; ok {
			ttl = seconds(v)
			return ttl, true, ttl > 0
		}
	}
	if v := strings.TrimSpace(h.Get("X-Accel-Expires")); v != "" {
		if at, ok := strings.CutPrefix(v, "@"); ok {
			if n, err := strconv.ParseInt(at, 10, 64); err == nil {
				ttl = time.Unix(n, 0).Sub(now)
				return ttl, true, ttl > 0
			}
		} else if n, err := strconv.ParseInt(v, 10, 64); err == nil && n >= 0 {
			ttl = time.Duration(n) * time.Second
			return ttl, true, ttl > 0
		}
	}
	if v, ok := cc["s-maxage"]; ok {
		if ttl = seconds(v); ttl > 0 {
			return ttl, true, true
		}
	}
	return 0, false, true
}

// edgeOnlyHeaders are instructions for this cache, not for browsers.
var edgeOnlyHeaders = []string{"X-Accel-Expires", "Surrogate-Control", "X-Accel-Buffering", "X-Accel-Limit-Rate", "X-Accel-Charset"}

func stripEdgeHeaders(h http.Header) {
	for _, k := range edgeOnlyHeaders {
		h.Del(k)
	}
}

func isStatic(pathQuery, contentType string) bool {
	p, _, _ := strings.Cut(pathQuery, "?")
	if staticExt[strings.ToLower(path.Ext(p))] {
		return true
	}
	ct := strings.ToLower(contentType)
	return strings.HasPrefix(ct, "image/") || strings.HasPrefix(ct, "font/") ||
		strings.HasPrefix(ct, "video/") || strings.HasPrefix(ct, "audio/") ||
		strings.HasPrefix(ct, "text/css") || strings.Contains(ct, "javascript")
}

func parseCacheControl(v string) map[string]string {
	out := map[string]string{}
	for _, part := range strings.Split(v, ",") {
		k, val, _ := strings.Cut(strings.TrimSpace(part), "=")
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" {
			out[k] = strings.Trim(strings.TrimSpace(val), `"`)
		}
	}
	return out
}

func seconds(v string) time.Duration {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return time.Duration(n) * time.Second
}
