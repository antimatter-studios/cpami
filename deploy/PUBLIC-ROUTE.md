# Publishing CPAMI at `/dashboard`

The plan's Phase 0. CPAMI is not reachable at the public host today:

```
GET https://ai.homelab.antimatter-studios.com/healthz    -> 200   (the gateway)
GET https://ai.homelab.antimatter-studios.com/dashboard  -> 404   (the same Gin server)
GET https://cpami.homelab.antimatter-studios.com/         -> 404   (the same Gin server)
ssh chris@158.220.100.6   -> Permission denied (publickey,password)
ssh chris@213.136.70.151  -> Permission denied (publickey,password)
```

There is no host routing and no proxy in front of the gateway, so this is the
one change the owner applies; nothing in CPAMI can create the route from here.

## What CPAMI needs

- **The same host, TLS terminated by the proxy.** CPAMI itself serves plain
  HTTP and has no certificate.
- **The prefix stripped.** CPAMI serves `/`, `/accounts`, `/api/*`, `/login`,
  `/healthz`; the proxy maps `/dashboard/*` onto `/`, so `/dashboard` becomes
  `/` and `/dashboard/api/accounts` becomes `/api/accounts`.
- **`CPAMI_SECURE_COOKIES=1`** (or `--secure-cookies`). The session cookie is
  `Secure` only when CPAMI sees TLS, and behind a proxy it only ever sees http;
  without this flag the cookie goes out without `Secure`.
- **No WebSocket, no CORS.** The page fetches same-origin paths only.

## Option A — Caddy on the VPS (one site block)

```caddy
ai.homelab.antimatter-studios.com {
	# the gateway keeps everything it has today
	handle /v0/* { reverse_proxy 127.0.0.1:8317 }
	handle /v1/* { reverse_proxy 127.0.0.1:8317 }

	# CPAMI, with the prefix stripped
	handle /dashboard* {
		uri strip_prefix /dashboard
		reverse_proxy 192.168.0.47:8099
	}
}
```

`192.168.0.47:8099` is the homelab over the reverse tunnel
(`ssh -N -R 8099:127.0.0.1:8099 chris@192.168.0.47` from the machine that runs
CPAMI), or a CPAMI container beside the gateway.

## Option B — nginx

```nginx
location = /dashboard { return 301 /dashboard/; }
location /dashboard/ {
	proxy_pass http://192.168.0.47:8099/;   # the trailing slash strips the prefix
	proxy_set_header Host $host;
	proxy_set_header X-Forwarded-Proto $scheme;
}
```

## Option D — CPAMI terminates TLS itself, no proxy at all

If a certificate can be issued for the host, CPAMI can serve HTTPS directly and
a DNS record points the host at it:

```sh
cpami serve \
  --dashboard-url https://0.0.0.0:8443 \
  --tls-cert /etc/cpami/tls.crt \
  --tls-key  /etc/cpami/tls.key
```

- `--tls-cert`/`--tls-key` (or `CPAMI_TLS_CERT`/`CPAMI_TLS_KEY`) make the
  listener TLS 1.2 or later, and the log says `https://` rather than `http://`.
- **The cookie is `Secure` by itself**, because `r.TLS` is set; there is no need
  for `CPAMI_SECURE_COOKIES` in this shape.
- Only one of the two is refused with `--tls-cert and --tls-key go together`.
- Verified with a self-signed certificate: `healthz` `200`, `/` `401`, the
  `Set-Cookie` line carries `Secure`, and `tools/smoke -insecure` is **41
  checks, 0 failed**. `-insecure` exists because the smoke client otherwise
  rejects a self-signed certificate.

## Option C — no public route, a tunnel only

If the public host stays the gateway's alone, CPAMI is still usable locally and
over the tunnel: `http://127.0.0.1:8099` on the machine that runs it, or
`http://127.0.0.1:8099` on the homelab through `-R 8099`. The cost is that the
address is not the public hostname, and the cookie is not `Secure` because there
is no TLS.

## Verify, in this order

```sh
# 1. the route exists and refuses an unauthenticated visitor
curl -s -o /dev/null -w '%{http_code}\n' https://ai.homelab.antimatter-studios.com/dashboard
# 2. the page is the login form, not the dashboard
curl -s https://ai.homelab.antimatter-studios.com/dashboard | grep -c 'name="key"'
# 3. the whole contract, signed in
CPAMI_MANAGEMENT_KEY=… go run ./tools/smoke -base https://ai.homelab.antimatter-studios.com/dashboard
# 4. the cookie says Secure
curl -s -D - -o /dev/null -X POST --data-urlencode "key=$KEY" \
  https://ai.homelab.antimatter-studios.com/dashboard/login | grep -i '^set-cookie'
```

Step 1 must be `401`, step 2 must print `1`, step 3 must be `41 checks, 0
failed`, and step 4 must carry `Secure`.

## Two consequences worth knowing

- **The login rate limit becomes shared.** CPAMI keys the bucket on the socket
  address, and behind a proxy that is the proxy's address, so every visitor
  shares one budget of 10 attempts a minute. For one operator that is fine; for
  several it is the safe direction, and the limit is a number in
  `internal/web/ratelimit.go`.
- **`X-Forwarded-For` is ignored on purpose.** A caller controls that header,
  so CPAMI never trusts it; a proxy that needs per-caller limits would have to
  pass the address some other way, which is not built.
