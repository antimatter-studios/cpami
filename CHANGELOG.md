# Changelog

Every tagged revision has a section here, and `git-changelog` refuses a `v*` tag
whose section is missing. The format is [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and the versions follow [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.1.15] — 2026-12-26

### Added

- **A declarative routing policy for `cpami next`.** `routing-policy.json`
  beside the config (or `--policy` / `CPAMI_ROUTING_POLICY`) chooses by
  workload with allow/deny/prefer providers, a paid-provider cost guard,
  pinned/excluded accounts, quota or priority ranking and a stated reason.
  The default keeps OpenCode on OpenScale's free `openscale/deepseek-v4.1-flash`
  plan and skips paid OpenRouter unless `allow_paid` is true or `--allow-paid`
  is passed.
- **Every pick can explain itself.** `cpami next --explain` returns the
  decision and each candidate's eligibility or rejection reason;
  `GET /api/next?explain=true` is the HTTP form. `cpami policy
  show|path|validate` and `GET/PUT /api/policy` inspect and validate the
  policy.
- **Native routing strategy from the CLI.** `cpami routing show|set STRATEGY`
  reads or writes CLIProxyAPI's `routing.strategy` (`fill-first`,
  `round-robin`, `weighted-round-robin`); session affinity stays gateway
  config.

## [0.1.14] — 2026-12-17

### Fixed

- **The last known quota reading is an XDG cache file, not a path in the OS
  tree.** `quota.json` is at `$XDG_CACHE_HOME/cpami/quota.json`, else
  `~/.cache/cpami/quota.json` (`%LOCALAPPDATA%\cpami\quota.json` on Windows);
  `CPAMI_CACHE_FILE` still names another path. `0.1.13` put it at
  `/var/lib/cpami/quota.json` on the homelab; that service now has a real home
  (`/var/lib/cpami`) instead of `/nonexistent`, so the default applies there too.

## [0.1.13] — 2026-12-17

### Added

- **CPAMI keeps its own last known quota reading across restarts.** The last
  successful provider observation per credential is written to `quota.json` beside
  the config (`CPAMI_CACHE_FILE` overrides; 0600; quota, timestamps and the
  credential handle, never a token). A throttled refresh (HTTP 429) or a CPAMI
  restart now shows that reading rather than "not reported" or an older gateway
  header.
- **Staleness is explicit.** `freshness` gains `stale` and `failed_at`;
  `observed_at` stays the time the value was last live and is never replaced
  with now. The panel says under the reading: "Last known reading: the refresh
  failed (HTTP 429). Last live 17 min ago." The account stays usable from the
  last known quota, labelled as such.

## [0.1.12] — 2026-12-17

### Fixed

- A failed quota refresh preserves the latest observation and reports the failure. Concurrent reads share a provider request, and throttled reads respect the provider's retry time.

## [0.1.11] — 2026-12-16

### Changed

- **The window reading speaks in words.** "35% used of 7-day window, resets in
  5 days 12 h (Mon 21 Dec, 23:21Z), as of just now" instead of raw RFC3339
  timestamps; the exact timestamp stays on the element's `title`, and a panel's
  back-at line names the day and the clock.

## [0.1.10] — 2026-12-14

### Added

- **Per-key usage, on the dashboard and in the API.** Each account panel gains a
  column: one line per client key over the usage plugin's 24 hours, then
  `key | requests | tokens | last used`, with the totals. `GET /api/usage` and
  `cpami usage` return the same numbers as `{as_of, reported, accounts[]}`, with
  a masked `machine:hash`, RFC3339 UTC timestamps and the 24 hourly points.
  `reported: false` means the gateway has no usage plugin, not that no traffic
  happened. A credential file joins by its file name, and a config-sourced
  upstream (OpenRouter, OpenScale) by its `openai-compatibility:<entry>:` handle,
  so an account the gateway counted is never silently absent.
