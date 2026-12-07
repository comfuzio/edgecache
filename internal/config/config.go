// Package config loads EdgeCache settings: defaults, then an optional JSON
// file (EC_CONFIG), then EC_* environment variables.
package config

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Duration is a time.Duration written as "90s", "5m", "24h" in JSON.
type Duration struct{ time.Duration }

func (d *Duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	d.Duration = v
	return err
}

func (d Duration) MarshalJSON() ([]byte, error) { return json.Marshal(d.String()) }

type Config struct {
	Listen      string `json:"listen"`
	AdminListen string `json:"admin_listen"`
	AdminToken  string `json:"admin_token"`

	// Origin is where the real site runs, e.g. http://app:3000.
	Origin string `json:"origin"`
	// SiteHost is the public host name (e-arena.gr). The warmer uses it, and
	// AllowedHosts defaults to it and its www. form.
	SiteHost string `json:"site_host"`
	// SiteScheme is the public scheme the warmer assumes ("https").
	SiteScheme string `json:"site_scheme"`
	// AllowedHosts rejects requests for any other Host header (421), which
	// stops cache-filling with fake hosts. Empty = any host.
	AllowedHosts []string `json:"allowed_hosts"`
	// PreserveHost sends the visitor's Host header to the origin.
	PreserveHost bool `json:"preserve_host"`
	// SecurityHeaders adds X-Content-Type-Options: nosniff and
	// Referrer-Policy when the origin did not set them.
	SecurityHeaders bool `json:"security_headers"`
	// FrameOptions, if set ("SAMEORIGIN" or "DENY"), adds X-Frame-Options when
	// the origin sent neither it nor a CSP frame-ancestors. Off by default:
	// it breaks pages that are meant to be embedded (widgets, overlays).
	FrameOptions  string   `json:"frame_options"`
	OriginTimeout Duration `json:"origin_timeout"`
	MaxBodyMB     int      `json:"max_body_mb"`

	Cache    CacheConfig    `json:"cache"`
	Firewall FirewallConfig `json:"firewall"`
	Warm     WarmConfig     `json:"warm"`
	Assets   AssetsConfig   `json:"assets"`

	// Sites turns on multi-site (hosting) mode: one EdgeCache in front of many
	// sites, each with its own settings. SitesFile holds more sites in a file
	// of its own ({"sites": [...]}) that a tool can rewrite and EdgeCache can
	// reload without a restart.
	Sites     []Site `json:"sites"`
	SitesFile string `json:"sites_file"`
	// UnknownHosts, in multi-site mode, decides what happens to a request for
	// a host no site lists: "pass" (default) sends it to the origin uncached
	// behind the server-wide firewall; "reject" answers 421.
	UnknownHosts string `json:"unknown_hosts"`

	// StaticDirs serves URL prefixes straight from local folders (uploads),
	// read-only, with long browser caching. The origin never sees them.
	StaticDirs []StaticDir `json:"static_dirs"`
	// CrowdSec blocks IPs CrowdSec banned and, optionally, asks its AppSec
	// WAF about requests.
	CrowdSec CrowdSecConfig `json:"crowdsec"`
	// BadURLStatus answers requests whose path has a broken %-escape
	// ("/%E0%A4%A"); Go's server would say 400. 0 keeps 400.
	BadURLStatus int `json:"bad_url_status"`
}

// StaticDir maps a URL prefix to a folder.
type StaticDir struct {
	Prefix string `json:"prefix"` // "/uploads/"
	Dir    string `json:"dir"`    // "/srv/uploads"
	// MaxAge is the browser lifetime; Immutable adds "immutable" (for file
	// names that change when the file does).
	MaxAge    Duration `json:"max_age"`
	Immutable bool     `json:"immutable"`
	// Hosts limits the mapping to some hosts (empty = every host).
	Hosts []string `json:"hosts"`
}

// CrowdSecConfig connects to a CrowdSec Local API as a bouncer.
type CrowdSecConfig struct {
	// LAPIURL turns the bouncer on, e.g. http://crowdsec:8080.
	LAPIURL string `json:"lapi_url"`
	// APIKey is the bouncer key (cscli bouncers add edgecache); AppSec uses it too.
	APIKey   string   `json:"api_key"`
	Interval Duration `json:"interval"`
	// AppSecURL turns the WAF check on, e.g. http://crowdsec:7422/.
	AppSecURL string `json:"appsec_url"`
	// AppSecMode: "origin" (default) checks requests that go to the origin
	// (misses, bypasses, POSTs); "all" checks cache hits too.
	AppSecMode      string   `json:"appsec_mode"`
	AppSecTimeout   Duration `json:"appsec_timeout"`
	AppSecMaxBodyKB int      `json:"appsec_max_body_kb"`
}

