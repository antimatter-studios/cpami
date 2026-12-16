# Screenshot history

Every visual change to the CPAMI page leaves an before and an after here, named
for the change, captured from the running page rather than from source.

Every address in a capture is blacked out before it is committed, so the images
can travel without publishing an account identity.

## Capturing at desktop width

Capture the running page, not a file, with headless Chrome. These flags are the
standard: `--headless=new`, `--force-prefers-reduced-motion` so nothing is
mid-animation, and a virtual time budget so the page has settled.

```sh
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --headless=new --disable-gpu --hide-scrollbars \
  --force-prefers-reduced-motion --virtual-time-budget=3000 \
  --window-size=1440,1000 \
  --screenshot="docs/history/$(date -u +%Y-%m-%dT%H-%M-%SZ)-<slug>-after.png" \
  http://127.0.0.1:8099/
```

Desktop width is safe with `--window-size`, because 1440 is above Chrome's
minimum window width. Below about 500 px it is not.

## Capturing at 360 px

A 360 px capture needs a real 360 by N viewport. Do not use `--window-size=360,N`:
Chrome's minimum window width is about 500 px, so the page is laid out at 500 px
and the picture is cropped to 360 px. The file is 360 px wide, but it shows a
500 px page with its right 140 px cut off, so a layout that is fine at 360 px
looks broken. Chrome does not warn about it. This is the measurement:

```sh
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" --headless=new \
  --window-size=360,800 --dump-dom \
  'data:text/html,<body><script>document.body.textContent="scrollWidth="+document.documentElement.scrollWidth</script>'
# <body>scrollWidth=500</body>
```

Set the viewport with DevTools device metrics instead: the
`Emulation.setDeviceMetricsOverride` command, with `width` 360, your height,
`deviceScaleFactor` 1 and `mobile` false. By hand, that is DevTools, the device
toolbar (Cmd-Shift-M), Responsive, 360 by N, device pixel ratio 1, and "Capture
screenshot" from its menu. To script it, start headless Chrome with a debugging
port and drive it from Node 22 or later, which has `fetch` and `WebSocket`
built in:

```sh
"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome" \
  --headless=new --disable-gpu --hide-scrollbars \
  --remote-debugging-port=9222 --user-data-dir="$(mktemp -d)" about:blank &
node shot360.mjs http://127.0.0.1:8099/ \
  "docs/history/$(date -u +%Y-%m-%dT%H-%M-%SZ)-<slug>-360-after.png" 1000
kill %1
```

where `shot360.mjs` (keep it outside the repository, or in `/tmp`) is:

```js
import { writeFileSync } from 'node:fs';

const [url, out, height = '1000'] = process.argv.slice(2);
const targets = await (await fetch('http://127.0.0.1:9222/json')).json();
const ws = new WebSocket(targets.find((t) => t.type === 'page').webSocketDebuggerUrl);
await new Promise((resolve) => ws.addEventListener('open', resolve));

let id = 0;
const waiting = new Map();
ws.addEventListener('message', (e) => {
  const m = JSON.parse(e.data);
  waiting.get(m.id)?.(m.result);
});
const send = (method, params = {}) =>
  new Promise((resolve) => {
    waiting.set(++id, resolve);
    ws.send(JSON.stringify({ id, method, params }));
  });

// A real 360 x N viewport, not a window size.
await send('Emulation.setDeviceMetricsOverride', {
  width: 360, height: Number(height), deviceScaleFactor: 1, mobile: false,
});
await send('Emulation.setEmulatedMedia', {
  features: [{ name: 'prefers-reduced-motion', value: 'reduce' }],
});
await send('Page.navigate', { url });
await new Promise((resolve) => setTimeout(resolve, 3000));

// The check: nothing may sit past the right edge, and the layout width is 360.
const { result } = await send('Runtime.evaluate', {
  expression: 'document.documentElement.scrollWidth', returnByValue: true,
});
if (result.value !== 360) {
  console.error(`scrollWidth is ${result.value}, not 360: not a 360 px capture`);
  process.exit(1);
}
const { data } = await send('Page.captureScreenshot', { format: 'png' });
writeFileSync(out, Buffer.from(data, 'base64'));
console.log(`${out}: scrollWidth 360`);
process.exit(0);
```

Check every 360 px capture before it goes into the table: in the page,
`document.documentElement.scrollWidth` must be exactly `360`. At 500 it is a
cropped window; above 360 on a real 360 px viewport it is a page that overflows,
which is a layout bug to fix, not a capture to keep. The script above refuses to
write the file otherwise.

