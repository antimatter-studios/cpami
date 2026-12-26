# CPAMI

One list of every agent account, with a typed quota, and a recommendation of
which one to use now.

![The accounts page](docs/history/2026-12-09T17-09-19Z-footer-sign-in-after.png)

| | |
|---|---|
| **One list** | Claude, Codex, OpenRouter and OpenScale in one `accounts[]`, each with a quota that says what kind it is. |
| **One word** | `ready`, `closed`, `waiting`, `disabled`, `unreported` or `signed-out`, so a caller never parses a message. |
| **One answer** | `cpami next` says which account to use now, and `--account <id>` overrides it. Nothing is recorded. |
| **One secret** | The gateway's management key. There is no provider key and no CPAMI token. |
| **No throughway** | CPAMI never proxies a model call: agents talk to the gateway directly. |

It runs as a single static binary with no build step, no JavaScript framework
and no database: the page is a Go template, and the only state is a sign-in
session in memory and one OpenScale device token on disk.

CLIProxyAPI stores credentials in two places and answers for them in two shapes:
OAuth logins under `oauth.auth-dir` (rate-limit windows) and API-key upstreams
under `api-keys.*` (a balance, a plan, or nothing). Its own dashboard renders
that as two pages and shows quota only where headers exist. CPAMI joins the two
into one `accounts[]`, keeps the quota as a tagged union, and adds the one
operation the gateway does not have: `next`, which says which account to use now.
`next` only reads the accounts and ranks them. It records nothing.

## Install

`brew install antimatter-studios/tap/cpami` on macOS and Linux. Linux without
Homebrew, Windows, and setting up the management key on each:
[docs/install.md](docs/install.md).

## Run

`cpami` with no arguments prints a short screen: what it is, the commands, where
the config file lives, and whether the gateway and the key are set. It starts
nothing. `cpami serve` runs the dashboard and the HTTP API; a bare flag
(`cpami --dashboard-url …`) still serves, so an older command line keeps working.

```sh
export CPAMI_GATEWAY_URL=https://gateway.example   # the CLIProxyAPI gateway; required, no default
export CPAMI_MANAGEMENT_KEY=...      # gateway /v0/management secret (64 hex, bare); the one secret
export CPAMI_OPENSCALE_LANES=2       # optional, environment only; lanes when the plan does not say, default 2
export CPAMI_OPENSCALE_SESSION=...   # optional, environment only; where the OpenScale sign-in is kept (default openscale.json beside the config file)

go run . --dashboard-url http://127.0.0.1:8099
```