// Site is one website in multi-site mode. Cache and Firewall hold only the
// settings that differ from the server-wide ones, e.g. {"aggressive": true}.
type Site struct {
	Name     string          `json:"name"`
	Hosts    []string        `json:"hosts"`
	Origin   string          `json:"origin"`
	MemoryMB int             `json:"memory_mb"`
	Cache    json.RawMessage `json:"cache"`
	Firewall json.RawMessage `json:"firewall"`
}

// ResolvedSite is a Site with every setting filled in.
type ResolvedSite struct {
	Name     string
	Hosts    []string
	Origin   string
	MemoryMB int
	Cache    CacheConfig
	Firewall FirewallConfig
}

type CacheConfig struct {
	// Enabled = false turns EdgeCache into a pure pass-through (firewall
	// only): the safe first step of a live rollout, and an instant kill switch.
	Enabled     bool `json:"enabled"`
	MaxMemoryMB int  `json:"max_memory_mb"`
	MaxObjectMB int  `json:"max_object_mb"`
	// DefaultTTL applies to pages that do not say how long to keep them.
	DefaultTTL Duration `json:"default_ttl"`
	// StaticTTL applies to static files (css, js, images, fonts) that do not say.
	StaticTTL Duration `json:"static_ttl"`
	// NegativeTTL caps how long 404/410 answers are kept.
	NegativeTTL Duration `json:"negative_ttl"`
	// StaleWhileRevalidate: after a page expires, keep serving it instantly
	// for this long while a fresh copy is fetched in the background.
	StaleWhileRevalidate Duration `json:"stale_while_revalidate"`
	// StaleIfError: if the origin is down, keep serving the last copy this long.
	StaleIfError Duration `json:"stale_if_error"`
	// Aggressive caches pages even when the origin says no-cache or
	// max-age=0. private, no-store and Set-Cookie are always respected.
	Aggressive bool `json:"aggressive"`
	// SessionCookies: a request carrying a cookie whose name contains any of
	// these goes straight to the origin and is never cached.
	SessionCookies []string `json:"session_cookies"`
	// CookiePolicy "session" (default) bypasses the cache only for the
	// SessionCookies above. "any" bypasses it for every cookie except
	// AllowCookies (analytics and consent): the safe choice for sites whose
	// login cookie names you do not know. Multi-site mode defaults to "any".
	CookiePolicy string `json:"cookie_policy"`
	// AllowCookies are the cookies "any" ignores. "_ga*" matches a prefix.
	AllowCookies []string `json:"allow_cookies"`
	// VaryCookies are cookies whose value picks a different version of a
	// page (language, currency, theme). Their values become part of the cache
	// key and are the only cookies sent to the origin when fetching for the
	// cache. They never bypass the cache.
	VaryCookies []string `json:"vary_cookies"`
	// IgnoreQueryParams are dropped from the cache key and the origin request
	// (tracking parameters). "utm_*" matches a prefix.
	IgnoreQueryParams []string `json:"ignore_query_params"`
	// BypassPaths are path prefixes never cached (admin, login, api, cart).
	BypassPaths []string `json:"bypass_paths"`
}

type FirewallConfig struct {
	// CloudflareOnly refuses every connection that does not come from
	// Cloudflare's published IP ranges.
	CloudflareOnly bool `json:"cloudflare_only"`
	// Mode "enforce" (default) blocks; "log" lets everything through and only
	// logs what would have been blocked, to tune rules on a live site first.
	Mode string `json:"mode"`
	// TrustedProxies are CIDRs (e.g. your own nginx) whose X-Forwarded-For
	// header is believed. Cloudflare's ranges are always trusted for
	// CF-Connecting-IP.
	TrustedProxies []string `json:"trusted_proxies"`
	// Allow: if set, only these client CIDRs/IPs get in.
	Allow []string `json:"allow"`
	// Deny: these client CIDRs/IPs never get in.
	Deny            []string `json:"deny"`
	AllowMethods    []string `json:"allow_methods"`
	RateLimitRPS    float64  `json:"rate_limit_rps"`
	RateLimitBurst  int      `json:"rate_limit_burst"`
	BlockDotfiles   bool     `json:"block_dotfiles"`
	BlockPaths      []string `json:"block_paths"`
	BlockUserAgents []string `json:"block_user_agents"`
	MaxURLLength    int      `json:"max_url_length"`
}

