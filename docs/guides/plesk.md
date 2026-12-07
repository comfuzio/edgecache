# Plesk hosting servers

**Status: in progress.** The engine for this is in place (since 0.3.0,
[multi-site mode](../multisite.md): per-site rules, RAM, firewall, safe defaults for
sites you don't control, reload without a restart). The Plesk integration itself isn't
finished and **hasn't been validated on a real Plesk server yet**, so there are no
step-by-step Plesk instructions here on purpose. The plan is in
[design/plesk.md](../design/plesk.md).

## How it will work

```
visitor ─► Plesk nginx (:443, Let's Encrypt) ─► EdgeCache (127.0.0.1) ─► Apache (:7080)
```

- Plesk's nginx keeps TLS and certificates; nothing changes for renewals.
- A custom Plesk nginx template sends opted-in domains to EdgeCache instead of
  straight to Apache. Reverting the template and running `plesk repair web` undoes it.
- A sync tool reads the domain list from Plesk, writes EdgeCache's sites file and
  reloads it; Plesk event handlers run it when domains are added, renamed or removed.
- Customers opt in per domain. Later: purge tokens per site and a WordPress plugin.

## What you can do today

- **On a test server**, you can try multi-site mode by hand: run EdgeCache on
  `127.0.0.1`, list a test domain in `sites.json` with `"origin": "http://<domain IP>:7080"`,
  and point that one domain's nginx at EdgeCache. Check that WordPress still sees
  HTTPS, that Apache logs show real visitor IPs, and that Let's Encrypt renewals work.
  These are exactly the open questions of phase 0 in the plan.
- **On production**, wait for the integration, or put individual sites behind
  [Cloudflare](cloudflare.md) with EdgeCache on a separate host.

Domains that Plesk serves with nginx only (no Apache) aren't covered by the plan's
first version; Plesk's own nginx caching is the better fit for them.
