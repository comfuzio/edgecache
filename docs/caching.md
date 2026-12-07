# Caching

## The request path

```
request ─► firewall ─► /_ec/* ─► external-image cache
                   ├─► bypass? ─► app (pass-through, streamed, never stored)
                   └─► RAM ── fresh ──► HIT
                          ├── expired, inside stale window ──► STALE (+ background refresh)
                          ├── app failed recently ──► STALE-ERROR
                          └── missing ──► one coalesced fetch ─► store if shareable ─► MISS
```

## What bypasses the cache (request side)

A request goes straight to the app, unchanged apart from verified forwarding headers,
when any of these is true:

- the method isn't GET or HEAD;
- it has an `Authorization` header, a `Range` header (video seeking, resumable
  downloads) or an `Upgrade` header (WebSockets);
- the path starts with one of `bypass_paths`;
- it carries a cookie whose name contains one of `session_cookies` (cookies in
  `vary_cookies` don't count: they pick a version of the page instead);
- it asks for `text/event-stream` (Server-Sent Events);
- the cache is switched off (`EC_CACHE=false`).

Visitor `Cache-Control` and `Pragma` headers are **ignored**. Otherwise anyone could
skip the cache, and load your app, just by pressing reload.

## What is never cached

The response is used for the visitor who asked but not shared (`X-Cache: UNCACHEABLE`)
when the app sends any of:

- `Set-Cookie`;
- `Cache-Control: private` or `no-store`;
- `Vary` on anything other than `Accept-Encoding` (and `Cookie`, when `vary_cookies`
  is set);
- `X-Accel-Expires: 0` or `Surrogate-Control: no-store`;
- a status other than 200, 203, 204, 300, 301, 308, 404 or 410.

These rules hold in every mode. They are what makes it safe to put EdgeCache in front of
a site you don't know well.

## How long things are kept

1. A lifetime meant only for shared caches, first one found: `Surrogate-Control:
   max-age=N`, `X-Accel-Expires: N` (seconds, or `@unix-time`, as in nginx), then
   `s-maxage` from `Cache-Control`. It wins over `max-age`, `no-cache` and
   `must-revalidate`, which are left for browsers.
2. Otherwise `max-age`. If the app says `no-cache` or `max-age=0`: in **aggressive**
   mode (default), use `default_ttl`; otherwise don't cache.
3. If the app says nothing: `static_ttl` for static files (by extension or content
   type), `default_ttl` for everything else.
4. 404 and 410 are kept at most `negative_ttl`.

So an app can send `Cache-Control: public, max-age=0, must-revalidate` with
`X-Accel-Expires: 60`: browsers always revalidate, EdgeCache keeps the page 60 s.
`X-Accel-Expires`, `Surrogate-Control` and the other `X-Accel-*` headers are removed
before responses reach visitors.

After expiry, the copy is served as `STALE` for `stale_while_revalidate` while one
background request refreshes it. If the app fails, the last good copy is served as
`STALE-ERROR` for `stale_if_error`. **A page whose fetch failed is not retried for
5 seconds**, so a struggling app isn't flooded with retries.

## Cache keys

`scheme://host/path?sorted-query`. Tracking parameters (`ignore_query_params`) are
removed, and the rest are sorted, so `?b=2&a=1&utm_source=x` and `?a=1&b=2` share one
entry. The host is part of the key, so two domains served by one app keep separate
copies. Cookies aren't part of the key, except those in `vary_cookies`: with
`vary_cookies: ["lang"]` a visitor with `lang=en` gets `scheme://host/path#lang=en`.
Requests that carry session cookies bypass the cache instead.

## How pages are fetched for the cache

The app sees an **anonymous visitor**. No cookies are sent (apart from the
`vary_cookies` of that version), only `Accept`,
`Accept-Language` and `User-Agent` are forwarded, and EdgeCache sets
`X-Forwarded-For`, `-Proto`, `-Host`, `X-Real-IP` and `X-EdgeCache: fetch` itself. So
no visitor can make the cached copy depend on a header they control (cache poisoning),
and no personal content can end up shared.

## Compression and validators

Compressible responses (text, JSON, JS, CSS, SVG, XML, fonts) are gzipped once when
stored and served compressed to clients that accept gzip. Cached responses get a weak
`ETag`, and `If-None-Match` is answered with `304`.

## Warming and refresh-ahead

- On start and every `warm.interval`, the warmer reads the sitemaps and fetches every
  listed page (home page first) into RAM.
- Every 10 s, pages that were **read** since they were stored and are in the last
  quarter of their TTL are re-fetched. Popular pages never expire in front of a
  visitor. Pages nobody reads drop out of this on their own.

## Coalescing

If many visitors ask for the same missing page at once, one request goes to the app and
all of them get its answer (1,000 visitors → 1 app render in the benchmark). Answers
that aren't shareable go only to the visitor whose request fetched them; the others go
to the app themselves.

## Purging

See [Admin API](admin-api.md). On a publish, purge the article URL, then the pages that
list it (home, category, tag, feeds), or `{"prefix": "https://example.com/news/"}`.
Purging affects only the replica you call.

## Large files

Responses bigger than `max_object_mb` are streamed straight through and never stored.
Range requests always bypass, so video seeking works.

## Making your app cacheable

To get page speed-ups, public pages must be shareable:

- send `Cache-Control: public, s-maxage=60` (or nothing, in aggressive mode) on public
  pages, and keep `private`/`no-store` for personal ones;
- don't send `Set-Cookie` to anonymous visitors on public pages (CSRF tokens, "first
  visit" cookies, A/B cookies). Set them only on the pages that need them, or from
  JavaScript;
- don't put per-request values in public HTML (CSP nonces, CSRF tokens, "server time").
  Use hash-based CSP or load such values with a small API call;
- use one canonical host (redirect `www.` or the bare domain) so pages aren't stored twice.

For Next.js, see [Next.js](nextjs.md).