type WarmConfig struct {
	// Enabled crawls the sitemap on start and every Interval, so pages are in
	// RAM before the first visitor asks.
	Enabled     bool     `json:"enabled"`
	Sitemaps    []string `json:"sitemaps"`
	Interval    Duration `json:"interval"`
	Concurrency int      `json:"concurrency"`
	MaxURLs     int      `json:"max_urls"`
	// Hosts warms several public host names of one origin (e-arena.gr and
	// e-arena.eu), each from its own sitemaps. Empty = site_host only.
	Hosts []string `json:"hosts"`
	// RefreshAhead re-fetches popular pages shortly before they expire, so
	// visitors almost never wait for the origin.
	RefreshAhead bool `json:"refresh_ahead"`
}

type AssetsConfig struct {
	// Enabled serves allowlisted third-party images (YouTube/TikTok
	// thumbnails, social CDNs) from our own RAM under /_ec/x/.
	Enabled bool `json:"enabled"`
	// Secret signs proxied URLs so /_ec/x/ is never an open proxy. Set it when
	// running more than one replica; otherwise a random one is made at start.
	Secret      string   `json:"secret"`
	Hosts       []string `json:"hosts"`
	Types       []string `json:"types"`
	TTL         Duration `json:"ttl"`
	MaxObjectMB int      `json:"max_object_mb"`
	// RewriteHTML points <img>/<source>/<video poster> URLs on allowlisted
	// hosts at the local copy.
	RewriteHTML bool `json:"rewrite_html"`
	// YouTubeFacade replaces YouTube iframes with a cached thumbnail and
	// loads the player only on click.
	YouTubeFacade bool `json:"youtube_facade"`
}

