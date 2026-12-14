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
