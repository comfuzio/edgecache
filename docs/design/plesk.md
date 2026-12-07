# Design: multi-site mode for Plesk hosting servers

Status: Phase 1 implemented in 0.3.0, the rest is planned.

Goal: one EdgeCache in front of a Plesk server that hosts many customer
sites, safe for sites we do not control, with each customer's site isolated
from the others.

## Where EdgeCache sits

```
visitor ─▶ Plesk nginx (:80/:443, TLS, Let's Encrypt) ─▶ EdgeCache (127.0.0.1) ─▶ Apache (:7080)
```

- Plesk's nginx keeps TLS and certificates. EdgeCache listens on 127.0.0.1
  only.
- A custom Plesk nginx template points each opted-in domain's `proxy_pass` at
  EdgeCache instead of Apache. Custom templates survive Plesk regenerating
  its configs; reverting the template and running `plesk repair web` undoes
  it.
- Domains running nginx only (no Apache) are left alone for now; Plesk's own
  nginx cache covers them.
- Domains can be bound to different IPs in Plesk, so each site can have its
  own `origin` (`http://<domain IP>:7080`).

## Phase 0: spike on a test Plesk VM (needs a VM)

Prove on a real Plesk before production:

- the custom template approach and rollback;
- WordPress still sees HTTPS through EdgeCache (no redirect loops): HTTP to
  7080 with `X-Forwarded-Proto`, or HTTPS to 7081 with SNI set to the site's
  host;
- real visitor IPs in Apache logs, PHP and Fail2ban (nginx → EdgeCache →
  Apache, each trusting the previous hop);
- Let's Encrypt renewals (`/.well-known/acme-challenge/`);
- per-domain PHP settings still apply.

## Phase 1 (0.3.0): safe for many customers (done)

1. **A list of sites** (`sites` inline, or `sites_file` so a tool can write
   it): each site has a name, its host names (exact or `*.example.com`), an
   optional origin, an optional RAM budget, and `cache` / `firewall` blocks
   that override the server-wide settings field by field.
2. **Hosting defaults** whenever sites are configured: aggressive mode off
   (only pages the site marks cacheable are cached) and `cookie_policy:
   "any"`: any cookie except known analytics/consent cookies sends the
   request straight to the origin. This closes the gap where a login cookie
   with an unknown name (Joomla, custom PHP) would not be recognised.
3. **Unknown hosts** are passed through uncached with the server-wide
   firewall (`unknown_hosts: "pass"`), or refused with 421 (`"reject"`).
4. **RAM per site:** a site with `memory_mb` gets its own pool, so a busy site
   only ever evicts its own pages. Sites without one share the main pool.
5. **Firewall per site:** every site gets its own rules and its own rate
   limiter (limits count per site and IP). Cloudflare ranges are shared.
6. **Hot reload:** `SIGHUP` or `POST /reload` re-reads the config and sites
   file. Sites that keep their name and RAM budget keep their cached pages;
   removed hosts are purged.
7. **Stats per site** under `sites` in `/stats`.

## Phase 2: customers purge their own site

- Purge tokens per site (stored as SHA-256 hashes), limited to the site's
  hosts: one URL, a prefix, or the whole site.
- A small WordPress plugin: purge on post/page/comment/menu/theme changes,
  plus a "Clear cache" button in the admin bar. Installable through WordPress
  Toolkit.

## Phase 3: warm every site

- Find each site's sitemap: `Sitemap:` lines in robots.txt, `/sitemap.xml`,
  `/wp-sitemap.xml`.
- One server-wide warm-up budget plus a per-site rate; skip sites that are
  over their RAM budget or have warming off.

## Phase 4: Plesk integration

1. `ec-plesk-sync`: read the domain list (`plesk bin site --list`, domain IPs),
   write the sites file, reload EdgeCache.
2. Plesk event handlers run it when a domain is created, renamed or deleted.
3. Install script and `docs/plesk.md`: template, real IP, rollback,
   troubleshooting.
4. Later, only if this is offered to other Plesk admins: a Plesk extension
   (per-domain switch, purge button, stats).

## Phase 5: rollout on one real server

1. Install with the cache off and the firewall in log mode.
2. Turn the cache on for our own sites.
3. Opt customer sites in one at a time. Never everyone at once.