### Known-cropped captures

These three were taken from the 500 px window with `--window-size=360`. They are
360 px wide files of a 500 px page, so they look cropped on the right and are not
a record of the layout at 360 px:

- `2026-12-09T18-13-58Z-accounts-360-after.png`
- `2026-12-09T18-13-58Z-dashboard-360-after.png`
- `2026-12-09T18-29-44Z-panels-360-before.png`

A later capture used a true 360 px viewport and corrected the record. History is
never overwritten, so the three stay as they are; read them with that in mind.

## Redacting a capture

A capture shows a real account address, and the repository is public, so a new
capture stays out of git until it is redacted. From the repository root:

```sh
go run ./tools/redact docs/history/<capture>.png…
```

The tool needs the `tesseract` binary on `PATH` (`brew install tesseract`) and
nothing else. It reads the image with tesseract, on the image and on an inverted
copy because tesseract cannot read light text on a dark page, blacks out the
address and every fragment of it, then reads the image again to prove it is gone.
It repeats until the second read finds nothing.

- Exit 0 and `clean` for every file: the capture is safe to commit.
- Exit 1 and `NOT CLEAN`: something is still legible. Do not commit the capture.
  Black it out by hand, then run the tool again; it must say `clean`.
- Exit 2: bad arguments, or `tesseract` is not installed.

**A capture is not committed until the tool reports clean.** Running it again on
a clean capture changes nothing. It never blacks out a provider name (Claude,
Codex, OpenRouter, OpenScale), a status word or a chart; it matches an address,
its fragments, and a contiguous tail such as `com`, and it matches them without
their dots, because tesseract sometimes reads `chris.alex.thomas@gmail.com` as
plain words. The name fragments it looks for are `chris,alex,thomas`; change them
with `-names a,b,c` or `REDACT_NAMES`, and add a pattern with `-pattern` or
`REDACT_PATTERN`.

The tool is for new captures. A capture already in `docs/history/` is never
rewritten when it is clean, so `go run ./tools/redact docs/history/*.png` is safe
as a check; do not use it to change the look of an old capture.

## History

