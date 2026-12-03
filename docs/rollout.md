# Live rollout

How to put EdgeCache in front of a production site without risk. Each phase can be
undone in seconds, and you move on only when the checks for the current phase pass.

## Before you start

1. **Find out what your app lets you cache.** From your own machine:
   ```sh
   curl -s -o /dev/null -D - https://your-site/ | grep -iE 'cache-control|set-cookie|vary|content-security'
   ```
   - `Cache-Control: private` or `no-store`, or `Set-Cookie` on public pages: those pages
     will **not** be cached (by design). The gain is then the firewall, static files and
     protection, not page speed. See [Caching](caching.md#making-your-app-cacheable).
   - `Vary:` with anything other than `Accept-Encoding` (for example Next.js's `rsc`
     headers): also not cached. See [Next.js](nextjs.md).
   - A per-request `nonce-…` in `Content-Security-Policy`: that page must not be cached.
     Sharing a nonce defeats its purpose. Apps with nonce CSP normally also send `no-store`.
2. **List your session cookies** (log in, then look in the browser dev tools →
   Application → Cookies). Any name containing `sess`, `sid`, `auth`, `token`, `jwt`,
   `login` or `cart` is already treated as "logged in". Add anything else to
   `EC_SESSION_COOKIES` (the list replaces the defaults, so include them).
3. **List the paths that must never be cached:** admin, dashboard, API, login,
   checkout, live widgets. Check `/robots.txt` for hints. Set `EC_BYPASS_PATHS` (again,
   the list replaces the defaults).
4. **Check for embedded pages** (widgets, OBS or stream overlays, iframes on other
   sites). EdgeCache doesn't add `X-Frame-Options` unless you set `EC_FRAME_OPTIONS`.
   Leave it unset if anything is embedded.
5. **Have a way back:** know how to point the proxy, tunnel or DNS back at the app.

## Phase 0: pass-through and firewall in log mode (zero behaviour change)

```env
EC_CACHE=false            # nothing is cached; every request goes to the app
EC_FIREWALL_MODE=log      # nothing is blocked; would-be blocks are logged
```

Point traffic at EdgeCache. Visitors see exactly what they saw before.

**Checks (a few hours to a day):**
- The site works: log in, log out, forms, uploads, live features (WebSockets/streaming).
- The app logs show **real visitor IPs**, not EdgeCache's or Cloudflare's. If not, fix
  `EC_TRUSTED_PROXIES` / the Cloudflare setup ([Deployment](deployment.md)).
- Look at `docker logs edgecache | grep "would block"` and at `/stats` →
  `firewall.blocked`. Every line is a request that enforce mode would refuse. Look for
  real visitors among them:
  - `rate_limit` on real users: raise `EC_RATE_LIMIT_RPS` / `EC_RATE_LIMIT_BURST`.
    Pages that fire many API calls need more headroom. Many users behind one office or
    mobile-carrier IP do too.
  - `blocked_path` on a real path: remove it from `block_paths` (dotfile blocking spares `/.well-known/`).
  - `bad_host`: add the missing host name to `EC_ALLOWED_HOSTS`.
  - `method`: add the method to `allow_methods`.

**Undo:** point traffic back at the app.

## Phase 1: firewall on

```env
EC_FIREWALL_MODE=enforce
EC_CLOUDFLARE_ONLY=true   # if behind Cloudflare without a tunnel
```

**Checks:** no new errors from real visitors, and `/stats` → `firewall.blocked` grows
only with junk (scanners, `.env` probes, direct-IP hits).
**Undo:** `EC_FIREWALL_MODE=log`.

## Phase 2: cache on

```env
EC_CACHE=true
```

Start with the defaults (60 s page TTL, aggressive mode). Then:

- **Logged-in check:** log in in one browser, open the same pages in a private window.
  The private window must never show the logged-in user's name, cart or admin bar. Also
  check that logged-in responses say `X-Cache: BYPASS`.
- **Freshness check:** publish or edit something. It should show up within the TTL, or
  at once if you purge ([Admin API](admin-api.md)).
- **Watch:** `/stats` → `requests.hit_ratio`, `origin_errors`, and `/entries` for what
  is hot. If nothing gets cached, `/entries` stays empty and responses say
  `UNCACHEABLE`. Look at the app's headers again (step 1 above).

**Undo:** `EC_CACHE=false` (instant; RAM is simply not used).

## Phase 3: tune

- Purge on publish: have your CMS call `POST /purge` for the article, home, tag and
  category pages, and feeds. Then you can raise `EC_DEFAULT_TTL`.
- Add the sitemap(s) to `EC_SITEMAPS` if they're not at `/sitemap.xml`.
- Optional: `EC_YOUTUBE_FACADE=true` if pages embed YouTube players.
- Pin the image version you have tested.

## Emergency switches

| Problem | Do this |
|---|---|
| Wrong content shown, any caching doubt | `EC_CACHE=false`, then purge all |
| Real visitors blocked | `EC_FIREWALL_MODE=log` |
| EdgeCache itself misbehaves | Point the proxy, tunnel or DNS back at the app |
