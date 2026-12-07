# Behind a reverse proxy

Your proxy keeps doing HTTPS and certificates; it forwards to EdgeCache instead of to
your app, and EdgeCache forwards to the app.

```
visitor ─► proxy :443 (TLS) ─► EdgeCache :8080 ─► app
```

Two things to get right with every proxy:

1. **Trust the proxy:** `EC_TRUSTED_PROXIES` lists its IP or network (for example
   `127.0.0.1` when it runs on the host, or the Docker network's subnet). Only then
   does EdgeCache believe its `X-Forwarded-For` (visitor IP) and `X-Forwarded-Proto`
   (https).
2. **Send those headers and the original `Host`.** Caddy, Traefik and Nginx Proxy
   Manager do by default; nginx and Apache need the lines below.

## nginx

```nginx
map $http_upgrade $connection_upgrade {
    default upgrade;
    ''      close;
}

server {
    listen 443 ssl;
    http2 on;
    server_name example.com www.example.com;
    # ssl_certificate ...; ssl_certificate_key ...;

    client_max_body_size 64m;

    location / {
        proxy_pass http://127.0.0.1:8080;
        proxy_http_version 1.1;
        proxy_set_header Host              $host;
        proxy_set_header X-Forwarded-For   $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
        proxy_set_header Upgrade           $http_upgrade;
        proxy_set_header Connection        $connection_upgrade;
        proxy_read_timeout 300s;
    }
}
```

EdgeCache: `EC_TRUSTED_PROXIES=127.0.0.1` (nginx on the host, EdgeCache published on
`127.0.0.1:8080`).

## Caddy

```
example.com, www.example.com {
	reverse_proxy edgecache:8080
}
```

Caddy sets `X-Forwarded-For` and `X-Forwarded-Proto` and keeps `Host`. EdgeCache:
`EC_TRUSTED_PROXIES=<the Docker network's subnet>`.

## Traefik

Labels on the EdgeCache container:

```yaml
    labels:
      - traefik.enable=true
      - traefik.http.routers.site.rule=Host(`example.com`) || Host(`www.example.com`)
      - traefik.http.routers.site.entrypoints=websecure
      - traefik.http.routers.site.tls.certresolver=le
      - traefik.http.services.site.loadbalancer.server.port=8080
```

Traefik sends the forwarding headers by default. EdgeCache:
`EC_TRUSTED_PROXIES=<Traefik's network subnet>`.

## Nginx Proxy Manager

Edit the proxy host: **Forward Hostname** `edgecache`, **Forward Port** `8080`, scheme
`http`, and turn on **Websockets Support**. Put NPM and EdgeCache on the same Docker
network and set `EC_TRUSTED_PROXIES` to that network's subnet.

## Apache httpd

```apache
<VirtualHost *:443>
    ServerName example.com
    # SSLEngine on ...
    ProxyPreserveHost On
    RequestHeader set X-Forwarded-Proto "https"
    ProxyPass        / http://127.0.0.1:8080/
    ProxyPassReverse / http://127.0.0.1:8080/
</VirtualHost>
```

Needs `mod_proxy`, `mod_proxy_http` and `mod_headers`. Apache adds `X-Forwarded-For`
itself. EdgeCache: `EC_TRUSTED_PROXIES=127.0.0.1`.

## Cloudflare in front of the proxy too

`visitor ─► Cloudflare ─► proxy ─► EdgeCache`: EdgeCache sees the proxy as the peer, so
the visitor IP must come through `X-Forwarded-For`. Have the proxy restore the real IP
from `CF-Connecting-IP` first (nginx: `real_ip_header CF-Connecting-IP` with
`set_real_ip_from` for Cloudflare's ranges; Caddy: `trusted_proxies` with Cloudflare's
ranges), so the `X-Forwarded-For` it sends starts from the visitor.

## Find the Docker subnet

```sh
docker network inspect <network> --format '{{range .IPAM.Config}}{{.Subnet}}{{end}}'
```

Or fix it in the compose file, as the [WordPress guide](wordpress.md) does
(`ipam: config: [{subnet: 172.30.0.0/24}]`).
