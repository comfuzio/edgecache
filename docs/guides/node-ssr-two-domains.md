# Node SSR site on two domains (Astro, Next.js, Express)

One server-rendered app answers two domains, say `example.gr` in Greek and `example.eu`
in English. Visitors may log in (a session cookie), pick a language (a cookie), and get
live updates over Server-Sent Events. Uploads sit in a folder on disk. CrowdSec watches
the logs. This guide puts EdgeCache in front of all of it.

```
visitor ─► Cloudflare ─► your TLS proxy (nginx, NPM, Caddy) ─► EdgeCache :8080 ─► app :4321
                                                                  │
                                                                  ├─ /uploads/ from disk
                                                                  └─ CrowdSec LAPI + AppSec
```

## 1. Tell EdgeCache how long to keep pages

Let browsers always revalidate, and give the edge its own lifetime:

```ts
// Astro: in a page or middleware
Astro.response.headers.set("Cache-Control", "public, max-age=0, must-revalidate");
Astro.response.headers.set("X-Accel-Expires", "60"); // EdgeCache keeps it 60 s
```

`s-maxage=60` or `Surrogate-Control: max-age=60` work too. On pages that must never be
shared, send `Cache-Control: private` (or `X-Accel-Expires: 0`). Never send
`Set-Cookie` on public pages: a response with it is never cached.

## 2. The compose file

```yaml
services:
  app:
    image: your-app
    volumes: ["./uploads:/app/uploads"]

  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.4
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    ports: ["127.0.0.1:8080:8080", "127.0.0.1:9090:9090"]
    volumes:
      - ./uploads:/srv/uploads:ro
    environment:
      EC_ORIGIN: http://app:4321
      EC_SITE_HOST: example.gr
      EC_ALLOWED_HOSTS: example.gr,www.example.gr,example.eu,www.example.eu
      EC_TRUSTED_PROXIES: 172.16.0.0/12      # your TLS proxy's network
      EC_AGGRESSIVE: "false"                 # the app says how long; trust it
      # Logged-in visitors skip the cache; language picks the cached version.
      EC_SESSION_COOKIES: app_sid
      EC_VARY_COOKIES: lang
      # Warm both domains, each from its own /sitemap.xml.
      EC_WARM_HOSTS: example.gr,example.eu
      # Uploads straight from disk, cached by browsers for a year.
      EC_STATIC_DIRS: /uploads/=/srv/uploads
      # CrowdSec: bans from the Local API, payload checks from AppSec.
      EC_CROWDSEC_LAPI_URL: http://crowdsec:8080
      EC_CROWDSEC_API_KEY: ${CROWDSEC_BOUNCER_KEY}
      EC_CROWDSEC_APPSEC_URL: http://crowdsec:7422/
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
```

Notes:

- **Session cookie.** `EC_SESSION_COOKIES` replaces the default list; a cookie whose
  name *contains* `app_sid` bypasses the cache. Analytics and consent cookies don't.
- **Language cookie.** With `EC_VARY_COOKIES=lang`, `/news/1` is kept once per `lang`
  value (plus once for visitors without it), and the app is sent only `lang=…` when
  EdgeCache fetches a copy. The app may answer `Vary: Cookie`. If the language comes
  from the domain alone, leave `EC_VARY_COOKIES` unset: the host is already part of the
  cache key.
- **Uploads.** If file names change when a file changes (hashes, ids), keep the
  default `immutable`. Otherwise use the JSON form of `static_dirs` with
  `"immutable": false` and a shorter `max_age`.
- **CrowdSec.** Create the key with `cscli bouncers add edgecache`. Enable the AppSec
  component in CrowdSec (`appsec` acquisition on `0.0.0.0:7422`). If CrowdSec is down,
  EdgeCache keeps the last bans and lets requests through. To try it first, set
  `EC_FIREWALL_MODE=log`: blocks are logged and counted, not enforced.
- **Live updates.** Requests with `Accept: text/event-stream` are passed through and
  never buffered. Nothing to configure.
- **Old broken links** such as `/news/%E0%A4%A` get `404`, not `400`
  (`EC_BAD_URL_STATUS`).

## 3. Purge when an article is published

Use the client in the [admin API docs](../admin-api.md#from-a-node-app-astro-nextjs-express)
and purge every page the change shows on, on both domains:

```ts
await purge({
  urls: ["example.gr", "example.eu"].flatMap((h) => [
    `https://${h}/`,
    `https://${h}/news/${slug}`,
  ]),
});
```

Each URL's purge removes every language version of it.

## 4. Check it

```sh
curl -sI https://example.gr/ | grep -i x-cache        # MISS, then HIT
curl -sI -H 'Cookie: app_sid=x' https://example.gr/ | grep -i x-cache   # BYPASS
curl -sI https://example.gr/uploads/some.jpg | grep -i 'x-cache\|cache-control'  # LOCAL, immutable
curl -s -H "Authorization: Bearer $EC_ADMIN_TOKEN" localhost:9090/stats | jq '.crowdsec, .warm'
```

Then follow [Live rollout](../rollout.md).
