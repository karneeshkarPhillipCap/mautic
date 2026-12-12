# Mautic front proxy

This directory has the reverse proxy for the step-by-step Go port.
The proxy is Caddy v2.11.9 in Docker.
Route groups that moved go to the Go backend.
All other requests go to PHP Mautic.

## Addresses

| What | Default | Variable |
| --- | --- | --- |
| Proxy listen address | `127.0.0.1:18700` | `MAUTIC_PROXY_BIND`, `MAUTIC_PROXY_PORT` |
| Caddy admin API | `127.0.0.1:18719` | `MAUTIC_PROXY_ADMIN` |
| PHP upstream | `127.0.0.1:18500` | `MAUTIC_PHP_UPSTREAM` |
| Go upstream | `127.0.0.1:18600` | `MAUTIC_GO_UPSTREAM` |
| Container name | `mautic-proxy` | `MAUTIC_PROXY_NAME` |
| Container ID file (written by `start`, optional) | none | `MAUTIC_PROXY_CIDFILE` |

Caddy reads the variables at start.
A reload does not read them again.
To change an address, stop and start the proxy.

## Files

| File | Purpose |
| --- | --- |
| `Caddyfile` | the proxy config |
| `routes.caddy` | the list of route groups that go to Go |
| `run.sh` | start, reload, validate, fmt, logs, stop |
| `test.sh` | end-to-end test |

## Commands

Run the commands from `port/proxy/`.
The PHP reference env (`port/ref/up.sh`) must run first.

```bash
./run.sh start      # validate, then start the container mautic-proxy
./run.sh reload     # load the changed files, no downtime
./run.sh validate   # check the config
./run.sh fmt        # check the format, no output means formatted
./run.sh logs       # follow the Caddy log
./run.sh stop       # remove the container
./test.sh           # end-to-end test on test ports, removes what it starts
```

`./run.sh start` is the same as this command:

```bash
docker run -d --name mautic-proxy --network host -v "$PWD:/etc/caddy:ro" \
  caddy:2.11.9-alpine@sha256:003a97808e781aa9f7e75cc2f43d34d461099031faf5e20faefb9f61126836f0 \
  caddy run --config /etc/caddy/Caddyfile --adapter caddyfile
```

`./run.sh reload` is the same as this command:

```bash
docker exec mautic-proxy caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile
```

The container uses `--network host`, so the `127.0.0.1` addresses are the host addresses.
The config directory is mounted read-only.
Docker binds no ports for the container.

## Move a route group to Go

Add one line to `routes.caddy`, then run `./run.sh reload`.
Example: `import go_route /api/contacts /api/contacts/*`.
Each line takes one or more Caddy path patterns.
`/x/*` matches all paths below `/x/`, but not `/x` itself.
Write `/x /x/*` to match both.
Caddy matches the path case-insensitively, after it decodes `%XX` and merges repeated slashes.
So `/_GO/health` and `//_go/health` also go to Go.
Caddy sends the path to the upstream unchanged, so the Go router must answer such paths itself (for example with 404).
The Go backend registers each group as one prefix with no overlap (see `backend/internal/platform/module/registry.go`), so the order of the lines does not matter.

## Rollback of one route group

1. Delete the line of the group in `routes.caddy`.
2. Run `./run.sh reload`.

No other step is necessary.
An empty `routes.caddy`, or one with only comments, is valid and sends all requests to PHP.
If the new file is not valid, the reload fails and Caddy keeps the old config.
Always read the reload output.

## Design

Each line in `routes.caddy` is `import go_route <patterns>`.
The `go_route` snippet makes one named matcher and one `handle` block for the line.
`handle` blocks are mutually exclusive, and Caddy puts blocks with a matcher before the block with no matcher.
So the PHP `handle` block catches all paths that no line matches.
With no lines, only the PHP block is left.

We do not use one shared named matcher that imports the list.
With an empty list, that matcher is empty, and an empty matcher matches all requests.
Then an empty list sends all requests to Go.

The first pattern of a line is also the matcher name.
Thus a duplicate line fails at load time.
A line with no pattern also fails at load time.

## Response header X-Mautic-Backend

The proxy sets `X-Mautic-Backend: php` or `X-Mautic-Backend: go` on each response.
The proxy replaces the value from the upstream, so the response has exactly one value.
The Go backend can also set the header, and the proxy then replaces it.

## Upstream errors

When an upstream is down, refuses the connection or times out, the proxy answers `502 Bad Gateway`.
The header is `X-Mautic-Backend` with the name of the backend that failed.
The body is `502 Bad Gateway: go backend unavailable` (or `php`).
The proxy does not send the request to the other backend.
A fallback to PHP hides a broken Go route, and the two backends can have different side effects.
Errors that the upstream itself sends (for example a 500 from PHP) go to the client unchanged.

## Request headers to the upstreams

| Header | Value |
| --- | --- |
| `Host` | unchanged from the client |
| `X-Forwarded-For` | the client address; the proxy drops the client value |
| `X-Forwarded-Proto` | `http`; the proxy drops the client value |
| `X-Forwarded-Host` | the client `Host`; the proxy drops the client value |
| `X-Request-Id` | the client value if it matches `^[A-Za-z0-9._:-]{8,128}$`, else a new UUID |

