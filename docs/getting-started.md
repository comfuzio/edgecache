# Getting started

This runs EdgeCache on your machine in front of a small test site, so you can see
what it does before you put it near a real one.

## 1. Run a test site and EdgeCache

```sh
docker network create ec-demo
docker run -d --rm --name demo-app --network ec-demo nginx:alpine
docker run -d --rm --name edgecache --network ec-demo -p 8080:8080 -p 127.0.0.1:9090:9090 \
  -e EC_ORIGIN=http://demo-app:80 \
  -e EC_SITE_HOST=localhost \
  -e EC_SITE_SCHEME=http \
  -e EC_ADMIN_TOKEN=demo-token \
  hub.virtualmachine.gr/edgecache:latest
```

`EC_SITE_SCHEME=http` is needed here only because the demo has no HTTPS in front of it
(see [Deployment](deployment.md#the-scheme-and-the-cache-key)).

## 2. Watch the cache work

```sh
curl -s -o /dev/null -D - http://localhost:8080/ | grep -iE 'x-cache|age'
# X-Cache: HIT    (the warm-up already fetched "/"; after 60 s you may see STALE, also served from RAM)
curl -s -o /dev/null -D - "http://localhost:8080/?utm_source=test" | grep -i x-cache
# X-Cache: HIT    (tracking parameters don't create new copies)
curl -s -o /dev/null -D - -H 'Cookie: session=abc' http://localhost:8080/ | grep -i x-cache
# X-Cache: BYPASS (a session cookie means "logged in": straight to the app)
curl -s -o /dev/null -w '%{http_code}\n' http://localhost:8080/.env
# 404             (the firewall blocks dotfiles)
```

## 3. Look inside

```sh
curl -s -H 'Authorization: Bearer demo-token' localhost:9090/stats
curl -s -H 'Authorization: Bearer demo-token' 'localhost:9090/entries?limit=5'
curl -s -H 'Authorization: Bearer demo-token' -X POST localhost:9090/purge -d '{"all":true}'
```

## 4. Clean up

```sh
docker stop edgecache demo-app && docker network rm ec-demo
```

## What the `X-Cache` header means

| Value | Meaning |
|---|---|
| `HIT` | Served from RAM, fresh. |
| `STALE` | Served from RAM after its TTL; a fresh copy is being fetched in the background. Visitors don't wait. |
| `MISS` | Not in RAM: fetched from the app, stored, served. |
| `STALE-ERROR` | The app failed (error or 5xx), so the last good copy was served instead. |
| `BYPASS` | Sent straight to the app and never cached: a logged-in visitor, a POST, an `/api/` path, a WebSocket, the cache switched off, … |
| `UNCACHEABLE` | Fetched from the app, but the app said not to share it (`Set-Cookie`, `private`, `no-store`, `Vary`). |

Next: [Deployment](deployment.md), then [Live rollout](rollout.md) for a production site.
