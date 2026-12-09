# Gateway management parity

What the CLIProxyAPI gateway's own management software can do, what CPAMI can do
today, and what CPAMI should pick up, defer or skip.

## How to read this

CPAMI is a management interface over the gateway. It reads accounts, and it
writes through the gateway's management API: it is not a second store of
credentials, quotas or config. The model this document judges against:

- One secret: the gateway's management key. No second token, no per-user login.
- Writes are in scope. Each one is a method-restricted route (`POST`, `PATCH`,
  `PUT` or `DELETE`, `405` for any other method), needs the management key even
  over loopback, and never echoes a secret.
- No state beyond one OpenScale device token. No claims, leases, queues, database
  or scheduler.
- CPAMI makes no model call and proxies no inference. Agents talk to the gateway
  directly. Every outbound call goes to the gateway.
- The page answers three questions first: which account can take work now, when a
  blocked one returns, how fast each quota is spending. Management panels come
  after that.

Evidence is tagged where it matters: **[live]** a GET against the running
gateway, **[src]** the gateway source at `/tmp/cpa-src`, **[ui]** the shipped
management panel (`management.html`, downloaded from the running gateway and read
as text, never executed).

## Method and limits

| Item | Value |
|---|---|
| Running gateway | `v8.1.17`, commit `b2e9927`, built 2026-12-06 (from the `X-CPA-VERSION`, `X-CPA-COMMIT`, `X-CPA-BUILD-DATE` response headers) |
| Latest release the gateway reports | `v8.1.19` (`GET /v8/management/server/latest-version`) |
| Source checkout read | `/tmp/cpa-src`, commit `4b6f627`, 2026-12-07, which is newer than the running build (`b2e9927`, 2026-12-06). I did not count the commits between them. A route that is in the source but was not probed may be absent on the running gateway |
| Management panel | A single 4 MB `management.html`, fetched by the gateway from a separate repository (`remote-management.panel-github-repository`), so it is not in the gateway source tree. Its version was not determined |
| Panel screens read | Eleven sidebar entries, read from the English locale and from the API paths the bundle calls. The panel calls only `/v8/management/...` |

What I could not determine is listed at the end.

## 1. Capability inventory