func Defaults() *Config {
	return &Config{
		Listen:          ":8080",
		AdminListen:     "127.0.0.1:9090",
		SiteScheme:      "https",
		PreserveHost:    true,
		SecurityHeaders: true,
		OriginTimeout:   Duration{30 * time.Second},
		MaxBodyMB:       64,
		Cache: CacheConfig{
			Enabled:              true,
			MaxMemoryMB:          512,
			MaxObjectMB:          16,
			DefaultTTL:           Duration{60 * time.Second},
			StaticTTL:            Duration{7 * 24 * time.Hour},
			NegativeTTL:          Duration{30 * time.Second},
			StaleWhileRevalidate: Duration{time.Hour},
			StaleIfError:         Duration{24 * time.Hour},
			Aggressive:           true,
			SessionCookies: []string{
				"sess", "sid", "auth", "token", "jwt", "login",
				"wordpress_logged_in", "wp-postpass", "comment_author",
				"woocommerce", "cart", "__host-", "__secure-",
			},
			CookiePolicy: "session",
			AllowCookies: []string{
				"_ga*", "_gid", "_gat*", "_gcl_*", "__utm*", "_fbp", "_fbc", "_hj*",
				"_clck", "_clsk", "_pk_*", "_tt_*", "_ttp", "_pin_*", "_uet*",
				"cookieyes-consent", "cookielawinfo*", "cmplz_*", "cookie_notice_accepted",
				"borlabs-cookie", "euconsent*", "cookieconsent_status",
			},
			IgnoreQueryParams: []string{
				"utm_*", "fbclid", "gclid", "gbraid", "wbraid", "msclkid", "dclid",
				"mc_cid", "mc_eid", "_ga", "_gl", "yclid", "igshid", "ttclid", "twclid",
			},
			BypassPaths: []string{
				"/admin", "/studio", "/api/", "/login", "/logout", "/account",
				"/wp-admin", "/wp-login.php", "/cart", "/checkout", "/my-account",
			},
		},
		Firewall: FirewallConfig{
			Mode:           "enforce",
			AllowMethods:   []string{"GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
			RateLimitRPS:   30,
			RateLimitBurst: 150,
			BlockDotfiles:  true,
			BlockPaths:     []string{"/wp-config.php", "/vendor/phpunit/", "/cgi-bin/", "/xmlrpc.php"},
			BlockUserAgents: []string{
				"sqlmap", "nikto", "nmap", "masscan", "zgrab", "nuclei", "wpscan", "dirbuster", "gobuster",
			},
			MaxURLLength: 4096,
		},
		Warm: WarmConfig{
			Enabled:      true,
			Sitemaps:     []string{"/sitemap.xml"},
			Interval:     Duration{30 * time.Minute},
			Concurrency:  4,
			MaxURLs:      5000,
			RefreshAhead: true,
		},
		Assets: AssetsConfig{
			Enabled: true,
			Hosts: []string{
				"i.ytimg.com", "img.youtube.com", "i.vimeocdn.com",
				"*.tiktokcdn.com", "*.tiktokcdn-us.com", "*.tiktokcdn-eu.com",
				"pbs.twimg.com", "*.cdninstagram.com", "*.fbcdn.net",
			},
			Types:         []string{"image/jpeg", "image/png", "image/webp", "image/avif", "image/gif"},
			TTL:           Duration{7 * 24 * time.Hour},
			MaxObjectMB:   10,
			RewriteHTML:   true,
			YouTubeFacade: false,
		},
		CrowdSec: CrowdSecConfig{
			Interval:        Duration{10 * time.Second},
			AppSecMode:      "origin",
			AppSecTimeout:   Duration{time.Second},
			AppSecMaxBodyKB: 64,
		},
		BadURLStatus: 404,
	}
}

// Load builds the config from defaults, an optional JSON file and EC_* env.
//
// When sites are configured (multi-site mode), hosting defaults are applied
// before the file and env, so anything set explicitly still wins.
func Load(path string) (*Config, error) {
	c := Defaults()
	var b []byte
	if path != "" {
		var err error
		if b, err = os.ReadFile(path); err != nil {
			return nil, fmt.Errorf("read config: %w", err)
		}
		var probe struct {
			Sites     []json.RawMessage `json:"sites"`
			SitesFile string            `json:"sites_file"`
		}
		if err := json.Unmarshal(b, &probe); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
		if len(probe.Sites) > 0 || probe.SitesFile != "" {
			c.applyHostingDefaults()
		}
	}
	if v := os.Getenv("EC_SITES_FILE"); v != "" {
		c.applyHostingDefaults()
	}
	if b != nil {
		if err := json.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	if err := c.applyEnv(); err != nil {
		return nil, err
	}
	if c.SitesFile != "" {
		if err := c.loadSitesFile(); err != nil {
			return nil, err
		}
	}
	return c, c.Validate()
}

// MultiSite reports whether sites are configured.
func (c *Config) MultiSite() bool { return len(c.Sites) > 0 || c.SitesFile != "" }

// applyHostingDefaults makes the defaults safe for sites we do not control.
func (c *Config) applyHostingDefaults() {
	c.Cache.Aggressive = false
	c.Cache.CookiePolicy = "any"
	c.Warm.Enabled = false // sitemap warming is per site in a later version
}

func (c *Config) loadSitesFile() error {
	b, err := os.ReadFile(c.SitesFile)
	if err != nil {
		return fmt.Errorf("read sites file: %w", err)
	}
	var f struct {
		Sites []Site `json:"sites"`
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return fmt.Errorf("parse sites file %s: %w", c.SitesFile, err)
	}
	c.Sites = append(c.Sites, f.Sites...)
	return nil
}

func (c *Config) applyEnv() error {
	var errs []error
	str := func(name string, dst *string) {
		if v, ok := os.LookupEnv(name); ok {
			*dst = v
		}
	}
	list := func(name string, dst *[]string) {
		if v, ok := os.LookupEnv(name); ok {
			*dst = splitList(v)
		}
	}
	boolean := func(name string, dst *bool) {
		if v, ok := os.LookupEnv(name); ok {
			b, err := strconv.ParseBool(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			}
			*dst = b
		}
	}
	integer := func(name string, dst *int) {
		if v, ok := os.LookupEnv(name); ok {
			n, err := strconv.Atoi(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			}
			*dst = n
		}
	}
	dur := func(name string, dst *Duration) {
		if v, ok := os.LookupEnv(name); ok {
			d, err := time.ParseDuration(v)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", name, err))
			}
			dst.Duration = d
		}
	}

	str("EC_LISTEN", &c.Listen)
	str("EC_ADMIN_LISTEN", &c.AdminListen)
	str("EC_ADMIN_TOKEN", &c.AdminToken)
	str("EC_ORIGIN", &c.Origin)
	str("EC_SITE_HOST", &c.SiteHost)
	str("EC_SITE_SCHEME", &c.SiteScheme)
	list("EC_ALLOWED_HOSTS", &c.AllowedHosts)
	boolean("EC_PRESERVE_HOST", &c.PreserveHost)
	boolean("EC_SECURITY_HEADERS", &c.SecurityHeaders)
	str("EC_FRAME_OPTIONS", &c.FrameOptions)

	boolean("EC_CACHE", &c.Cache.Enabled)
	integer("EC_MAX_MEMORY_MB", &c.Cache.MaxMemoryMB)
	dur("EC_DEFAULT_TTL", &c.Cache.DefaultTTL)
	boolean("EC_AGGRESSIVE", &c.Cache.Aggressive)
	list("EC_SESSION_COOKIES", &c.Cache.SessionCookies)
	list("EC_BYPASS_PATHS", &c.Cache.BypassPaths)
	str("EC_COOKIE_POLICY", &c.Cache.CookiePolicy)
	list("EC_ALLOW_COOKIES", &c.Cache.AllowCookies)
	list("EC_VARY_COOKIES", &c.Cache.VaryCookies)
	str("EC_SITES_FILE", &c.SitesFile)
	str("EC_UNKNOWN_HOSTS", &c.UnknownHosts)

	boolean("EC_CLOUDFLARE_ONLY", &c.Firewall.CloudflareOnly)
	str("EC_FIREWALL_MODE", &c.Firewall.Mode)
	list("EC_TRUSTED_PROXIES", &c.Firewall.TrustedProxies)
	list("EC_ALLOW", &c.Firewall.Allow)
	list("EC_DENY", &c.Firewall.Deny)
	if v, ok := os.LookupEnv("EC_RATE_LIMIT_RPS"); ok {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			errs = append(errs, fmt.Errorf("EC_RATE_LIMIT_RPS: %w", err))
		}
		c.Firewall.RateLimitRPS = f
	}
	integer("EC_RATE_LIMIT_BURST", &c.Firewall.RateLimitBurst)

	boolean("EC_WARM", &c.Warm.Enabled)
	list("EC_SITEMAPS", &c.Warm.Sitemaps)
	list("EC_WARM_HOSTS", &c.Warm.Hosts)

	str("EC_CROWDSEC_LAPI_URL", &c.CrowdSec.LAPIURL)
	str("EC_CROWDSEC_API_KEY", &c.CrowdSec.APIKey)
	dur("EC_CROWDSEC_INTERVAL", &c.CrowdSec.Interval)
	str("EC_CROWDSEC_APPSEC_URL", &c.CrowdSec.AppSecURL)
	str("EC_CROWDSEC_APPSEC_MODE", &c.CrowdSec.AppSecMode)
	dur("EC_CROWDSEC_APPSEC_TIMEOUT", &c.CrowdSec.AppSecTimeout)
	if v, ok := os.LookupEnv("EC_STATIC_DIRS"); ok {
		// "/uploads/=/srv/uploads,/media/=/srv/media"
		c.StaticDirs = nil
		for _, item := range splitList(v) {
			prefix, dir, ok := strings.Cut(item, "=")
			if !ok {
				errs = append(errs, fmt.Errorf("EC_STATIC_DIRS: %q is not /prefix/=/dir", item))
				continue
			}
			c.StaticDirs = append(c.StaticDirs, StaticDir{Prefix: strings.TrimSpace(prefix), Dir: strings.TrimSpace(dir), MaxAge: Duration{365 * 24 * time.Hour}, Immutable: true})
		}
	}
	integer("EC_BAD_URL_STATUS", &c.BadURLStatus)

	boolean("EC_ASSETS", &c.Assets.Enabled)
	str("EC_ASSETS_SECRET", &c.Assets.Secret)
	list("EC_ASSET_HOSTS", &c.Assets.Hosts)
	boolean("EC_YOUTUBE_FACADE", &c.Assets.YouTubeFacade)
	return errors.Join(errs...)
}

