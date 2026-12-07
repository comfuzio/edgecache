# Configuration

Settings are applied in this order, each overriding the one before:

1. built-in defaults (below);
2. a JSON file, if `EC_CONFIG=/path/config.json` (or `-config`) is set, with any subset
   of the keys (see [config.example.json](../config.example.json));
3. `EC_*` environment variables.

Lists in environment variables are comma-separated. **A list replaces the default list;
it doesn't add to it.** Durations use Go syntax: `90s`, `5m`, `24h`.

## General

| JSON key | Env var | Default | Description |
|---|---|---|---|
| `origin` | `EC_ORIGIN` | *(required)* | Where the app runs, e.g. `http://app:3000`. |
| `site_host` | `EC_SITE_HOST` | origin's host | Public host name. Used by the warmer and for the default `allowed_hosts`. |
| `site_scheme` | `EC_SITE_SCHEME` | `https` | Scheme visitors use; the warmer fills keys for it. See [Deployment](deployment.md#the-scheme-and-the-cache-key). |
| `allowed_hosts` | `EC_ALLOWED_HOSTS` | `site_host`, `www.site_host` | Other `Host` headers get `421`. Empty = any host. |
| `listen` | `EC_LISTEN` | `:8080` | Site listener. |
| `admin_listen` | `EC_ADMIN_LISTEN` | `127.0.0.1:9090` (`:9090` in the image) | Admin API listener. |
| `admin_token` | `EC_ADMIN_TOKEN` | random each start, logged | Bearer token for the admin API. **Set it.** |
| `preserve_host` | `EC_PRESERVE_HOST` | `true` | Send the visitor's `Host` to the app. |
| `security_headers` | `EC_SECURITY_HEADERS` | `true` | Add `X-Content-Type-Options: nosniff` and `Referrer-Policy: strict-origin-when-cross-origin` when the app didn't send them. |
| `frame_options` | `EC_FRAME_OPTIONS` | *(empty)* | `SAMEORIGIN` or `DENY` adds `X-Frame-Options` when the app sent neither it nor CSP `frame-ancestors`. Leave empty if pages are embedded anywhere. |
| `origin_timeout` | – | `30s` | Time allowed for the app's response headers and for buffering a cacheable body. Large streamed downloads have no limit. |
| `max_body_mb` | – | `64` | Largest request body passed to the app (uploads). |
| `sites` | – | *(none)* | Sites for [multi-site mode](multisite.md). Setting it (or `sites_file`) turns that mode on. |
| `sites_file` | `EC_SITES_FILE` | *(none)* | A JSON file `{"sites": [...]}` with more sites, re-read on reload. |
| `unknown_hosts` | `EC_UNKNOWN_HOSTS` | `pass` | Multi-site mode: `pass` sends hosts no site lists to `origin` uncached; `reject` answers `421`. |

## Cache (`cache`)

| JSON key | Env var | Default | Description |
|---|---|---|---|
| `enabled` | `EC_CACHE` | `true` | `false` = pure pass-through (firewall only). Kill switch. |
| `max_memory_mb` | `EC_MAX_MEMORY_MB` | `512` | RAM budget for cached responses. |
| `max_object_mb` | – | `16` | Larger responses are streamed, not cached. At most a quarter of `max_memory_mb`. |
| `default_ttl` | `EC_DEFAULT_TTL` | `60s` | Freshness for pages that don't say (or that say `no-cache` in aggressive mode). |
| `static_ttl` | – | `168h` | Freshness for static files (css, js, images, fonts, …) that don't say. |
| `negative_ttl` | – | `30s` | Upper limit for caching 404/410. |
| `stale_while_revalidate` | – | `1h` | After expiry, keep serving the old copy instantly this long while refreshing in the background. |
| `stale_if_error` | – | `24h` | If the app fails, keep serving the last good copy this long. |
| `aggressive` | `EC_AGGRESSIVE` | `true` (`false` in multi-site mode) | Also cache pages marked `no-cache` / `max-age=0`. `private`, `no-store`, `Set-Cookie` and `Vary` are always respected. |
| `session_cookies` | `EC_SESSION_COOKIES` | `sess, sid, auth, token, jwt, login, wordpress_logged_in, wp-postpass, comment_author, woocommerce, cart, __host-, __secure-` | A request with a cookie whose name *contains* any of these bypasses the cache. |
| `cookie_policy` | `EC_COOKIE_POLICY` | `session` (`any` in multi-site mode) | `any` = a request with any cookie bypasses the cache, except `allow_cookies`. The safe choice when you don't know the site's login cookie names. |
| `allow_cookies` | `EC_ALLOW_COOKIES` | `_ga*, _gid, _gat*, _gcl_*, __utm*, _fbp, _fbc, _hj*, _clck, _clsk, _pk_*, _tt_*, _ttp, _pin_*, _uet*, cookieyes-consent, cookielawinfo*, cmplz_*, cookie_notice_accepted, borlabs-cookie, euconsent*, cookieconsent_status` | Analytics and consent cookies that `any` ignores. `x*` matches a prefix. Only list cookies that never change the page. |
| `ignore_query_params` | – | `utm_*, fbclid, gclid, gbraid, wbraid, msclkid, dclid, mc_cid, mc_eid, _ga, _gl, yclid, igshid, ttclid, twclid` | Dropped from the cache key and from the app request. `x_*` matches a prefix. |
| `bypass_paths` | `EC_BYPASS_PATHS` | `/admin, /studio, /api/, /login, /logout, /account, /wp-admin, /wp-login.php, /cart, /checkout, /my-account` | Path prefixes never cached (case-insensitive). |

## Firewall (`firewall`)

| JSON key | Env var | Default | Description |
|---|---|---|---|
| `mode` | `EC_FIREWALL_MODE` | `enforce` | `log` = block nothing, log and count what would be blocked. |
| `cloudflare_only` | `EC_CLOUDFLARE_ONLY` | `false` | Refuse connections not from Cloudflare's IP ranges. |
| `trusted_proxies` | `EC_TRUSTED_PROXIES` | *(none)* | CIDRs whose `X-Forwarded-For`/`-Proto` are believed. |
| `allow` | `EC_ALLOW` | *(none)* | If set, only these client CIDRs/IPs get in. |
| `deny` | `EC_DENY` | *(none)* | These client CIDRs/IPs never get in. |
| `allow_methods` | – | `GET, HEAD, POST, PUT, PATCH, DELETE, OPTIONS` | Other methods get `405`. |
| `rate_limit_rps` | `EC_RATE_LIMIT_RPS` | `30` | Sustained requests per second per client IP (IPv6 per /64). `0` = off. |
| `rate_limit_burst` | `EC_RATE_LIMIT_BURST` | `150` | Burst allowance on top. |
| `block_dotfiles` | – | `true` | `404` for any path segment starting with `.` except `/.well-known/`. |
| `block_paths` | – | `/wp-config.php, /vendor/phpunit/, /cgi-bin/, /xmlrpc.php` | Path prefixes answered with `404`. |
| `block_user_agents` | – | `sqlmap, nikto, nmap, masscan, zgrab, nuclei, wpscan, dirbuster, gobuster` | User-agent substrings answered with `403`. |
| `max_url_length` | – | `4096` | Longer request URIs get `414`. |

## Warmer (`warm`)

| JSON key | Env var | Default | Description |
|---|---|---|---|
| `enabled` | `EC_WARM` | `true` (`false` in multi-site mode) | Crawl the sitemaps 2 s after start and every `interval`. |
| `sitemaps` | `EC_SITEMAPS` | `/sitemap.xml` | Paths on the app; sitemap indexes are followed two levels deep. |
| `interval` | – | `30m` | Time between crawls (at least 1 minute). |
| `concurrency` | – | `4` | Parallel fetches while warming and refreshing. |
| `max_urls` | – | `5000` | Upper limit per crawl. |
| `refresh_ahead` | – | `true` | Every 10 s, re-fetch pages that were read since stored and are in the last quarter of their TTL. |

## External images (`assets`)

| JSON key | Env var | Default | Description |
|---|---|---|---|
| `enabled` | `EC_ASSETS` | `true` | Serve allowlisted third-party images from `/_ec/x/`. |
| `secret` | `EC_ASSETS_SECRET` | random each start | HMAC key for signed URLs, at least 16 characters. Set it (and use the same one on every replica). |
| `hosts` | `EC_ASSET_HOSTS` | `i.ytimg.com, img.youtube.com, i.vimeocdn.com, *.tiktokcdn.com, *.tiktokcdn-us.com, *.tiktokcdn-eu.com, pbs.twimg.com, *.cdninstagram.com, *.fbcdn.net` | Hosts allowed; `*.x.com` matches subdomains only. |
| `types` | – | `image/jpeg, image/png, image/webp, image/avif, image/gif` | Content types allowed. SVG is left out on purpose ([why](assets.md#security)). |
| `ttl` | – | `168h` | How long a copy is kept. |
| `max_object_mb` | – | `10` | Largest image accepted. |
| `rewrite_html` | – | `true` | Rewrite `<img>`, `<source>`, `<video poster>` URLs in cached HTML. |
| `youtube_facade` | `EC_YOUTUBE_FACADE` | `false` | Replace YouTube iframes with a click-to-play thumbnail. |

## Example

```sh
EC_ORIGIN=http://app:3000
EC_SITE_HOST=example.com
EC_ADMIN_TOKEN=…            # openssl rand -hex 24
EC_ASSETS_SECRET=…          # openssl rand -hex 24
EC_CLOUDFLARE_ONLY=true
EC_BYPASS_PATHS=/admin,/dashboard,/api/,/login,/logout,/account
```
