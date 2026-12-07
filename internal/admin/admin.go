// Package admin is the control API on its own port (127.0.0.1 by default):
// stats, the hottest URLs, purge and warm-up. Every route except /healthz
// needs "Authorization: Bearer <admin token>".
package admin

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/comfuzio/edgecache/internal/assets"
	"github.com/comfuzio/edgecache/internal/cache"
	"github.com/comfuzio/edgecache/internal/crowdsec"
	"github.com/comfuzio/edgecache/internal/proxy"
	"github.com/comfuzio/edgecache/internal/warmer"
)

type Server struct {
	Token   string
	Version string
	Proxy   *proxy.Proxy
	Assets  *assets.Assets
	Warmer  *warmer.Warmer
	Started time.Time
	Ctx     context.Context
	// Reload re-reads the config and swaps in the new sites (POST /reload).
	Reload func() error
	// CrowdSec is the bouncer, or nil.
	CrowdSec *crowdsec.Bouncer
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /stats", s.auth(s.stats))
	mux.HandleFunc("GET /entries", s.auth(s.entries))
	mux.HandleFunc("POST /purge", s.auth(s.purge))
	mux.HandleFunc("POST /warm", s.auth(s.warm))
	mux.HandleFunc("POST /reload", s.auth(s.reload))
	return mux
}

func (s *Server) reload(w http.ResponseWriter, r *http.Request) {
	if s.Reload == nil {
		writeJSON(w, http.StatusNotImplemented, map[string]string{"error": "reload is not available"})
		return
	}
	if err := s.Reload(); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "reloaded"})
}

func (s *Server) auth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		if !ok || subtle.ConstantTimeCompare([]byte(got), []byte(s.Token)) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		next(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	enc.Encode(v)
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	out := map[string]any{
		"version":  s.Version,
		"uptime":   time.Since(s.Started).Round(time.Second).String(),
		"cache":    s.Proxy.CacheStats(),
		"requests": s.Proxy.Stats.Map(),
		"firewall": s.Proxy.FirewallStats(),
		"warm":     s.Warmer.Last(),
	}
	if sites := s.Proxy.SitesStats(); sites != nil {
		out["sites"] = sites
	}
	if s.Assets != nil {
		out["assets"] = s.Assets.Stats()
	}
	if s.CrowdSec != nil {
		out["crowdsec"] = s.CrowdSec.Stats()
	}
	writeJSON(w, http.StatusOK, out)
}

type entryInfo struct {
	Key      string `json:"key"`
	Status   int    `json:"status"`
	Hits     int64  `json:"hits"`
	Bytes    int64  `json:"bytes"`
	Age      string `json:"age"`
	FreshFor string `json:"fresh_for"`
}

// entries lists the hottest entries (most hits since stored).
func (s *Server) entries(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 1000 {
		limit = 50
	}
	now := time.Now()
	var list []entryInfo
	s.Proxy.Range(func(e *cache.Entry) bool {
		list = append(list, entryInfo{
			Key: e.Key, Status: e.Status, Hits: e.Hits(), Bytes: e.Size(),
			Age:      now.Sub(e.StoredAt).Round(time.Second).String(),
			FreshFor: max(e.FreshUntil.Sub(now), 0).Round(time.Second).String(),
		})
		return true
	})
	sort.Slice(list, func(i, j int) bool { return list[i].Hits > list[j].Hits })
	writeJSON(w, http.StatusOK, list[:min(limit, len(list))])
}

// purge takes {"url": "https://site/page"}, {"prefix": "https://site/news/"},
// {"all": true}, or lists: {"urls": [...], "prefixes": [...]} (one call for
// everything a publish touched).
func (s *Server) purge(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL      string   `json:"url"`
		Prefix   string   `json:"prefix"`
		All      bool     `json:"all"`
		URLs     []string `json:"urls"`
		Prefixes []string `json:"prefixes"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "body must be JSON: {url} | {prefix} | {urls:[]} | {prefixes:[]} | {all:true}"})
		return
	}
	if req.All {
		writeJSON(w, http.StatusOK, map[string]int{"purged": s.Proxy.PurgePrefix("")})
		return
	}
	urls, prefixes := req.URLs, req.Prefixes
	if req.URL != "" {
		urls = append(urls, req.URL)
	}
	if req.Prefix != "" {
		prefixes = append(prefixes, req.Prefix)
	}
	if len(urls) == 0 && len(prefixes) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "give url, urls, prefix, prefixes or all"})
		return
	}
	var parsed []*url.URL
	for _, raw := range urls {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "url must be absolute: " + raw})
			return
		}
		parsed = append(parsed, u)
	}
	for _, p := range prefixes {
		if p == "" {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "an empty prefix would purge everything; use {all:true}"})
			return
		}
	}
	n := 0
	for _, u := range parsed {
		n += s.Proxy.PurgeURL(u)
	}
	for _, p := range prefixes {
		n += s.Proxy.PurgePrefix(p)
	}
	writeJSON(w, http.StatusOK, map[string]int{"purged": n})
}

func (s *Server) warm(w http.ResponseWriter, r *http.Request) {
	go s.Warmer.WarmNow(s.Ctx)
	writeJSON(w, http.StatusAccepted, map[string]string{"status": "warm-up started"})
}