| When (UTC) | Change | Before | After |
|---|---|---|---|
| 2026-12-09T12:55Z | first ledger layout drafted | — | <a href="2026-12-09T12-55-57Z-dispatch-board-before.png"><img src="2026-12-09T12-55-57Z-dispatch-board-before.png" width="320" alt=""></a> |
| 2026-12-09T13:35Z | “7-day window” label, as-of freshness, lanes inside quota | <a href="2026-12-09T12-55-57Z-dispatch-board-before.png">2026-12-09T12-55-57Z-dispatch-board-before.png</a> | <a href="2026-12-09T13-35-31Z-ledger-baseline-after.png"><img src="2026-12-09T13-35-31Z-ledger-baseline-after.png" width="320" alt=""></a> |
| 2026-12-09T13:49Z | full overhaul: headline answer, status plates, graphs | <a href="2026-12-09T13-35-31Z-ledger-baseline-after.png">2026-12-09T13-35-31Z-ledger-baseline-after.png</a> | <a href="2026-12-09T13-52-30Z-overhaul-layout-after.png"><img src="2026-12-09T13-52-30Z-overhaul-layout-after.png" width="320" alt=""></a> |
| 2026-12-09T13:56Z | graphs: window meters, burn bars, token mix, lease bars | <a href="2026-12-09T13-52-30Z-overhaul-layout-after.png">2026-12-09T13-52-30Z-overhaul-layout-after.png</a> | <a href="2026-12-09T13-56-23Z-overhaul-graphs-after.png"><img src="2026-12-09T13-56-23Z-overhaul-graphs-after.png" width="320" alt=""></a> |
| 2026-12-09T13:57Z | final pass on the plates and readings | <a href="2026-12-09T13-56-23Z-overhaul-graphs-after.png">2026-12-09T13-56-23Z-overhaul-graphs-after.png</a> | <a href="2026-12-09T13-57-30Z-overhaul-final-after.png"><img src="2026-12-09T13-57-30Z-overhaul-final-after.png" width="320" alt=""></a> |
| 2026-12-09T14:02Z | verified after restart: shared claims file, full-height capture | <a href="2026-12-09T13-57-30Z-overhaul-final-after.png">2026-12-09T13-57-30Z-overhaul-final-after.png</a> | <a href="2026-12-09T14-02-57Z-overhaul-verified-after.png"><img src="2026-12-09T14-02-57Z-overhaul-verified-after.png" width="320" alt=""></a> |
| 2026-12-09T14:17Z | window pace: weekly meters split into seven labelled days, the marker now shows where an even pace would be, and a line says over or under pace and when the quota runs out at this pace; the credit runway now uses this UTC week's daily rate (it was "about 16 weeks", which divided a Monday-to-Wednesday spend by a full week) | <a href="2026-12-09T14-02-57Z-overhaul-verified-after.png">2026-12-09T14-02-57Z-overhaul-verified-after.png</a> | <a href="2026-12-09T14-17-50Z-window-pace-after.png"><img src="2026-12-09T14-17-50Z-window-pace-after.png" width="320" alt=""></a> |
| 2026-12-09T14:24Z | USD and month on the credits cell, “Reserve” instead of “Lease” | <a href="2026-12-09T14-17-50Z-window-pace-after.png">2026-12-09T14-17-50Z-window-pace-after.png</a> | <a href="2026-12-09T14-24-54Z-currency-month-after.png"><img src="2026-12-09T14-24-54Z-currency-month-after.png" width="320" alt=""></a> |
| 2026-12-09T14:28Z | the section follows the action: Reservations, not Leases | <a href="2026-12-09T14-24-54Z-currency-month-after.png">2026-12-09T14-24-54Z-currency-month-after.png</a> | <a href="2026-12-09T14-26-05Z-reservations-rename-after.png"><img src="2026-12-09T14-26-05Z-reservations-rename-after.png" width="320" alt=""></a> |
| 2026-12-09T16:27Z | night console redesign: dark blue panels, a ring dial per account (waiting accounts show their return time in amber), a burn-up chart with the even pace, now and the projected run-out for windows, runway as a large figure for credits; the flat light table read as dated | <a href="2026-12-09T16-16-46Z-studio-redesign-before.png">2026-12-09T16-16-46Z-studio-redesign-before.png</a> | <a href="2026-12-09T16-27-14Z-night-console-after.png"><img src="2026-12-09T16-27-14Z-night-console-after.png" width="320" alt=""></a> |
| 2026-12-09T16:34Z | status from `.Status`: codex is red “Closed” (out of quota), amber is kept for a rate limit; the reserve form and reservations are gone because `pick` only recommends, and a line says `cpami next` or `GET /api/pick`; the page swaps `/fragment` in place instead of reloading; fluid `clamp()` columns with fixed figure columns | <a href="2026-12-09T16-27-14Z-night-console-after.png">2026-12-09T16-27-14Z-night-console-after.png</a> | <a href="2026-12-09T16-34-07Z-status-fragment-after.png"><img src="2026-12-09T16-34-07Z-status-fragment-after.png" width="320" alt=""></a> |
| 2026-12-09T16:58Z | sign-in panels: a `signed-out` account is red “Signed out” with “Sign in again” (link, pasted code, status poll, cancel); the OpenScale panel says “Live lanes not reported” with “Sign in to OpenScale” (link, large code, status poll, sign out); the 20-second swap pauses while a sign-in is open | <a href="2026-12-09T16-34-07Z-status-fragment-after.png">2026-12-09T16-34-07Z-status-fragment-after.png</a> | <a href="2026-12-09T16-57-53Z-sign-in-panels-after.png"><img src="2026-12-09T16-57-53Z-sign-in-panels-after.png" width="320" alt=""></a> |
| 2026-12-09T17:09Z | the sign-in page joins the night console (one panel, same palette and type), the footer gains a “Sign in” link, and its line now reads “Signing in is the only thing it writes.” The live accounts are all ready, so neither the signed-out panel nor the OpenScale sign-in flow is in these shots | <a href="2026-12-09T17-08-44Z-login-console-before.png">2026-12-09T17-08-44Z-login-console-before.png</a> | <a href="2026-12-09T17-09-19Z-login-console-after.png"><img src="2026-12-09T17-09-19Z-login-console-after.png" width="320" alt=""></a>, <a href="2026-12-09T17-09-19Z-footer-sign-in-after.png"><img src="2026-12-09T17-09-19Z-footer-sign-in-after.png" width="320" alt=""></a> |
| 2026-12-09T18:13Z | dashboard: `/` is a full-width dashboard with a top bar (CPAMI, Dashboard and Accounts, as-of, sign in or out), the headline answer, the return times, and one compact table per account (status, account, the quota figure, spending pace or runway, back at, and the warning when not usable); no charts | <a href="2026-12-09T18-10-28Z-dashboard-before.png">2026-12-09T18-10-28Z-dashboard-before.png</a> | <a href="2026-12-09T18-13-39Z-dashboard-after.png"><img src="2026-12-09T18-13-39Z-dashboard-after.png" width="320" alt=""></a>, 360px <a href="2026-12-09T18-13-58Z-dashboard-360-after.png"><img src="2026-12-09T18-13-58Z-dashboard-360-after.png" width="320" alt=""></a> |
| 2026-12-09T18:13Z | accounts section: `/accounts` keeps the dials, charts, pace and sign-in panels under the same top bar, full width, and swaps only its own regions from `/fragment?page=accounts` | <a href="2026-12-09T18-10-28Z-accounts-section-before.png">2026-12-09T18-10-28Z-accounts-section-before.png</a> | <a href="2026-12-09T18-13-39Z-accounts-section-after.png"><img src="2026-12-09T18-13-39Z-accounts-section-after.png" width="320" alt=""></a>, 360px <a href="2026-12-09T18-13-58Z-accounts-360-after.png"><img src="2026-12-09T18-13-58Z-accounts-360-after.png" width="320" alt=""></a> |
| 2026-12-09T18:32Z | swap: the dashboard (`/`) is the visual overview with the headline, return times, `cpami next` and the per-account panels; Accounts (`/accounts`) is the table, each name linking to its panel at `/#acct-…`. Below 52rem the chart's y-axis labels and their gutter are hidden. 360px captures now use a true 360px viewport (DevTools device metrics); both pages measure a scroll width of 360, nothing past the right edge. The earlier 360px shots, and `…18-29-44Z-panels-360-before.png`, came from Chrome's 500px minimum window and look cut for that reason | <a href="2026-12-09T18-29-44Z-dashboard-panels-before.png">2026-12-09T18-29-44Z-dashboard-panels-before.png</a>, <a href="2026-12-09T18-29-44Z-accounts-table-before.png">2026-12-09T18-29-44Z-accounts-table-before.png</a> | <a href="2026-12-09T18-32-01Z-dashboard-panels-after.png"><img src="2026-12-09T18-32-01Z-dashboard-panels-after.png" width="320" alt=""></a>, <a href="2026-12-09T18-32-01Z-accounts-table-after.png"><img src="2026-12-09T18-32-01Z-accounts-table-after.png" width="320" alt=""></a>, 360px <a href="2026-12-09T18-32-01Z-dashboard-360-after.png"><img src="2026-12-09T18-32-01Z-dashboard-360-after.png" width="320" alt=""></a>, <a href="2026-12-09T18-32-01Z-accounts-360-after.png"><img src="2026-12-09T18-32-01Z-accounts-360-after.png" width="320" alt=""></a> |
| 2026-12-09T18:45Z | sign-in page redesigned as a card: the CPAMI mark top left over a hairline with a short accent, a “Sign in” eyebrow, the line “Enter your key.”, the field and button at console control height, and a reserved line for the error so the card never moves when it shows; the bare form was too plain. The page says nothing else. 360px is a true 360px viewport | <a href="2026-12-09T18-44-04Z-login-bare-form-before.png">2026-12-09T18-44-04Z-login-bare-form-before.png</a>, 360px <a href="2026-12-09T18-44-04Z-login-bare-form-360-before.png">2026-12-09T18-44-04Z-login-bare-form-360-before.png</a> | <a href="2026-12-09T18-45-11Z-login-card-after.png"><img src="2026-12-09T18-45-11Z-login-card-after.png" width="320" alt=""></a>, 360px <a href="2026-12-09T18-45-11Z-login-card-360-after.png"><img src="2026-12-09T18-45-11Z-login-card-360-after.png" width="320" alt=""></a> |
| 2026-12-09T18:53Z | the dashboard top bar gains a request pulse: a 6rem sparkline and the number of requests in the gateway's own 10-minute buckets, polled from `/api/pulse` every 5 seconds; it sits in the sticky bar so the board never moves, and a failed poll keeps the last drawing. OpenScale lanes now read the plan's own size (6, not the catalogue's largest tier of 28) | <a href="2026-12-09T18-32-01Z-dashboard-panels-after.png">2026-12-09T18-32-01Z-dashboard-panels-after.png</a> | <a href="2026-12-09T18-48-41Z-pulse-after.png"><img src="2026-12-09T18-48-41Z-pulse-after.png" width="320" alt=""></a>, 360px <a href="2026-12-09T18-48-41Z-pulse-360-after.png"><img src="2026-12-09T18-48-41Z-pulse-360-after.png" width="320" alt=""></a> |
| 2026-12-09T19:40Z | account controls: the Accounts table gains a Manage column. A credential file has Disable or Enable, Refresh and Delete; OpenRouter and OpenScale, which live in the gateway config, show a quiet line saying so. Delete asks a second time, names the account, and only then sends `?confirm=`; an error stays in its row. The heading gains "Add an account", a small form (Claude or Codex) that starts the existing sign-in. The new controls have square corners (at most .25rem), the console's type scale and no hover change, and Delete is the red of Closed. The footer now says what CPAMI writes. The last two captures show the open states: the delete confirm at 1440 and the add form at 360px. Every address is blacked out | <a href="2026-12-09T19-24-41Z-account-controls-before.png">2026-12-09T19-24-41Z-account-controls-before.png</a>, 360px <a href="2026-12-09T19-24-41Z-account-controls-360-before.png">2026-12-09T19-24-41Z-account-controls-360-before.png</a> | <a href="2026-12-09T19-40-16Z-account-controls-after.png"><img src="2026-12-09T19-40-16Z-account-controls-after.png" width="320" alt=""></a>, 360px <a href="2026-12-09T19-40-16Z-account-controls-360-after.png"><img src="2026-12-09T19-40-16Z-account-controls-360-after.png" width="320" alt=""></a>, delete confirm <a href="2026-12-09T19-40-16Z-account-controls-confirm-after.png"><img src="2026-12-09T19-40-16Z-account-controls-confirm-after.png" width="320" alt=""></a>, add form 360px <a href="2026-12-09T19-40-16Z-account-controls-add-360-after.png"><img src="2026-12-09T19-40-16Z-account-controls-add-360-after.png" width="320" alt=""></a> |
| 2026-12-09T20:25Z | a signed-out visitor gets the login card and nothing else: the gate has no exemption (not even loopback), so `/`, `/accounts`, `/fragment` and the whole `/api` answer 401 with the sign-in form; no page shell, no account rows, no signed-out panel. The login card drops to the sharp radius scale too | `2026-12-09T19-02-00Z-header-after.png` | `2026-12-09T20-25-14Z-signed-out-login-only-after.png`, 360px `2026-12-09T20-25-14Z-signed-out-login-360-after.png` |
| 2026-12-09T20:25Z | a signed-out visitor gets the login card and nothing else: the gate has no exemption (not even loopback), so `/`, `/accounts`, `/fragment` and the whole `/api` answer 401 with the sign-in form; no page shell, no account rows, no signed-out panel. The login card drops to the sharp radius scale too | `2026-12-09T19-02-00Z-header-after.png` | `2026-12-09T20-25-14Z-signed-out-login-only-after.png`, 360px `2026-12-09T20-25-14Z-signed-out-login-360-after.png` |
| 2026-12-10T03:17Z | the Accounts page gains the routing control: the gateway's dispatch strategy as a select with its three values and a Save, under the heading; it reads /api/routing and writes PATCH /api/routing, and the swap pauses while the select is focused | `2026-12-09T22-28-45Z-manage-row-after.png` | `2026-12-10T03-17-16Z-routing-control-after.png` |
| 2026-12-10T03:48Z | the Accounts page gains the settings panel: the eight fields CPAMI may change, each on its own gateway route, loaded only when asked (`Load the settings`) and saved one row at a time; it sits outside the swapped regions, so an open panel survives a swap | `2026-12-10T03-17-16Z-routing-control-after.png` | `2026-12-10T03-48-58Z-settings-panel-after.png` |
| 2026-12-16T10:57Z | the window reading speaks in words: “35% used of 7-day window, resets in 5 days 12 h (Mon 21 Dec, 23:21Z), as of just now”, not a raw RFC3339 timestamp, and a panel's back-at line names the day and the clock; the exact timestamp stays on the element's `title`. Fixture and test: `internal/web/reading_test.go` | <a href="2026-12-16T10-57-42Z-reading-words-before.png">2026-12-16T10-57-42Z-reading-words-before.png</a> | <a href="2026-12-16T10-57-42Z-reading-words-after.png"><img src="2026-12-16T10-57-42Z-reading-words-after.png" width="320" alt=""></a> |