func (c *Config) Validate() error {
	if c.Origin == "" {
		return errors.New("origin is required (EC_ORIGIN=http://app:3000)")
	}
	u, err := url.Parse(c.Origin)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("origin %q must be an http(s) URL", c.Origin)
	}
	if c.SiteHost == "" {
		c.SiteHost = u.Hostname()
	}
	c.SiteHost = strings.ToLower(c.SiteHost)
	if c.MultiSite() {
		// Each site lists its own hosts; unknown_hosts covers the rest.
		c.AllowedHosts = nil
	} else if len(c.AllowedHosts) == 0 && c.SiteHost != u.Hostname() {
		c.AllowedHosts = []string{c.SiteHost, "www." + strings.TrimPrefix(c.SiteHost, "www.")}
	}
	if c.SiteScheme != "http" && c.SiteScheme != "https" {
		return fmt.Errorf("site_scheme must be http or https")
	}
	switch c.UnknownHosts = strings.ToLower(c.UnknownHosts); c.UnknownHosts {
	case "":
		c.UnknownHosts = "pass"
	case "pass", "reject":
	default:
		return fmt.Errorf("unknown_hosts must be pass or reject")
	}
	if err := normalizeFirewall(&c.Firewall); err != nil {
		return err
	}
	if err := normalizeCache(&c.Cache); err != nil {
		return err
	}
	switch c.FrameOptions = strings.ToUpper(c.FrameOptions); c.FrameOptions {
	case "", "SAMEORIGIN", "DENY":
	default:
		return fmt.Errorf("frame_options must be SAMEORIGIN, DENY or empty")
	}
	if c.Cache.MaxMemoryMB < 16 {
		return fmt.Errorf("cache.max_memory_mb must be at least 16")
	}
	if c.Cache.MaxObjectMB < 1 || c.Cache.MaxObjectMB*4 > c.Cache.MaxMemoryMB {
		return fmt.Errorf("cache.max_object_mb must be between 1 and a quarter of max_memory_mb")
	}
	if c.Warm.Concurrency < 1 {
		c.Warm.Concurrency = 1
	}
	if c.Warm.Interval.Duration < time.Minute {
		c.Warm.Interval.Duration = time.Minute
	}
	for i := range c.Warm.Hosts {
		c.Warm.Hosts[i] = strings.ToLower(strings.TrimSpace(c.Warm.Hosts[i]))
	}
	if err := normalizeStaticDirs(c.StaticDirs); err != nil {
		return err
	}
	if err := normalizeCrowdSec(&c.CrowdSec); err != nil {
		return err
	}
	if c.BadURLStatus != 0 && (c.BadURLStatus < 400 || c.BadURLStatus > 499) {
		return fmt.Errorf("bad_url_status must be a 4xx status or 0")
	}
	if _, err := c.ResolveSites(); err != nil {
		return err
	}
	return nil
}

