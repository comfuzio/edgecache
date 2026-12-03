# Deployment

EdgeCache is one container that listens for HTTP on `:8080` and forwards to your app
(the *origin*). TLS is handled in front of it, by Cloudflare or your reverse proxy.
The admin API listens on `:9090`; never expose it publicly.

## Pick a topology

### A. Behind Cloudflare (recommended)

```
visitor ─► Cloudflare ─► EdgeCache :8080 ─► app
```

- Point the Cloudflare DNS record (or tunnel) at EdgeCache instead of the app.
- Set `EC_CLOUDFLARE_ONLY=true` once it works: anything that doesn't come from
  Cloudflare's IP ranges is refused, so nobody can bypass Cloudflare by hitting your
  server's IP. The ranges are built in and refreshed daily from cloudflare.com.
- The real visitor IP comes from `CF-Connecting-IP`, and the scheme from `CF-Visitor`.
  Both are trusted only when the connection really comes from Cloudflare.
- With a **Cloudflare Tunnel** (`cloudflared`), connections reach EdgeCache from the
  `cloudflared` container, not from Cloudflare's IPs. Don't use `EC_CLOUDFLARE_ONLY`
  there: the tunnel already guarantees that. Add the tunnel container's network to
  `EC_TRUSTED_PROXIES` instead, so the visitor IP is read from `X-Forwarded-For`.
  (`CF-Connecting-IP` is trusted only from Cloudflare's own IP ranges.)

### B. Behind nginx / Nginx Proxy Manager / Traefik

```
visitor ─► nginx (TLS) ─► EdgeCache :8080 ─► app
```

- Point the proxy's upstream at `edgecache:8080` instead of the app.
- Set `EC_TRUSTED_PROXIES` to the proxy's address or Docker network (for example
  `172.16.0.0/12`), so EdgeCache believes its `X-Forwarded-For` and `X-Forwarded-Proto`.
  Make sure the proxy sends both headers.
- If Cloudflare is also in front of nginx, the visitor IP comes from nginx's
  `X-Forwarded-For`. In that case have nginx pass `CF-Connecting-IP` through as
  `X-Forwarded-For`, or restrict nginx itself to Cloudflare.

### C. Direct (plain HTTP)

Fine for internal sites and tests. Set `EC_SITE_SCHEME=http`.

## The scheme and the cache key

The cache key includes the scheme the visitor used (`https://example.com/page`). The
warmer fills keys for `EC_SITE_SCHEME` (default `https`). If EdgeCache can't tell that
visitors arrived over HTTPS (no Cloudflare, untrusted proxy, missing
`X-Forwarded-Proto`), visitors' keys start with `http://` and never match the warmed
ones. The symptom: `MISS` on pages the warmer just fetched. The fix: trust the proxy
(B), or set `EC_SITE_SCHEME=http` (C).

## Docker Compose

```yaml
services:
  edgecache:
    image: hub.virtualmachine.gr/edgecache:0.2.0   # pin a version in production
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 768m                  # EC_MAX_MEMORY_MB + ~50% for Go and connections
    ports:
      - "127.0.0.1:9090:9090"        # admin API, localhost only
    expose: ["8080"]                 # reached by your proxy / tunnel on the Docker network
    environment:
      EC_ORIGIN: http://app:3000
      EC_SITE_HOST: example.com
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
      EC_TRUSTED_PROXIES: 172.16.0.0/12
    healthcheck:
      test: ["NONE"]                 # distroless has no shell or curl; monitor :9090/healthz from outside
```

Keep secrets in an `.env` file next to the compose file, not in the YAML.

## Sizing

- **Memory:** `EC_MAX_MEMORY_MB` is the cache budget (default 512 MB). The container
  needs about 50% more for Go's runtime and connections. Pages are stored twice (plain
  and gzip) when compression helps. Rough guide: 10,000 pages of 50 KB need about 650 MB
  of budget.
- **CPU:** in the benchmark, 2 CPU threads served about 25,000 pages/s. One CPU is
  plenty for most sites.
- **Replicas:** each replica has its own RAM cache. Purges must be sent to each one.
  Set the same `EC_ASSETS_SECRET` on all replicas.

## Upgrading and rolling back

Images are tagged with versions (`0.2.0`) plus `latest`. Pin a version in production.
Restarting empties the RAM cache, and the warmer refills it from the sitemap within
seconds, so a restart costs a short burst of origin load, not downtime.

**Rollback:** run the previous tag. **Emergency:** set `EC_CACHE=false`, which makes it
a pure pass-through with the firewall still on, or point your proxy back at the app.
