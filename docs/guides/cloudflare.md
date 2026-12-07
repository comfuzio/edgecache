# Behind Cloudflare

Cloudflare handles HTTPS, DDoS and the CDN for static files; EdgeCache adds a RAM
cache for your HTML right next to the app, keeps the site up when the app fails, and
locks the origin so nobody can go around Cloudflare.

```
visitor ─► Cloudflare ─► EdgeCache :8080 ─► app
```

There are two ways to connect Cloudflare to EdgeCache. A tunnel is simpler and safer.

## Option A: Cloudflare Tunnel (recommended)

No open ports on your server, and the link from Cloudflare is encrypted.

```yaml
services:
  cloudflared:
    image: cloudflare/cloudflared:latest
    restart: unless-stopped
    command: tunnel --no-autoupdate run
    environment:
      TUNNEL_TOKEN: ${CF_TUNNEL_TOKEN}
    networks: [web]

  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.3
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    ports: ["127.0.0.1:9090:9090"]
    environment:
      EC_ORIGIN: http://app:3000
      EC_SITE_HOST: example.com
      EC_TRUSTED_PROXIES: 172.30.0.0/24    # believe cloudflared's X-Forwarded-For
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
    networks: [web]

networks:
  web:
    ipam:
      config: [{ subnet: 172.30.0.0/24 }]
```

In the Cloudflare dashboard (Zero Trust → Networks → Tunnels), create the tunnel, copy
its token into `.env`, and add a public hostname `example.com` with service
`http://edgecache:8080`.

Don't set `EC_CLOUDFLARE_ONLY` with a tunnel: connections come from the `cloudflared`
container, not from Cloudflare's IPs, and the tunnel already guarantees nobody else
can reach EdgeCache.

## Option B: DNS record to your server

Point the proxied (orange-cloud) DNS record at your server, publish EdgeCache on port
80, and lock it to Cloudflare:

```yaml
    ports: ["80:8080", "127.0.0.1:9090:9090"]
    environment:
      EC_CLOUDFLARE_ONLY: "true"
```

- With `EC_CLOUDFLARE_ONLY`, every connection that isn't from Cloudflare's published
  IP ranges gets `403`. The list is built in and refreshed daily.
- The visitor IP comes from `CF-Connecting-IP` and the scheme from `CF-Visitor`, both
  believed only from Cloudflare's ranges.
- **SSL mode:** EdgeCache speaks plain HTTP, so Cloudflare must reach it with
  "Flexible" SSL. That leaves the hop from Cloudflare to your server unencrypted. For
  "Full (strict)", put a TLS proxy with a Cloudflare Origin CA certificate in front of
  EdgeCache ([Reverse proxies](reverse-proxies.md)), or use Option A.

## Cloudflare settings that work well with EdgeCache

- **Caching:** leave Cloudflare's default (it caches static files, not HTML). EdgeCache
  caches the HTML. If you also add a Cloudflare "cache everything" rule, purge both
  after changes.
- **Always Use HTTPS:** on.
- **Rocket Loader, Email Obfuscation:** they change HTML on the way out; harmless for
  EdgeCache.
- **WAF and bot rules:** keep them. EdgeCache's firewall is a second layer close to the
  app, not a replacement.

## Check it

```sh
curl -sI https://example.com/ | grep -iE 'cf-cache-status|x-cache'
```

`cf-cache-status: DYNAMIC` with `x-cache: HIT` means Cloudflare passed the page on and
EdgeCache served it from RAM.