func normalizeStaticDirs(dirs []StaticDir) error {
	for i := range dirs {
		d := &dirs[i]
		if !strings.HasPrefix(d.Prefix, "/") || len(d.Prefix) < 2 {
			return fmt.Errorf("static_dirs[%d]: prefix must look like /uploads/", i)
		}
		if !strings.HasSuffix(d.Prefix, "/") {
			d.Prefix += "/"
		}
		if d.Dir == "" {
			return fmt.Errorf("static_dirs[%d]: dir is required", i)
		}
		if st, err := os.Stat(d.Dir); err != nil || !st.IsDir() {
			return fmt.Errorf("static_dirs[%d]: %q is not a folder", i, d.Dir)
		}
		if d.MaxAge.Duration < 0 {
			return fmt.Errorf("static_dirs[%d]: max_age must not be negative", i)
		}
		if d.MaxAge.Duration == 0 {
			d.MaxAge.Duration = 365 * 24 * time.Hour
		}
		for j, h := range d.Hosts {
			d.Hosts[j] = strings.ToLower(strings.TrimSpace(h))
		}
	}
	return nil
}

func normalizeCrowdSec(cs *CrowdSecConfig) error {
	if cs.LAPIURL == "" && cs.AppSecURL == "" {
		return nil
	}
	for _, u := range []string{cs.LAPIURL, cs.AppSecURL} {
		if u == "" {
			continue
		}
		if p, err := url.Parse(u); err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
			return fmt.Errorf("crowdsec: %q must be an http(s) URL", u)
		}
	}
	if cs.APIKey == "" {
		return fmt.Errorf("crowdsec.api_key is required (cscli bouncers add edgecache)")
	}
	if cs.Interval.Duration < time.Second {
		cs.Interval.Duration = 10 * time.Second
	}
	switch cs.AppSecMode = strings.ToLower(cs.AppSecMode); cs.AppSecMode {
	case "":
		cs.AppSecMode = "origin"
	case "origin", "all":
	default:
		return fmt.Errorf("crowdsec.appsec_mode must be origin or all")
	}
	if cs.AppSecTimeout.Duration <= 0 {
		cs.AppSecTimeout.Duration = time.Second
	}
	if cs.AppSecMaxBodyKB <= 0 {
		cs.AppSecMaxBodyKB = 64
	}
	return nil
}

