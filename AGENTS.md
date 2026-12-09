# CPAMI — working rules

CPAMI is the CLIProxyAPI Management Interface: one account list over the
gateway and the provider APIs, in `~/projects/cpami`. These rules are the
standing agreement for the project; `CLAUDE.md` is a symlink to this file.

## The dashboard must never go down

- `air` builds to a temporary binary and restarts; a failed build must leave the
  process that is already serving alive (`stop_on_error = false`).
- Every rebuild is gated by `go test ./internal/web -run TestTemplates`, so a
  template error fails the build instead of crashing the running binary.
- A handler renders into a buffer before writing, so a template error returns a
  clean `500` and never a half-written page.
- The page reloads itself only when `/healthz` answers `200`, and never while a
  field has focus, so a restart never leaves the browser on an error page.

## Keep a screenshot history

Every visual change leaves two screenshots in `docs/history/`:

1. `YYYY-MM-DDTHH-MM-SSZ-<slug>-before.png` — the page as it was.
2. `YYYY-MM-DDTHH-MM-SSZ-<slug>-after.png` — the page as it is.

- Capture the running page at `http://127.0.0.1:8099/`, not a static file and
  not the source, so the history shows what a person actually saw. The in-app
  browser is not attached to this session, so use headless Chrome, which also
  honours `prefers-reduced-motion` and waits for the page to settle:

  ```sh
  "/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
    --headless=new --disable-gpu --hide-scrollbars \
    --force-prefers-reduced-motion --virtual-time-budget=3000 \
    --window-size=1440,1000 \
    --screenshot="docs/history/$(date -u +%Y-%m-%dT%H-%M-%SZ)-<slug>-after.png" \
    http://127.0.0.1:8099/
  ```
- A 360px capture needs a real 360xN viewport, not `--window-size=360`: Chrome
  will not open a window under about 500px, so that flag gives a 500px page
  cropped. Follow [Capturing at 360 px](docs/history/README.md#capturing-at-360-px)
  (DevTools device metrics, then check `scrollWidth == 360`).
- Every address in a capture is blacked out, and a capture is not committed until
  `go run ./tools/redact <file>…` reports clean. See
  [Redacting a capture](docs/history/README.md#redacting-a-capture). Keep a new
  capture out of git until then.
- Name the file for the change, not for the timestamp: `<slug>` describes what
  changed (`compact-rows`, `lane-meter`, `type-scale`).
- Add a row to `docs/history/README.md` with the files, what changed, and why.
  A screenshot without its reason is a picture, not a record.
- One pair per visual change, not per keystroke. If a change is invisible at the
  page level, say so instead of adding an identical image.
- The screenshots are history: never overwrite or delete them when the design
  moves on.

## The account model

- One `Account`: `id`, `provider`, `type` (`subscription` | `api_key`), `label`,
  `models`, `quota` (tagged union: `window` | `credits` | `plan` | `unknown`),
  `capacity`, `usable`, `back_at`, `observed_at`, `source`.
- The adapter is chosen by `provider`; `type` selects the quota shape it speaks.
  The UI never branches on a provider name.
- A disabled or missing provider still appears in the list, with the reason. An
  absent row is not the same as “no quota”.
- `usable` is about quota only, for every kind. A quota that is not reported
  (`unknown`) is never usable and warns `quota not reported: <reason>`. Lanes are
  `capacity`, not quota.
- `back_at` is a timestamp or `null`, never a sentence. Every reason in words is
  the `warning`. The flat `account` is the whole id.
- Secrets stay out of the model: an account may name where its secret lives, never
  the secret itself.
- One secret: the gateway's management key. It is also the bearer every request
  except `/healthz` must carry; there is no separate CPAMI token. Every provider
  (OpenRouter and OpenScale included) is read through the gateway; CPAMI makes no
  direct provider call.
- The one thing CPAMI stores is the OpenScale device token, written only after the
  owner approves the sign-in link, to `openscale.json` beside the config file
  (`0600`, atomic write). It goes to the gateway in the plan read and nowhere else,
  and is never printed: not in an error, JSON, `-h` or a log.
- `next` is a stateless recommendation: it reads the accounts, filters and ranks
  them, and records nothing. Keep it that way.

## Development

- `./dev.sh` loads the keys, builds, and runs under `air`; the page is at
  `http://127.0.0.1:8099/`.
- The gateway is already running on homelab; CPAMI reads it. It writes to a
  credential only when asked: enable or disable it, refresh it, delete it, and a
  sign-in. It never writes the gateway's config, a provider key or a token. An
  API-key account (OpenRouter, OpenScale) comes from that config, so a write on it
  is `501`. A new write follows the same rules: typed route, management key even
  over loopback (there is no exemption), id resolved from a fresh read of the
  list, never from the path.
- Tests live beside the package and run with `go test ./...`; a template change
  needs the template test to pass before it is committed.

## Pull requests

- A pull request is merged, never closed. If `main` has moved, rebase onto it and
  merge; if it conflicts, resolve it and merge.
- A privacy or history purge rewrites `main` and rebases the open pull request
  onto the new history. It never deletes the branch, because deleting a branch
  closes its pull request and loses the record of what it carried.
- Closing is only for a pull request replaced by another, and the closing comment
  names the replacement.
