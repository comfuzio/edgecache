# EdgeCache

A single Docker container that sits in front of **any** website and makes it
faster and safer at the same time:

- **RAM cache.** Pages and static files are served from memory in well under a millisecond.
- **Warms itself.** It crawls the sitemap on start and every 30 minutes, and re-fetches
  popular pages just before they expire, so visitors almost never wait for the origin.
- **Keeps the site up.** If the origin is slow or down, it serves the last good copy
  (stale-while-revalidate, stale-if-error).
- **Local copies of outside images.** YouTube, TikTok and social-media thumbnails are
  stored in our RAM and served from our own domain. An optional click-to-play YouTube
  facade cuts roughly 500 KB+ of third-party load per embed.
- **Firewall.** Cloudflare-only mode, allow/deny lists, a per-IP rate limit, scanner and
  dotfile blocking, a Host allowlist and verified client IPs.

Go standard library only: no third-party dependencies, a static binary and a distroless
non-root image.

## Quick start

```sh
docker build -t edgecache .
docker run -p 80:8080 -p 127.0.0.1:9090:9090 \
  -e EC_ORIGIN=http://your-app:3000 -e EC_SITE_HOST=example.com \
  -e EC_ADMIN_TOKEN=... -e EC_ASSETS_SECRET=... edgecache
```

Every response carries `X-Cache: HIT | MISS | STALE | STALE-ERROR | BYPASS | UNCACHEABLE`.

The cache key includes the visitor's scheme. Behind Cloudflare it is read from
`CF-Visitor`; behind nginx/NPM, add the proxy to `EC_TRUSTED_PROXIES` so its
`X-Forwarded-Proto` is believed. If the site is served over plain HTTP only, set
`EC_SITE_SCHEME=http`. Otherwise the warmer fills `https` keys that visitors never ask for.

All settings are in [config.example.json](config.example.json) (mount it and set
`EC_CONFIG`). The most-used ones also exist as `EC_*` environment variables; see
[internal/config/config.go](internal/config/config.go).

## Request path

```
visitor ─► firewall ─► /_ec/* asset cache
                   └─► bypass? (POST, Authorization, session cookie, /admin…) ─► origin
                   └─► RAM cache ── HIT / STALE (refresh in background)
                                └── MISS ─► one coalesced origin fetch ─► store ─► serve
warmer ─► sitemap crawl + refresh-ahead ─► same fetch path
```

## What is never cached (safety rules)

- Requests with a session-like cookie (`*sess*`, `*sid*`, `*auth*`, `*token*`, WordPress,
  WooCommerce…), an `Authorization` header, a non-GET method, or a bypass path.
- Responses with `Set-Cookie`, `Cache-Control: private` or `no-store`, or `Vary` on
  anything other than `Accept-Encoding`.
- Pages are fetched for the cache **as an anonymous visitor**: no cookies, only `Accept`,
  `Accept-Language` and `User-Agent` are forwarded, and `X-Forwarded-*` is set by us. One
  visitor can't poison the copy others get, and a personal page can't leak.
- Client `Cache-Control` and `Pragma` are ignored, so pressing reload can't be used to
  hammer the origin. Tracking parameters (`utm_*`, `fbclid`, …) are dropped from the key.

`aggressive: true` (the default) also caches pages that say `no-cache` or `max-age=0`,
using `default_ttl` (60s). Most CMSs send those headers on public pages. With
refresh-ahead the content still updates within about a minute, or instantly through the
purge API.

## Firewall

| Setting | Effect |
|---|---|
| `cloudflare_only` | Refuse anything not from Cloudflare's IP ranges (built in, refreshed daily). The origin can no longer be hit directly. |
| `trusted_proxies` | CIDRs (your nginx/NPM) whose `X-Forwarded-For` is believed, read right to left. |
| `allow` / `deny` | Client CIDR lists. |
| `rate_limit_rps` / `_burst` | Token bucket per client IP (IPv6 grouped per /64). 429 when exceeded. |
| `block_dotfiles`, `block_paths`, `block_user_agents` | `/.env`, `/.git`, `wp-config.php`, scanners → 404/403. |
| `allowed_hosts` | Other `Host` headers → 421 (no cache-filling with fake hosts). |

Spoofed `CF-Connecting-IP` / `X-Forwarded-For` from untrusted peers are ignored and
stripped before reaching the origin.

## External images (`/_ec/x/`)

HTML pages that are cached have `<img>`, `<source>` and `<video poster>` URLs on
allowlisted hosts rewritten to `/_ec/x/<signature>/<url>`. That endpoint:

- serves only HMAC-signed URLs, so it is not an open proxy;
- fetches only `https` on the host allowlist, and only image types (no SVG by default);
- refuses private, loopback and link-local addresses *after DNS resolution*, which blocks
  SSRF and DNS rebinding; redirects are re-checked;
- serves results with `CSP: sandbox` and `nosniff`.

**Videos themselves** (YouTube and TikTok streams) are not proxied. They are signed,
time-limited and DRM-protected streams, and re-hosting them breaks those platforms'
terms. The facade gets most of the gain instead: nothing loads from YouTube until the
visitor clicks play.

## Admin API (port 9090, `Authorization: Bearer $EC_ADMIN_TOKEN`)

```sh
curl -H "Authorization: Bearer $T" localhost:9090/stats
curl -H "Authorization: Bearer $T" localhost:9090/entries?limit=20      # hottest URLs
curl -H "Authorization: Bearer $T" -X POST localhost:9090/purge -d '{"url":"https://example.com/news/1"}'
curl -H "Authorization: Bearer $T" -X POST localhost:9090/purge -d '{"prefix":"https://example.com/news/"}'
curl -H "Authorization: Bearer $T" -X POST localhost:9090/purge -d '{"all":true}'
curl -H "Authorization: Bearer $T" -X POST localhost:9090/warm
curl localhost:9090/healthz
```

## Roadmap (next sessions)

1. **E-Arena integration**: compose service in front of `app`, and Studio calls `/purge`
   on publish (article URL, home, tag and category pages, feeds).
2. **Brotli** pre-compression next to gzip.
3. **Dashboard** UI on the admin port: hit ratio, memory, hottest URLs, purge button,
   blocked requests by reason.
4. **Smarter firewall**: miss-rate limiting per IP (stops query-string cache-busting),
   country rules from `CF-IPCountry`, a challenge page, CrowdSec bouncer integration.
5. **Cookie variants**: optional cache variants per named cookie (theme, language).
6. **TLS** directly in the container (ACME) for sites not behind Cloudflare or nginx.
7. **Cluster mode**: several replicas sharing purges (pub/sub), optional disk tier.
8. **Benchmark against E-Arena's real app** (the synthetic suite is done, see below).

## Benchmarks

On a simulated CMS origin, dynamic pages get **76–89× more throughput and 30–110×
lower latency**, 66% less bandwidth, and 0 errors during a 25 s origin outage. Full
results, method and caveats are in [bench/README.md](bench/README.md).
