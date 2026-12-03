# Operations

## Logs

JSON lines on stdout (`docker logs edgecache`):

| Message | Level | When |
|---|---|---|
| `edgecache started` | INFO | Start-up, with the effective key settings |
| `no EC_ADMIN_TOKEN set; generated one for this run` | WARN | Set a token |
| `no EC_ASSETS_SECRET set; using a random one` | WARN | Set a secret |
| `warm-up done` | INFO | After each sitemap crawl: urls, warmed, errors, took |
| `sitemap fetch failed` / `sitemap parse failed` | WARN | Wrong `EC_SITEMAPS`, or the site has no sitemap |
| `firewall would block` | WARN | Log mode only (at most 20 a second) |
| `cloudflare ranges refreshed` / `… refresh failed` | INFO | Daily, in Cloudflare-only mode |

There are no per-request access logs (they cost more than the cache saves). Use your
proxy's or Cloudflare's logs for those.

## What to watch

From `GET /stats` (see [Admin API](admin-api.md)):

| Metric | Healthy | If not |
|---|---|---|
| `requests.hit_ratio` | Above 0.9 on content sites | See "Nothing is cached" below |
| `requests.origin_errors` | Close to 0, flat | The app is failing; visitors are getting `STALE-ERROR` copies |
| `requests.stale_on_error` | 0 | Same: the app is down or answering 5xx |
| `cache.used_bytes` vs `max_bytes` | Below max, or at max with few `evictions` | Raise `EC_MAX_MEMORY_MB` if evictions climb fast |
| `firewall.blocked.rate_limit` | Low, from obvious bots | If real users are in it, raise the limits |
| `warm.errors` | 0 | Sitemap lists URLs that fail, or the app is struggling |

`GET /healthz` on the admin port works for uptime monitors. The image has no shell, so
Docker `HEALTHCHECK` commands can't run inside it. Check from outside instead.

## Troubleshooting

**Every response says `UNCACHEABLE`.** The app sends `Set-Cookie`,
`private`/`no-store` or a `Vary` header on those pages. Check with
`curl -sD - -o /dev/null https://site/page`. See
[Making your app cacheable](caching.md#making-your-app-cacheable).

**Every response says `BYPASS`.** Either the cache is off (`EC_CACHE=false`), the path
matches `bypass_paths`, or a cookie name matches `session_cookies`. Cookie matching is
by substring, so a harmless cookie named `sidebar` contains `sid`. Set
`EC_SESSION_COOKIES` to an explicit list.

**Pages warmed by the sitemap still show `MISS`.** The scheme doesn't match. See
[Deployment](deployment.md#the-scheme-and-the-cache-key).

**`421 Misdirected Request`.** The `Host` isn't in `allowed_hosts`. Add it to
`EC_ALLOWED_HOSTS` (for example the `www.` form, or a second domain).

**The app logs EdgeCache's or Cloudflare's IP instead of the visitor's.** The peer isn't
trusted. Behind Cloudflare, check that connections really come from Cloudflare's IPs.
Behind a proxy, set `EC_TRUSTED_PROXIES`.

**Real visitors get `429`.** Raise `EC_RATE_LIMIT_RPS`/`EC_RATE_LIMIT_BURST`, or check
that the client IP is right (if everyone shows as one proxy IP, they all share one
bucket).

**A change on the site doesn't show.** Wait for the TTL, or purge the URL. Remember that
Cloudflare may cache too.

**Logged-in content seen by others.** This shouldn't be possible with the default rules.
Set `EC_CACHE=false` at once, purge all, then check which cookie the app uses for login
and add it to `EC_SESSION_COOKIES`. Please report it as a bug.

## Restarts

The cache lives only in RAM, so a restart empties it. The warmer refills sitemap pages
within seconds, and the rest fill on first request (coalesced). Restart during quiet
hours if the app is slow.
