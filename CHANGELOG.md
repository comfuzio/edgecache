# Changelog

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
