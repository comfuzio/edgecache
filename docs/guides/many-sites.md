# Many sites on one server

One server, several sites (a blog, a shop, a client's site, an internal tool), each in
its own container. One EdgeCache serves all of them in
[multi-site mode](../multisite.md): every site gets its own cache rules, firewall, rate
limits and, if you want, its own slice of RAM.

```
                       ┌─► blog      (WordPress)
visitor ─► Caddy :443 ─► EdgeCache ─┼─► shop      (WooCommerce)
                       ├─► client    (static)
                       └─► tools     (internal app, firewall only)
```

## Compose

```yaml
services:
  caddy:
    image: caddy:2
    restart: unless-stopped
    ports: ["80:80", "443:443"]
    volumes: ["./Caddyfile:/etc/caddy/Caddyfile:ro", "caddy_data:/data"]
    networks: [web]

  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.3
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    mem_limit: 1536m
    ports: ["127.0.0.1:9090:9090"]
    volumes: ["./edgecache:/etc/edgecache:ro"]
    environment:
      EC_CONFIG: /etc/edgecache/config.json
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
    networks: [web]

  # blog, shop, client, tools: your app containers on the "web" network

networks:
  web:
    ipam:
      config: [{ subnet: 172.30.0.0/24 }]

volumes: { caddy_data: {} }
```

`Caddyfile`: every site goes to EdgeCache, which picks the site by host name.

```
blog.example.com, shop.example.com, www.client.example, tools.example.com {
	reverse_proxy edgecache:8080
}
```

`edgecache/config.json`: settings for every site.

```json
{
  "origin": "http://blog",
  "sites_file": "/etc/edgecache/sites.json",
  "unknown_hosts": "reject",
  "cache": { "max_memory_mb": 512 },
  "firewall": { "trusted_proxies": ["172.30.0.0/24"], "mode": "log" }
}
```

`edgecache/sites.json`: what's different per site.

```json
{
  "sites": [
    { "name": "blog", "hosts": ["blog.example.com"], "origin": "http://blog",
      "cache": { "session_cookies": ["wordpress_logged_in", "wp-postpass", "comment_author"] } },

    { "name": "shop", "hosts": ["shop.example.com"], "origin": "http://shop",
      "memory_mb": 256,
      "firewall": { "rate_limit_rps": 60, "rate_limit_burst": 300 } },

    { "name": "client", "hosts": ["www.client.example", "client.example"], "origin": "http://client",
      "cache": { "aggressive": true, "default_ttl": "1h" } },

    { "name": "tools", "hosts": ["tools.example.com"], "origin": "http://tools:3000",
      "cache": { "enabled": false },
      "firewall": { "allow": ["203.0.113.0/24"], "mode": "enforce" } }
  ]
}
```

What this does:

- **blog** uses the safe multi-site defaults (any cookie except analytics bypasses,
  pages cached only when WordPress allows it).
- **shop** has its own 256 MB, so a traffic spike on the blog can't push the shop's
  pages out, and a higher rate limit for product browsing.
- **client** is a static site: cached aggressively for an hour.
- **tools** isn't cached at all and only opens for the office network.
- **Any other host** pointed at the server gets `421` (`unknown_hosts: reject`).

## Add, change or remove a site

Edit `sites.json`, then reload. Cached pages of unchanged sites stay in RAM.

```sh
docker kill -s HUP edgecache
# or
curl -fsS -X POST http://127.0.0.1:9090/reload -H "Authorization: Bearer $EC_ADMIN_TOKEN"
```

A mistake in the file (a typo in a key, a host listed twice) is refused and the
running config stays; `/reload` returns the error.

## Watch each site

```sh
curl -s http://127.0.0.1:9090/stats -H "Authorization: Bearer $EC_ADMIN_TOKEN" | jq '.sites'
```

Per site: hits, misses, bypasses, firewall blocks, its RAM pool and the rules in
effect. Purge one site with a prefix:

```sh
curl -fsS -X POST http://127.0.0.1:9090/purge -H "Authorization: Bearer $EC_ADMIN_TOKEN" \
  -d '{"prefix":"https://shop.example.com/"}'
```

## Memory

`cache.max_memory_mb` is the shared pool for sites without their own `memory_mb`.
Every own pool comes on top. Give the container about 1.5 × the total.
