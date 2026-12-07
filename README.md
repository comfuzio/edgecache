# EdgeCache

**A RAM cache and firewall in one small Docker container, in front of any website.**

Point your traffic at EdgeCache instead of your app. It serves pages and static files from
memory in under a millisecond, keeps itself warm, keeps your site up when the app
goes down, and stops bad traffic before it reaches your server.

> **Status: beta (0.4.x).** In use on a test basis on our own sites. Expect
> configuration names to settle before 1.0.
>
> **Free for noncommercial use** ([PolyForm Noncommercial 1.0.0](LICENSE.md)).
> Businesses need a commercial license: see [License](#license).

Not sure where to start? **[Pick your use case](docs/guides/README.md)**: WordPress,
any PHP site or CMS, static sites, Next.js, firewall only, several sites on one
server, and more.

## Why

On a simulated CMS site (Docker, same CPU budget for both), from the
[benchmarks](bench/README.md):

| | Direct to the app | Through EdgeCache |
|---|---|---|
| Pages per second, 200 visitors at once | 334 (app maxed out) | **25,411 (76×)** |
| Median response time | 590 ms | **7 ms** |
| Bytes per page | 49.7 KB | **16.9 KB (gzip)** |
| App down for 25 s | 1.9 million errors | **0 errors** |
| 1,000 visitors on one new page at the same moment | 1,000 app renders | **1 app render** |

Against a tuned nginx `proxy_cache` on the same 2 threads, EdgeCache serves about 7×
more gzipped pages per second (nginx re-compresses every response). With nginx's gzip
off they are close, and nginx has the lower p99. EdgeCache's other advantages are a
quieter origin during outages (11× fewer requests to a dead app) and tracking
parameters that don't split the cache ([comparison](bench/README.md#compared-with-a-tuned-nginx-proxy_cache-2026-12-07)).

How much you gain depends on your site: the slower and more cacheable the pages, the
bigger the gain. See [What gets cached](docs/caching.md#what-is-never-cached) before
you expect page speed-ups. Some apps (for example Next.js App Router with nonce CSP)
mark every page private, and then the gain is protection and static files only.

## Features

- **RAM cache:** a byte-bounded LRU with gzip done once at store time, request
  coalescing, stale-while-revalidate and stale-if-error.
- **Safe by default:** logged-in visitors, `Set-Cookie`, `private`/`no-store` and
  `Vary` responses are never shared. Pages are fetched for the cache as an anonymous
  visitor, so one visitor can't poison what others get.
- **Follows your app's rules:** an edge-only lifetime from `X-Accel-Expires`,
  `Surrogate-Control` or `s-maxage` (browsers can always revalidate), cached versions
  per language cookie, and Server-Sent Events passed through unbuffered.
- **Warms itself:** it crawls your sitemaps (one per domain) and refreshes popular
  pages before they expire.
- **Firewall:** a Cloudflare-only lock, allow/deny lists, a per-IP rate limit, scanner
  and dotfile blocking, a Host allowlist and verified client IPs. A log-only mode lets
  you try the rules on a live site first. Optional CrowdSec bouncer (Local API bans)
  and AppSec WAF checks, both failing open.
- **Local copies of outside images:** YouTube, TikTok and social-media thumbnails are
  served from your own domain, with an optional click-to-play YouTube facade. Built so
  it can't be abused as an open proxy (signed URLs, SSRF-safe).
- **Many sites, one instance:** multi-site mode for hosting servers gives each site its
  own cache rules, firewall, rate limits and RAM budget, with safer defaults for sites
  you don't control, and reloads without losing the cache.
- **Local folders:** serve `/uploads/` and similar straight from disk with long
  immutable caching.
- **Admin API:** stats, hottest URLs, purge by URLs, prefixes or all, a manual warm-up
  and a reload.
- **Safe rollout:** `EC_CACHE=false` turns it into a pure pass-through and works as a
  kill switch; `EC_FIREWALL_MODE=log` only logs what would be blocked.
- **Small and dependency-free:** Go standard library only, an 18 MB distroless image,
  runs as non-root on a read-only filesystem.

## Quick start

```sh
docker run -d --name edgecache --read-only --cap-drop ALL \
  -p 80:8080 -p 127.0.0.1:9090:9090 \
  -e EC_ORIGIN=http://your-app:3000 \
  -e EC_SITE_HOST=example.com \
  -e EC_ADMIN_TOKEN="$(openssl rand -hex 24)" \
  -e EC_ASSETS_SECRET="$(openssl rand -hex 24)" \
  ghcr.io/comfuzio/edgecache:latest

curl -sI http://localhost/ -H 'Host: example.com' | grep -i x-cache   # MISS, then HIT
```

Every response carries `X-Cache: HIT | MISS | STALE | STALE-ERROR | BYPASS | UNCACHEABLE`.

## Documentation

| | |
|---|---|
| [Use-case guides](docs/guides/README.md) | Step-by-step setups: WordPress, PHP/CMS, static sites, Next.js, firewall only, many sites, Plesk |
| [Getting started](docs/getting-started.md) | Run it locally in five minutes and read the `X-Cache` header |
| [Deployment](docs/deployment.md) | Behind Cloudflare, behind nginx/NPM, or direct; sizing; upgrades |
| [Live rollout](docs/rollout.md) | Step-by-step plan for putting it in front of a production site safely |
| [Configuration](docs/configuration.md) | Every setting: JSON key, environment variable, default |
| [Caching](docs/caching.md) | What is cached and for how long, cache keys, warming, purging, making your app cacheable |
| [Firewall](docs/firewall.md) | Rules, client-IP handling, log mode, tuning |
| [External images](docs/assets.md) | Local copies of third-party images and the YouTube facade |
| [Multi-site mode](docs/multisite.md) | Many sites behind one EdgeCache (hosting servers), per-site rules, reloads |
| [Admin API](docs/admin-api.md) | Stats, entries, purge, warm, reload |
| [Next.js](docs/nextjs.md) | What works today with Next.js App Router, and what it takes to cache pages |
| [Operations](docs/operations.md) | Monitoring, logs, troubleshooting |
| [Security model](docs/security.md) | What EdgeCache protects against, and what it doesn't |
| [Benchmarks](bench/README.md) | Method, full results, caveats, how to rerun |
| [Changelog](CHANGELOG.md) | |

## Building

```sh
go test ./...                                         # unit tests
docker build -t edgecache .                           # image
docker compose -f bench/docker-compose.yml up --build --abort-on-container-exit --exit-code-from bench
```

Requires Go 1.24+ (the image builds with Go 1.27).

**Images:** `ghcr.io/comfuzio/edgecache:<version>` and `:latest`, for `linux/amd64`
and `linux/arm64`. Pushing a `v*` tag builds and publishes them
([release workflow](.github/workflows/release.yml)) together with a GitHub release.

## Roadmap

In progress: Plesk hosting servers. Multi-site mode is done; next are per-site purge
tokens with a WordPress plugin, sitemap warming for every site, and a Plesk sync tool
with templates ([plan](docs/design/plesk.md)).

1. Vary-aware cache keys, so Next.js App Router pages (`Vary: rsc, next-router-*`) can be cached.
2. Limit cache misses per client IP (stops cache-busting with random query strings).
3. Brotli next to gzip.
4. A dashboard on the admin port.
5. Country rules from `CF-IPCountry`, a challenge page (for CrowdSec captcha decisions too).
6. Built-in TLS (ACME) for sites not behind Cloudflare or a proxy.
7. Cluster mode: replicas sharing purges.

## License

EdgeCache is source-available under the
[PolyForm Noncommercial License 1.0.0](LICENSE.md).

- **Free** for personal use, hobby projects, research, testing, and for charities,
  schools, public research, health and government organizations.
- **Commercial use needs a license from the author.** That includes a business running
  it in front of its own website, and selling it or a service built on it. Contact the
  author through [GitHub](https://github.com/comfuzio) to ask.

Required Notice: Copyright (c) 2026 Comfuzio (https://github.com/comfuzio/edgecache)
