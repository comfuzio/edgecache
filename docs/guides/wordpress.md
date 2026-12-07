# WordPress and WooCommerce

What you get: anonymous visitors are served from RAM, logged-in users, carts and
checkout always reach WordPress, the site stays up during short outages, and scanners
are blocked before PHP runs.

EdgeCache's defaults already know WordPress: logged-in, password-post, commenter and
WooCommerce cookies bypass the cache, and `/wp-admin`, `/wp-login.php`, `/cart`,
`/checkout` and `/my-account` are never cached. `/xmlrpc.php` and `/wp-config.php`
are blocked.

## 1. Docker Compose with HTTPS (Caddy)

Caddy gets the TLS certificate; EdgeCache sits between Caddy and WordPress.

```
visitor ─► Caddy :443 (TLS) ─► EdgeCache :8080 ─► WordPress :80 ─► MariaDB
```

`docker-compose.yml`:

```yaml
services:
  caddy:
    image: caddy:2
    restart: unless-stopped
    ports: ["80:80", "443:443"]
    volumes:
      - ./Caddyfile:/etc/caddy/Caddyfile:ro
      - caddy_data:/data
    networks: [web]

  edgecache:
    image: ghcr.io/comfuzio/edgecache:0.4
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    mem_limit: 768m
    ports: ["127.0.0.1:9090:9090"]          # admin API, this machine only
    environment:
      EC_ORIGIN: http://wordpress
      EC_SITE_HOST: example.com
      EC_TRUSTED_PROXIES: 172.30.0.0/24      # the "web" network below: believe Caddy's X-Forwarded-*
      EC_SITEMAPS: /wp-sitemap.xml           # Yoast: /sitemap_index.xml, Rank Math: /sitemap_index.xml
      EC_BYPASS_PATHS: /wp-admin,/wp-login.php,/wp-json/,/cart,/checkout,/my-account,/basket,/kasse
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
      EC_ASSETS_SECRET: ${EC_ASSETS_SECRET}
    networks: [web]

  wordpress:
    image: wordpress:6-apache
    restart: unless-stopped
    environment:
      WORDPRESS_DB_HOST: db
      WORDPRESS_DB_USER: wordpress
      WORDPRESS_DB_PASSWORD: ${DB_PASSWORD}
      WORDPRESS_DB_NAME: wordpress
      WORDPRESS_CONFIG_EXTRA: |
        define('EDGECACHE_ADMIN', 'http://edgecache:9090');
        define('EDGECACHE_TOKEN', getenv('EC_ADMIN_TOKEN'));
      EC_ADMIN_TOKEN: ${EC_ADMIN_TOKEN}
    volumes: [wp:/var/www/html]
    networks: [web]

  db:
    image: mariadb:11
    restart: unless-stopped
    environment:
      MARIADB_DATABASE: wordpress
      MARIADB_USER: wordpress
      MARIADB_PASSWORD: ${DB_PASSWORD}
      MARIADB_RANDOM_ROOT_PASSWORD: "1"
    volumes: [db:/var/lib/mysql]
    networks: [web]

networks:
  web:
    ipam:
      config: [{ subnet: 172.30.0.0/24 }]

volumes: { caddy_data: {}, wp: {}, db: {} }
```

`Caddyfile`:

```
example.com, www.example.com {
	reverse_proxy edgecache:8080
}
```

`.env` (next to the compose file, never committed):

```sh
EC_ADMIN_TOKEN=<openssl rand -hex 24>
EC_ASSETS_SECRET=<openssl rand -hex 24>
DB_PASSWORD=<openssl rand -hex 24>
```

Start it with `docker compose up -d` and check a page twice:

```sh
curl -sI https://example.com/ | grep -i x-cache    # MISS, then HIT
```

**Already running WordPress elsewhere?** Keep it as it is and point EdgeCache's
`EC_ORIGIN` at it, then point your proxy (or Cloudflare) at EdgeCache instead of
WordPress. See [Reverse proxies](reverse-proxies.md) and [Cloudflare](cloudflare.md).

## 2. Make WordPress see HTTPS

WordPress must know visitors use HTTPS, or it redirects in a loop or builds `http://`
links. EdgeCache always sends `X-Forwarded-Proto`. The official `wordpress` image
already reads it. For any other install, add this near the top of `wp-config.php`:

```php
if (isset($_SERVER['HTTP_X_FORWARDED_PROTO']) && $_SERVER['HTTP_X_FORWARDED_PROTO'] === 'https') {
    $_SERVER['HTTPS'] = 'on';
}
```