A repeated `X-Request-Id` header does not match the pattern, so the proxy replaces it.
The proxy does not send `X-Request-Id` back in the response.

The proxy removes these client headers: `Client-IP`, `X-Real-IP`, `X-Forwarded`, `X-Cluster-Client-IP`, `Forwarded-For`, `Forwarded`, `X-Forwarded-Port`, `X-Forwarded-Prefix`.
`IpLookupHelper::getIpAddressFromRequest()` in Mautic reads `Client-IP`, `X-Forwarded-For`, `X-Forwarded`, `X-Cluster-Client-IP`, `Forwarded-For` and `Forwarded` without a trust check.
Without this removal, a client can set its tracked IP address with them.
`X-Real-IP` is removed so that the Go backend cannot read a client value by mistake.
Caddy does not set `Forwarded`, `X-Forwarded-Port` or `X-Forwarded-Prefix`, so the upstreams must not see a client value.

### What PHP trusts

`app/middlewares/TrustMiddleware.php` calls `Request::setTrustedProxies()` only when `trusted_proxies` in the Mautic config is not empty.
The default is an empty list, so Symfony trusts no forwarded header.
Then `getClientIp()` is `REMOTE_ADDR`, and scheme and host come from the request itself.
With `trusted_proxies` set, Symfony trusts all forwarded headers (`Forwarded` and `X-Forwarded-For/Host/Proto/Port/Prefix`) from these addresses only.
Mautic does not set a trusted header set, so the Symfony default is all headers.

The proxy connects to `127.0.0.1:18500` on the host.
Docker sends this connection to the PHP container from the gateway of the `mautic-ref_default` network.
So PHP sees `REMOTE_ADDR` = `172.18.0.1` (the gateway address), not `127.0.0.1`.
To make PHP trust the proxy, set `trusted_proxies` to the gateway address, for example `['172.18.0.1']`.
Get the gateway address with `docker network inspect mautic-ref_default --format '{{(index .IPAM.Config 0).Gateway}}'`.
Do not trust the full private range: other containers on the host are in it too.
Note that `IpLookupHelper` reads `X-Forwarded-For` with or without `trusted_proxies`.

### What Go must trust

The Go backend must use the forwarded headers only when the TCP peer is the proxy (`127.0.0.1` with this setup).
From the proxy, Go can trust `X-Forwarded-For` (one address, the client), `X-Forwarded-Proto`, `X-Forwarded-Host` and `X-Request-Id`.
Go must not trust `Forwarded`, because the proxy removes it and does not set it.

## Bodies, streaming and uploads

The proxy does not change or buffer request or response bodies.
Caddy streams the request body to the upstream.
Caddy has no default body size limit, and this config sets none.
PHP limits uploads to 64M (`upload_max_filesize` and `post_max_size` in `port/ref/docker/php.ini`).
`test.sh` sends an 80 MiB body to Go and checks its SHA-256.

The config does not set `flush_interval`.
Caddy flushes at once for `text/event-stream` and for responses with no `Content-Length`, so chunked and streamed responses do not wait.
Mautic has no SSE endpoint now.
Add `flush_interval -1` only if a Go route streams with a `Content-Length`.

## Redirects and site_url

These are the results through the proxy at `http://127.0.0.1:18700`, with `site_url` = `http://localhost:18500`:

| Request | Answer |
| --- | --- |
| `GET /` | `302`, `Location: /s/dashboard` |
| `GET /s/dashboard` (no session) | `302`, `Location: /s/login` |
| `GET /s/logout` | `302`, `Location: http://127.0.0.1:18700/s/login` (from the `Host` header) |
| `GET /index.php/api/contacts` | `301`, `Location: http://127.0.0.1:18700/api/contacts` (from the `Host` header) |

The redirects stay on the proxy.
Pages and assets that use `site_url` do not stay on the proxy.
For example, `/mtc.js` has `http://localhost:18500/mtracking.gif` and `http://localhost:18500/mtc`.
Emails, tracking pixels, form embeds and links that Mautic makes from cron and the CLI also use `site_url`.
These go directly to PHP and so do not pass through the proxy and do not reach Go.

Fix: when the proxy is the front door, set `site_url` to the proxy URL, for example `http://localhost:18700`.
Do this with `port/ref/docker/set-config.php`, not by hand.
Then clear the cache (`php bin/console cache:clear`).
After this change, parity tests that call PHP directly at 18500 also get proxy URLs in the bodies.
Compare both sides with the same `site_url`.

## Tests

`test.sh` runs Caddy on `127.0.0.1:18790` (admin `18791`) and a Go stub on `127.0.0.1:18690`.
It uses a temp copy of `Caddyfile` and `routes.caddy`, so the files here do not change.
It does not touch a running `mautic-proxy` container.
It checks format, validation, routing, request headers, a large body, rollback, an empty list, a bad list and a stopped Go upstream.
It removes the container, the stub and the temp files at exit.
