# EdgeCache benchmark results

Docker on one host (Ryzen 7 9800X3D). Origin, EdgeCache and nginx pinned to 2 CPU threads each; load generator 8 threads. Simulated CMS origin: 500 articles of ~55 KB, 25 ms database wait + ~5 ms render CPU per page, 16 workers, sends Cache-Control: no-cache on pages (EdgeCache TTL 10 s); static files: 80 KB CSS, 250 KB JS, 120 KB images.

Run: 2026-12-07 12:40 UTC

| Scenario | Target | Conc. | Req/s | p50 ms | p90 ms | p99 ms | Errors | Avg bytes | Origin reqs | X-Cache |
|---|---|---:|---:|---:|---:|---:|---:|---:|---:|---|
| Pages (Zipf over 500) | direct | 10 | 258 | 37.08 | 49.11 | 58.61 | 0 | 49707 | 3871 |  |
| Pages (Zipf over 500) | edgecache | 10 | 28164 | 0.28 | 0.62 | 1.43 | 0 | 16940 | 1000 | HIT 417526, STALE 4964 |
| Pages (Zipf over 500) | nginx | 10 | 3606 | 1.71 | 3.62 | 33.38 | 0 | 17826 | 1357 | HIT 53111, STALE 972, UPDATING 76 |
| Pages (Zipf over 500) | direct | 50 | 338 | 144.54 | 177.25 | 205.74 | 0 | 49707 | 5227 |  |
| Pages (Zipf over 500) | edgecache | 50 | 29832 | 1.39 | 3.32 | 6.15 | 0 | 16940 | 1130 | HIT 440752, STALE 6769 |
| Pages (Zipf over 500) | nginx | 50 | 4104 | 11.52 | 12.88 | 52.35 | 0 | 17825 | 1485 | HIT 60177, STALE 985, UPDATING 450 |
| Pages (Zipf over 500) | direct | 200 | 348 | 570.41 | 620.33 | 659.09 | 0 | 49707 | 5397 |  |
| Pages (Zipf over 500) | edgecache | 200 | 30658 | 5.89 | 11.82 | 19.29 | 0 | 16941 | 1000 | HIT 453033, STALE 7162 |
| Pages (Zipf over 500) | nginx | 200 | 4171 | 47.05 | 51.39 | 130.50 | 0 | 17826 | 1416 | HIT 60651, STALE 985, UPDATING 1128 |
| Static files | direct | 100 | 24178 | 3.61 | 8.38 | 12.14 | 0 | 141305 | 362836 |  |
| Static files | edgecache | 100 | 28294 | 3.08 | 7.09 | 10.57 | 0 | 88185 | 22 | HIT 424386, MISS 118 |
| Static files | nginx | 100 | 4804 | 20.58 | 25.84 | 30.79 | 0 | 89609 | 0 | HIT 72167 |
| Cold cache, first 15s | edgecache | 200 | 28372 | 5.92 | 11.84 | 19.37 | 0 | 16941 | 1337 | HIT 422820, MISS 1340, STALE 1570 |
| Thundering herd (1000 at once) | edgecache | 1000 | 8546 | 80.29 | 106.33 | 113.14 | 0 | 0 | 1 |  |
| Thundering herd (1000 at once) | nginx | 1000 | 1751 | 144.04 | 545.13 | 566.09 | 0 | 0 | 1 |  |
| Origin down (503) for 25s | direct | 50 | 88008 | 0.47 | 1.06 | 1.95 | 2200212 | 12 | 2200215 |  |
| Origin down (503) for 25s | edgecache | 50 | 33007 | 1.29 | 2.99 | 4.66 | 0 | 16941 | 2499 | STALE 825225 |
| Origin down (503) for 25s | nginx | 50 | 1955 | 19.37 | 57.51 | 69.60 | 0 | 17826 | 27884 | STALE 26384, UPDATING 22568 |
| Bust with random utm_source | edgecache | 50 | 30058 | 1.38 | 3.29 | 5.78 | 0 | 16941 | 500 | HIT 158757, STALE 141856 |
| Bust with random utm_source | nginx | 50 | 351 | 138.86 | 166.90 | 197.70 | 0 | 17829 | 3579 | MISS 3553 |
| Bust with random ?x= | edgecache | 50 | 325 | 150.87 | 178.90 | 203.34 | 0 | 16935 | 3563 | MISS 3297 |
| Bust with random ?x= | nginx | 50 | 327 | 150.72 | 178.56 | 197.80 | 0 | 17826 | 3525 | MISS 3320 |