The visitor's IP arrives in `X-Forwarded-For` and `X-Real-IP`. Security and analytics
plugins usually have a setting for "behind a proxy": pick `X-Real-IP` or
`X-Forwarded-For`.

## 3. Purge when content changes

Pages are kept for `EC_DEFAULT_TTL` (60 s by default) unless WordPress says otherwise,
so edits show within a minute anyway. To show them at once, drop this file in
`wp-content/mu-plugins/edgecache-purge.php`. It clears the whole site, because a new
post also changes the home page, archives and feeds.

```php
<?php
/**
 * Plugin Name: EdgeCache purge
 * Description: Clears this site from EdgeCache when content changes.
 */

function edgecache_purge_site() {
    if (!defined('EDGECACHE_ADMIN') || !defined('EDGECACHE_TOKEN') || !EDGECACHE_TOKEN) {
        return;
    }
    static $done = false;   // once per request, however many hooks fire
    if ($done) {
        return;
    }
    $done = true;
    $host = wp_parse_url(home_url(), PHP_URL_HOST);
    foreach (array('https', 'http') as $scheme) {
        wp_remote_post(rtrim(EDGECACHE_ADMIN, '/') . '/purge', array(
            'headers'  => array(
                'Authorization' => 'Bearer ' . EDGECACHE_TOKEN,
                'Content-Type'  => 'application/json',
            ),
            'body'     => wp_json_encode(array('prefix' => $scheme . '://' . $host . '/')),
            'timeout'  => 2,
            'blocking' => false,
        ));
    }
}

add_action('save_post', function ($post_id) {
    if (wp_is_post_revision($post_id) || wp_is_post_autosave($post_id)) {
        return;
    }
    edgecache_purge_site();
});
foreach (array('deleted_post', 'comment_post', 'edit_comment', 'wp_set_comment_status',
               'wp_update_nav_menu', 'switch_theme', 'customize_save_after',
               'activated_plugin', 'deactivated_plugin') as $hook) {
    add_action($hook, 'edgecache_purge_site');
}
```

The compose file above already defines `EDGECACHE_ADMIN` and `EDGECACHE_TOKEN`. On
another install, add the two `define(...)` lines to `wp-config.php` with your values.
Purge by hand any time:

```sh
curl -fsS -X POST http://127.0.0.1:9090/purge -H "Authorization: Bearer $EC_ADMIN_TOKEN" -d '{"all":true}'
```

## 4. WooCommerce

- The cart, checkout, account pages and every visitor with a cart or session cookie go
  straight to WordPress. Product and category pages are cached for visitors without
  a cart.
- Stock levels on cached product pages can be up to `EC_DEFAULT_TTL` old. Keep it at
  `60s` or lower for shops with fast-moving stock. Checkout always checks stock.
- If your shop uses other slugs for the cart or checkout (translated shops), add them
  to `EC_BYPASS_PATHS` (the example includes `/basket` and `/kasse`).
- Remove the "cart fragments" AJAX call only if you know your theme doesn't need it;
  EdgeCache doesn't require that.

## 5. Other caching plugins

Turn off **page** caching in WP Rocket, W3 Total Cache, LiteSpeed Cache and the like:
two page caches make purging confusing. Keep their minify, lazy-load and image
features if you like them. Object caching (Redis) is fine and still helps logged-in
users.

## Troubleshooting

| Symptom | Cause and fix |
|---|---|
| Everything is `BYPASS` | A plugin sets a cookie for every visitor. Find it with `curl -sI https://example.com/ \| grep -i set-cookie`. If it never changes the page (analytics, consent), set `EC_COOKIE_POLICY=any` and add it to `EC_ALLOW_COOKIES`. |
| Everything is `UNCACHEABLE` | WordPress sends `Set-Cookie`, `private` or `no-store` on every page (often a plugin starting a PHP session). Fix the plugin; EdgeCache won't share those pages. |
| Redirect loop or mixed content | Step 2: WordPress doesn't see HTTPS. |
| Pages warmed but visitors get `MISS` | EdgeCache doesn't trust your proxy: check `EC_TRUSTED_PROXIES`. |
| Logged-in admin sees a cached page | Your login cookie name isn't recognised (a custom login plugin). Add it to `EC_SESSION_COOKIES`, or set `EC_COOKIE_POLICY=any`. |
