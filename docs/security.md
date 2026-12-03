# Security model

## What EdgeCache protects against

| Threat | Defence |
|---|---|
| Leaking a logged-in page to other visitors | Session-cookie, `Authorization`, path bypass; `Set-Cookie`/`private`/`no-store`/`Vary` never shared; cache fetches are anonymous (no cookies) |
| Cache poisoning via unkeyed headers (`X-Forwarded-Host`, …) | Only `Accept`, `Accept-Language` and `User-Agent` reach the app on cache fetches; forwarding headers are set by EdgeCache |
| Cache poisoning via fake `Host` headers | `allowed_hosts`; Host is part of the cache key |
| Spoofed client IPs | Forwarding headers believed only from Cloudflare IPs or `trusted_proxies`; visitor-supplied IP headers stripped before the app |
| Bypassing Cloudflare by hitting the server IP | `cloudflare_only` |
| Floods from one client | Per-IP token bucket (IPv6 per /64) |
| Reload / no-cache floods | Visitor `Cache-Control` ignored |
| Thundering herd on a missing page | Request coalescing |
| App outage | stale-if-error; 5 s per-page back-off so the app isn't flooded with retries |
| Scanners and secret-file probes | Dotfile, path and user-agent rules |
| Open proxy / SSRF via the image cache | HMAC-signed URLs, host allowlist, `https` only, post-DNS private-IP block, re-checked redirects |
| Script in proxied images | Image types only (no SVG by default), sandbox CSP, `nosniff` |
| Admin API abuse | Separate port, bound to localhost by default, bearer token with constant-time compare |
| Container escape impact | Distroless image (no shell), non-root, works with `read_only` and `cap_drop: ALL` |
| Slow-loris | Header timeout 10 s, body read timeout 5 min, 64 KB header limit, body size limit |

## What it doesn't do

- **Payload inspection (WAF).** SQL injection, XSS and the like are not looked at. Use
  Cloudflare's WAF or CrowdSec.
- **Volumetric DDoS.** A single container can't absorb a network flood. That's
  Cloudflare's job.
- **Cache-busting with unknown query parameters.** `?x=<random>` makes every request a
  miss, so an attacker reaches the app at full cost, which is no worse than having no
  cache. A per-IP miss limit is on the roadmap.
- **TLS.** Terminate it in front (Cloudflare or a proxy).
- **Bot management, challenges, CAPTCHAs.**

## Operator checklist

- Set `EC_ADMIN_TOKEN` and `EC_ASSETS_SECRET` (`openssl rand -hex 24`).
- Never publish port 9090 to the internet.
- Behind Cloudflare: `EC_CLOUDFLARE_ONLY=true`, and make sure the app itself is not
  reachable from outside (only EdgeCache can talk to it).
- Run with `read_only: true`, `cap_drop: [ALL]`, `no-new-privileges`.
- Pin an image version.
- List the app's session cookies in `EC_SESSION_COOKIES` if they don't match the
  defaults.

## Reporting

While the repository is private, report problems directly to the maintainer.
