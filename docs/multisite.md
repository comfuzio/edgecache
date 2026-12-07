# Multi-site mode (hosting servers)

One EdgeCache can sit in front of many websites, for example every domain on a Plesk
or cPanel server. Each site gets its own cache rules, firewall, rate limits, counters
and, if you want, its own RAM budget. Settings are safe by default for sites you don't
control.

Status: new in 0.3.0. The plan for full Plesk integration (sync tool, per-site purge
tokens, WordPress plugin) is in [design/plesk.md](design/plesk.md).

## Turning it on

List the sites in the main config (`sites`), in a separate file (`sites_file`,
`EC_SITES_FILE`), or both. As soon as either is set, EdgeCache runs in multi-site
mode.

```json
{
  "origin": "http://10.0.0.1:7080",
  "admin_token": "…",
  "sites_file": "/etc/edgecache/sites.json",
  "firewall": { "mode": "log", "trusted_proxies": ["127.0.0.1"] }
}
```

`/etc/edgecache/sites.json`:

```json
{
  "sites": [
    { "name": "example", "hosts": ["example.com", "www.example.com"] },
    { "name": "shop", "hosts": ["shop.example.org", "*.shop.example.org"],
      "origin": "http://10.0.0.2:7080", "memory_mb": 128,
      "cache": { "default_ttl": "5m" },
      "firewall": { "cloudflare_only": true, "rate_limit_rps": 60 } },
    { "name": "news", "hosts": ["news.example.net"],
      "cache": { "aggressive": true, "bypass_paths": ["/wp-admin", "/wp-login.php", "/members"] } }
  ]
}
```

## Site settings

| Key | Default | Description |
|---|---|---|
| `name` | first host | Unique. Used in `/stats` and to keep a site's RAM across reloads. |
| `hosts` | *(required)* | Exact host names, or `*.example.com` for every subdomain (not `example.com` itself). A host may belong to one site only. |
| `origin` | the main `origin` | Where this site's app runs, e.g. the IP the domain is bound to: `http://10.0.0.2:7080`. |
| `memory_mb` | `0` | `0` = the shared pool (`cache.max_memory_mb`). `8` or more = a pool of its own, so a busy site only ever evicts its own pages. Responses over a quarter of it are streamed, not cached. |
| `cache` | server-wide `cache` | Any [cache setting](configuration.md#cache-cache), only those that differ. |
| `firewall` | server-wide `firewall` | Any [firewall setting](configuration.md#firewall-firewall), only those that differ. |

Overrides work key by key: `{"aggressive": true}` changes only that and keeps the rest.
**A list replaces the server-wide list**, it doesn't add to it, so a site's
`bypass_paths` must repeat the defaults it still wants.

Unknown keys are an error (`"agressive"` is refused), so a typo can't silently fall
back to the defaults.

## Safer defaults

In multi-site mode these server-wide defaults change, unless your config sets them
explicitly:

| Setting | Single site | Multi-site | Why |
|---|---|---|---|
| `cache.aggressive` | `true` | `false` | Only pages the site marks cacheable (`Cache-Control: max-age`/`s-maxage`, or no header) are cached. A site that says `no-cache` means it. |
| `cache.cookie_policy` | `session` | `any` | A request with **any** cookie goes to the origin, except analytics and consent cookies (`allow_cookies`). Login cookies with names nobody can list (Joomla uses a random hash) are caught. |
| `warm.enabled` | `true` | `false` | Sitemap warming is single-site for now; refresh-ahead still works for every site. |

`session_cookies` still apply with `cookie_policy: any`: a cookie like `_ga_session`
bypasses even though it starts with `_ga`.

The server-wide `cache.enabled: false` (`EC_CACHE=false`) is a kill switch for every
site: a site can't turn caching back on.

## Hosts no site lists

`unknown_hosts` (`EC_UNKNOWN_HOSTS`):

- `pass` (default): sent to the main `origin`, never cached, behind the server-wide
  firewall. Shows in `/stats` as the site `_unknown`.
- `reject`: answered with `421 Misdirected Request` and counted as `unknown_host`.

`allowed_hosts` is ignored in multi-site mode: the sites' `hosts` and `unknown_hosts`
replace it.

## Firewall per site

Every site gets its own firewall built from the server-wide settings plus its
overrides. Rate limits count **per site and per client IP**: a visitor who is limited
on one site isn't limited on another. Cloudflare's IP list is shared and refreshed
once a day for everyone. `trusted_proxies` normally belongs in the server-wide block,
because it describes how traffic reaches EdgeCache.

## Reloading without a restart

`kill -HUP <pid>` (`docker kill -s HUP edgecache`) or `POST /reload` on the admin API
re-reads the config and the sites file.

- Sites that keep their `name` and `memory_mb` keep their cached pages and counters.
- Hosts that left a site (or moved to another) are purged.
- New rules apply to new requests at once. Pages already cached keep the TTL they were
  stored with; purge a site after tightening its rules.
- A bad file is refused and the running config is kept. The error is logged and
  returned by `/reload`.
- Listen addresses, the admin token, external images, warming and the server-wide
  firewall's own settings (used for unknown hosts) need a restart. Switching between
  single-site and multi-site mode needs a restart too.

## What to check in `/stats`

`sites` lists every site with its hosts, pool, request counters, firewall counters and
the main rules in effect:

```json
"sites": {
  "shop": {
    "hosts": ["shop.example.org", "*.shop.example.org"],
    "pool": "own (128 MB)",
    "cache": { "entries": 812, "used_bytes": 40211233, "max_bytes": 134217728, "evictions": 0 },
    "caching": true,
    "requests": { "hit": 51230, "miss": 802, "bypass": 9120, "hit_ratio": 0.98, "…": 0 },
    "firewall": { "mode": "enforce", "passed": 61152, "blocked": { "rate_limit": 3 } },
    "rules": { "aggressive": false, "cookie_policy": "any", "default_ttl": "5m0s",
               "firewall_mode": "enforce", "origin": "http://10.0.0.2:7080" }
  }
}
```

A site with a high `bypass` count is probably setting a cookie on every visitor (a
plugin, a consent tool): add that cookie to its `allow_cookies` only if it never
changes the page.

## Not in this version

- Purge tokens per site (today only the admin token can purge).
- Sitemap warming for every site.
- HTTPS on EdgeCache itself: run it behind something that terminates TLS (the hosting
  panel's nginx, Cloudflare).
- Plesk sync and templates.

See [design/plesk.md](design/plesk.md).
