// Package config loads EdgeCache settings: defaults, then an optional JSON
// file (EC_CONFIG), then EC_* environment variables.
package config

import (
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
	}
}

// Load builds the config from defaults, an optional JSON file and EC_* env.
func Load(path string) (*Config, error) {
	c := Defaults()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config: %w", err)
		}
		if err := json.Unmarshal(b, c); err != nil {
			return nil, fmt.Errorf("parse config %s: %w", path, err)
		}
	}
	if err := c.applyEnv(); err != nil {
		return nil, err
	}
	return c, c.Validate()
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
	if len(c.AllowedHosts) == 0 && c.SiteHost != u.Hostname() {
		c.AllowedHosts = []string{c.SiteHost, "www." + strings.TrimPrefix(c.SiteHost, "www.")}
	}
	if c.SiteScheme != "http" && c.SiteScheme != "https" {
		return fmt.Errorf("site_scheme must be http or https")
	}
	switch c.Firewall.Mode = strings.ToLower(c.Firewall.Mode); c.Firewall.Mode {
	case "":
		c.Firewall.Mode = "enforce"
	case "enforce", "log":
	default:
		return fmt.Errorf("firewall.mode must be enforce or log")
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
	return nil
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
