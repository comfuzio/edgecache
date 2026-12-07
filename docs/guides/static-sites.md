# Static sites

Hugo, Jekyll, Eleventy, Astro, Gatsby, a React/Vue/Svelte build, plain HTML. Every
page can be served from RAM, so the web server behind EdgeCache only works when a page
changes.

## Setup

Serve the built files with any small web server, and put EdgeCache in front:

```yaml
services:
  site:
    image: nginx:alpine
    volumes: ["./public:/usr/share/nginx/html:ro"]

  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.4
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    ports: ["8080:8080", "127.0.0.1:9090:9090"]
    environment:
      EC_ORIGIN: http://site
      EC_SITE_HOST: example.com
      EC_DEFAULT_TTL: 1h             # HTML: an hour, then refreshed in the background
      EC_MAX_MEMORY_MB: "256"
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
```

Put HTTPS in front with [Cloudflare](cloudflare.md) or a
[reverse proxy](reverse-proxies.md).

- **TTL:** with `aggressive` on (the default), HTML is kept for `EC_DEFAULT_TTL` even if
  the server says `no-cache`; css, js, images and fonts for 7 days. After the TTL,
  visitors still get the old copy instantly while a fresh one is fetched
  (`stale_while_revalidate`, 1 h).
- **Warming:** the generator's `sitemap.xml` is crawled on start and every 30 minutes,
  so every page is in RAM before anyone asks. Set `EC_SITEMAPS` if yours lives
  elsewhere.
- **Memory:** a few thousand pages fit in the default 512 MB. Count roughly
  page size × 1.3 per page (a plain and a gzip copy).

## Purge on deploy

Add a step to your deploy, after the new files are in place:

```sh
curl -fsS -X POST http://127.0.0.1:9090/purge \
  -H "Authorization: Bearer $EC_ADMIN_TOKEN" -d '{"all":true}'
curl -fsS -X POST http://127.0.0.1:9090/warm -H "Authorization: Bearer $EC_ADMIN_TOKEN"
```

If file names carry a content hash (`app.3f9a1c.js`, the default for most bundlers),
only HTML changes between deploys, and you can purge just the pages instead of
everything.

## Single-page apps

For an SPA that answers every path with `index.html`, the HTML is cached per path, which
is fine. Make sure API calls go to another host or to a path in `EC_BYPASS_PATHS`
(`/api/` is there by default), and that they send `private` or `no-store` if they
depend on the user.
