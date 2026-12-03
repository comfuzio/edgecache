# Next.js

Next.js (App Router) sites need a specific note, because of how they mark their pages.

## What a typical App Router site sends

Checked on a live Next.js site behind Cloudflare (December 2026):

| Path | `Cache-Control` | `Vary` | EdgeCache today |
|---|---|---|---|
| Pages (`/`, `/…`) | `private, no-cache, no-store, max-age=0, must-revalidate` | `rsc, next-router-state-tree, next-router-prefetch, next-router-segment-prefetch, Accept-Encoding` | **Not cached** (`private`/`no-store`, and `Vary`) |
| `/_next/static/*` | `public, max-age=31536000, immutable` | `Accept-Encoding` | Cached for a year |
| `/favicon.ico` and other metadata routes | `public, max-age=14400` | `rsc, …` | Not cached (`Vary`) |
| `/_next/image` | depends on config | usually `Accept` | Not cached (`Vary`) |

Pages are `private, no-store` because the site uses a **per-request CSP nonce**
(`script-src 'nonce-…'`), which forces every page to be rendered for each request.
Caching such a page would hand the same nonce to everyone, which defeats the nonce.
EdgeCache refuses, as it should.

The `Vary: rsc, next-router-*` header matters too. For the same URL, Next.js returns
HTML to a normal page load and an RSC payload to client-side navigation (`RSC: 1`
header). A cache that ignored that `Vary` would serve RSC payloads to browsers expecting
HTML, and the reverse. EdgeCache doesn't store any response with such a `Vary`.

## What you get on such a site today

- **Firewall:** the Cloudflare-only lock (nobody reaches the app around Cloudflare),
  per-IP rate limits, scanner and dotfile blocking, verified client IPs for the app.
- **Static files** from RAM and gzipped. These are usually cached by Cloudflare anyway
  (`cf-cache-status: HIT`), so the extra gain is on Cloudflare misses and in a lower
  origin load.
- **No page speed-up**, until the app makes public pages cacheable (below).
- WebSockets, streaming responses and Server Actions (POST) pass through untouched.

## Making pages cacheable (app changes)

1. **Drop the nonce on public pages.** Use a hash-based CSP or `'strict-dynamic'` with
   hashes, or apply the nonce middleware only to routes that need it (dashboards,
   admin). Statically rendered or ISR pages can't carry nonces anyway.
2. **Render public pages statically or with ISR** (`export const revalidate = 60`).
   Next.js then sends `Cache-Control: s-maxage=60, stale-while-revalidate`.
3. **Keep personal pages dynamic and `private`** (dashboard, settings). EdgeCache will
   keep bypassing them.

Even then, EdgeCache 0.2 won't store these pages, because of their
`Vary: rsc, next-router-*`. **Vary-aware cache keys are the top roadmap item**: the
`RSC`, `Next-Router-State-Tree`, `Next-Router-Prefetch` and
`Next-Router-Segment-Prefetch` request headers will become part of the key, so HTML and
RSC payloads get separate entries.

## Suggested settings

```env
EC_BYPASS_PATHS=/admin,/dashboard,/api/,/overlay/,/login,/logout,/account
# EC_FRAME_OPTIONS stays unset: overlays and widgets may be embedded elsewhere.
# EC_SITEMAPS: only if the site has one; without it only "/" is warmed (and isn't cacheable).
EC_WARM=false            # nothing to warm until pages are cacheable
```

Start with the [rollout](rollout.md) phases. On a site like this, phases 0–1
(pass-through, then firewall) are where the value is today.
