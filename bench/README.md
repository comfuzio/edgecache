# EdgeCache benchmarks

The same traffic is sent straight to an origin, through EdgeCache, and through a
tuned nginx `proxy_cache`. Everything runs in Docker on one machine, and origin,
EdgeCache and nginx are each pinned to the same number of CPU threads.

```sh
docker compose -f bench/docker-compose.yml up --build --abort-on-container-exit --exit-code-from bench
```

It takes about 7 minutes. The raw numbers land in `bench/results/results.md` and `results.json`.

## Setup

- **Origin** ([simorigin](simorigin/main.go)) stands in for a typical CMS or news site.
  It has 500 articles of about 50 KB of varied text (gzips about 3×, like real HTML).
  Each page costs a 25 ms database wait plus about 5 ms of render CPU, and there are
  16 workers, so extra requests queue as they would on a Node or PHP-FPM server.
  Pages send `Cache-Control: no-cache`, as many CMSs do.
- **EdgeCache** runs with its defaults, except a **10 s page TTL** (conservative: pages
  are never more than about 10 s old) and the rate limit turned off, because all load
  comes from one IP.
- **Traffic** follows a Zipf distribution over the 500 pages: a few popular pages get
  most of the visits, as on a real site. Requests send `Accept-Encoding: gzip`, like
  browsers do.
- **nginx** (1.31, [config](nginx.conf)) is set up the way you would tune it for this
  job: `proxy_cache` on tmpfs (RAM), `proxy_cache_lock`, `proxy_cache_background_update`,
  `proxy_cache_use_stale updating error timeout http_5xx`, keep-alive to the origin,
  the same 10 s page lifetime, gzip at level 1, 2 worker processes. Before the tests
  it is warmed with every page, as EdgeCache's sitemap warmer warms EdgeCache.
- **Hardware:** Ryzen 7 9800X3D. Origin, EdgeCache and nginx get 2 threads each; the
  load generator gets 8.

## Results (2026-12-03, reference run)

| Scenario | Direct to origin | Through EdgeCache | Difference |
|---|---|---|---|
| Pages, 10 concurrent: throughput | 243 req/s | 21,637 req/s | **89×** |
| Pages, 10 concurrent: median latency | 39.7 ms | 0.35 ms | **113× faster** |
| Pages, 200 concurrent: throughput | 334 req/s (origin maxed out) | 25,411 req/s | **76×** |
| Pages, 200 concurrent: median / p99 | 590 / 682 ms | 7.0 / 23.6 ms | **84× / 29× faster** |
| Bytes per page | 49.7 KB | 16.9 KB (gzip) | **−66% bandwidth** |
| Origin requests in 15 s at 200 concurrent | 5,310 (saturated) | 987 (refreshes only) | **−81% origin load** |
| Static files: throughput | 20,257 req/s | 24,188 req/s | +19% |
| Static files: bytes / origin requests | 141 KB / 304,371 | 88 KB / 205 | −37% bytes, origin almost idle |
| 1,000 visitors hit one uncached page at once | — | 1 origin request, 0 errors | request coalescing works |
| Cold cache (purged, no warm-up), 200 concurrent | — | 24,111 req/s, 99.7% hits in 15 s | fills itself in seconds |
| Origin down (503) for 25 s | 100% errors | **0 errors**, all served stale | site stays up |
| Origin load during that outage | — | 2,500 requests (1 check per page every 5 s) | doesn't hammer a sick origin |
| Cache-busting with random `utm_source` | — | still 100% hits | tracking params ignored |
| Cache-busting with random `?x=` | — | 335 req/s, every request a miss | **weakness**, see below |

## Compared with a tuned nginx `proxy_cache` (2026-12-07)

Two runs: nginx with gzip on (as most sites run it), and with gzip off to see where
the difference comes from. Raw numbers: [gzip on](results/results.md),
[gzip off](results/results-nginx-gzip-off.md).

