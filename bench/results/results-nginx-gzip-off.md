# EdgeCache benchmark results (nginx with gzip off)

Docker on one host (Ryzen 7 9800X3D). Origin, EdgeCache and nginx pinned to 2 CPU threads each; load generator 8 threads. Simulated CMS origin: 500 articles of ~55 KB, 25 ms database wait + ~5 ms render CPU per page, 16 workers, sends Cache-Control: no-cache on pages (EdgeCache TTL 10 s); static files: 80 KB CSS, 250 KB JS, 120 KB images.

Run: 2026-12-07 12:46 UTC

| Scenario | Target | Conc. | Req/s | p50 ms | p90 ms | p99 ms | Errors | Avg bytes | Origin reqs | X-Cache |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| Pages (Zipf over 500) | direct | 10 | 253 | 38.40 | 52.01 | 62.24 | 0 | 49707 | 3804 |  |
| Pages (Zipf over 500) | edgecache | 10 | 28645 | 0.27 | 0.61 | 1.40 | 0 | 16941 | 1000 | HIT 424239, STALE 5447 |
| Pages (Zipf over 500) | nginx | 10 | 16225 | 0.39 | 0.83 | 1.21 | 0 | 49707 | 1398 | HIT 242270, STALE 1000, UPDATING 130 |
| Pages (Zipf over 500) | direct | 50 | 340 | 143.55 | 174.06 | 209.40 | 0 | 49707 | 5253 |  |
| Pages (Zipf over 500) | edgecache | 50 | 30062 | 1.40 | 3.29 | 5.56 | 0 | 16941 | 1159 | HIT 443483, STALE 7491 |
| Pages (Zipf over 500) | nginx | 50 | 24440 | 1.67 | 2.66 | 3.49 | 0 | 49707 | 1500 | HIT 364703, STALE 1000, UPDATING 955 |
| Pages (Zipf over 500) | direct | 200 | 348 | 572.27 | 617.03 | 665.57 | 0 | 49707 | 5443 |  |
| Pages (Zipf over 500) | edgecache | 200 | 32167 | 5.67 | 11.21 | 17.98 | 0 | 16941 | 1000 | HIT 475570, STALE 7114 |
| Pages (Zipf over 500) | nginx | 200 | 26989 | 7.04 | 9.25 | 11.31 | 0 | 49707 | 1375 | HIT 394900, STALE 1000, UPDATING 9144 |
| Static files | direct | 100 | 23628 | 3.66 | 8.62 | 12.78 | 0 | 141330 | 354654 |  |
| Static files | edgecache | 100 | 27832 | 3.12 | 7.20 | 10.84 | 0 | 88178 | 22 | HIT 417489, MISS 94 |
| Static files | nginx | 100 | 21444 | 4.57 | 5.54 | 6.49 | 0 | 141418 | 0 | HIT 321764 |
| Cold cache, first 15s | edgecache | 200 | 27690 | 6.08 | 12.22 | 19.52 | 0 | 16941 | 1401 | HIT 412687, MISS 1305, STALE 1539 |
| Thundering herd (1000 at once) | edgecache | 1000 | 10434 | 52.09 | 88.15 | 91.05 | 0 | 0 | 5 |  |
| Thundering herd (1000 at once) | nginx | 1000 | 1641 | 564.12 | 592.50 | 605.68 | 0 | 0 | 1 |  |
| Origin down (503) for 25s | direct | 50 | 85998 | 0.48 | 1.09 | 2.02 | 2150002 | 12 | 2150005 |  |
| Origin down (503) for 25s | edgecache | 50 | 32652 | 1.30 | 3.02 | 4.78 | 0 | 16941 | 2500 | STALE 816345 |
| Origin down (503) for 25s | nginx | 50 | 2230 | 10.30 | 49.20 | 101.82 | 0 | 49707 | 29729 | STALE 32660, UPDATING 23309 |
| Bust with random utm_source | edgecache | 50 | 31441 | 1.32 | 3.14 | 5.52 | 0 | 16940 | 500 | HIT 180988, STALE 133459 |
| Bust with random utm_source | nginx | 50 | 539 | 92.77 | 101.97 | 106.33 | 5448 | 158 | 132 |  |
| Bust with random ?x= | edgecache | 50 | 328 | 149.75 | 175.27 | 196.14 | 0 | 16945 | 3593 | MISS 3325 |
| Bust with random ?x= | nginx | 50 | 453 | 106.83 | 155.53 | 207.59 | 3196 | 15288 | 1505 | MISS 1405 |