- **`cpami usage`** `[--account ID] [--machine NAME] [--lines]`: the same read
  from the gateway, with JSON by default like every command but `next`.
- **The dashboard ranks accounts by traffic**, most requests first, so the
  accounts being spent are the ones a person sees; the Accounts page keeps its
  readiness order, which its own copy states.

### Fixed

- **The stale notice names the failure instead of assuming a restart.** A slow
  refresh, a fragment that could not be read and an unreachable server are three
  different messages in the fixed header, and each clears when its own cause
  clears. A region whose markup did not change is no longer swapped, and no
  animation replays after the first load, so the board stops flickering every
  20 seconds.

## [0.1.9] — 2026-12-10

### Added

- **The CLI is styled on a terminal, and plain everywhere else** (#132): a bold
  heading, bold key names, green for a value the file sets, dim for a default and
  the descriptions, and yellow for `(not set)`, in the config table and the usage
  list. The padding is computed before the style is applied, so the escapes never
  count towards the column width, and a pipe, a log, a buffer or `NO_COLOR` gets
  the same text with no escapes. There is no interactive TUI and no bubbletea:
  nothing takes over the screen or waits for a keypress.

## [0.1.8] — 2026-12-10

### Fixed

- **The key mask no longer prints the key's length.** `Mask` printed the first
  four characters and then one `*` per remaining character, so a 64-character
  management key became 4 characters and 60 stars on a screen anyone can see. It
  is now the first four and a fixed `****`, and a secret of eight characters or
  fewer is all stars (#128).
- **`cpami config get management-key` printed the key whole**, so a one-key read
  was a second way to see it. It is masked like every other screen now, and
  `config get --reveal` is rejected, so `config list --reveal` stays the only
  way to print it whole (#128).

## [0.1.7] — 2026-12-10

### Added

- **`cpami serve --tls-cert --tls-key`** terminates TLS itself (#92).
- **The Accounts page** shows routing, the allowlisted settings, every cooldown,
  each account's last 10-minute request count, the models the gateway excludes,
  a read-only plugin view, and the gateway's version in the footer (#68–#85).
- **Web hardening**: the four security headers on every answer, a per-caller
  budget on the login form, and a Secure session cookie behind a TLS proxy
  (#60–#66).

### Changed

- **Bare `cpami` masks the management key** the way `config get` does (`1b88****`)
  instead of saying `set`, and points at `cpami config get` and `cpami help`.
- **`--type` and `--provider` no longer offer `gateway`.** It is not a provider;
  `--type gateway` still filters to the gateway's own error row.
- **An account nothing has used since the gateway started** says so, instead of
  "gateway returned no quota signals": the gateway learns quota from the
  provider's response headers, so it has none until the first request.

## [0.1.6] — 2026-12-10

### Changed

- **One way to ask for the version: `cpami --version` (or `-V`).** The `version`
  command did the same thing and is gone; `cpami version` now lists the commands.
- **`--config` is `--config-file`, and `CPAMI_CONFIG` is `CPAMI_CONFIG_FILE`**
  (`-c` stays). The flag names which file to read instead of
  `~/.config/cpami/config.json`; the old name read like the `config` command, which
  shows and edits that file.

## [0.1.5] — 2026-12-10

### Added

- **Account verbs on the CLI**: `cpami account disable|enable|refresh|delete <id>`
  (`delete` needs `--confirm <id>`), and secret redaction across the output (#46).
- **`cpami` with no command prints a landing screen**: the version, what cpami is,
  the main commands and the current settings. It never starts a server (#48).

### Changed

- **A missing or wrong value lists what would work, instead of the whole help.**
  `cpami account quota` (and `disable`, `enable`, `refresh`, `delete`) with no id
  lists the account ids with their status; an unknown command, `account` or
  `config` subcommand lists the ones there are; `config unset` with no key and an
  unknown key list the keys; `config set KEY` with no value says what the key is
  for and what it holds now; `--type` or `--provider` with a name that is not a
  provider lists the providers. Every one is still exit 2 with nothing on stdout.
  Other usage errors are one line and point at `cpami help`.
- **A flag with no command (`cpami --dashboard-url …`) no longer starts the
  server.** The server runs only as `cpami serve`, and `deploy/cpami.yaml` now
  says so.

## [0.1.4] — 2026-12-09

### Changed

- **No default gateway.** cpami is public, so a built-in gateway address published
  where one gateway lives. `gateway-url` is now required, and a command without one
  says how to set it: `cpami config set gateway-url <url>` or `CPAMI_GATEWAY_URL`.
- **Config keys renamed and cut to three:** `gateway` is `gateway-url`,
  `management_key` is `management-key`, and `addr` and `dashboard` are one key,
  `dashboard-url`: where `cpami serve` runs, which it listens on (default
  `http://127.0.0.1:8099`, this machine only). A file with an old name is refused
  with the new one. `CPAMI_ADDR` is gone; `CPAMI_DASHBOARD_URL` replaces it.
- **Flags renamed to match:** `--gateway-url/-g` and `--dashboard-url/-d` (serve)
  replace `--gateway` and `--addr/-a`.
- **`cpami config get` describes every key**: its value or default, what it is
  for, and whether the environment overrides it.

### Added

- **Manage an account from the Accounts page and over HTTP.** `PATCH
  /api/accounts/{id}` enables or disables a credential file, `POST
  /api/accounts/{id}/refresh` asks the gateway to refresh it, and `DELETE
  /api/accounts/{id}?confirm={id}` deletes it. Each resolves the id from a fresh
  read of the gateway's list, returns the account as the gateway then lists it, and
  needs the management key even over loopback. An OpenRouter or OpenScale account
  answers `501`. The page has a Manage column and an "Add an account" form for
  Claude and Codex.

### Changed

- **CPAMI now says what it writes**: a credential's enable, disable, refresh and
  delete, and a sign-in. It still never writes the gateway's config, a provider key
  or a token.

## [0.1.3] — 2026-12-09

### Changed

- **`cpami config get` and `cpami config set` with no key show the whole config**:
  the file's path, then every one of the four keys, set or not, with a note on any
  the environment overrides. The config is a fixed set of keys, so this is the
  list of what can be set.
- **The management key is masked as its first four characters and stars**
  everywhere it is shown, instead of the word `set`, so two machines' keys can be
  told apart. A key of eight characters or fewer is all stars. `config list
  --reveal` still prints it whole.

### Fixed

- **`cpami config … -c PATH` works.** The help lists `-c` as short for `--config`,
  but the config subcommands only accepted the long form.

## [0.1.2] — 2026-12-09

### Changed

- **Homebrew comes from the tap, not from this release.** `brew install
  antimatter-studios/tap/cpami` installs it. The tap pulls each release itself and
  checks it, so the release no longer writes a formula and needs no tap token.

### Added

- **A build-provenance attestation for every archive**, signed by this repository's
  `release.yml`. The tap refuses an archive without one. Check a download with
  `gh attestation verify <file> --repo antimatter-studios/cpami`.

## [0.1.1] — 2026-12-09

The first release that publishes binaries: 0.1.0 was tagged, but its release job
stopped before anything was uploaded.

### Fixed

- **The release job installs `syft`**, which goreleaser needs for the SBOMs. Without
  it the job failed after building, so no GitHub release was created.
- **`TestAccountList` no longer fails at random.** OpenRouter and OpenScale report
  `observed_at` as the time the gateway read them, so two reads that crossed a second
  boundary differed. The test now ignores `observed_at`, as it already ignored `as_of`.

## [0.1.0] — 2026-12-09

The first public release: one list of every agent account, a typed quota, and a
recommendation of which account to use now.

### Added

- **One account list.** Claude and Codex come from the gateway's auth files,
  OpenRouter and OpenScale from the gateway's `api-call`, so one `accounts[]` holds
  all four with no provider key in CPAMI. Each carries `id`, `provider`, `kind`,
  `source`, `disabled`, `quota`, `usable`, `status`, `back_at`, `warning` and
  `freshness`.
- **A typed quota** — `window` (a resetting percentage), `credits` (a prepaid
  balance with today, this week and this month), `plan` (covered usage, a per-minute
  limit, lanes and a token mix), or `unknown` with a reason. `unknown` is never
  usable, so an unreadable balance cannot be spent by accident.
- **`status`**, one word the page paints: `ready`, `closed`, `waiting`,
  `disabled`, `unreported`, `signed-out`.
- **`next`** (and `pick`) — reads the accounts, filters, ranks by the quota left
  and answers; `account` overrides the ranking by name. It records nothing.
- **A CLI** — `serve`, `account list` (`-lines`, `-quiet`, `-usable`, `-type`,
  `-provider`), `account quota`, `next`, `health`, `config path|list|get|set|unset`,
  and `--version`.
- **A config file** — `$XDG_CONFIG_HOME/cpami/config.json`, else
  `~/.config/cpami/config.json` (`%USERPROFILE%\.config\cpami\config.json` on
  Windows), with four keys: `dashboard`, `gateway`, `management_key` and `addr`.
  Flag beats environment beats file beats default; writes are atomic, mode `0600`,
  in a `0700` directory.
- **An HTTP API** — `GET /healthz`, `GET /api/accounts`, `GET /api/accounts/{id}`,
  `GET /api/pick`, `GET /api/next`, `GET /fragment`, plus the sign-in routes.
- **A sign-in session.** `POST /login` verifies the management key against the
  gateway once and sets an `HttpOnly` cookie holding its SHA-256, so the page can
  write without ever holding the key. Reads from loopback need no key.
- **Re-login for Claude and Codex.** When a credential deauthenticates, the page
  shows `Signed out` and asks the gateway for a login URL, shows it, takes the
  pasted code and posts it to `/v8/management/oauth/callback`. CPAMI keeps no
  token.
- **An OpenScale sign-in.** Live lane counts need a signed-in device, so the page
  shows the device link and code, polls for approval, and keeps the token at
  `openscale.json` beside the config file (`0600`). The plan is read through the
  gateway with that token.
- **A dashboard** — the headline answer, one panel per account with a dial and a
  chart, pace against an even split, runway for a prepaid balance, lanes and token
  mix for a plan. It refreshes by swapping two regions every 20 seconds instead
  of reloading, so nothing flickers and focus is never lost.
- **Releases** — six static targets (`linux`, `darwin`, `windows` × `amd64`,
  `arm64`) with archives, `checksums.txt`, an SBOM per archive, and a Homebrew
  formula in `antimatter-studios/homebrew-tap`.
- **A container** — `FROM scratch` with the binary only, no CA bundle, no shell
  and no user database. The Kubernetes manifest mounts the config from a Secret and
  keeps the OpenScale token on an `emptyDir`.

[Unreleased]: https://github.com/antimatter-studios/cpami/compare/v0.1.15...HEAD
[0.1.15]: https://github.com/antimatter-studios/cpami/compare/v0.1.14...v0.1.15
[0.1.14]: https://github.com/antimatter-studios/cpami/compare/v0.1.13...v0.1.14
[0.1.13]: https://github.com/antimatter-studios/cpami/compare/v0.1.12...v0.1.13
[0.1.12]: https://github.com/antimatter-studios/cpami/compare/v0.1.11...v0.1.12
[0.1.11]: https://github.com/antimatter-studios/cpami/compare/v0.1.10...v0.1.11
[0.1.10]: https://github.com/antimatter-studios/cpami/compare/v0.1.0...v0.1.10
[0.1.0]: https://github.com/antimatter-studios/cpami/releases/tag/v0.1.0
