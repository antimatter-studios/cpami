# Overnight plan: CPAMI at `/dashboard` on the public host

**Goal.** CPAMI runs at `https://ai.homelab.antimatter-studios.com/dashboard`,
reads every account the gateway holds, and works well enough to replace the
gateway's own panel full time. This file is the state: each run takes the first
unchecked item, does it, and ticks it or says why it cannot.

A scheduled prompt runs every 15 minutes. It never fakes a check: a public
answer is a `curl`, and an item that needs an access I do not have is marked
**blocked** with the exact command and the reason, not skipped silently.

## What "done" means

- [x] `https://ai.homelab.antimatter-studios.com/dashboard` answers `401` and the
      sign-in card to an unauthenticated visitor, and the dashboard after signing in.
      **Proven on the public name:** `/dashboard` -> `301` to `/dashboard/`, which
      answers `401` with `<form method="post" action="/dashboard/login">` and
      `<input type="password" name="key">`; `POST /dashboard/login` sets the
      session cookie, and `/dashboard/` then answers `200` (57,502 bytes) naming
      claude, codex, openrouter and openscale, with the management key absent
      from the page.
- [x] All four accounts are live on the public host with a typed quota: claude and
      codex (the provider's own usage through `api-call`), openrouter (credits
      through `api-call`), openscale (plan through `api-call`).
      **Proven on the public name** (`GET /dashboard/api/accounts`, this run):
      claude `window` 13% of a 7-day window resetting `2026-12-16T12:00:00Z`;
      codex `window` 0% resetting `2026-12-17T08:59:23Z`; openrouter `credits`
      total `260`, used `249.96`, remaining `10.04` USD; openscale `plan`
      "6-agent plan", covered, 480 requests/min and 24M tokens/min. Both windows
      carry `observed_at 2026-12-10T08:59:23Z`, from the provider on this read.
      **The quota no longer needs a request:** the provider's usage endpoint
      (`api/oauth/usage`, `backend-api/wham/usage`) is the source and the
      rate-limit header is only the fallback (#122, #123). The "what changed"
      answer (#109, #110) was nothing: the old code read only the header, so a
      restart made codex read "no request has used this account".
      **The open scale lanes are met, and I was reading the wrong field:**
      `GET /dashboard/api/accounts` carries them in `capacity`, not in the
      plan: `{"lanes_total":6,"concurrency":{"known":true,"in_use":0,
      "source":"provider"}}`. So the earlier "live lanes are not met" was
      mine, not the machine's: `plan.lanes` does not exist in the payload
      (`Plan` has no `Lanes` field, `accounts.go:96`), so reading it always
      answered `null`; the session reports `signed-in`, and the provider's own
      `in_use` is what the dashboard shows.
      **Proven on the public name, this run:** the login sets
      `cpami_session=<token>; Path=/; Max-Age=43200; HttpOnly; Secure;
      SameSite=Strict`; the unauthenticated page is `401`, 3,938 bytes, holding
      only `<form method="post" action="/dashboard/login">` and
      `name="key"` (its one `@` is the Google Fonts URL, not an identity); the
      management key occurs `0` times in the signed-in page; the
      `/api/accounts` response headers name no provider or account; and the
      service log over the last two hours has `0` lines matching an identity —
      it prints the listen address and the gateway, nothing about an account.
- [x] `go test -race ./...` is green and a smoke script covers every route.
      `tools/smoke` (`-base`, key from `CPAMI_MANAGEMENT_KEY`): **41 checks,
      0 failed** against the running server — the two open paths, 22 protected
      paths and methods, a forged cookie, a spoofed `X-Forwarded-For`, a wrong
      key, the login and its cookie, the pages, both fragments, every read, the
      `/api/accounts` and `/api/pulse` shapes, and the four headers.

## Phase 0 — how `/dashboard` reaches CPAMI (the blocker)

The host resolves to a VPS (`158.220.100.6`, `213.136.70.151`) that serves the
gateway itself on `443`. CPAMI is not on it:

```
GET https://ai.homelab.antimatter-studios.com/healthz   -> 200
GET https://ai.homelab.antimatter-studios.com/dashboard -> 404 (Gin, x-content-type-options: nosniff)
GET https://cpami.homelab.antimatter-studios.com/       -> 404 (the same Gin server)
ssh chris@158.220.100.6  -> Permission denied (publickey,password)
ssh chris@213.136.70.151 -> Permission denied (publickey,password)
```

So there is no host routing and no proxy in front of the gateway, and the VPS
refuses SSH with both keys in `~/.ssh`.

- [x] **P0.1** Publish `/dashboard` on the gateway's own host. **Done**, and no
      key was ever the blocker: the way in is
      `homelab-server/CLAUDE.md`'s, through s2 with the `antimatter-studios/ssh`
      key only (`ssh -p 20022 chris@127.0.0.1`, `ProxyCommand` via
      `admin@s2.antimatter-studios.com`). The far end is the **Ryzen homelab
      server** (`homelab`, `x86_64`), not a Raspberry Pi.
      **The gateway's route was narrower than assumed:** its Ingress
      (`cli-proxy-api/cli-proxy-api-public`) lists `/v1`, `/v1beta`, `/openai`,
      `/backend-api`, `/healthz`, `/management.html`, `/v0/management` and
      `/v8/management`; `/dashboard` is not there and `/` is `404`, so the path
      was free and nothing was shadowed.
      **Applied** (`deploy/HOMELAB-APPLIED.md`): CPAMI runs from systemd as
      `/usr/local/bin/cpami serve --dashboard-url http://0.0.0.0:8100
      --base-path /dashboard --secure-cookies`, and `kubectl apply -f
      deploy/homelab-ingress.yaml` adds the selectorless Service, its Endpoints
      and the one Ingress path.
      **Proven with curl on the public name:** `/dashboard` `301`,
      `/dashboard/` `401`, `/dashboard/healthz` `200`, the gateway's `/healthz`
      `200`, the gateway's `/v0/management/auth-files` `401` (not `404`), the
      login cookie `HttpOnly; Secure; SameSite=Strict`,
      `/dashboard/accounts` `200` with it, and `tools/smoke -base
      https://ai.homelab…/dashboard` -> **41 checks, 0 failed**.
- [x] **P0.2** If the gateway can host it: confirm its routing/static support and
      add `/dashboard` → CPAMI. The gateway is the owner's; a change there is his call.
      **Not taken, and nothing in the gateway changed** — proven on the cluster:
      `kubectl get ingress -n cli-proxy-api cli-proxy-api-public` still lists
      exactly `/v1`, `/v1beta`, `/openai`, `/backend-api`, `/healthz`,
      `/management.html`, `/v0/management` and `/v8/management`, while the `cpami`
      Ingress lists only `/dashboard` on the same host. On the public name those
      answer `200` (`/healthz`), `401` (`/v0/management/auth-files`,
      `/v1/models`) and `200` (CPAMI at `/dashboard/healthz`). Closed as "not
      the path we took", not as applied.
- [x] **P0.3** If a proxy is in front: route `/dashboard` → the homelab tunnel
      (`ssh -R 8099`) or a CPAMI container, with TLS and the same cookie domain.
      **Done instead by P0.1:** the change is on the **homelab server**
      (`deploy/HOMELAB-ROUTE.md`, applied as `deploy/HOMELAB-APPLIED.md`),
      because the VPS only sends the wildcard there; `antimatter-vps` needs no
      change. It needs an image, which `.github/workflows/image.yml` pushes to
      `ghcr.io/antimatter-studios/cpami`.
      **The pod shape is proven:** `deploy/cpami.yaml` now names
      `ghcr.io/antimatter-studios/cpami:edge`, passes `--secure-cookies`, and
      mounts a `ca-certificates` ConfigMap at `/etc/ssl/certs`. Built and run
      here with the real gateway: `healthz 200`, `/ 401`, the cookie `Secure`,
      and `tools/smoke` **41 checks, 0 failed** — the container reads
      `https://ai.homelab…` with the mounted CA.
      **The route belongs on the homelab server, not on the VPS** (the owner's
      correction, and he is right): the VPS sends every `*.homelab…` name to the
      tunnel, so `ai.homelab…` is answered by the homelab server's Traefik and
      `antimatter-vps` needs no change. `deploy/HOMELAB-ROUTE.md` is the exact change there: a Pulumi
      Ingress for `Host(ai.homelab…)` and `Path /dashboard` (`Prefix`), which
      wins over whatever answers `/`, so the gateway keeps `/v0/*`. It also names
      the trap: an Ingress path is not stripped, so `/dashboard/...` would reach
      CPAMI and `404`, and the `stripPrefix` Middleware is the change.
      **The gateway's route on the homelab server was undeclared:** `homelab-server` has no
      `ai.homelab` at all (`go/copyparty.go` is the only Ingress pattern), so
      it is `cli-proxy-api/cli-proxy-api-public`, whose paths are explicit and do
      not include `/dashboard` (found with `kubectl get ingress -A -o wide`).
      **Not applied:** `homelab-server` is mid-edit by another agent
      (`go/githubRunners.go`, `go/crashCapture.go` and a crash-capture file),
      so the component is written out rather than committed under them.
      **A second path was built instead of waiting:** `serve --tls-cert`/
      `--tls-key` (or `CPAMI_TLS_CERT`/`CPAMI_TLS_KEY`) terminates TLS in
      CPAMI itself, so a host with a certificate needs no proxy. Proven with a
      self-signed certificate: `https` in the log, `healthz 200`, `/ 401`, the
      cookie `Secure` by itself (no `CPAMI_SECURE_COOKIES`), and
      `tools/smoke -insecure` -> **41 checks, 0 failed**. `-insecure` was added
      to the smoke for exactly that case.
- [x] **P0.4** Once routed: `curl -si https://…/dashboard` returns `401` and the
      sign-in card, and `curl -si https://…/healthz` returns `200`.
      **Proven, this run:** `GET /dashboard` -> `301` to `/dashboard/`;
      `GET /dashboard/` with `Accept: text/html` -> `401` with
      `<form method="post" action="/dashboard/login">` and `name="key"`;
      `GET /dashboard/healthz` -> `200`; `GET /healthz` -> `200`. The `404`s
      recorded below were the missing route, which P0.1 added.
      **Checked at 05:35 and still 404, at the route level:** `tools/smoke`
      against `…/dashboard` fails its first check with `404`, and both open paths
      answer `404`:
      `GET …/dashboard/healthz` -> `404`, `GET …/dashboard/login` -> `404`. So
      every check fails for the same reason — there is no route — not for a
      contract mismatch.

## Phase 1 — local parity against the live gateway

The gateway answered `200` at the start of this plan, so everything here is
verifiable now.

- [x] **P1.1** `cpami account list` on the live gateway: four accounts, typed
      quotas, `source` gateway for all four, `status` correct.
      Proven at `2026-12-09T23:59:37Z`: claude `window` ready, openrouter
      `credits` ready, openscale `plan` ready, codex `unknown`/`unreported`
      (`quota not reported: gateway returned no quota signals`), and
      `next --type opencode` is `openscale:account`.
      Finding: codex lost its quota signals when the gateway came back, so it
      reads `unreported` rather than `closed`. Either it needs a re-login or the
      gateway has to report its window again; that is P1.4/P1.6 work.
- [x] **P1.2** `cpami next` and `pick`: one answer, the `--account` override, 3
      when nothing is usable.
      Proven live at 01:20: `next` -> `claude:chris.alex.thomas@gmail.com`,
      `next --type opencode` -> `openscale:account`, `next --lines` -> one line
      with `ready 11% used of the 7-day window`, `--account` returns that account.
      A type that names no provider is exit 2 (`--type "nosuch" is not a provider`).
      Exit 3 is proven by `internal/cli` (`TestNext` and
      `TestNextOpencodeFallsBackToTheBalance` assert `ExitNone` with
      `no usable account`), not by the live gateway, where all four are usable.
- [x] **P1.3** The pages: `/` and `/accounts` render every account, no overflow at
      360px, the swaps do not touch focus.
      Proven at 00:30: `/` and `/accounts` with a session carry all four accounts
      (claude, openrouter, openscale, codex), and `scrollWidth == innerWidth` at
      1440 and 360 on both pages.
      **Bug found and fixed:** a swap replaced the region, so a focused provider
      link lost focus and the page went to `<body>`. The swap now remembers the
      focused element's `data-focus-key` and restores it afterwards with
      `preventScroll`, and the provider link carries
      `data-focus-key="prov-<id>"`. Re-proven: focusing `claude` and waiting
      24 seconds swapped the region (`00:36:51Z` -> `00:37:12Z`) and left focus
      on the new link (`prov-claude:…`), with `scrollY` unchanged.
- [x] **P1.4** The account writes: disable, enable, refresh, delete (on a
      throwaway credential), and add an account through the OAuth flow.
      Proven at 00:45 against the live gateway, on codex (already `unreported`,
      so nothing usable is disturbed):
      `PATCH {"disabled":true}` -> `status: disabled, disabled: true`; `{"disabled":false}`
      -> back to `unreported, disabled: false`; `POST /refresh` -> 200 and the
      account returned, still `unreported` (the gateway holds no codex signals, so
      a refresh does not restore the window); `DELETE` without `?confirm=` -> `400`
      with `deleting removes the credential file; confirm it with ?confirm=<the
      account id>, exactly`, and no account was removed (still four).
      Add: `GET /api/auth/start?provider=codex` -> 200 with an
      `auth.openai.com` URL and a state, `DELETE /api/auth/session?state=` -> `200`,
      and the status afterwards is readable.
      **Blocked:** delete on a real credential needs a throwaway credential file,
      which does not exist; deleting codex or claude would break an account. It
      stays unproven live and is covered by the fixture tests in
      `internal/web/accounts_actions_test.go` (the exact gateway call, the
      confirm, and the 501 for an API-key account).
- [x] **P1.5** The sign-in: `/login` with the key, the session survives a restart,
      `/logout` clears it, a 401 on a write goes to the login page.
      Proven at 00:52: `POST /login` with the key -> `303` and a cookie; the cookie
      reads `/api/accounts` (`200`) and writes (`PATCH {"disabled":false}` -> `200`).
      The process was killed and `dev.sh` restarted a new one (pid `80390` ->
      `84734`), and **the same cookie still reads `200`** — the token is signed,
      not held in memory. A forged cookie (`eyJleHAiOjk5OTk5OTk5OTl9.bogus`) is
      `401`. `POST /logout` -> `303`, and then a write is `401` and `/` is the
      login form. The browser redirect on 401 is the page's own `call` helper
      (`location.assign('/login')`), covered by `TestNothingIsExempt` and the
      page as it was in P1.3.
- [x] **P1.6** OpenScale: the device flow, live lanes, sign out.
      Proven at 01:15: `GET /api/openscale/session` -> `{"state":"signed-in"}`,
      and `/api/accounts` carries
      `"capacity":{"lanes_total":6,"concurrency":{"known":true,"in_use":2,"source":"provider"}}`
      with `limits: {"requests_per_minute":480,"tokens_per_minute":24000000}`.
      The device flow itself was approved in the browser earlier, and the token
      lives at `~/.config/cpami/openscale.json` (0600).
      **Sign out is blocked for an unattended run:** `DELETE
      /api/openscale/session` would drop the approval, and restoring it needs the
      owner's browser. The route and the panel button are covered by
      `internal/web/openscale_test.go` against the fixture instead.
- [x] **P1.7** The pulse: `/api/pulse` answers, the number moves, a failed poll
      keeps the last drawing.
      Proven at 01:16: `/api/pulse` -> `requests: 122`, `buckets: 12`, and its
      `as_of` tracks the read. The number moves across runs (148 at 00:30, 122 at
      01:16) as the 12 buckets roll, not within a minute, because the source is
      the gateway's 10-minute buckets and nothing was inferring during the check.
      A failed poll: with `*/api/pulse*` blocked in DevTools, the sparkline keeps
      its 127-character path, the figure stays `122`, and `#pulse` gains
      `stale: true` with the title `…poll failed, so this is the last reading.`

## Phase 2 — security, before it is public

- [x] **P2.1** An unauthenticated request to `/`, `/accounts`, `/fragment` and
      every `/api` route is `401`, and only `/login` and `/healthz` answer without
      a session.
      Proven at 01:26 (19 routes, 0 failures) and again at 05:05 by
      `tools/smoke`, which now covers 22 protected paths and methods.
- [x] **P2.2** The cookie is `Secure`, `HttpOnly`, `SameSite=Strict` behind TLS,
      and its value is a signed token, not a hash of the key.
      Proven at 01:26: the value is `eyJleHAiOjE3OTY5MDk2MjZ9.<sig>` — a signed
      payload, and the key's own SHA-256 starts `9b2d4d05`, so the cookie is not
      a hash of the key. `HttpOnly; SameSite=Strict; Path=/; Max-Age=43200` are
      on both.
      **Bug found and fixed:** `Secure` was `r.TLS != nil`, and a TLS proxy in
      front means this process only sees http, so the public cookie would have
      gone without `Secure`. There is now `--secure-cookies` (and
      `CPAMI_SECURE_COOKIES`) which forces it, for the proxy deployment; the
      local server leaves it off because a browser drops a Secure cookie it got
      over http. Proven: with the flag `HttpOnly; Secure; SameSite=Strict`,
      without it `HttpOnly; SameSite=Strict`.
- [x] **P2.3** No secret in any page, JSON, error or log: a planted key is never
      echoed (issue #12 covers this; re-check on the public host).
      Proven at 01:34 against the live gateway: the management key's first eight
      characters and any `sk-…` pattern appear **0** times in `/`, `/accounts`,
      `/login`, `/api/accounts`, `/api/pulse`, both fragments, two error answers
      (the key planted in a `PATCH` body and in the account path) and
      `/tmp/cpami-dev.log`. The public host cannot be re-checked until P0.1 is
      unblocked; this is the local server the tunnel exposes.
- [x] **P2.4** No account identity in an unauthenticated response: no email, no
      provider count, no quota figure.
      Proven at 01:41: `/`, `/accounts`, `/login`, both fragments, five API
      routes and a 401 body carry **0** email-shaped strings, **0** provider
      names and **0** quota words. (A first pass counted `@media` and `%` in the
      CSS as hits; the scan is now an email regex and the real words.)
- [x] **P2.5** `X-Forwarded-For` is not trusted; the gate uses only the socket.
      Proven at 01:41: `GET /api/accounts` with `X-Forwarded-For: 127.0.0.1` and
      `X-Real-IP: 127.0.0.1` -> `401`; the headers cannot claim loopback.
- [x] **P2.6** The login has a rate limit, and a wrong key costs no gateway call.
      Found at 01:41 (20 attempts in 0s, no 429) and fixed at 01:52: a per-caller
      bucket of 10 a minute keyed on the socket address, never
      `X-Forwarded-For`. Proven on a second server: `401` ten times, then
      `429` with `Retry-After: 60`; another caller is unaffected; the window
      frees after a minute; a wrong key never asks the gateway.
- [x] **P2.7** Security headers on every page: `Content-Security-Policy`,
      `X-Content-Type-Options`, `Referrer-Policy`, `X-Frame-Options`.
      Found at 01:41 (only `nosniff`) and fixed at 02:05: one middleware sets all
      four on every answer, a page, a JSON body and an error alike. The policy is
      `default-src 'none'`, fonts from the two Google hosts, `connect-src 'self'`,
      `form-action 'self'`, `frame-ancestors 'none'`, `base-uri 'none'`; inline
      style and script are allowed because the page keeps both inline.
      `HEAD /login` was `405` and now answers `200` like GET.
      Proven with `curl -I` on `/`, `/login` and `/healthz`, and the dashboard
      still renders with the policy.
- [x] **P2.8** No open redirect on `/login`, and no key in a URL.
      Proven at 01:41: `GET /login?next=https://evil.example` -> `200` with the
      form, and no `Location`; the `next` parameter is not used at all. A key in a
      URL is not read anywhere (P2.3's path test).

## Phase 3 — a full replacement for the gateway panel

- [x] **P3.1** Cooldowns and failure reasons on every account (#15).
      Done at 02:20: `Account.Cooldowns` carries every entry the gateway
      recorded (scope, reason, model, retry_at, remaining_seconds,
      http_status), and the Accounts table lists them under the warning
      (`gpt-6-luna quota, until 2026-12-10T07:38:47Z, 48490s left`). The
      credential-scope one still drives `waiting`/`back_at`.
      **Live proof blocked:** the gateway reports no cooldowns today
      (`claude []`, `codex []`), so the fixture and its tests are the proof until
      a real cooldown happens.
- [x] **P3.2** Routing panel with ETag (#9), priority and weight (#10).
      The strategy is done end to end: `GET|PATCH /api/routing` (#69), and the
      Accounts page control (a select with the three values + Save, reading the
      live `fill-first`). The rest is recorded as unavailable:
      ETag is not on this route (it belongs to the config panel, #11); session
      affinity and failover have no route (`/session-affinity` -> `404`);
      priority and weight are not in the credential list, so #10 is blocked on
      finding where the gateway keeps them.
      A live save is not made: changing the owner's routing unattended is unsafe.
      **Strategy: API done, UI not.** `GET /v0/management/routing/strategy` ->
      `{"strategy":"fill-first"}` (live), and `PUT|PATCH` with
      `{"value": …}` for one of `fill-first`, `round-robin`,
      `weighted-round-robin`. CPAMI's `GET|PATCH /api/routing` is typed, refuses
      an unknown name before any call (`502`), and answers `405` with `Allow`.
      The write is proven on the fixture and **not on the live gateway**, because
      changing the owner's routing unattended is not safe.
      **ETag:** not on this route; a single field, so the conditional write
      belongs to the config panel (#11).
      **Session affinity and failover:** the gateway has no route
      (`/v0/management/session-affinity` -> `404`), so that half of #9 is
      **blocked** on a gateway change.
      **Priority and weight (#10):** the live credential list carries neither
      (`auth-files` has no `priority`/`weight`), so it is **blocked** on finding
      where the gateway keeps them (`internal/credentialweight` exists, but no
      management route exposes it).
      Remaining: a select + save in the Accounts head.
- [x] **P3.3** The allowlisted settings panel (#11).
      **API done, UI not.** Eight fields, each its own gateway route, read live
      (`logging-to-file true`, `usage-statistics-enabled true`, `request-log false`,
      `request-retry 0`, `max-retry-credentials 0`, `max-retry-interval 0`,
      `force-model-prefix false`, `ws-auth true`), with `GET|PATCH /api/settings`.
      An unknown key and a wrong type are `400` before any call; `405` otherwise.
      **ETag/If-Match is blocked:** the gateway has no whole-config route
      (`/v8/management/config` -> `404`), so a write is per-field and
      last-write-wins; a conditional write would need a gateway change.
      The panel is done too: the Accounts page carries a `Settings` section that
      loads the eight fields only when asked (`Load the settings`), one row per
      field (a checkbox for a bool, a number for an int) with its own `Save`, and
      it sits outside the swapped regions so an open panel survives a swap.
      Proven live: clicking load renders **8 rows** with `8 settings.` and the
      right controls (`logging-to-file` checked, `request-retry` 0, `ws-auth`
      checked).
      **Not done:** a live write (it changes the owner's settings unattended); the
      write is proven on the fixture.
- [~] **P3.4** The remaining parity items (#14, #16–#21).
      **#16 blocked:** the gateway has no cooldown reset
      (`/routing/cooldown/reset` -> `404`, `/cooldowns/clear` -> `404`; the only
      reset is `/reset-quota`, a plugin quota reset that wants a plugin
      `auth_index`, and it answers `auth not found` for a credential's).
      **#17 done (read half):** `GET /api/version` -> `v8.1.17`,
      `b2e9927`, `2026-12-06T08:24:28Z`, latest `v8.1.20`, from the gateway's
      own answer headers plus `latest-version`; the footer shows
      `gateway v8.1.17, latest v8.1.20`. The in-flight count has no route
      (`/in-flight` -> `404`), and an update button is not a route CPAMI should
      call.
      **#18 blocked:** no route reaches a provider's usage endpoint
      (`quota/providers` -> `{"providers":[]}`, `quota/fetch` with the claude
      index -> `501 no quota provider available for credential`, `/usage` and
      `/credential/usage` -> `404`, and the source has no such URL).
      **#19 done:** `Account.Requests` and `RequestsWindow` from the newest
      `recent_requests` bucket, shown under the provider name
      (`0 requests in 12:10-12:20` live; a fixture with two buckets takes the
      newest, not the sum).
      **#20 done (provider level):** `GET /api/model-rules` from
      `oauth-excluded-models` -> live `claude 16 excluded`, `codex 15 excluded`,
      shown beside the settings when the panel loads. A per-credential rule and the
      aliases in use do not exist on this gateway (`model-rules` -> `404`,
      `oauth-model-alias` -> `null`).
      **#21 done (read half):** `GET /api/plugins` -> live `enabled false`,
      `dir plugins`, `installed []`, `available 213`, from `plugins` and
      `plugin-store`; the settings panel shows one line. Preferring
      plugin-reported quota stays blocked (`quota/providers` -> `[]`,
      `quota/fetch` -> `501`).
      **P3.4 complete** except #16 and #18, both blocked on a gateway route.

## Phase 4 — the chore handoff (T1), and what blocks it

- [x] **T1: cpami ranks, and `chore global:agents` consumes it.** **Done.**
      `~/.config/chore/global.d/agents.yaml` gained a `cpami-pick` task, and `next`
      asks it whenever no override is set: `cpami next --json` names the ranked
      account, the task maps it to the chore profile whose `type` is its `provider`
      and whose directory exists here, and `next` prints chore's own fields plus
      cpami's `id`. An override stays chore's and wins over any ranking,
      `opencode` stays behind `-- opencode`, and a failed `cpami` is loud rather
      than a silent fall back to a ranking the agents cannot trust.
      ```
      $ chore global:agents:next --effort high
      {"account":"codex-default","id":"codex:chris.alex.thomas@gmail.com"}
      $ chore global:agents:next -- claude
      {"account":"claude-personal","id":"claude:chris.alex.thomas@gmail.com"}
      $ chore global:agents:next --override codex-default
      {"account":"codex-default","override":true}
      ```
      **The mapping is by provider, because email cannot do it:** both gateway
      accounts are `chris.alex.thomas@gmail.com` (`GET /dashboard/api/accounts`),
      so email maps both to one profile.
      **One caveat, and it is chore's own path:** with an override set, `next` uses
      chore's quota lookup, and `claude-personal`'s keychain token expired
      (`expiresAt 1796771985597`, 2026-12-09 00:19), so that path answers
      `HTTP 401`; without an override the ranking comes from cpami and claude
      answers normally.
## Phase 5 — limit which models a key may use

- [ ] **A key may use only some models, so the TV cannot spend Opus.** Chris:
      *"I don't want my TV using opus, it's too expensive, but if the agent
      decides to use it, I have no way to stop it right now."* **Blocked on the
      owner's go-ahead, because it changes the process that serves every agent.**
      - The core's own key list cannot do it: `GET /v0/management/api-keys`
        returns five `name:key` strings with no per-key fields, and
        `GET /v0/management/config` has `plugins: {"enabled": false, "dir":
        "plugins", "configs": {}}`. Upstream [PR
        #7554](https://github.com/router-for-me/CLIProxyAPI/pull/7554) would add
        `access.api-key-model-access`, and it is still open.
      - The binary can load plugins: every management answer carries
        `x-cpa-support-plugin: 1`, and `GET /v0/management/plugin-store` has 213
        entries, including `key-model-access` (per-key model allow and deny, and it
        filters `/v1/models`), `cpa-key-policy`, and `cpa-combo-access`.
      - It needs, on the homelab: the plugin's `.so` in
        `/root/.cli-proxy-api/plugins/` (the PVC), a `plugins:` block in
        `/root/.cli-proxy-api/config.yaml` with `enabled: true` and an
        **allowlist** for the `agent-tv` key (`claude-sonnet-*`, `claude-haiku-*`,
        …) rather than a deny, so it fails closed, and a restart of the pod.
      - **Proof to expect:** `403 model_not_allowed` for that key on
        `claude-opus-*` and `200` on `claude-sonnet-*`, with the catalog under
        `GET /v1/models` no longer listing Opus. The request-time check is the
        boundary; the catalog is ergonomics.
      - **The artifact is prepared and verified this run**, so applying it is a
        copy, not a discovery: `LTbinglingfeng/key-model-access` `v0.2.2`,
        `key-model-access_0.2.2_linux_amd64.zip` 2,183,826 bytes, sha256
        `e3e723d826bf61b22d73dda388876209daa26d5bcec1a4a8fb8b976bddb3a79a`
        (matches its `checksums.txt`), and the zip holds one file,
        `key-model-access.so`, 5,270,024 bytes, `ELF 64-bit LSB shared object,
        x86-64` — the platform the gateway pod runs.
      - **The policy composes, as the owner put it:** *"why not an allowlist and
        then a deny list to limit the scope even more? so the allow list restricts
        the initial scope and then the deny list strips away from the remaining
        list specific items?"* That is exactly the order the plugins apply:
        `allowed_models` narrows the set, `denied_models` subtracts from what
        survived, and if both match, **deny wins**. So the TV can read
        `allowed_models: ["claude-*", "gpt-5*"]` with
        `denied_models: ["*opus*", "*-preview"]`, which keeps working when a new
        cheap model ships. The denylist only removes, though: the fail-closed
        property still comes from the allowlist being present and strict, because a
        name matching neither list is governed by the allowlist.
      - **The realtime/Live caveat does not apply here, and the owner is right:**
        *"I don't think this is a concern for the tv, which has a request ->
        transcription -> model -> response model, it's not got a websocket like
        model."* Every model call in that pipeline is an ordinary HTTP POST that
        the request interceptor sees, so the `403` covers all of them, and the
        `alpha/search`/Codex Live/duplex-WS gap is not part of this decision.
      - **Retried at 23:10, still blocked on the same state:**
        `GET /v0/management/config` -> `plugins: {"enabled": false, "dir":
        "plugins", "configs": {}}`, `GET /v0/management/plugin-store` -> 213
        entries. Nothing has changed since, so no run here applies it.
      - **The management API does write, and the answer is in
        `docs/management-api-v8.md` at `v8.1.17`** — my earlier "writes are
        unproven" was wrong, and so was the 404 I recorded for the cooldown
        reset: those paths were the v8 surface and I was calling `/v0/…`. On the
        live gateway, this run:
        ```
        GET  /v8/management/config                     -> 200
        GET  /v8/management/config/server/server-id     -> 200
        POST /v8/management/routing/cooldown/reset      -> 400 "invalid request body"
        ```
        A `400` is the route existing and refusing an empty body, not a `404`. The
        doc lists `/config` **GET, PUT, PATCH**, `/config.yaml` GET, PUT,
        `/config/<section>/<field>` GET, PUT, PATCH, DELETE,
        `/plugins/store/<id>/install` POST, `/plugins/<id>` DELETE, `/credentials`
        GET, POST, DELETE, `/credentials/status` PATCH, `/credentials/refresh`
        POST, and `/requests/api-call` POST.
      - **So the designated-vs-live model is buildable, not hypothetical:** a
        filter written with `PATCH /v8/management/config` is one request, no pod
        restart, and `GET /v8/management/config` reads back what is live. Pulumi
        declares it, CPAMI diffs and promotes it, and the gateway is only ever the
        live side — which is what the owner asked for: *"a system I can edit, but
        one I can set in stone once I'm happy."*
      - **The v8 config tree, read this run, decides where a filter is written:**
        `GET /v8/management/config` -> top keys `access`, `api-keys`,
        `config-version`, `management`, `oauth`, `observability`, `routing`,
        `server`, with `access.api-keys` holding the same five
        `name:key` entries the legacy view returns. The legacy
        `GET /v0/management/config` is the flat view instead: `plugins:
        {"enabled": false, "dir": "plugins", "configs": {}}` and `api-keys` as a
        list of five. So the write is `PATCH /v8/management/config` against the
        **v8 tree** (`access`), and `plugins` is not a top-level key there —
        which is the one shape still to pin down before writing a policy.
      - **The write path is the plugin's own route, not the config tree** (read
        this run):
        ```
        GET /v8/management/config/access    -> {"api-keys": [...]}  (no plugins)
        GET /v8/management/config/plugins   -> 404 {"error":"not_found"}
        GET /v8/management/plugins          -> {"plugins_enabled":false,"plugins_dir":"plugins","plugins":[]}
        GET /v8/management/plugins/key-model-access          -> 404
        GET /v8/management/plugins/key-model-access/config   -> 404
        ```
        So the v8 config tree has no `plugins` section at all — plugin state is
        its own resource, `POST /v8/management/plugins/store/<id>/install` per the
        doc, and the policy is then written through the installed plugin's own
        management route (the store entry advertises a "Management-key-protected
        settings UI"). Those 404s are the plugin not being installed, not the
        route being absent — which is why the order has to be install, then
        configure, then the keys are filtered.
      - **Why it waits:** it is third-party code loaded into the request path and a
        restart of the gateway all agents use. That is the owner's decision, not a
        scheduled run's.

## Rules for each run

- Take the first unchecked item, in order, and do it.
- While Phase 0 is blocked (a `404` on `/dashboard` and no SSH), a run retries
  the two commands, reports, and **does not commit a repeat**: a new commit is
  only for new evidence or new work. That keeps the history honest instead of
  one "still blocked" commit every 15 minutes.
- A public claim is a `curl` in the same run; never say "should work".
- An item that needs access I do not have is marked **blocked** with the exact
  command tried and its answer, then the next item is taken.
- Commit through a PR on `main`; never push to `main`.
- Every change is an issue first, then a PR that names it.
