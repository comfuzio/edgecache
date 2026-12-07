// Package crowdsec is a CrowdSec bouncer: it keeps the Local API's ban
// decisions in memory (stream mode) and can ask the AppSec component (WAF)
// about a request. Both fail open: when CrowdSec is down, the last decisions
// we got stay in force and AppSec lets requests through.
package crowdsec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/comfuzio/edgecache/internal/config"
)

// decisions is one immutable snapshot of the bans in force.
type decisions struct {
	ips    map[netip.Addr]time.Time   // ip -> until
	ranges map[netip.Prefix]time.Time // range -> until
}

// Bouncer holds the LAPI decisions and talks to AppSec.
type Bouncer struct {
	cfg    config.CrowdSecConfig
	client *http.Client
	snap   atomic.Pointer[decisions]
	mu     sync.Mutex // serialises updates of snap

	Logf func(msg string, args ...any)

	// counters
	pulls, pullErrors     atomic.Int64
	appsecChecks          atomic.Int64
	appsecBlocks          atomic.Int64
	appsecErrors          atomic.Int64
	lastPull              atomic.Int64 // unix seconds of the last good pull
	started               atomic.Bool
	streamStartupRequired atomic.Bool
}

// New builds a bouncer; it does nothing until Run (decisions) or Check
// (AppSec) is called.
func New(cfg config.CrowdSecConfig) *Bouncer {
	b := &Bouncer{cfg: cfg, client: &http.Client{Timeout: 15 * time.Second}}
	b.snap.Store(&decisions{ips: map[netip.Addr]time.Time{}, ranges: map[netip.Prefix]time.Time{}})
	b.streamStartupRequired.Store(true)
	return b
}

// LAPIEnabled says whether ban decisions are pulled.
func (b *Bouncer) LAPIEnabled() bool { return b != nil && b.cfg.LAPIURL != "" }

// AppSecEnabled says whether requests are sent to the WAF.
func (b *Bouncer) AppSecEnabled() bool { return b != nil && b.cfg.AppSecURL != "" }

// AppSecAll says whether every request (even cache hits) is checked, not
// only the ones that reach the origin.
func (b *Bouncer) AppSecAll() bool { return b.AppSecEnabled() && b.cfg.AppSecMode == "all" }

// Blocked reports whether ip has a ban in force.
func (b *Bouncer) Blocked(ip netip.Addr) bool {
	if b == nil {
		return false
	}
	d := b.snap.Load()
	if len(d.ips) == 0 && len(d.ranges) == 0 {
		return false
	}
	ip = ip.Unmap()
	now := time.Now()
	if until, ok := d.ips[ip]; ok && now.Before(until) {
		return true
	}
	for p, until := range d.ranges {
		if p.Contains(ip) && now.Before(until) {
			return true
		}
	}
	return false
}

