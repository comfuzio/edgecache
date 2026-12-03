# EdgeCache benchmark results

Docker on one host (Ryzen 7 9800X3D). Origin and EdgeCache pinned to 2 CPU threads each; load generator 8 threads. Simulated CMS origin: 500 articles of ~55 KB, 25 ms database wait + ~5 ms render CPU per page, 16 workers, sends Cache-Control: no-cache on pages (EdgeCache TTL 10 s); static files: 80 KB CSS, 250 KB JS, 120 KB images.

Run: 2026-12-03 07:46 UTC

| Scenario | Target | Conc. | Req/s | p50 ms | p90 ms | p99 ms | Errors | Avg bytes | Origin reqs | X-Cache |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| Pages (Zipf over 500) | direct | 10 | 243 | 39.70 | 53.92 | 64.11 | 0 | 49707 | 3654 |  |
| Pages (Zipf over 500) | edgecache | 10 | 21637 | 0.35 | 0.83 | 1.98 | 0 | 16941 | 1000 | HIT 320853, STALE 3726 |
| Pages (Zipf over 500) | direct | 50 | 324 | 152.09 | 180.87 | 204.64 | 0 | 49707 | 5171 |  |
| Pages (Zipf over 500) | edgecache | 50 | 21226 | 1.88 | 4.76 | 9.28 | 0 | 16940 | 1141 | HIT 315578, STALE 2882 |
| Pages (Zipf over 500) | direct | 200 | 334 | 589.58 | 641.14 | 681.64 | 0 | 49707 | 5310 |  |
| Pages (Zipf over 500) | edgecache | 200 | 25411 | 7.00 | 14.57 | 23.62 | 0 | 16941 | 987 | HIT 376604, STALE 4737 |
| Static files | direct | 100 | 20257 | 4.15 | 10.10 | 16.91 | 0 | 141291 | 304371 |  |
| Static files | edgecache | 100 | 24188 | 3.54 | 8.36 | 12.98 | 0 | 88310 | 205 | HIT 362837, MISS 90 |
| Cold cache, first 15s | edgecache | 200 | 24111 | 6.97 | 14.24 | 22.27 | 0 | 16941 | 1000 | HIT 359030, MISS 1252, STALE 1549 |
| Thundering herd (1000 at once) | edgecache | 1000 | 3386 | 62.59 | 104.95 | 110.09 | 0 | 0 | 1 |  |
| Origin down (503) for 25s | direct | 50 | 76938 | 0.54 | 1.23 | 2.34 | 1923524 | 12 | 1923526 |  |
| Origin down (503) for 25s | edgecache | 50 | 27633 | 1.52 | 3.60 | 5.81 | 0 | 16941 | 2500 | STALE 690891 |
| Bust with random utm_source | edgecache | 50 | 27504 | 1.50 | 3.59 | 6.62 | 0 | 16941 | 500 | HIT 271100, STALE 4005 |
| Bust with random ?x= | edgecache | 50 | 335 | 146.09 | 175.23 | 201.25 | 0 | 16935 | 3514 | MISS 3410 |