func normalizeFirewall(f *FirewallConfig) error {
	switch f.Mode = strings.ToLower(f.Mode); f.Mode {
	case "":
		f.Mode = "enforce"
	case "enforce", "log":
	default:
		return fmt.Errorf("firewall.mode must be enforce or log")
	}
	return nil
}

func normalizeCache(cc *CacheConfig) error {
	switch cc.CookiePolicy = strings.ToLower(cc.CookiePolicy); cc.CookiePolicy {
	case "":
		cc.CookiePolicy = "session"
	case "session", "any":
	default:
		return fmt.Errorf("cache.cookie_policy must be session or any")
	}
	return nil
}

// ResolveSites fills in every site's settings from the server-wide ones and
// checks them. It returns nil in single-site mode.
func (c *Config) ResolveSites() ([]ResolvedSite, error) {
	var out []ResolvedSite
	seenName := map[string]bool{}
	seenHost := map[string]string{}
	for i, s := range c.Sites {
		r := ResolvedSite{Name: strings.TrimSpace(s.Name), Origin: s.Origin, MemoryMB: s.MemoryMB}
		for _, h := range s.Hosts {
			if h = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(h), ".")); h != "" {
				r.Hosts = append(r.Hosts, h)
			}
		}
		if len(r.Hosts) == 0 {
			return nil, fmt.Errorf("sites[%d]: hosts is required", i)
		}
		if r.Name == "" {
			r.Name = r.Hosts[0]
		}
		where := fmt.Sprintf("site %q", r.Name)
		if seenName[r.Name] {
			return nil, fmt.Errorf("%s: name used twice", where)
		}
		seenName[r.Name] = true
		for _, h := range r.Hosts {
			if strings.Contains(h, "*") && (!strings.HasPrefix(h, "*.") || strings.Count(h, "*") > 1 || len(h) < 4) {
				return nil, fmt.Errorf("%s: host %q: wildcards look like *.example.com", where, h)
			}
			if other, dup := seenHost[h]; dup {
				return nil, fmt.Errorf("%s: host %q is already listed by site %q", where, h, other)
			}
			seenHost[h] = r.Name
		}
		if r.Origin != "" {
			u, err := url.Parse(r.Origin)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return nil, fmt.Errorf("%s: origin %q must be an http(s) URL", where, r.Origin)
			}
		}
		if r.MemoryMB != 0 && r.MemoryMB < 8 {
			return nil, fmt.Errorf("%s: memory_mb must be 0 (shared pool) or at least 8", where)
		}
		if err := overlay(c.Cache, s.Cache, &r.Cache); err != nil {
			return nil, fmt.Errorf("%s: cache: %w", where, err)
		}
		if err := overlay(c.Firewall, s.Firewall, &r.Firewall); err != nil {
			return nil, fmt.Errorf("%s: firewall: %w", where, err)
		}
		if !c.Cache.Enabled {
			r.Cache.Enabled = false // the server-wide switch is a kill switch for every site
		}
		if err := normalizeCache(&r.Cache); err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		if err := normalizeFirewall(&r.Firewall); err != nil {
			return nil, fmt.Errorf("%s: %w", where, err)
		}
		out = append(out, r)
	}
	return out, nil
}

// overlay copies base into dst (deeply, through JSON, so no slice is shared)
// and then applies the site's overrides. Unknown fields are an error: a typo
// in a site's settings must not silently fall back to the defaults.
func overlay[T any](base T, override json.RawMessage, dst *T) error {
	b, err := json.Marshal(base)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return err
	}
	if len(bytes.TrimSpace(override)) == 0 || string(bytes.TrimSpace(override)) == "null" {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(override))
	dec.DisallowUnknownFields()
	return dec.Decode(dst)
}

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
