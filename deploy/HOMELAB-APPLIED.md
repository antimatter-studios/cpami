# What is running on the homelab, and the route that publishes it

This is the applied form of `deploy/HOMELAB-ROUTE.md`. It is not a proposal: it
is what answers today, and every claim below is a command run against the live
host or the public name.

## The machine

`homelab-server/CLAUDE.md`: *"The Ryzen homelab server (192.168.0.170)"*, hostname
`homelab`, `uname -m` = `x86_64`. The Raspberry Pi is retired; the
`antimatter-vps` comments that still say "Pi" are stale words for this machine.

Reached from outside with the `antimatter-studios/ssh` key, jumping through s2:

```sh
ssh -o BatchMode=yes -o IdentitiesOnly=yes -i <antimatter-studios/ssh> \
    -o ProxyCommand="ssh -o BatchMode=yes -o IdentitiesOnly=yes -i <same key> -W %h:%p admin@s2.antimatter-studios.com" \
    -p 20022 chris@127.0.0.1
```

## CPAMI: a systemd service, mounted at `/dashboard`

`/etc/systemd/system/cpami.service` runs the static binary as the `cpami` user:

```
ExecStart=/usr/local/bin/cpami serve --dashboard-url http://0.0.0.0:8100 --base-path /dashboard --secure-cookies
Environment=CPAMI_CONFIG_FILE=/etc/cpami/config.json
Environment=CPAMI_OPENSCALE_SESSION=/var/lib/cpami/openscale.json
Environment=CPAMI_CACHE_FILE=/var/lib/cpami/quota.json
```

`CPAMI_CACHE_FILE` is a drop-in, `/etc/systemd/system/cpami.service.d/10-cache-file.conf`:
`ProtectSystem=strict` leaves `/var/lib/cpami` as the only writable place, so
the last known quota reading (`quota.json`, `0600 cpami:cpami`) sits beside the
OpenScale sign-in there, not beside the read-only config at `/etc/cpami/`.

- `/etc/cpami/config.json` is `0600 cpami:cpami` and holds the gateway's
  management key and `gateway-url`, which is the gateway's in-cluster ClusterIP
  (`http://10.43.19.80`) — no TLS hop, so no CA bundle is needed.
- `--base-path /dashboard` is why the mount works: the process strips it before
  its routes and the pages carry it back, so `action="/dashboard/login"` and
  `href="/dashboard/accounts"` are what the browser gets.
- `--secure-cookies` is because the VPS ends TLS and this process only sees http.
- **Port 8100, not 8099**: `127.0.0.1:8099` is occupied by a leftover
  `ssh -R 8099` forward, which answered every path with its own `401`.

## The route: one Ingress on the gateway's own host

`kubectl apply -f deploy/homelab-ingress.yaml` creates a `cpami` namespace, a
selectorless `Service`, its `Endpoints` (`192.168.0.170:8100`) and one Ingress:

```
cpami  traefik  ai.homelab.antimatter-studios.com  80
paths: /dashboard -> cpami:8100
```

The gateway's own Ingress on that host lists `/v1`, `/v1beta`, `/openai`,
`/backend-api`, `/healthz`, `/management.html`, `/v0/management` and
`/v8/management`. `/dashboard` is not among them and `/` is a `404`, so this path
is new and nothing is shadowed. No `tls` block: the VPS ends the wildcard.

## Proof, as run

```
GET https://ai.homelab.antimatter-studios.com/dashboard            -> 301 (to /dashboard/)
GET https://ai.homelab.antimatter-studios.com/dashboard/           -> 401, the sign-in card
GET https://ai.homelab.antimatter-studios.com/dashboard/healthz     -> 200
GET https://ai.homelab.antimatter-studios.com/healthz               -> 200 (the gateway)
GET https://ai.homelab.antimatter-studios.com/v0/management/auth-files -> 401, not 404 (the gateway)
POST …/dashboard/login                                             -> 303, Set-Cookie: … HttpOnly; Secure; SameSite=Strict
GET  …/dashboard/accounts (with that cookie)                        -> 200
GET  …/dashboard/api/pulse (with that cookie)                       -> 200
<form method="post" action="/dashboard/login">                      the mount travels
CPAMI_MANAGEMENT_KEY=… go run ./tools/smoke -base https://…/dashboard
                                                                   -> 41 checks, 0 failed
```