// Run pulls decisions every interval until ctx ends.
func (b *Bouncer) Run(ctx context.Context) {
	if !b.LAPIEnabled() {
		return
	}
	t := time.NewTicker(b.cfg.Interval.Duration)
	defer t.Stop()
	for {
		if err := b.Pull(ctx); err != nil && ctx.Err() == nil {
			b.pullErrors.Add(1)
			b.logf("crowdsec: pulling decisions failed; keeping the last ones", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type decision struct {
	Duration string `json:"duration"`
	Scope    string `json:"scope"`
	Type     string `json:"type"`
	Value    string `json:"value"`
	Origin   string `json:"origin"`
	Scenario string `json:"scenario"`
}

type streamAnswer struct {
	New     []decision `json:"new"`
	Deleted []decision `json:"deleted"`
}

// Pull asks the LAPI for what changed since the last pull (everything on the
// first one) and applies it.
func (b *Bouncer) Pull(ctx context.Context) error {
	startup := b.streamStartupRequired.Load()
	u := strings.TrimRight(b.cfg.LAPIURL, "/") + "/v1/decisions/stream?startup=" + strconv.FormatBool(startup)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-Api-Key", b.cfg.APIKey)
	req.Header.Set("User-Agent", "edgecache-bouncer")
	resp, err := b.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusUnauthorized {
			return fmt.Errorf("LAPI refused the API key (%s)", resp.Status)
		}
		return fmt.Errorf("LAPI answered %s", resp.Status)
	}
	var ans streamAnswer
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<20)).Decode(&ans); err != nil {
		return fmt.Errorf("LAPI answer: %w", err)
	}
	b.apply(ans, startup, time.Now())
	b.streamStartupRequired.Store(false)
	b.pulls.Add(1)
	b.lastPull.Store(time.Now().Unix())
	if !b.started.Swap(true) {
		d := b.snap.Load()
		b.logf("crowdsec: decisions loaded", "ips", len(d.ips), "ranges", len(d.ranges))
	}
	return nil
}

// apply builds a new snapshot: startup replaces everything, later pulls add
// and remove. Expired bans are dropped on the way.
func (b *Bouncer) apply(ans streamAnswer, startup bool, now time.Time) {
	b.mu.Lock()
	defer b.mu.Unlock()
	old := b.snap.Load()
	next := &decisions{ips: make(map[netip.Addr]time.Time, len(old.ips)), ranges: make(map[netip.Prefix]time.Time, len(old.ranges))}
	if !startup {
		for k, v := range old.ips {
			if now.Before(v) {
				next.ips[k] = v
			}
		}
		for k, v := range old.ranges {
			if now.Before(v) {
				next.ranges[k] = v
			}
		}
	}
	for _, d := range ans.Deleted {
		if ip, p, ok := target(d); ok {
			if p.IsValid() {
				delete(next.ranges, p)
			} else {
				delete(next.ips, ip)
			}
		}
	}
	for _, d := range ans.New {
		if !strings.EqualFold(d.Type, "ban") {
			continue // captcha and others need a challenge page we don't have
		}
		dur, err := time.ParseDuration(d.Duration)
		if err != nil || dur <= 0 {
			continue
		}
		until := now.Add(dur)
		ip, p, ok := target(d)
		if !ok {
			continue
		}
		if p.IsValid() {
			if until.After(next.ranges[p]) {
				next.ranges[p] = until
			}
		} else if until.After(next.ips[ip]) {
			next.ips[ip] = until
		}
	}
	b.snap.Store(next)
}

// target reads a decision's IP, or its range (a /32 or /128 range is an IP).
func target(d decision) (netip.Addr, netip.Prefix, bool) {
	v := strings.TrimSpace(d.Value)
	switch strings.ToLower(d.Scope) {
	case "ip":
		if ip, err := netip.ParseAddr(v); err == nil {
			return ip.Unmap(), netip.Prefix{}, true
		}
		fallthrough
	case "range":
		p, err := netip.ParsePrefix(v)
		if err != nil {
			return netip.Addr{}, netip.Prefix{}, false
		}
		p = p.Masked()
		if p.IsSingleIP() {
			return p.Addr().Unmap(), netip.Prefix{}, true
		}
		return netip.Addr{}, p, true
	}
	return netip.Addr{}, netip.Prefix{}, false
}

// Verdict is AppSec's answer.
type Verdict struct {
	Block  bool
	Status int // HTTP status to answer with when blocking
	Action string
}

// ErrAppSec marks an AppSec failure (the request is let through).
var ErrAppSec = errors.New("appsec unavailable")

// Check asks AppSec about r. The request body, if any, is read up to the
// configured limit and put back so the request can still be forwarded.
// On any failure the verdict is "allow" and the error says why.
func (b *Bouncer) Check(r *http.Request, clientIP netip.Addr) (Verdict, error) {
	b.appsecChecks.Add(1)
	ctx, cancel := context.WithTimeout(r.Context(), b.cfg.AppSecTimeout.Duration)
	defer cancel()

	var body []byte
	method := http.MethodGet
	if r.Body != nil && r.Body != http.NoBody && r.ContentLength != 0 {
		limit := int64(b.cfg.AppSecMaxBodyKB) << 10
		buf, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
		// Put back what we read, followed by the rest of the stream.
		r.Body = readCloser{io.MultiReader(bytes.NewReader(buf), r.Body), r.Body}
		if err != nil {
			return b.fail(err)
		}
		if int64(len(buf)) <= limit {
			body = buf
		} else {
			body = buf[:limit] // AppSec sees the first part only
		}
		if len(body) > 0 {
			method = http.MethodPost
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, b.cfg.AppSecURL, bytes.NewReader(body))
	if err != nil {
		return b.fail(err)
	}
	if method == http.MethodGet {
		req.Body, req.ContentLength = http.NoBody, 0
	}
	ver := "11"
	if r.ProtoMajor == 1 && r.ProtoMinor == 0 {
		ver = "10"
	} else if r.ProtoMajor >= 2 {
		ver = strconv.Itoa(r.ProtoMajor * 10)
	}
	req.Header.Set("X-Crowdsec-Appsec-Ip", clientIP.String())
	req.Header.Set("X-Crowdsec-Appsec-Uri", r.URL.RequestURI())
	req.Header.Set("X-Crowdsec-Appsec-Host", r.Host)
	req.Header.Set("X-Crowdsec-Appsec-Verb", r.Method)
	req.Header.Set("X-Crowdsec-Appsec-Api-Key", b.cfg.APIKey)
	req.Header.Set("X-Crowdsec-Appsec-User-Agent", r.UserAgent())
	req.Header.Set("X-Crowdsec-Appsec-Http-Version", ver)
	// The visitor's headers, so header rules work.
	for k, vs := range r.Header {
		if strings.HasPrefix(strings.ToLower(k), "x-crowdsec-") {
			continue
		}
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	req.Host = ""
	resp, err := b.client.Do(req)
	if err != nil {
		return b.fail(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case http.StatusOK:
		return Verdict{}, nil
	case http.StatusForbidden:
		v := Verdict{Block: true, Status: http.StatusForbidden, Action: "ban"}
		var a struct {
			Action     string `json:"action"`
			HTTPStatus int    `json:"http_status"`
		}
		if json.Unmarshal(raw, &a) == nil {
			if a.Action != "" {
				v.Action = a.Action
			}
			if a.HTTPStatus >= 400 && a.HTTPStatus <= 599 {
				v.Status = a.HTTPStatus
			}
		}
		if v.Action == "allow" {
			return Verdict{}, nil
		}
		b.appsecBlocks.Add(1)
		return v, nil
	case http.StatusUnauthorized:
		return b.fail(errors.New("AppSec refused the API key"))
	default:
		return b.fail(fmt.Errorf("AppSec answered %s", resp.Status))
	}
}

func (b *Bouncer) fail(err error) (Verdict, error) {
	b.appsecErrors.Add(1)
	return Verdict{}, fmt.Errorf("%w: %v", ErrAppSec, err)
}

type readCloser struct {
	io.Reader
	io.Closer
}

// Stats is the bouncer's part of /stats.
type Stats struct {
	LAPI         bool   `json:"lapi"`
	AppSec       string `json:"appsec,omitempty"` // "", "origin" or "all"
	BannedIPs    int    `json:"banned_ips"`
	BannedRanges int    `json:"banned_ranges"`
	Pulls        int64  `json:"pulls"`
	PullErrors   int64  `json:"pull_errors"`
	LastPull     string `json:"last_pull,omitempty"`
	AppSecChecks int64  `json:"appsec_checks"`
	AppSecBlocks int64  `json:"appsec_blocks"`
	AppSecErrors int64  `json:"appsec_errors"`
}

func (b *Bouncer) Stats() Stats {
	d := b.snap.Load()
	s := Stats{
		LAPI: b.LAPIEnabled(), BannedIPs: len(d.ips), BannedRanges: len(d.ranges),
		Pulls: b.pulls.Load(), PullErrors: b.pullErrors.Load(),
		AppSecChecks: b.appsecChecks.Load(), AppSecBlocks: b.appsecBlocks.Load(), AppSecErrors: b.appsecErrors.Load(),
	}
	if b.AppSecEnabled() {
		s.AppSec = b.cfg.AppSecMode
	}
	if t := b.lastPull.Load(); t > 0 {
		s.LastPull = time.Unix(t, 0).UTC().Format(time.RFC3339)
	}
	return s
}

func (b *Bouncer) logf(msg string, args ...any) {
	if b.Logf != nil {
		b.Logf(msg, args...)
	}
}