There is no provider key and no CPAMI token. OpenRouter and OpenScale are read
through the gateway, and the management key is also what callers of CPAMI's own
API send. The one thing CPAMI stores is the OpenScale sign-in token, only after
the owner approves it (see [OpenScale sign-in](#openscale-sign-in)).

`cpami --version` (or `-V`) prints `cpami <version> (<commit>, <build date>)`. A build without release flags says `cpami dev (none, unknown)`.

## Config file

The same settings can live in one JSON file, so a laptop does not need a shell
profile full of keys. The file is `$XDG_CONFIG_HOME/cpami/config.json`, else
`~/.config/cpami/config.json` (on Windows `%USERPROFILE%\.config\cpami\config.json`).
`--config-file PATH` or `CPAMI_CONFIG_FILE` points somewhere else. A missing file is fine;
a file that is not valid JSON, or has an unknown key, stops the command with
exit 1 and names the path and line, never a value.

There are exactly three keys:

```json
{
  "gateway-url": "https://gateway.example",
  "management-key": "…",
  "dashboard-url": "http://127.0.0.1:8099"
}
```

| Key | Environment variable | Default | What it is |
|---|---|---|---|
| `gateway-url` | `CPAMI_GATEWAY_URL` | none; required | the CLIProxyAPI gateway CPAMI reads |
| `management-key` | `CPAMI_MANAGEMENT_KEY` | none; required | the gateway's management secret, and the bearer CPAMI's own API asks for; the only secret |
| `dashboard-url` | `CPAMI_DASHBOARD_URL` | `http://127.0.0.1:8099` | where `cpami serve` runs the dashboard; it listens on this URL's host and port |

There is deliberately no default gateway: CPAMI is public, and a built-in
address would publish where someone's gateway lives. A command that needs the
gateway and has no `gateway-url` says how to set one. `dashboard-url` defaults to
this machine only; `http://0.0.0.0:8099` listens on every interface.

`gateway-url` and `dashboard-url` are not secrets. `management-key` is the only
one: `config get` and `config list` show its first four characters and then
stars. A file that still uses an old name (`gateway`, `management_key`, `addr`,
`dashboard`) is refused with the new name. Five keys the file used to accept
(`token`, `openrouter_key`, `openscale_key`, `openscale_lanes`, `claims_file`) are
gone, and a file that still holds one stops the command like any other unknown
key. The OpenScale lane fallback is read from the environment only
(`CPAMI_OPENSCALE_LANES`).

Each setting comes from the first of: the flag (`--gateway-url`, `--dashboard-url`,
`--config-file`), the environment variable, the config file, the default. The
file never overrides the environment, so a deployment that sets only variables
behaves as before.

```sh
cpami config path                      # where the file is, whether or not it exists
cpami config set gateway-url https://gateway.example
cpami config get                       # every key with its value or default and what it is for; the key masked (also: config set)
cpami config list                      # what the file holds, as JSON; the key shows as abcd****
cpami config list --reveal             # the only way to print it
cpami config get gateway-url           # the raw value, one line; exit 1 and "unset: gateway-url" if unset
cpami config unset gateway-url         # exit 0 even when it was not set
```

An unknown key is exit 2, and the error lists the four known ones. `set` writes
atomically (a temporary file, then a rename), so a failure leaves the old file;
the file is mode `0600` in a `0700` directory. `get` and `list` show what the
file holds, not what an environment variable overrides it with. `set` takes the
value as an argument, which a process list shows, so put the management key in
the file with an editor or use the environment.

## HTTP

| Method | Path | Returns |
|---|---|---|
| GET | `/` | the dashboard: the answer, when a blocked account returns, and one compact row per account |
| GET | `/accounts` | the accounts table, with a Manage column (disable or enable, refresh, delete) and an "Add an account" form; see [Writes](#writes) |
| GET | `/fragment?page=dashboard\|accounts` | that page's regions, `Cache-Control: no-store`; the page swaps it in every 20 seconds |
| GET | `/api/accounts` | `{as_of, accounts[]}` |
| GET | `/api/accounts/{id}` | one account |
| PATCH | `/api/accounts/{id}` | `{"disabled": true\|false}`: disable or enable a credential file; returns the account as the gateway now lists it |
| POST | `/api/accounts/{id}/refresh` | ask the gateway to refresh the credential's token; returns the account |
| DELETE | `/api/accounts/{id}?confirm={id}` | delete the credential file; `400` unless `confirm` is the id exactly; `{"id","deleted":true}` |
| GET | `/api/pulse` | `{as_of, buckets[{time,success,failed}], success, failed, requests}`: the last 12 of the gateway's 10-minute buckets summed over every credential, `Cache-Control: no-store`. One read of `auth-files`; `502` with the same shape and an `error` when the gateway cannot be read. The dashboard polls it every 5 seconds |
| GET | `/api/pick?type=claude` | the account to use now, as an account object; `409 {"error":"no usable account"}` when none |
| GET | `/api/next` | the same as `/api/pick` |
| GET | `/healthz` | `ok` |

### Authentication

Every path except `/healthz` and `/login` needs `Authorization: Bearer
<management key>` — the same key CPAMI is configured with (`management_key`) — or
the session cookie the login form sets. There is no second token.

There is no exemption, not even over loopback: a request with no key and no session
is `401` with `WWW-Authenticate: Bearer`, and a browser asking for the page gets
**the login form and nothing else** — no account list, no quota, no signed-out
panel, no page shell. `/healthz` and `/login` are the two paths outside the gate.

CPAMI checks the key against the gateway once (`GET /v0/management/auth-files`,
the call `health` makes) and keeps only the SHA-256 of the verified key in memory;
a later request is accepted when its key hashes to that value. A key that is not
the configured one is refused without calling the gateway. If the gateway cannot
be reached the answer is `503`, which is not remembered, so the next request asks
again. With no management key configured every request but `/healthz` is `401`.
The key is never logged and never written to a response.

The browser session is a cookie signed with the management key:
`base64url({"exp":<unix>}) "." base64url(HMAC-SHA256(key, payload))`, valid for 12
hours, `HttpOnly`, `SameSite=Strict`, `Secure` under TLS. It holds no state on the
server, so a restart does not sign the browser out; changing the key does.

The browser page needs the same header, so a plain browser cannot open it: use a
client or proxy that adds `Authorization`, or `curl -H "Authorization: Bearer $KEY"`.

## The account model

```json
{
  "id": "claude:someone@example.com",
  "provider": "claude",
  "kind": "subscription",            // subscription | api-key
  "source": "gateway",               // every account is read through the gateway
  "quota": { "kind": "window", ... }, // window | credits | plan | unknown
  "usable": false,
  "back_at": "2026-12-09T12:00:00Z",
  "warning": null,
  "capacity": { "lanes_total": 6, "concurrency": { "known": false, "source": "not reported", "reason": "sign in to OpenScale to read the plan" } }
}
```

Beside the typed model every account carries a flat block, with every key always
present (`null` where it does not apply): `account` (the whole id, the same as
`id`), `type` (the provider), `provider`, `usable`, `back_at`, `warning`,
`five_hour`, `seven_day`, `usd`, `plan` and `freshness`.

`back_at` is a timestamp or `null`, never a sentence: when a window resets, or
when the gateway will retry a disabled credential. Every reason in words is the
`warning`:

| `warning` | When | `back_at` |
|---|---|---|
| `disabled` | the account is switched off | the gateway's retry time, if it gives one |
| `out of quota` | a window at 100%, or rejected | the window's `reset_at` |
| `top-up required` | credits at zero | `null` |
| `plan not covering; top-up required` | a plan its balance no longer covers | `null` |
| `rate limit reached; wait for the minute window` | a plan at its per-minute limit | `null` |
| `quota not reported: <reason>` | quota kind `unknown` (`…: not reported` with no reason) | `null` |

A disabled account says `disabled` even when its quota is also unknown; the
reason for that stays in `quota.reason`.

Quota shapes do not get coerced into one number:

- `window` — a resetting percentage (`used_percentage`, `reset_at`). Claude, Codex.
- `credits` — a prepaid balance (`total`, `used`, `remaining`). OpenRouter.
- `plan` — covered, with a per-minute rate limit and N lanes. OpenScale.
- `unknown` — the quota is not reported. Never omitted, and never usable.

`usable` is about quota only, for every kind: a window with room, credits above
zero, a covered plan with rate headroom (one the provider does not report is not
an exhausted one). An `unknown` quota is never usable. Unusable accounts sort after
every usable one. Lanes are capacity, not quota: a plan reports
`capacity.lanes_total` and what the provider says about use. OpenScale says
nothing about use to the gateway's API key, so `concurrency.known` is `false` and
`concurrency.reason` says why (`sign in to OpenScale to read the plan`); once the
owner has signed in, `known` is `true`, `source` is `provider` and `in_use` is the
count. An unknown count is never a zero.

## Adapters

| Adapter | Source | Shape |
|---|---|---|
| gateway | `GET /v0/management/auth-files` | `window` from `Anthropic-Ratelimit-*` and `X-Codex-*` |
| openrouter | the gateway: `GET /v0/management/openai-compatibility`, then `POST /v0/management/api-call` | `credits`, or `unknown` |
| openscale | the gateway: `GET /v0/management/openai-compatibility`, then `POST /v0/management/api-call` for `https://api.openscale.so/api/cli/{balance,limits,usage}` | `plan` + rate limits + usage, or `unknown` |

OpenRouter is read through the gateway and CPAMI never calls `openrouter.ai`. The
gateway keeps it as an OpenAI-compatible provider, so CPAMI finds the credential
and its `auth-index` in `openai-compatibility` (it decodes the name, the disabled
flag, the base URL and the `auth-index`, never the upstream `api-key`). It then
asks the gateway to make two calls for that credential:

```
POST /v0/management/api-call
{"auth_index": "…", "method": "GET", "url": "https://openrouter.ai/api/v1/credits",
 "header": {"Authorization": "Bearer $TOKEN$"}}
```

The gateway swaps `$TOKEN$` for the credential's own token, so CPAMI never holds
it. `/credits` gives the balance and `/key` the daily, weekly and monthly spend.
These are reads of OpenRouter's balance; the gateway's config is not written.
When the gateway cannot resolve the credential (`400 auth credential not found`,
`404` or `501`) the account stays in the list with
`quota: {"kind": "unknown", "reason": "gateway api-call cannot resolve API-key credentials"}`
and `source: "gateway"`, and the list does not fail. When it can, the account
becomes `credits` and the warning goes with no change of shape.

OpenScale is read the same way, so CPAMI holds no OpenScale key and calls no
provider directly. The `openscale` entry in `openai-compatibility` gives the
`auth-index` (name, disabled flag, base URL and `auth-index` are decoded; the
upstream `api-key` is never read), and the gateway makes the three GETs. The
endpoints are the CLI's product API, not the inference API, so the base is the
entry's `base-url` with its `/v1` swapped for `/api/cli`
(`https://api.openscale.so/v1` gives `https://api.openscale.so/api/cli`); an entry
with no `base-url` falls back to `https://api.openscale.so/api/cli`. The lane count
is the number in the plan string (`6 agents`), or `CPAMI_OPENSCALE_LANES` when the
plan names none. With no `openscale` entry, or an entry with no `auth-index`, the
account stays in the list with
`quota: {"kind": "unknown", "reason": "gateway lists no auth_index for the openscale credential"}`
and `source: "gateway"`, like OpenRouter.

### OpenScale sign-in

`/api/cli/plan` is the only place OpenScale says how many lanes are busy, and it
refuses the gateway's API key (`401 login_required`). It wants a device token, so
the owner signs in once, in a browser:

1. `POST /api/openscale/session` asks OpenScale (through the gateway's `api-call`,
   so CPAMI still makes no direct HTTPS call) for a device code. The answer is a
   link and a code: `{"state":"pending","url":"https://app.openscale.so/cli?code=…","code":"FXBZ-RJDW","expires_at":"…"}`.
2. The owner opens the link and approves. CPAMI polls `POST /api/cli/token`, also
   through the gateway, at the interval OpenScale gives, until it answers a token or
   `expiresIn` (10 minutes) passes. The poll token lives in memory only.
3. The token is saved, and the plan is read with it: `GET /api/cli/plan` with a
   literal `Authorization: Bearer <token>` and `X-Opscale-Account: <accountId>`.
   In use is `slots.priority + slots.side`, held to the plan's `prioritySlots`.

If the plan answers `401 login_required`, or nobody has signed in, the count stays
unknown with the reason above. The account keeps its quota, its `usable` and its
warning: a missing sign-in is never a warning and never makes an account unusable.

| Request | Answer |
|---|---|
| `GET /api/openscale/session` | `{"state":"none"}` or `{"state":"signed-in"}` |
| `POST /api/openscale/session` | start: `{"state":"pending","url","code","expires_at"}`; `409` with the same link and code while one is pending |
| `DELETE /api/openscale/session` | forget the token: `{"state":"none"}` |
| `GET /api/openscale/session/status` | `{"state":"none\|pending\|signed-in\|expired\|error","error":"…"}` |

`POST` and `DELETE` are writes, so they need the management key even over
loopback. No answer holds the token, and neither does an error, `-h` or a log.

The token is kept in `openscale.json` beside the config file
(`$XDG_CONFIG_HOME/cpami/`, else `~/.config/cpami/`, on Windows
`%USERPROFILE%\.config\cpami\`), as
`{"token","account_id","email","saved_at"}`. The file is `0600` in a `0700`
directory and is replaced atomically, so a failed save leaves the old one.
`CPAMI_OPENSCALE_SESSION` (environment only) names another path. A missing or empty
file means "not signed in", not an error. The container root is read-only, so a
pod needs `CPAMI_OPENSCALE_SESSION` on a volume it can write to, or it cannot keep
a sign-in.

## Last known quota and staleness

When the provider's usage endpoint fails (HTTP 429, a timeout, an answer that is
not usage), CPAMI keeps the last successful observation for that credential
instead of dropping to an older gateway header or to "not reported". The last
good observation per credential is kept in `$XDG_CACHE_HOME/cpami/quota.json`,
else `~/.cache/cpami/quota.json` (`%LOCALAPPDATA%\cpami\quota.json` on
Windows); `CPAMI_CACHE_FILE` (environment only) names another path. It is
derived data, so it lives in the XDG cache directory, not in the OS tree or
beside the config file — `0600`, replaced atomically, quota figures, timestamps
and the credential handle only, never a token — so it survives a restart and a
throttle.

`freshness.observed_at` is when the value was last live and is never replaced
with now on a failed refresh. `freshness.stale` is `true` while the last refresh
failed, with `freshness.failed_at` and `freshness.last_error`; the panel says
"Last known reading: the refresh failed (…). Last live …" and the account stays
usable from the last known quota, labelled as such. All three are additive: a
gateway header that is newer than the last known observation is still used, and
a reader that ignores the two new fields sees the same `observed_at` as before.

## Next and the routing policy

`cpami next` and `GET /api/pick` (also `GET /api/next`) say which account to use
now, and why. They read every account, keep the usable ones that pass the filter,
then evaluate the declarative routing policy. They record nothing, so the same
quota and policy give the same answer, however often it is asked and from where.

The policy is JSON, inspectable, editable and validated, at
`routing-policy.json` beside the config file (`~/.config/cpami/routing-policy.json`
by default; `--policy FILE` or `CPAMI_ROUTING_POLICY` names another path). A
missing file uses the built-in default. The default makes OpenCode prefer
OpenScale's free `openscale/deepseek-v4.1-flash` plan and skip paid OpenRouter
unless a rule sets `allow_paid` or a caller passes `--allow-paid`; Claude and
Codex choose the usable account with the most remaining quota.

Each rule keyed by workload (`opencode`, `claude`, `codex`, ...) or `default` can
set:

- `allow_providers` / `deny_providers` / `prefer_providers` — narrow, remove or
  order providers (deny wins);
- `paid_providers` and `allow_paid` — the cost guard: a paid provider is rejected
  with `provider openrouter is paid and allow_paid is false` unless allowed;
- `pin` and `exclude_accounts` — choose one account or remove accounts;
- `rank` — `quota` (most remaining quota, the default) or `priority`;
- `model` and `reason` — the model the workload should use and the human-readable
  rationale carried into every decision.

```sh
cpami policy show                       # print the effective policy JSON
cpami policy path                       # where the local policy file lives
cpami policy validate FILE              # validate a policy before using it
cpami next --type opencode --explain    # decision JSON: chosen account, why, and every candidate's criteria
cpami next --type opencode --allow-paid # permit the paid provider for this one pick
cpami next --type claude                # only claude accounts
cpami next --lines / --json             # summary line / account JSON
cpami next --account openscale:account  # explicit override, whatever the policy says
```

The ranking within the policy's preferred providers, best first: most quota left
(a window by lowest used percentage, a plan by rate headroom, credits by share of
balance), larger remaining balance, lower account id. `GET /api/policy` reads the
policy and `PUT /api/policy` validates and saves it; `GET /api/next?explain=true`
returns the decision rather than only the account. `--account` / `?account=`
overrides policy and filter for that call. `pick` is an alias of `next`.

When nothing is usable `cpami next` exits `3` with nothing on stdout, so
`$(cpami next)` is empty, and writes `no usable account` to stderr with a line for
each account the filter allows and why it cannot take work; when the cost guard
is the reason it names `--allow-paid` and the policy field. Over HTTP it is
`409 {"error":"no usable account"}` (or the decision JSON with `?explain=true`).

### Native gateway load balancing

`next` is a recommendation for callers such as `chore global.agents.next`; it
does not dispatch requests. The actual request-level spreading and stickiness
are CLIProxyAPI's own: `routing.strategy` (`fill-first`, `round-robin`,
`weighted-round-robin`) and `routing.session-affinity` (sticky sessions, TTL,
rebind policy). CPAMI exposes the strategy natively without editing config:
the Accounts page's Routing select, `GET/PATCH /api/routing`, and
`cpami routing show|set STRATEGY`. Session affinity and per-credential weights
live in the gateway config (`routing.session-affinity`, `weight` on a
credential), managed by the homelab pipeline; CPAMI never rewrites that file.

## Writes

CPAMI reads the gateway, and it writes to a credential only when asked. What it
writes:

- **Enable or disable a credential file**, **refresh** its token, and **delete**
  it: the three routes above, on the Accounts page and over HTTP.
- **A sign-in**: a Claude or Codex login, from a signed-out account or from "Add
  an account", and an OpenScale device approval.

What it never writes: the gateway's config, a provider key, or a token. An
OpenRouter or OpenScale account comes from the gateway's config, not from a
credential file, so all three account routes answer `501` for it. The gateway
exchanges a sign-in code and keeps the credential; CPAMI keeps only its own
OpenScale device token.

Each of the three routes:

- Resolves the id from a fresh read of the gateway's credential list. The id holds
  a colon and an address, so the path segment is decoded and then only compared
  with that list; the file name sent to the gateway is the list's own, never part of
  the request. An id that names no file is `404`.
- Makes one gateway call, `PATCH /v8/management/credentials/status`,
  `POST /v8/management/credentials/refresh` or
  `DELETE /v8/management/credentials?name=`. A gateway without the v8 route (`404`
  with no error body) is asked the v0 one, `/v0/management/auth-files/status`,
  `/refresh` or `?name=`, once. A `404` that carries an error is the gateway's
  answer and is not retried.
- Reads the account again and returns it, so a caller needs no second request. A
  delete returns `{"id","deleted":true}`.
- Answers `405` with `Allow` for any other method, `501` for an API-key account,
  and `502` with the gateway's short message when the gateway refuses or cannot be
  asked (a refused key says so in words). The management key is never in an answer.
- Needs the management key or a session, even over loopback. A request a browser
  marks as cross-site (`Sec-Fetch-Site`, or an `Origin` that is not the page's own)
  is `403`, and `PATCH` needs a JSON body of exactly `{"disabled": true|false}`.

They follow the same rules as every write CPAMI may add: the one management key,
method-restricted routes, and no unauthenticated path, not even over loopback.

## Deploy

`deploy/Dockerfile` builds a static binary into `scratch`: the binary is the only
file, with no CA bundle, no shell and no user database. The image runs
`cpami serve`. `deploy/cpami.yaml` is a Deployment and Service in the
`ai-gateway` namespace:

- The management key and the gateway URL come from the `cpami-config` Secret,
  mounted as the config file at `/etc/cpami/config.json` (`CPAMI_CONFIG_FILE`). There
  is no `CPAMI_TOKEN`: the management key is the bearer for callers too.
- There is no CA bundle, because the image has none and CPAMI's one outbound
  call goes to the in-cluster plain-HTTP Service (`gateway` must be
  `http://…svc.cluster.local:<port>`, never the `https://` ingress name). An
  HTTPS gateway would need a ConfigMap bundle and `SSL_CERT_FILE`.
- The root filesystem is read-only; the one writable mount is an `emptyDir` at
  `/state` for the OpenScale device token (`CPAMI_OPENSCALE_SESSION`). It is
  lost with the pod, which costs one approval; a PVC keeps it.
- One replica is enough, and the login session no longer needs it: the session
  cookie is signed with the management key, so any replica or a restart accepts
  it. Only the verified key hash is per process, and it costs one gateway call.
- The container sets `runAsNonRoot: false` on purpose: a `scratch` image has no
  `/etc/passwd`, so there is no user to name and the binary runs as root. It keeps
  `allowPrivilegeEscalation: false`, `readOnlyRootFilesystem: true` and
  `capabilities: {drop: ["ALL"]}`.

It never writes the gateway's config, and changes a credential only when asked
(see [Writes](#writes)).

```sh
docker build -f deploy/Dockerfile -t registry.example/cpami:dev .
kubectl -n ai-gateway apply -f deploy/cpami.yaml
```

## Smoke

`tools/smoke` checks a running server end to end: the two open paths, every
protected route (22 paths and methods) without a session, a forged cookie, a
spoofed `X-Forwarded-For`, a wrong key, the login and its cookie, the pages, both
fragments, every read, the `/api/accounts` and `/api/pulse` shapes, and the four
security headers. The key comes from `CPAMI_MANAGEMENT_KEY`, never an argument.

```sh
CPAMI_MANAGEMENT_KEY=… go run ./tools/smoke                  # http://127.0.0.1:8099
CPAMI_MANAGEMENT_KEY=… go run ./tools/smoke -base https://…   # a deployment
```

It exits 1 on any failure and 2 on a bad invocation.

## Release

A tag `vX.Y.Z` is the release: `git-changelog` refuses a tag whose
`CHANGELOG.md` section is missing, and the same extraction writes the release
body, so the gate and the published notes cannot disagree.

`.goreleaser.yaml` builds `cpami` for linux, darwin and windows on amd64 and
arm64 (`CGO_ENABLED=0`, `-trimpath`), and stamps `main.version`, `main.commit`
and `main.date`. It makes one archive per target (`.tar.gz`, `.zip` on Windows
with `cpami.exe`), `checksums.txt`, an SBOM per archive, and a build-provenance
attestation per archive. The Homebrew formula is not written here: the tap
`antimatter-studios/homebrew-tap` pulls each release, checks the checksums and the
attestation, and keeps `Formula/cpami.rb` (`brew install antimatter-studios/tap/cpami`). `goreleaser check` validates it;
`goreleaser release --snapshot --clean` builds locally and publishes nothing.

The repository is `antimatter-studios/cpami`. `main` is protected: a pull request
is required, linear history is enforced, force-push and deletion are refused, and
the `CI` check must pass. `github-guard` installs the client-side walls for that
(`bash ~/.claude/skills/github-guard/install.sh .`), so a merge commit or a push
straight to `main` is refused before it leaves the machine.