| Scenario | EdgeCache | nginx, gzip on | nginx, gzip off |
|---|---|---|---|
| Pages, 10 concurrent: req/s, p50 / p99 | 28,164, 0.28 / 1.4 ms | 3,606, 1.7 / 33 ms | 16,225, 0.39 / 1.2 ms |
| Pages, 200 concurrent: req/s, p50 / p99 | 30,658, 5.9 / 19 ms | 4,171, 47 / 131 ms | 26,989, 7.0 / 11 ms |
| Bytes per page | 16.9 KB | 17.8 KB | 49.7 KB |
| Static files: req/s, p99 | 28,294, 10.6 ms | 4,804, 31 ms | 21,444, 6.5 ms |
| 1,000 at once on one uncached page: origin requests, p99 | 1, 113 ms | 1, 566 ms | 1, 606 ms |
| Origin down 25 s: errors, req/s | 0, 33,007 | 0, 1,955 | 0, 2,230 |
| Origin requests during that outage | 2,499 | 27,884 | 29,729 |
| Random `utm_source` on every request | all hits, 500 origin reqs | every request a miss | every request a miss |
| Random `?x=` on every request | every request a miss | every request a miss | every request a miss |

What it shows:

- **Most of the throughput gap is compression.** nginx gzips every response again,
  which on 2 threads caps it at about 4,000 pages/s. EdgeCache gzips once when it
  stores a page. With gzip off nginx is close (27,000 vs 30,600 pages/s at 200
  concurrent) and has a **better p99** (11 vs 19 ms), but sends 3× the bytes.
  Pre-compressing in nginx needs the origin to gzip and a cache key per encoding;
  EdgeCache does it by itself.
- **Both coalesce a stampede into one origin request**, but nginx's lock makes the
  waiters poll (`proxy_cache_lock` retries every 500 ms), so their p99 is ~0.6 s against
  EdgeCache's 0.1 s.
- **During an outage both keep the site up, but nginx keeps hitting the dead origin:**
  every request for an expired page starts another background update (about 1,100 a
  second here), and its throughput drops to about 2,000 req/s. EdgeCache backs off for
  5 s per page (100 a second) and keeps serving at full speed.
- **Tracking parameters:** EdgeCache drops `utm_*`, `fbclid` and others from the key;
  stock nginx caches each variant separately, so links shared on social media miss.
  Random other parameters (`?x=`) defeat both.
- In the gzip-off run, nginx returned errors in the two cache-busting tests that
  followed the outage test (5,448 and 3,196); they didn't appear in the gzip-on run, so
  read those two rows as noisy.

## What this shows

- **Dynamic pages are where it pays off: 76–89× more throughput and 30–110× lower
  latency.** The origin tops out at about 330 pages/s however many visitors come, and
  latency grows with the queue (590 ms median at 200 concurrent). Through EdgeCache the
  same box serves about 25,000 pages/s. Even its p99 (24 ms) beats the origin's best
  case (40 ms median at low load).
- **The origin gets quieter, not just faster for visitors.** With a 10 s TTL it renders
  about 65 pages/s to keep 500 pages fresh, instead of being pinned at 100%. A longer
  TTL (or purge-on-publish) cuts that further.
- **Static files gain less** (+19% throughput) because the test origin serves them from
  memory, which is already a cache. The gain there is 37% less bandwidth (gzip on CSS
  and JS) and an almost idle origin. Behind Cloudflare, static files are usually cached
  at the edge anyway.
- **Resilience:** an outage that would show visitors 1.9 million errors in 25 s showed
  them none.

## Bug found and fixed by this benchmark

The first run showed EdgeCache firing **237,950 requests at the dead origin in 25 s**:
each stale page served started a new background refresh that failed instantly. Now a
page whose fetch fails is left alone for 5 s and keeps being served from cache. A
regression test (`TestOutageDoesNotHammerOrigin`) checks that 400 visitors during an
outage cause exactly one origin request.

## Known weakness

Random query parameters that aren't on the ignore list (`/news/1?x=<random>`) make
every request a miss, so an attacker can still reach the origin at full cost. This is
the same as having no cache, but no better. Planned fixes (roadmap): limit cache misses
per client IP, and an option to drop query parameters a page doesn't use.

## Caveats

- The origin is simulated, so the speed-up depends on how slow the real origin is: the
  slower the site, the bigger the gain. The next step is the same suite against
  E-Arena's real app.
- All containers share one machine and talk over Docker's network, with no real
  internet latency. These numbers measure server capacity, not what a visitor on 4G
  feels.
- With CPU quotas (`cpus: 2`) instead of pinning, Docker's throttling adds about
  70 ms to EdgeCache's p99. That is why the compose file pins CPUs.
