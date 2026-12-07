# Use-case guides

Each guide is a complete, copy-paste setup for one situation. Pick the row that looks
most like yours.

| You have… | You want… | Guide |
|---|---|---|
| A WordPress or WooCommerce site | Faster pages, lower server load, protection | [WordPress](wordpress.md) |
| Joomla, Drupal, Laravel, PrestaShop or custom PHP | The same, without knowing every cookie name | [PHP sites and other CMSs](php-cms.md) |
| A static site (Hugo, Jekyll, Astro, an SPA build) | Everything from RAM, purge on deploy | [Static sites](static-sites.md) |
| A Next.js app | What works today and what's coming | [Next.js](../nextjs.md) |
| A Node SSR app (Astro, Next.js, Express) on two domains, with logins, a language cookie, uploads and CrowdSec | Pages from RAM per domain and language, purge on publish | [Node SSR on two domains](node-ssr-two-domains.md) |
| An app, API or admin panel that must not be cached | Only the firewall: Cloudflare lock, IP allowlists, rate limits | [Firewall only](firewall-only.md) |
| Your site behind Cloudflare | The right Cloudflare settings and a locked origin | [Cloudflare](cloudflare.md) |
| nginx, Caddy, Traefik, Nginx Proxy Manager or Apache in front | The proxy config to put EdgeCache behind it | [Reverse proxies](reverse-proxies.md) |
| Several sites on one server (Docker) | One EdgeCache for all of them, isolated per site | [Many sites on one server](many-sites.md) |
| A Plesk hosting server | Caching for customer sites | [Plesk](plesk.md) (status and plan) |
| Kubernetes | A Deployment and a Service | [Kubernetes](kubernetes.md) |

New to EdgeCache? Run the five-minute [Getting started](../getting-started.md) first,
then follow [Live rollout](../rollout.md) when you put it in front of a real site.

## The three things every setup gets right

1. **Traffic goes through EdgeCache.** Visitors (or your TLS proxy, or Cloudflare)
   reach EdgeCache on port `8080`, and EdgeCache reaches your app at `EC_ORIGIN`.
   EdgeCache doesn't do HTTPS itself; something in front of it does.
2. **EdgeCache knows the real visitor IP and scheme.** Behind Cloudflare that's
   automatic. Behind your own proxy, list the proxy in `EC_TRUSTED_PROXIES` so its
   `X-Forwarded-For` and `X-Forwarded-Proto` are believed. Without this the firewall
   sees one IP for everyone, and warmed pages don't match visitors' pages (see
   [the scheme and the cache key](../deployment.md#the-scheme-and-the-cache-key)).
3. **The admin API stays private.** Port `9090` is for you and your CMS's purge hook,
   never for the internet. Set `EC_ADMIN_TOKEN` to a long random value.

## Image

```
ghcr.io/comfuzio/edgecache:0.4      # newest 0.4.x
ghcr.io/comfuzio/edgecache:0.4.0    # exact version
ghcr.io/comfuzio/edgecache:latest
```

`linux/amd64` and `linux/arm64`. Pin a version in production.

## License

Free for noncommercial use. A business running EdgeCache, even only in front of its
own website, needs a commercial license: see [License](../../README.md#license).
