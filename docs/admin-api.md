# Admin API

The admin API listens on `admin_listen` (`:9090` in the image). Publish it only on
localhost (`127.0.0.1:9090:9090`) or a private network.

Every endpoint except `/healthz` needs `Authorization: Bearer <EC_ADMIN_TOKEN>`. The
token is compared in constant time. Wrong or missing token: `401`.

## `GET /healthz`

`200 ok`. No token needed. Use it for uptime checks.

## `GET /stats`

```json
{
  "uptime": "3h12m4s",
  "cache":    { "entries": 1834, "used_bytes": 96231122, "max_bytes": 536870912, "evictions": 0 },
  "requests": { "hit": 912003, "stale": 4211, "miss": 2210, "hit_ratio": 0.9976,
                "stale_on_error": 0, "bypass": 48211, "uncacheable": 113,
                "origin_errors": 2, "background_refreshes": 18003 },
  "firewall": { "mode": "enforce", "passed": 966540, "cloudflare_ranges": 22,
                "blocked": { "blocked_path": 412, "rate_limit": 37, "bad_bot": 9 } },
  "assets":   { "hits": 5120, "misses": 61, "rejected": 0, "errors": 1 },
  "warm":     { "started": "…", "duration": "4.1s", "urls": 501, "warmed": 501, "errors": 0 }
}
```

In [multi-site mode](multisite.md#what-to-check-in-stats), `cache`, `requests` and
`firewall` are totals over every site, and `sites` breaks them down per site.
`requests.unknown_host` counts requests refused with `unknown_hosts: reject`.

`hit_ratio` = (hit + stale) / (hit + stale + miss). Bypassed and uncacheable requests
aren't part of it, so also compare `bypass` with the total to see how much traffic the
cache can't help with.

## `GET /entries?limit=50`

The hottest entries (most hits since stored), up to 1,000:

```json
[{ "key": "https://example.com/", "status": 200, "hits": 18233, "bytes": 61234, "age": "41s", "fresh_for": "19s" }]
```

## `POST /purge`

Body: one of

```json
{ "url": "https://example.com/news/42" }
{ "prefix": "https://example.com/news/" }
{ "all": true }
{ "urls": ["https://example.gr/news/42", "https://example.eu/news/42"],
  "prefixes": ["https://example.gr/tag/esports/"] }
```

Answer: `{"purged": 3}`. `url` purges the `https` and `http` versions, normalized the
same way as cache keys (tracking parameters dropped, query sorted). `prefix` is matched
against raw keys (`scheme://host/path`). `urls` and `prefixes` purge several in one
call; the answer is the total. A URL's purge also removes every `vary_cookies` version
of it.

Example: purge from a CMS hook after publishing.

```sh
curl -fsS -X POST http://edgecache:9090/purge \
  -H "Authorization: Bearer $EC_ADMIN_TOKEN" \
  -d '{"url":"https://example.com/news/42"}'
```

### From a Node app (Astro, Next.js, Express)

Call it after saving, for every page the change shows on. Keep it best-effort: a failed
purge should not fail the publish, the page expires on its own anyway.

```ts
// purge.ts
const EC_ADMIN = process.env.EC_ADMIN_URL ?? "http://edgecache:9090";
const EC_TOKEN = process.env.EC_ADMIN_TOKEN ?? "";

export async function purge(opts: { urls?: string[]; prefixes?: string[] }) {
  if (!EC_TOKEN) return;
  try {
    const res = await fetch(`${EC_ADMIN}/purge`, {
      method: "POST",
      headers: { Authorization: `Bearer ${EC_TOKEN}`, "Content-Type": "application/json" },
      body: JSON.stringify(opts),
      signal: AbortSignal.timeout(3000),
    });
    if (!res.ok) console.warn("edgecache purge:", res.status, await res.text());
  } catch (err) {
    console.warn("edgecache purge failed:", err);
  }
}

// After an article is published or edited, on both domains:
await purge({
  urls: ["example.gr", "example.eu"].flatMap((h) => [
    `https://${h}/`,
    `https://${h}/news/${slug}`,
  ]),
  prefixes: ["https://example.gr/news?", "https://example.eu/news?"], // paginated lists
});
```

## `POST /warm`

Starts a sitemap crawl in the background. Answer: `202`. If one is already running,
the request does nothing. Results show in `/stats` → `warm`.

## `POST /reload`

Re-reads the config file and the sites file and swaps in the new sites and rules,
keeping cached pages (same as `SIGHUP`). Answer: `{"status": "reloaded"}`, or `400`
with `{"error": "…"}` if the new config is invalid, in which case nothing changes. See
[what a reload applies](multisite.md#reloading-without-a-restart).

In multi-site mode, `purge` with `all` or `prefix` covers every site's pool, and `url`
finds the pool of that URL's site.