Legend for **R/W**: R is a read, W is a write, W! is a write that cannot be undone
or that spends something, R* is a `GET` with a side effect or a secret in the body
(see [Hazards](#gateway-reads-that-mutate-or-leak)).

`v8` paths are under `/v8/management`, `v0` paths under `/v0/management`. Where
both exist the v8 path is shown first. The panel uses v8 only.

### A. Credentials and auth files

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| List credentials with status | v8 `GET /credentials`, v0 `GET /auth-files` (`?name=`, `?auth_index=`, `?page=&page_size=`) | Auth Files, Dashboard "Credential status" | One entry per credential: `status`, `status_message`, `disabled`, `unavailable`, `cooldowns[]`, `quota.signals`, `model_quotas`, `recent_requests[]`, `success`/`failed` counts, `last_refresh`, `source` [live] | R |
| Enable or disable | v8 `PATCH /credentials/status` `{name\|auth_index, disabled}` | Auth Files | Takes a credential in or out of rotation. No expiry [src] | W |
| Edit routing fields | v8 `PATCH /credentials/fields` `{name, priority, weight, prefix, note, proxy_url, headers, excluded_models, model_aliases, request_retry, websockets, disable_cooling}` | Auth Files, Routing | Per-credential knobs. File-backed credentials only; config-sourced ones return `404` [src] | W |
| Force a token refresh | v8 `POST /credentials/refresh` `{name\|auth_index\|all}` | Auth Files | Refreshes one or all OAuth tokens now [src] | W |
| Verify a credential | v8 `POST /credentials/verify` `{name, model?}` | Auth Files, OAuth Login | Runs a pinned one-token inference through the credential. Spends upstream quota [src] | W! |
| Models a credential serves | v8 `GET /credentials/models`, v0 `GET /auth-files/models?name=` | Auth Files | The model list for one credential [live: `200`, empty for an unknown name] | R |
| Upload a credential file | v8 `POST /credentials` (multipart or raw JSON), v8 `POST /oauth/import?provider=vertex` | Auth Files, Vertex JSON Login | Adds a token file, or imports a Vertex service-account key | W |
| Delete a credential | v8 `DELETE /credentials?name=` or all | Auth Files | Removes the file and its token | W! |
| Download a credential file | v8 `GET /credentials/download?name=` | Auth Files | Returns the whole token JSON | R* |

### B. OAuth and re-login

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Start a login | v8 `GET\|POST /oauth/auth-url?provider=` (`claude`, `codex`, `antigravity`, `kimi`, `kimi-ai`, `xai`, `devin`, `copilot`, `meta`, plugin id); `name`/`auth_index` target an existing credential; `verify:true` opts into a post-login inference. v0 has one `GET /<provider>-auth-url` per provider | OAuth Login | Returns an authorization URL and a `state`. A `GET` starts a flow | W (flow) |
| Poll a login | v8 `GET /oauth/status?state=`, v0 `GET /get-auth-status` | OAuth Login | `wait`, `ok` or `error` | R |
| Submit a pasted callback | v8 `GET\|POST /oauth/callback` (`provider`, `state`, `code`, `redirect_url`) | OAuth Login | Remote-browser mode: paste the final redirect URL. No management key needed, state is the proof | W |
| Cancel a login | v8 `DELETE /oauth/session?state=` | OAuth Login | Drops a pending session | W |
| Bind Sign in with ChatGPT | v8 `POST /oauth/siwc/bind`, `GET /oauth/siwc/status` | OAuth Login, "Bind SIWC" | Adds a second credential partition to a Codex login | W / R |
| Renewal and recovery state | fields on `GET /credentials`: `requires_sign_in`, `renewal_state`, `recovery_stage`, `refresh_error`, `next_action`, `recovery_hint` | Auth Files | Says which credential needs a person to sign in again [src] | R |
| Login proxy for new logins | panel-side toggle that sends the login through a proxy | OAuth Login | Client behaviour, not a gateway route [ui] | W |

### C. Provider keys and upstreams

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Upstream API keys per provider | v0 `GET\|PUT\|PATCH\|DELETE` on `/gemini-api-key`, `/claude-api-key`, `/codex-api-key`, `/xai-api-key`, `/meta-api-key`, `/vertex-api-key`, `/interactions-api-key`; v8 `/config/api-keys/<provider>` | AI Providers | Lists and edits the provider keys the gateway holds. Reads return the keys in clear | R* / W |
| OpenAI-compatible upstreams | v0 `GET\|PUT\|PATCH\|DELETE /openai-compatibility` (`name`, `base-url`, `api-key-entries`, `models`, `priority`, `prefix`, `disabled`, `headers`, `request-retry`) | AI Providers | OpenRouter and OpenScale live here [live: 2 entries] | R* / W |
| Shared provider settings | v8 `/config/upstream/<provider>` | AI Providers | Per-provider shared settings [doc] | R / W |
| Client access keys | v0 `GET\|PUT\|PATCH\|DELETE /api-keys`, v8 `/config/access/api-keys` | Config Panel, Quick Start | The keys agents present to the gateway. Reads return them in clear [live: 5 keys] | R* / W |
| Usage by upstream key | v8 `GET /observability/usage/api-keys`, v0 `GET /api-key-usage` | Dashboard, AI Providers | Per-key success and failure with the last 20 requests [live] | R* |
| Arbitrary upstream call | v8 `POST /requests/api-call` `{auth_index, method, url, header, data}`; `$TOKEN$` is replaced with the credential's token | Quota Management | The one door CPAMI already uses. The panel uses it for provider quota (section I) | W (call) |

### D. Config

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Read whole config | v8 `GET /config` and `/config.yaml`, v0 `GET /config` and `/config.yaml` | Config Panel | Returns the config. v8 returns a strong `ETag` of the stored bytes [live: `ETag` present on `/v8/management/config/routing`, absent on v0] | R* |
| Replace or merge config | v8 `PUT\|PATCH /config`, `PUT /config.yaml`, v0 `PUT /config.yaml` | Config Panel (YAML editor) | Whole-file write. `If-Match` guards lost updates (`412` stale, `409` raced) [src] | W! |
| Read or write one path | v8 `GET\|PUT\|PATCH\|DELETE /config/<section>/<field>` | Config Panel, Routing, Basic settings | Typed per-field access in the v8 tree, comments preserved [src] | R / W |
| Flat v0 setters | v0 `/debug`, `/logging-to-file`, `/logs-max-total-size-mb`, `/error-logs-max-files`, `/usage-statistics-enabled`, `/proxy-url`, `/request-log`, `/ws-auth`, `/force-model-prefix`, `/request-retry`, `/max-retry-credentials`, `/max-retry-interval`, `/quota-exceeded/*` | Config Panel | One endpoint per scalar. All answered `200` on a read [live] | R / W |
| Config revision and identity | v8 `GET /server/server-id`; header `X-CPA-SERVER-ID` | Management Center Info | The deployment UUID [live] | R |
| Sensitive-text replacement | config section, edited in the panel | Config Panel | Literal and regex replacements applied to traffic [ui] | W |

### E. Logs and usage

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Application log | v8 `GET /observability/logs` (`?limit=&cursor=&after=`), v0 `GET /logs` | Logs Viewer | Tails `main.log`. Needs `logging-to-file` [live: `200`, cursor and line-count keys] | R |
| Clear logs | v8 `DELETE /observability/logs` | Logs Viewer | Deletes rotated files and truncates the active one | W! |
| Error request logs | v8 `GET /observability/logs/errors`, `GET /observability/logs/errors/{name}`, `GET /observability/logs/requests/{id}` | Logs Viewer | Lists and downloads request logs that failed. Files are named by request id [live: 10 files] | R |
| Usage events | v8 `GET /observability/usage/queue?count=`, v0 `GET /usage-queue` | none (Redis-style consumer) | **Pops** the oldest events. Each carries `auth_index`, `model`, token counts, latency, `client_ip`, `api_key` [src, live] | R* (destructive) |
| In-flight requests | v8 `GET /observability/requests/in-flight` | Dashboard | `{in_flight, oldest_started_at, by_provider{}}` [live: `200`] | R |
| Request log toggle, usage statistics toggle | v0 `/request-log`, `/usage-statistics-enabled` | Basic settings | Switches | R / W |
| Dashboard traffic | the panel calls `usage/api-keys` and `credentials`; the screen shows 10-minute request buckets, success rate, fleet by provider and credential health (how the buckets are computed is inferred from the strings) [ui] | Dashboard | Request volume, success rate, fleet by provider, credential health | R* |

### F. Models

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Model catalog per channel | v8 `GET /routing/model-definitions/{channel}`, v0 `GET /model-definitions/{channel}` | Management Center Info "Available Models" | Static catalog with context length, thinking range, modalities [live: 20 Claude models] | R |
| Refresh the catalog | v8 `POST /models/refresh`, `POST /routing/model-definitions/refresh` | Management Center Info | Pulls the shared catalog now | W |
| Excluded models per provider | v0 `/oauth-excluded-models`, v8 `/config/oauth/excluded-models` | Routing "Model rules" | Wildcard rules that hide models from a provider [live: Claude 16 rules, Codex 15] | R / W |
| Model aliases per provider | v0 `/oauth-model-alias`, v8 `/config/oauth/model-alias` | Routing "OAuth Model Aliases" | Renames or forks a model name [live: unset] | R / W |
| Request-scoped error rules | v0 `/oauth-request-scoped-errors` | Config Panel | Rules that classify an upstream error as the request's fault, not the account's [live: unset] | R / W |
| Force model prefix | v0 `/force-model-prefix` | Config Panel | Requires `prefix/model` names | R / W |

### G. Cooldowns and routing

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Routing strategy and session affinity | v8 `GET\|PUT\|PATCH /config/routing`, v0 `/routing/strategy` (`round-robin`, `weighted-round-robin`, `fill-first`) | Routing "Gateway policy" | How a tier shares requests [live: `{session-affinity, strategy}`] | R / W |
| Failover | v0 `/request-retry`, `/max-retry-credentials`, `/max-retry-interval` | Routing "Failover" | Extra rounds, credentials tried per round, wait [live] | R / W |
| Priority tiers and weights | `priority` and `weight` fields (credentials: `PATCH /credentials/fields`; upstreams: `PATCH /openai-compatibility`) | Routing | Tiers and the weights inside a tier | W |
| Cooldown view | `cooldowns[]` on each credential: `{scope: credential\|model, model_key, reason, retry_at, remaining_seconds, backoff_level, http_status}` [live: a Codex credential had one credential-scope and one model-scope cooldown] | Auth Files, Quota Management "Recovers first" | Why a credential cannot take work and when it returns | R |
| Reset cooldown | v8 `POST /routing/cooldown/reset` `{auth_index}`, v0 `POST /reset-quota` | Quota Management | Clears quota and cooldown state for one credential, so the gateway routes to it again | W |
| Release session affinity | v8 `DELETE /routing/session-affinity?session_id=\|auth_index=\|name=` | none found in the panel | Frees sticky bindings without a restart. `removed` count in the answer [src] | W |
| Quota-exceeded behaviour | v0 `/quota-exceeded/switch-project`, `/switch-preview-model` | Config Panel | What to do on quota exhaustion | R / W |
| Cooldown persistence and disable | config `disable-cooling`, `save-cooldown-status`, `transient-error-cooldown-seconds` | Config Panel | Whether cooldowns happen at all and survive restart [live: present in `GET /config`] | R / W |

### H. Server and plugins

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Version | headers `X-CPA-VERSION`, `X-CPA-COMMIT`, `X-CPA-BUILD-DATE`; v8 `GET /server/latest-version` | Dashboard "Server version", Management Center Info | Running and newest release [live] | R |
| Control panel update | gateway side: auto-updater fetches `management.html` every 3 hours | none | Not a management route [src] | n/a |
| Plugin list | v8 `GET /plugins`, v0 `GET /plugins` | Plugins | Installed plugins [live: none installed] | R |
| Plugin store | v8 `GET /plugins/store` (`?refresh=true`), v0 `GET /plugin-store` | Plugins "Store" | 213 plugins from one source, with install and update state [live] | R |
| Install, update, delete a plugin | v8 `POST /plugins/store/{id}/install`, `DELETE /plugins/{id}` | Plugins | Installs third-party code that "runs with full backend access" (the panel's own banner) | W! |
| Enable, configure a plugin | v0 only: `PATCH /plugins/{id}/enabled`, `GET\|PUT\|PATCH /plugins/{id}/config`. v8 has no route for these [src] | Plugins | Per-plugin switches and config | R / W |
| Plugin-defined routes | any `/v0/management/...` path a plugin declares | Plugins (plugin pages) | Extension point | varies |

### I. Quota

| Capability | Routes | Panel screen | What it does | R/W |
|---|---|---|---|---|
| Header-derived quota | `quota.signals` and `model_quotas[model].signals` on `GET /credentials` (`Anthropic-Ratelimit-Unified-*`, `X-Codex-*`) [live] | Auth Files | Rate-limit headers the gateway saw on the last response. Stale until a request happens | R |
| Provider usage endpoints, fetched by the browser | `POST /requests/api-call` to `api.anthropic.com/api/oauth/usage` and `/api/oauth/profile`, `chatgpt.com/backend-api/wham/usage`, `/subscriptions`, `/wham/rate-limit-reset-credits`, `api.kimi.com` and `api.kimi.ai` `/coding/v1/usages`, `cli-chat-proxy.grok.com/v1/billing` and `/v1/user` | Quota Management, one card layout per provider (Claude, Codex, Antigravity, Kimi, xAI, Devin, Meta, Copilot) [ui] | The panel's richer quota: every window, per-model windows, extra usage, plan, credits | R |
| Banked resets | Codex: `POST chatgpt.com/backend-api/wham/rate-limit-reset-credits/consume` through `api-call`. Claude: strings only ("Banked resets", weekly, 5-hour, full, Fable) [ui] | Quota Management | Spends a limited reset grant to clear a usage window now | W! |
| Quota provider plugins | v0 `GET /quota/providers`, `POST /quota/fetch`, `POST /quota/reset`, `GET\|POST\|DELETE /plugins/{id}/quota` | Quota Management ("Plugin Auth Files") | Lets a plugin report quota for a provider the gateway cannot. `501` when no provider [src; live: providers list is empty] | R / W |
| Switch project, preview model | v0 `/quota-exceeded/*` | Config Panel | See G | R / W |

### J. Panel-only behaviour (no gateway route)

Language, theme, card layout, sidebar, notifications, "clear local login data",
and the first-run "Quick Start" page (a sponsor setup link). These are the panel's
own client state. None belongs in CPAMI.

### Gateway reads that mutate or leak

These matter because CPAMI must never call them the way the panel does.

| Route | Problem |
|---|---|
| `GET /v8/management/observability/usage/queue` and v0 `GET /usage-queue` | **Pops** events (`redisqueue.PopOldest`, default `count=1`). One probe consumed one usage record. Never call it for display; any other consumer of the queue loses the events. The body also carries `client_ip`, an access-token hash and the upstream `api_key` |
| `GET /v8/management/observability/usage/api-keys` and v0 `GET /api-key-usage` | The map is keyed by `<base-url>\|<upstream API key>`, so the raw provider keys are JSON object keys [live] |
| `GET /v0/management/config`, `GET /api-keys`, `GET /v8/management/config/access/api-keys` | Return the client access keys in clear [live] |
| `GET /openai-compatibility`, `GET /*-api-key` | `api-key-entries` carry the upstream key in clear. CPAMI already decodes everything but that field |
| `GET /auth-files/download` | The whole credential JSON, tokens included |
| `GET /*-auth-url`, `GET /v8/management/oauth/auth-url`, `GET /oauth-callback` | Start an OAuth flow or write a callback. Not probed |
| `GET /logs`, `GET /observability/logs/requests/{id}` | May contain request content. Probed with `limit=1`, shape only |

## 2. Comparison with CPAMI

Today CPAMI's outbound calls to the gateway are `GET /v0/management/auth-files`,
`GET /v0/management/openai-compatibility`, `POST /v0/management/api-call`, and the
OAuth calls (`GET /v0/management/anthropic-auth-url`, `codex-auth-url`, or v8
`oauth/auth-url`, `oauth/status`, `oauth/callback`, `oauth/session`). Nothing
else. CPAMI does not read `cooldowns[]`, `recent_requests`, `status_message`,
`model_quotas` or the in-flight count, although `auth-files` already returns them.

"Has" means CPAMI does it today. "Partial" means CPAMI shows or does a subset.
"Lacks" means it does neither.

| Capability | CPAMI | CPAMI route or command |
|---|---|---|
| One account list across providers | Has (the gateway panel has two pages) | `GET /api/accounts`, `GET /api/accounts/{id}`, `cpami account list` |
| Header-derived window quota (Claude, Codex) | Has | `quota.kind = window` in `/api/accounts` |
| Credits quota (OpenRouter), plan quota (OpenScale) | Has, through `api-call` | `quota.kind = credits \| plan` |
| Provider usage endpoints (Claude oauth usage, Codex wham usage, Kimi, xAI) | Lacks. CPAMI reads only headers for subscriptions, so a window is stale until a request happens and per-model windows and extra usage are missing | none |
| Status word and return time | Partial. `status` and `back_at` come from quota only, not from `cooldowns[]` | `status`, `back_at`, `warning` |
| Cooldown list with scope and reason | Lacks | none |
| Recommendation of the account to use now | Has (the gateway has no such answer) | `GET /api/pick`, `GET /api/next`, `cpami next` |
| What the gateway would pick | Lacks. `next` ranks by quota left and ignores `priority`, `weight` and `strategy` | none |
| Credential status, refresh error, sign-in-needed flag | Partial. `signed-out` is derived; `refresh_error`, `renewal_state`, `status_message` are not shown | `status = signed-out` |
| Re-login Claude or Codex | Has | `POST /api/auth/start`, `GET /api/auth/status`, `POST /api/auth/callback`, `DELETE /api/auth/session` |
| Add a new account (Claude or Codex) | Has. "Add an account" on `/accounts` starts the same flow with a provider and no account target | same routes |
| Login for Antigravity, Kimi, xAI, Devin, Copilot, Meta, plugin providers | Lacks | none |
| SIWC bind | Lacks | none |
| OpenScale device sign-in | Has (CPAMI-only; the gateway has nothing like it) | `/api/openscale/session*` |
| Enable or disable an account | Has, for a credential file. An API-key account (OpenRouter, OpenScale) is `501`: it lives in the gateway config, which CPAMI never writes | `PATCH /api/accounts/{id}` `{"disabled": true\|false}` |
| Delete a credential | Has, with `?confirm=<id>` | `DELETE /api/accounts/{id}?confirm={id}` |
| Reset a cooldown | Lacks | none |
| Refresh a token | Has, for a credential file | `POST /api/accounts/{id}/refresh` |
| Verify a credential | Lacks | none |
| Per-account priority, weight, prefix, note, proxy | Lacks | none |
| Routing strategy, session affinity, failover | Lacks | none |
| Release session affinity | Lacks | none |
| Excluded models, model aliases | Lacks | none |
| Model catalog | Lacks | none |
| Provider keys: list, add, rotate, delete | Lacks, by design so far (no provider key) | none |
| OpenAI-compatible upstreams: add, edit, disable | Lacks | none |
| Client access keys: list, create, revoke | Lacks | none |
| Whole-config view and edit | Lacks | CPAMI's own config only: `cpami config path\|list\|get\|set\|unset` |
| Per-field gateway settings (debug, logging, retry, proxy, quota-exceeded) | Lacks | none |
| Application and error logs | Lacks | none |
| Usage and request counts per account | Lacks (`recent_requests` unused) | none |
| In-flight requests | Lacks | none |
| Gateway version and update check | Lacks. `cpami health` checks the key only | `cpami health`, `cpami --version` (CPAMI's own) |
| Plugins: list, enable, configure, install | Lacks | none |
| Quota provider plugins | Lacks | none |
| Banked resets | Lacks | none |
| Upload or download credential files, Vertex import | Lacks | none |
| Sensitive-text replacement | Lacks | none |
| Dashboard in a browser, with a key | Has | `GET /`, `GET /fragment`, `POST /login`, `POST /logout` |
| Health probe | Has | `GET /healthz`, `cpami health` |
| Own settings file | Has (CPAMI-only) | `cpami config ...` |

## 3. Proposal

### Rules for every write

These keep CPAMI a thin layer on one key, and they apply to every item below.

1. **Typed routes, never a passthrough.** No `/api/gateway/*` that forwards any
   path. A generic proxy would make CPAMI a second console and a
   confused deputy: anyone with the one key could reach every gateway route,
   including plugin install and config replace. Each write is a named route with a
   closed body.
2. **Resolve ids in CPAMI.** An account id (`claude:alice@example.com`) maps to
   the gateway's `name` or `auth_index`. The caller never sees the gateway handle.
3. **Optimistic concurrency for config.** The gateway's v8 `ETag` and `If-Match`
   are the only guard. CPAMI passes the `ETag` out on `GET` and requires
   `If-Match` on `PATCH`, and maps `412` and `409` to `412` and `409`.
4. **No history in CPAMI.** Every write returns the new typed object and the
   `previous` value, so a client can undo by sending `previous` back. CPAMI keeps
   no audit log and no undo stack; that would be state. The gateway's own log is
   the record.
5. **Redact on the way out.** Client keys and upstream keys are never returned.
   CPAMI returns `{"has_key": true}` and a name, never a prefix or suffix.
6. **Destructive means confirmed.** `DELETE` of a credential and any action that
   spends something requires `?confirm=<account id>` and refuses without it.
   `?dry_run=1` on a composed write returns the gateway calls it would make and
   makes none.
7. **Same gate as reads.** Management key, `401` with `WWW-Authenticate`, loopback
   exempts reads only.
8. **CLI noun.** `cpami config` already means CPAMI's own settings. Gateway
   settings use `cpami gateway get|set`, accounts use `cpami account ...`.

### Pick up

Costs are rough engineering hours including tests and the panel, not review time.

#### 1. Cooldowns and failure reasons on every account (read)

- **Why it fits.** It is question two ("when does a blocked one return") answered
  with the gateway's own data. CPAMI derives `back_at` from quota headers only.
  A live Codex credential had a credential-scope cooldown and a model-scope
  cooldown with `http_status: 429`, and a `status_message` of `usage_limit_reached`;
  CPAMI cannot show that today.
- **Gateway route.** `GET /v0/management/auth-files`, already called. Fields:
  `cooldowns[]`, `status_message`, `unavailable`, `refresh_error`, `renewal_state`.
- **CPAMI shape.** Add `cooldowns[]` to the account object on `GET /api/accounts`
  and `{id}`. `back_at` becomes the credential-scope `retry_at` if present, else the
  earliest model-scope `retry_at` for a model the owner cares about, else the quota
  reset. Show the reason as the `warning`. One row of chips under the dial.
- **Composes.** Reads one gateway call; no new outbound call.
- **Missing at the gateway.** Nothing.
- **Cost.** 3 to 4 h.

#### 2. Enable, disable, reset cooldown, refresh (writes on one account)

**Built (issue 4):** enable or disable, refresh, delete, and add an account, as
`PATCH`, `POST .../refresh` and `DELETE` on `/api/accounts/{id}` and the Manage
column on `/accounts`. They resolve the id from the same `auth-files` list the page
reads, which carries `name` and `auth_index`, and send the file `name`, falling back
to the v0 `auth-files` routes when v8 answers a bare `404`. Config-sourced accounts
answer `501`. **Not built:** reset cooldown, and the CLI verbs.

- **Why it fits.** These are the weekly account actions, and each is one gateway
  call on a credential CPAMI already lists.
- **Gateway routes.**
  - Disable: `PATCH /v8/management/credentials/status` `{name, disabled}`.
  - Reset cooldown: `POST /v8/management/routing/cooldown/reset` `{auth_index}`.
  - Refresh: `POST /v8/management/credentials/refresh` `{auth_index}`.
- **CPAMI routes.**
  - `PATCH /api/accounts/{id}` `{"disabled": true}`
  - `POST /api/accounts/{id}/cooldown/reset`
  - `POST /api/accounts/{id}/refresh`
- **Surface.** Buttons in the account panel's footer; `cpami account disable|enable|reset|refresh <id>`.
- **Composes.** Yes. Each action reads the list first to resolve the handle and
  to check the guard, calls the gateway once, then re-reads the account and
  returns it. Reset is guarded: CPAMI refuses (`409`) when the quota says the
  window is closed, unless `?force=1`, because clearing a real provider limit
  only sends traffic into a `429`. The gateway has no such guard.
- **Missing at the gateway.** Disable has no expiry (see "Missing gateway
  functionality"). For config-sourced upstreams (OpenRouter, OpenScale) the
  disable path is `PATCH /v0/management/openai-compatibility` with
  `disabled`; I read the field in the handler but did not confirm that
  `credentials/status` accepts them, so those accounts need a one-line check
  before this ships.
- **Cost.** 5 to 7 h for all four, including the footer buttons and the CLI.

#### 3. Routing panel (strategy, session affinity, failover)

- **Why it fits.** "Change its routing and rules" is the owner's own wording, and
  these are the weekly knobs. The gateway already exposes them as typed fields.
- **Gateway routes.** `GET|PATCH /v8/management/config/routing` (`strategy`,
  `session-affinity`) and `/config/routing/retry/request-retry`, plus
  `max-retry-credentials` and `max-retry-interval`.
- **CPAMI routes.** `GET /api/routing` returns the values and the `ETag`;
  `PATCH /api/routing` with `If-Match` takes any of `strategy`
  (`round-robin`, `weighted-round-robin`, `fill-first`), `session_affinity`,
  `request_retry`, `max_retry_credentials`, `max_retry_interval`.
  `DELETE /api/routing/affinity?account=<id>|session=<id>` calls
  `DELETE /v8/management/routing/session-affinity`.
  (Source only: I did not call this route.)
- **Surface.** A "Routing" panel below the account board; `cpami gateway get routing`,
  `cpami gateway set routing.strategy fill-first`.
- **Composes.** One `GET` and one `PATCH` per change. CPAMI validates the enum
  before calling.
- **Missing at the gateway.** A dry run of "who would be picked now". See
  "Missing gateway functionality".
- **Cost.** 6 to 8 h.

#### 4. Per-account priority and weight

- **Why it fits.** It is the routing rule that actually decides which account an
  agent lands on; the strategy only matters inside a tier.
- **Gateway routes.** `PATCH /v8/management/credentials/fields` `{name, priority, weight}`
  for file-backed credentials; `PATCH /v0/management/openai-compatibility` with
  `priority` for upstreams.
- **CPAMI route.** `PATCH /api/accounts/{id}/routing` `{"priority": 10, "weight": 3}`.
  Read side: CPAMI should show the current `priority` and `weight`, but the live
  credential list I probed carried neither key, so the read needs one more
  look at where the gateway keeps them (the credential file, or the config entry)
  before the panel can show the current value.
- **Surface.** Two small number inputs in the account panel; `cpami account set <id> --priority 10 --weight 3`.
- **Composes.** Resolve the handle, choose the gateway route by source
  (file or config), one call, re-read.
- **Missing at the gateway.** Nothing for file credentials. Weight applies only
  under `weighted-round-robin`; CPAMI warns when the strategy makes it inert.
- **Cost.** 5 to 6 h.

#### 5. Allowlisted gateway settings

- **Why it fits.** Config is a weekly task, but the whole-file editor is the
  gateway's own screen. An allowlist of scalar fields covers what a person
  changes without making CPAMI a second config console.
- **Allowlist.** `debug`, `logging-to-file`, `request-log`,
  `usage-statistics-enabled`, `proxy-url`, `quota-exceeded.switch-project`,
  `quota-exceeded.switch-preview-model`, `disable-cooling`,
  `transient-error-cooldown-seconds`, `force-model-prefix`, `ws-auth`.
  **Denied:** `api-keys`, `tls`, `remote-management`, `plugins`, `home`, `pprof`,
  and anything holding a secret or an address that could lock the owner out.
- **Gateway routes.** `GET|PATCH /v8/management/config/<path>` with the `ETag`.
- **CPAMI routes.** `GET /api/settings`, `GET /api/settings/{key}`,
  `PATCH /api/settings/{key}` `{"value": ...}` with `If-Match`.
- **Surface.** A "Settings" panel of switches and number fields;
  `cpami gateway get|set <key> [value]`.
- **Composes.** One `PATCH` on a single path, so a failed write cannot corrupt
  the rest of the file.
- **Missing at the gateway.** A way to tell which keys need a restart. Treat the
  reload as live (the gateway hot-reloads) and say so only if the answer says
  otherwise.
- **Cost.** 8 to 10 h.

#### 6. Add an account (extend the existing sign-in)

- **Why it fits.** The sign-in flow already exists for Claude and Codex. It is
  framed as re-login of a known account. Adding an account is the same
  `auth-url`, `status`, `callback`, `session` calls with no `name` target.
- **Gateway routes.** `GET /v8/management/oauth/auth-url?provider=<p>` and the
  existing status, callback and session routes.
- **CPAMI routes.** The existing `/api/auth/*`, with `provider` and no `account`.
- **Surface.** An "Add account" control beside the board; `cpami account login <provider>`.
- **Composes.** No. Providers beyond Claude and Codex (`antigravity`, `kimi`,
  `kimi-ai`, `xai`, `devin`, `copilot`, `meta`) use device codes or callbacks with
  provider-specific copy; add them one at a time as they are needed.
- **Missing at the gateway.** Nothing.
- **Cost.** 3 to 4 h for Claude and Codex; about 2 h per added provider.

#### 7. Gateway identity and load strip (read)

- **Why it fits.** Answers "is the gateway the version I think it is" and "is this
  account busy right now".
- **Gateway routes.** `X-CPA-VERSION`, `X-CPA-COMMIT` response headers;
  `GET /v8/management/server/latest-version`;
  `GET /v8/management/observability/requests/in-flight`.
- **CPAMI route.** `GET /api/gateway` returns
  `{version, commit, latest, update_available, in_flight, by_provider}`.
- **Surface.** One line in the page footer: "Gateway v8.1.17, v8.1.19 is out. 1 request in flight."
  `cpami health` prints the same.
- **Composes.** Two gateway calls; both read-only.
- **Bonus.** `by_provider` can fill an OpenScale account's `capacity.concurrency`
  with `known: true`, `source: "gateway"` without the device sign-in. It counts only
  requests through this gateway, which is every agent's path, so the label says
  `gateway` and not `provider`.
- **Cost.** 2 to 3 h.

#### 8. Quota from the provider's own endpoints (read)

- **Why it fits.** Question three ("how fast is each quota spending") needs a
  fresh number. Header signals only exist after a request; the panel's Quota page
  reads the provider's usage endpoint through `api-call`, which is the call CPAMI
  already makes for OpenRouter and OpenScale.
- **Gateway route.** `POST /v0/management/api-call` with `{auth_index, method:
  "GET", url: "https://api.anthropic.com/api/oauth/usage", header: {Authorization:
  "Bearer $TOKEN$"}}`, and the Codex `wham/usage` equivalent.
- **CPAMI shape.** A new adapter per provider that overrides the header-derived
  window when the endpoint answers and falls back to it when it does not. No new
  route.
- **Composes.** One extra `api-call` per subscription account per refresh. Cache
  it for a minute inside the process.
- **Risk.** The endpoint shapes are private and change. The adapter must degrade to
  headers, never to an error.
- **Cost.** 6 to 8 h for Claude and Codex; 3 h for each of Kimi and xAI.

#### 9. Per-account request history (read)

- **Why it fits.** `recent_requests` (20 time-bucketed `{time, success, failed}`)
  and the success and failure totals are already in the list CPAMI fetches. A
  sparkline per account is request pace, which sits beside quota pace.
- **CPAMI shape.** Add `recent` and `totals` to the account object. No route.
- **Cost.** 3 h.

#### 10. Model rules, read first (excluded models and aliases)

- **Why it fits.** "Why can't this account serve model X" is a support question
  that today needs the gateway panel.
- **Gateway routes.** `GET /v0/management/oauth-excluded-models`,
  `GET /v0/management/oauth-model-alias`, `GET /v0/management/auth-files/models?name=`.
- **CPAMI routes.** `GET /api/models` (catalog and per-account availability).
  Write later: `PUT /api/models/excluded/{provider}` with `If-Match`.
- **Risk.** `PUT` on these replaces the whole list; a stale `If-Match` is the only
  defence, so the write ships only with the `ETag` check and a `previous` echo.
- **Cost.** 3 to 4 h read, 5 to 6 h write.

#### 11. Delete an account (guarded)

- **Gateway route.** `DELETE /v8/management/credentials?name=`.
- **CPAMI route.** `DELETE /api/accounts/{id}?confirm=<id>`.
- **Why it ranks low.** It destroys a token that cannot be recovered. It belongs
  in the list only because a management interface that can add but not remove an
  account is incomplete. `disabled` covers the weekly case.
- **Cost.** 2 h.

### Later

Each needs something CPAMI does not have yet.

| Item | What it needs | Notes |
|---|---|---|
| Write provider keys: add, rotate an OpenRouter or OpenScale key | A write-only input path: the body is never logged and never echoed, and CPAMI does not hold the value after the call | The secret transits CPAMI once. This bends "CPAMI holds no provider key"; it needs an owner decision. Gateway route: `PATCH /v0/management/openai-compatibility` with `api-key-entries`. Cost 6 h |
| Create and revoke client access keys | A "shown once" exception to "never echo a secret" | The gateway stores `access.api-keys` as a plain list; `PUT` replaces all keys, so a stale read revokes every agent. Needs `If-Match` and a confirm. Cost 6 h |
| Spend a banked reset (Codex `rate-limit-reset-credits/consume`; Claude route not found) | The owner's decision that a spend-and-cannot-undo write is allowed, plus the Claude request, which I could not find | It changes "when a blocked account returns", so it is valuable. Reading the balance is cheap: add "2 resets banked" to the account first |
| Verify a credential (`POST /credentials/verify`) | A decision on "CPAMI makes no model call" | CPAMI makes no call; the gateway runs a one-token inference and spends quota. Reasonable as an explicit button, not a poll |
| Pin or drain an account with an expiry ("off for 2 hours") | A timer, which is state | Needs either a CPAMI scheduler (rejected) or an upstream `until` on `credentials/status` |
| Plugins: list, enable, configure | v0 routes only (v8 has none for enable or config) | Read-only list first (1 to 2 h). Enable and config only if a plugin is installed; none is on this gateway |
| Plugin-backed quota | A quota plugin installed on the gateway | `GET /quota/providers` is empty today; once a plugin reports, CPAMI should prefer `POST /quota/fetch` over its own adapter |
| Error request logs per account | A link from account to request id | Error files are named by request id and carry no account handle; the only join is the destructive usage queue. Needs upstream help (below) |
| More providers in the account list (Antigravity, Kimi, xAI, Devin, Copilot, Meta) | One adapter per provider and its quota endpoint | The gateway panel already has the endpoints (section I) |

### Skip

| Item | Reason |
|---|---|
| Whole-file config editor (`PUT /config`, `PUT /config.yaml`) | Duplicates the gateway's Config Panel and adds nothing: it moves the whole file, secrets included, through CPAMI, and one bad body takes the gateway down. The allowlisted settings (pick-up 5) are the CPAMI shape |
| Generic gateway passthrough route | Makes CPAMI a second console and a confused deputy for plugin install and config replace |
| Credential download (`GET /credentials/download`) | Returns a token file; "never echo a secret" |
| Credential upload and Vertex import | Moves provider secrets through CPAMI for a rare action the gateway panel already does. Revisit under "write provider keys" |
| Plugin install, update, delete | Third-party code with full backend access on the gateway, installed through one key. The risk is the gateway's; CPAMI should not add a second way to trigger it |
| Application log viewer, clear logs | Duplicates a gateway screen, adds nothing. `DELETE /logs` is also irreversible |
| Usage queue consumer | `GET` pops events; any CPAMI poll would steal them from another consumer, and it needs a store to be useful. Violates "no state" |
| Notifications (webhook when an account closes or returns) | Needs a scheduler and outbound calls to a non-gateway target, both outside the model |
| Billing, spend history, charts across days | Needs storage. The page shows the current window only |
| Dashboard traffic charts (10-minute buckets, fleet view) | Duplicates the gateway's Dashboard; the request pace sparkline (pick-up 9) is the part that serves the three questions |
| Sensitive-text replacement editor | A gateway content rule with no bearing on which account can take work; low frequency |
| Quick Start, language, theme, card layout, login proxy toggle | Panel-only client state |

**Which gateway features are just its own account-management UI.** The gateway
stores credentials as files under `oauth.auth-dir` and provider keys in
`config.yaml`; its panel is the editor for both. Credential upload, download and
delete, provider-key lists, the OpenAI-compatibility editor, client-key lists and
the YAML editor are that editor. CPAMI must not mirror their contents: that would
make it a second store of truth for credentials and keys. CPAMI may offer a
safe action on top of them (disable, reset, set priority, change one setting), and
it must read the credential list from the gateway every time instead of keeping
one.

### Missing gateway functionality

What the gateway cannot do today, and where it can be added.

| Capability | Why the gateway cannot do it | Where it goes |
|---|---|---|
| Safe cooldown reset | `POST /routing/cooldown/reset` clears state without checking that the provider has actually recovered | CPAMI layer: a guard that refuses unless the quota window is open or `force` is set (pick-up 2) |
| "When does it return", merged across scopes | `cooldowns[]` has credential and model scopes and the quota headers have their own reset; nothing combines them | CPAMI layer: a derived `back_at` (pick-up 1) |
| What the gateway would pick | No dry-run selection endpoint. `next` approximates it by quota left and ignores `priority`, `weight`, `strategy` and session affinity | CPAMI layer can mirror priority tiers and weights and label the answer "advisory". An exact answer needs upstream: a `POST /v8/management/routing/explain {model}` beside `routing/session-affinity` in `internal/api/server_management_v8.go` |
| Redacted views of keys | `GET /config`, `/api-keys`, `/openai-compatibility` and `/*-api-key` return secrets in clear | CPAMI layer: typed wrappers that never return a key (rule 5) |
| Usage keyed by account, not by key | `GET /observability/usage/api-keys` uses `<base-url>\|<key>` as the map key | Upstream: key it by `auth_index` in `internal/api/handlers/management/api_key_usage.go`. Until then CPAMI never calls it |
| Non-destructive usage read | `GET /observability/usage/queue` pops; there is no peek, no per-account or per-day counters | Upstream: a `peek=true` or a summary route in `internal/api/handlers/management/usage.go` (it calls `redisqueue.PopOldest`). CPAMI cannot add it without becoming the queue's only consumer and a store |
| Temporary disable | `PATCH /credentials/status` takes only `disabled` | Upstream: an `until` timestamp in `auth_files_fields.go`. A CPAMI timer would be state |
| Plugin enable and config over v8 | v8 lists and installs plugins but has no `enabled` or `config` route; the panel and CPAMI must use v0 | CPAMI layer can call v0; the gap is the gateway's own inconsistency |
| Gateway-wide account×model availability matrix | The data is in `model_quotas`, `cooldowns[]` and `excluded_models` but no route joins it | CPAMI layer: a derived read view, no storage |
| Config change history or undo | The gateway has an `ETag` and nothing else | CPAMI layer: return `previous` with every write (rule 4). A real history needs storage and is out |
| Consistent running-version report | Running version is only in a header; `latest-version` is the release, not the running build | CPAMI layer: read the header (pick-up 7) |

## 4. The top five

Ordered by how often a person does it: daily reads and weekly account, routing and
config changes first; rare actions (plugins, updates, deletes) last.

| # | Pick-up | Line on the page or in the CLI | Risk |
|---|---|---|---|
| 1 | Cooldowns and failure reasons (1) | Under the dial: "Back in 2 h 14 min. Credential limit; one model also waits 41 min." `cpami next` prints the same reason on a blocked account | The `reason` strings are the gateway's, unversioned. Reading them as an enum would break on a new one; show them as text and derive only `retry_at` |
| 2 | Enable, disable, reset cooldown, refresh (2) | Footer of each panel: **Disable**, **Reset cooldown**, **Refresh token**. `cpami account disable claude:alice@example.com` | Reset against a real provider limit routes traffic into `429`s; the guard refuses it unless `force`. Disable has no expiry, so an account can be forgotten off |
| 3 | Routing panel (3) | "Routing: fill-first, affinity on, 2 retries". `cpami gateway set routing.strategy weighted-round-robin` | It changes every agent's behaviour at once and the gateway applies it live. A typo in a weight is silent; validate the enum, and show `previous` after the write |
| 4 | Per-account priority and weight (4) | Two number fields per account: "Priority 10, weight 3". `cpami account set <id> --priority 10` | Weight does nothing outside `weighted-round-robin`, and a priority tier above a healthy one can starve it. The panel should say which one is inert |
| 5 | Allowlisted settings (5) | "Settings: debug off, request log on, proxy unset". `cpami gateway set debug true` | Hiding a setting from the allowlist is the safety, so the allowlist is the part to review. A stale `ETag` must fail, not retry |

Next after these: gateway version and in-flight strip (7, cheap and read-only),
quota from the provider endpoints (8, fixes stale windows), add an account (6).

## 5. Could not determine

- **Panel version.** The bundle does not carry a readable version string.
- **Panel buttons for AI Providers, Auth Files and Config Panel.** I did not find
  those screens' strings in the English locale block. Their contents above come
  from the API paths the bundle calls and from the handlers, so a button may exist
  that I did not list.
- **Claude banked-reset route.** The panel has Claude reset strings (weekly,
  5-hour, full, Fable). I found the Codex endpoint
  (`wham/rate-limit-reset-credits/consume`) but no Claude one. The write is not
  specified here.
- **Whether `credentials/status` disables config-sourced upstreams**
  (OpenRouter, OpenScale). The handler references a config-key disable helper;
  the openai-compatibility handler has its own `disabled` field. I did not run
  either.
- **Whether `priority` and `weight` appear in the live credential list.** They
  were not in the entry keys of the credentials I probed. The data may sit only in
  the credential file or config entry.
- **Provider-endpoint quota shapes.** I did not call any provider usage endpoint
  through `api-call`: it is a `POST`, outside the read-only brief. The shapes in
  pick-up 8 are from the panel's code, not from a live answer.
- **Behaviour on the running build for routes added after `b2e9927`.** The source
  checkout is newer than the running build; I did not diff the two.
- **Plugin behaviour.** No plugin is installed, so every plugin route was read
  from source only.

## Probe log

Reads only. Key held in memory and never printed. All against the running gateway.

| Route | Status |
|---|---|
| `GET /v0/management/latest-version` | 200 |
| `GET /v0/management/config` | 200 |
| `GET /v8/management/server/server-id` | 200 |
| `GET /v8/management/server/latest-version` | 200 |
| `GET /v0/management/auth-files` | 200 (two probes) |
| `GET /v0/management/quota/providers` | 200 (empty) |
| `GET /v0/management/plugins`, `GET /v8/management/plugins` | 200 (empty) |
| `GET /v0/management/plugin-store`, `GET /v8/management/plugins/store` | 200 |
| `GET /v0/management/routing/strategy` | 200 |
| `GET /v0/management/request-retry`, `max-retry-credentials`, `proxy-url`, `ws-auth`, `request-log`, `force-model-prefix`, `logging-to-file`, `usage-statistics-enabled` | 200 each |
| `GET /v0/management/quota-exceeded/switch-project` | 200 |
| `GET /v0/management/oauth-excluded-models`, `oauth-model-alias`, `oauth-request-scoped-errors` | 200 each |
| `GET /v0/management/openai-compatibility`, `claude-api-key`, `codex-api-key`, `gemini-api-key`, `api-keys` | 200 each |
| `GET /v0/management/logs?limit=1` | 200 |
| `GET /v0/management/model-definitions/claude` | 200 |
| `GET /v0/management/auth-files/models?name=none` | 200 (empty) |
| `GET /v8/management/config/routing` | 200 (with `ETag`) |
| `GET /v8/management/observability/requests/in-flight` | 200 |
| `GET /v8/management/observability/usage/api-keys` | 200 |
| `GET /v8/management/observability/logs/errors` | 200 |
| `GET /v8/management/observability/usage/queue` | 200. **This pops one event** (see Hazards): one usage record was consumed by this probe and is gone |
| `GET /management.html` | 200 (4 MB, read as text only) |

Not probed, on purpose: every `*-auth-url`, `oauth/auth-url`, `oauth-callback`,
`auth-files/download`, `usage-queue` (again), and every `POST`, `PUT`, `PATCH` and
`DELETE`.
