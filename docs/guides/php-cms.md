# PHP sites and other CMSs

Joomla, Drupal, Laravel, PrestaShop, OpenCart, custom PHP. The setup is the same as for
[WordPress](wordpress.md) (a TLS proxy or Cloudflare in front, EdgeCache in the middle,
your app as the origin). What differs is how EdgeCache recognises logged-in visitors.

## The one setting that matters: `EC_COOKIE_POLICY=any`

By default EdgeCache bypasses the cache for cookies whose names contain `sess`, `sid`,
`auth`, `token`, `login`, `cart` and a few more. Some systems name their login cookie
with a random hash (Joomla does), and a logged-in page could then be cached and shown
to others.

`EC_COOKIE_POLICY=any` closes that: **any cookie** sends the request to your app,
except analytics and consent cookies (`_ga`, `_fbp`, Cookiebot/CookieYes/Complianz
consent and the like, see `allow_cookies` in [Configuration](../configuration.md)).
Use it whenever you're not sure.

```yaml
  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.4
    environment:
      EC_ORIGIN: http://app
      EC_SITE_HOST: example.com
      EC_COOKIE_POLICY: any
      EC_AGGRESSIVE: "false"        # respect the app's no-cache, see below
      EC_TRUSTED_PROXIES: 172.30.0.0/24
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
```

## `EC_AGGRESSIVE`: true or false?

- `true` (default): pages marked `no-cache` or `max-age=0` are cached anyway for
  `EC_DEFAULT_TTL`. Good for your own sites where you know `no-cache` is just a
  framework default.
- `false`: only pages that allow it are cached. Choose this when you don't know the
  app, or when it marks pages `no-cache` on purpose.

Either way, `private`, `no-store`, `Set-Cookie` and `Vary` (other than
`Accept-Encoding`) are always respected.

## Per system

| System | Admin / login paths | Notes |
|---|---|---|
| **Joomla** | `/administrator` (covered by the default `/admin`) | Session cookie names are random hashes: use `EC_COOKIE_POLICY=any`. |
| **Drupal** | `/user`, `/admin` | Session cookies start with `SESS`/`SSESS` (recognised). Drupal's own page cache sends `Cache-Control: max-age=…, public` for anonymous pages when "Browser and proxy cache maximum age" is set; set it. Add `EC_BYPASS_PATHS=/admin,/user,/node/add,/cart,/checkout`. |
| **Laravel** | your routes | Laravel starts a session for every visitor on `web` routes, so every page has `Set-Cookie` and isn't cached. Serve public pages from routes without the session middleware, or from a separate route group, to make them cacheable. |
| **PrestaShop** | `/admin…` (renamed folder), `/login`, `/cart`, `/order` | Uses a `PrestaShop-<hash>` cookie for every visitor: with `EC_COOKIE_POLICY=any` pages are only cached for visitors before that cookie is set. Gains are mostly static files and protection. |
| **OpenCart** | `/admin`, `index.php?route=account/…`, `…checkout/…` | `OCSESSID` is recognised. Query-string routes: purge with prefixes, and keep `EC_DEFAULT_TTL` short. |
| **Custom PHP** | yours | `session_start()` sends `Cache-Control: no-store` and `Set-Cookie`: those pages are never cached. Only start sessions on pages that need them. |

## Tell EdgeCache how long to keep pages

The cleanest way is from the app. Send, on public pages:

```php
header('Cache-Control: public, max-age=300');   // 5 minutes
```

EdgeCache uses `s-maxage` if present, otherwise `max-age`. Static files without a
header get `cache.static_ttl` (7 days). Purge after deploys and content changes:

```sh
curl -fsS -X POST http://127.0.0.1:9090/purge \
  -H "Authorization: Bearer $EC_ADMIN_TOKEN" -d '{"prefix":"https://example.com/"}'
```

## Check what's happening

```sh
curl -sI https://example.com/some-page | grep -iE 'x-cache|cache-control|set-cookie'
```

`X-Cache: BYPASS` with a cookie you didn't expect, or `UNCACHEABLE` with `Set-Cookie`,
tells you which change makes the page cacheable. More in [Caching](../caching.md).
