# Changelog

## 0.4.0 (unreleased)

- **Edge-only lifetimes:** `Surrogate-Control: max-age`, `X-Accel-Expires` (seconds or
  `@unix`) and `s-maxage` set how long EdgeCache keeps a page, apart from the browser's
  `Cache-Control`. `X-Accel-Expires: 0` / `Surrogate-Control: no-store` forbid caching.
  These headers are removed before responses reach visitors.
- **`cache.vary_cookies`** (`EC_VARY_COOKIES`): cookies such as `lang` pick a cached
  version of a page instead of bypassing the cache; `Vary: Cookie` is then allowed.
- **Per-host warm-up:** `warm.hosts` (`EC_WARM_HOSTS`) warms several domains of one app,
  each from its own sitemap.
- **Batch purge:** `POST /purge` takes `urls` and `prefixes` lists; a URL purge removes
  every cookie version. Node/TypeScript client snippet in the admin API docs.
- **CrowdSec:** bouncer for Local API ban decisions (stream mode, IPs and ranges) and an
  optional AppSec WAF check; both fail open. `/stats` → `crowdsec`.
- **`static_dirs`** (`EC_STATIC_DIRS`): serve `/uploads/` and similar from read-only local
  folders with long immutable caching.
- **Server-Sent Events** are never buffered or cached (`Accept: text/event-stream`
  bypasses; event-stream responses are flushed as they arrive).
- **`bad_url_status`** (default `404`): requests with a broken `%`-escape no longer get
  Go's `400`.
- New guide: [Node SSR site on two domains](docs/guides/node-ssr-two-domains.md).
- Benchmark now also runs a tuned nginx `proxy_cache` on the same traffic.

## 0.3.0 (2026-12-07)

- **Multi-site mode** for hosting servers ([docs](docs/multisite.md)): `sites` and
  `sites_file` list many sites behind one instance, each with its own hosts (exact or
  `*.example.com`), origin, cache and firewall overrides, and optionally its own RAM
  pool (`memory_mb`).
- Safer defaults in multi-site mode: `aggressive` off, `cookie_policy: any` (any cookie
  except analytics/consent bypasses the cache), sitemap warming off.
- New `cache.cookie_policy` and `cache.allow_cookies`, usable in single-site mode too.
- `unknown_hosts`: pass hosts no site lists through uncached, or refuse them with `421`.
- Firewall and rate limits per site; Cloudflare's ranges are shared.
- Reload without a restart: `SIGHUP` or `POST /reload`. Sites keep their cached pages;
  hosts that leave a site are purged; an invalid config is refused.
- `/stats` → `sites` with per-site counters; totals cover every pool.
- Design and plan for Plesk servers: [docs/design/plesk.md](docs/design/plesk.md).
- **Use-case guides** ([docs/guides](docs/guides/README.md)): WordPress/WooCommerce,
  PHP sites and other CMSs, static sites, firewall only, Cloudflare, reverse proxies,
  many sites on one server, Kubernetes, Plesk status.
- **Public images** on `ghcr.io/comfuzio/edgecache` for `linux/amd64` and
  `linux/arm64`, built by a release workflow on every version tag. The Dockerfile
  cross-compiles.
- The version is stamped into the binary: in the start-up log and `/stats` → `version`.
- License: [PolyForm Noncommercial 1.0.0](LICENSE.md). Free for noncommercial use;
  commercial use needs a license from the author.

## 0.2.0 (2026-12-03)

- **Safe rollout switches:** `EC_CACHE=false` makes EdgeCache a pure pass-through with
  the firewall still on, and doubles as a kill switch. `EC_FIREWALL_MODE=log` blocks
  nothing and logs what would have been blocked (at most 20 lines per second).
- `X-Frame-Options` is no longer added by default (it broke embedded pages and
  overlays). Opt in with `EC_FRAME_OPTIONS=SAMEORIGIN|DENY`.
- `/stats` → `firewall.mode`.
- Go module path is now `github.com/comfuzio/edgecache`.
- Full documentation in `docs/`, and a CI workflow.
- Test showing WebSocket and other upgraded connections stay open past the server's read timeout.

## 0.1.1 (2026-12-03)

- **Fix:** during an origin outage, every stale hit started a new background refresh,
  sending about 10,000 requests per second at the dead origin. A page whose fetch fails
  is now left alone for 5 s and keeps being served from cache.
- Benchmark suite (`bench/`).

## 0.1.0 (2026-12-03)

- First version: RAM cache, warmer, refresh-ahead, request coalescing, stale serving,
  firewall, external image cache, YouTube facade, admin API, Docker image.
