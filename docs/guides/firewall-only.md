# Firewall only

For apps that must never be cached (dashboards, APIs, admin panels, media servers,
anything with per-user content), EdgeCache can run as a firewall alone. Nothing is
stored; every request goes to the app, after the firewall has checked it.

```yaml
  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.3
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    environment:
      EC_ORIGIN: http://app:3000
      EC_SITE_HOST: app.example.com
      EC_CACHE: "false"              # pass-through: no caching, no warming
      EC_ASSETS: "false"             # no external image proxy
      EC_FIREWALL_MODE: log          # start by logging only, then switch to enforce
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
```

Everything is passed through as it is: cookies, `Authorization`, uploads (up to
`max_body_mb`, 64 MB), WebSockets and long-lived connections.

## Rules you can use

| Need | Setting |
|---|---|
| Only Cloudflare may connect (nobody can bypass it via your IP) | `EC_CLOUDFLARE_ONLY=true` |
| Only the office and the VPN may open the admin panel | `EC_ALLOW=203.0.113.0/24,198.51.100.7` |
| Block a network | `EC_DENY=192.0.2.0/24` |
| Limit each client IP | `EC_RATE_LIMIT_RPS=30`, `EC_RATE_LIMIT_BURST=150` (IPv6 counted per /64) |
| Only accept your own host names | `EC_ALLOWED_HOSTS=app.example.com` (others get `421`) |
| Block scanners and secret files | on by default: dotfiles, `/wp-config.php`, `/vendor/phpunit/`, `sqlmap`, `nikto`… |

Rate limits count every request, including API calls and page assets. An app that
makes many calls per page view (dashboards, streaming) needs a higher limit, or `0` to
turn it off. Visitors behind one shared IP (offices, mobile networks) share one limit.

## Roll out safely

1. Start with `EC_FIREWALL_MODE=log`. Nothing is blocked; would-be blocks are logged
   (at most 20 lines a second) and counted in `/stats` → `firewall.blocked`.
2. After a few days of normal traffic, check the counters. Anything a real user would
   trigger means a rule to loosen.
3. Switch to `enforce`.

See [Firewall](../firewall.md) for every rule and how the client IP is worked out.

## Different rules for different hosts

One EdgeCache can protect several apps with different rules, for example a public
site and an admin panel only the office may reach. Use
[multi-site mode](../multisite.md) with `"cache": {"enabled": false}` and a `firewall`
block per site.
