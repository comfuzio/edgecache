# External images

Pages often embed images from other sites: YouTube and TikTok thumbnails, Instagram,
Facebook and X pictures. Each one is an extra connection from the visitor's browser to
a third party. EdgeCache can keep its own copy and serve it from your domain.

## How it works

1. When an HTML page is stored in the cache, `<img src>`, `<img srcset>`,
   `<source srcset>`, `<video poster>` and `data-src`/`data-srcset`/`data-lazy-src`
   URLs pointing at an allowlisted host are rewritten to
   `/_ec/x/<signature>/<encoded-url>`. Scripts, links and other tags are never touched.
2. The first request for that path fetches the image, checks it, and keeps it in RAM
   for `assets.ttl` (7 days). Later requests are served from RAM.

Only cached HTML is rewritten. Bypassed or uncacheable pages keep their original URLs.

## YouTube facade

With `EC_YOUTUBE_FACADE=true`, every `<iframe src="https://www.youtube.com/embed/ID">`
(or `youtube-nocookie.com`) in cached HTML becomes a thumbnail with a play button. The
real player loads only when the visitor clicks, and then starts playing. Pages with
several videos save roughly 500 KB or more of third-party JavaScript per embed until
then.

Mechanics: the original iframe is kept, unloaded, inside a `<template>`, and
`/_ec/yt.js` (about 1 KB, cached for a day) swaps it in on click. It uses no inline
script and no inline style attribute, so a strict `Content-Security-Policy` keeps
working as long as it allows `script-src 'self'`.

## Videos themselves

EdgeCache doesn't proxy YouTube or TikTok **video streams**. They're signed,
time-limited and often DRM-protected, and re-hosting them breaks the platforms' terms.
The facade gives most of the benefit instead.

## Security

The image endpoint is built so it can't be turned into an open proxy, or used to reach
your internal network:

- **Signed URLs.** Only URLs that EdgeCache itself wrote (HMAC-SHA256 with
  `assets.secret`) are served. Anything else gets `403`.
- **Allowlist.** `https` only, port 443, no user:password, host on `assets.hosts`.
- **No internal addresses.** Each connection is checked *after* DNS resolution:
  loopback, private, link-local, CGNAT, multicast and documentation ranges are refused.
  That blocks SSRF and DNS-rebinding tricks. Redirects (at most 3) are re-checked
  against the same rules.
- **Images only.** The content type must be on `assets.types`. SVG isn't on the default
  list because it can carry script.
- **Defanged.** Copies are served with `Content-Security-Policy: default-src 'none';
  sandbox`, `X-Content-Type-Options: nosniff` and `Cross-Origin-Resource-Policy:
  same-site`.
- **Limits.** `assets.max_object_mb` per image. Missing images (404/410) are remembered
  for 5 minutes, so a broken embed can't hammer the third party.

Set `EC_ASSETS_SECRET` explicitly. With a random secret, image URLs in cached pages
change on every restart (harmless, but wasteful) and differ between replicas.
