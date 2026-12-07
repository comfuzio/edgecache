# Firewall

The firewall runs on every request before anything else, cheapest check first. Blocked
requests never reach the app or the cache.

## Order of checks

| # | Check | Answer | `blocked` reason |
|---|---|---|---|
| 1 | Client or peer IP in `deny` | 403 | `deny` |
| 2 | Client banned by CrowdSec ([`crowdsec`](configuration.md#crowdsec-crowdsec)) | 403 | `crowdsec` |
| 3 | `cloudflare_only` and the peer isn't a Cloudflare IP | 403 | `not_cloudflare` |
| 4 | `allow` is set and the client isn't in it | 403 | `not_allowed` |
| 5 | `allowed_hosts` is set and `Host` isn't in it | 421 | `bad_host` |
| 6 | Method not in `allow_methods` | 405 | `method` |
| 7 | Request URI longer than `max_url_length` | 414 | `uri_too_long` |
| 8 | Path has `..`, a NUL byte, or doesn't start with `/` | 400 | `bad_path` |
| 9 | Dotfile segment (except `/.well-known/`), or a `block_paths` prefix | 404 | `blocked_path` |
| 10 | User agent contains a `block_user_agents` entry | 403 | `bad_bot` |
| 11 | Rate limit exceeded | 429 | `rate_limit` |

Blocked paths answer `404`, not `403`, so scanners can't tell the file exists.

## Who is the client?

The TCP peer is the client, unless the peer is trusted:

- **Peer is a Cloudflare IP:** the client is `CF-Connecting-IP`, and the scheme comes
  from `CF-Visitor`.
- **Peer is in `trusted_proxies`:** `X-Forwarded-For` is read right to left, and the
  first address that isn't a trusted proxy is the client. Entries further left were
  written by the client and could be anything. The scheme comes from
  `X-Forwarded-Proto`.
- **Anyone else:** forwarding headers are ignored.

Before a request goes to the app, EdgeCache **removes** visitor-supplied
`CF-Connecting-IP`, `True-Client-IP`, `X-Real-IP`, `X-Client-IP` and `Forwarded`, then
sets `X-Forwarded-For` and `X-Real-IP` to the verified client. It sets
`CF-Connecting-IP` too, but only for requests that really came through Cloudflare. Your
app can trust these headers as long as it can only be reached through EdgeCache.

## Rate limiting

A token bucket per client: `rate_limit_rps` sustained, `rate_limit_burst` extra. IPv6
clients are grouped per /64, because one household or server usually owns a whole /64.
The defaults (30/s, burst 150) leave room for a page load that pulls 50–100 assets
through EdgeCache. Raise them for API-heavy apps, or for many users behind one NAT
(offices, mobile carriers). Phase 0 of the [rollout](rollout.md) shows you the right
values.

## Log mode

`EC_FIREWALL_MODE=log` lets every request through, counts would-be blocks in
`/stats` → `firewall.blocked`, and logs them (at most 20 lines per second):

```json
{"level":"WARN","msg":"firewall would block","reason":"rate_limit","status":429,"ip":"198.51.100.7","method":"GET","host":"example.com","path":"/api/feed","ua":"Mozilla/5.0 …"}
```

## Cloudflare ranges

Built in, and refreshed every 24 h from `cloudflare.com/ips-v4` and `/ips-v6` when
`cloudflare_only` is on. A refresh that fails or returns fewer than 10 ranges is
ignored, so a network problem can never lock everyone out. `/stats` →
`firewall.cloudflare_ranges` shows how many are loaded.

## What it is not

On its own it isn't a WAF: there's no SQL-injection or XSS payload inspection. It's a
fast front door that cuts out the bulk of junk traffic. For payload rules, use
Cloudflare's WAF or connect CrowdSec's AppSec component
([`crowdsec.appsec_url`](configuration.md#crowdsec-crowdsec)): its blocks count as
`appsec`.
