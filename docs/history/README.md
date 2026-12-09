# Screenshot history

Every visual change to the CPAMI page leaves an before and an after here, named
for the change, captured from the running page rather than from source.

The images are not committed: they show real account identities. `.gitignore`
keeps `docs/history/*.png` local, so this file is the record that travels and
the pictures stay on the machine that took them.

| When (UTC) | Change | Before | After |
|---|---|---|---|
| 2026-12-09T12:55Z | first ledger layout drafted | — | `2026-12-09T12-55-57Z-dispatch-board-before.png` |
| 2026-12-09T13:35Z | “7-day window” label, as-of freshness, lanes inside quota | `2026-12-09T12-55-57Z-dispatch-board-before.png` | `2026-12-09T13-35-31Z-ledger-baseline-after.png` |
| 2026-12-09T13:49Z | full overhaul: headline answer, status plates, graphs | `2026-12-09T13-35-31Z-ledger-baseline-after.png` | `2026-12-09T13-52-30Z-overhaul-layout-after.png` |
| 2026-12-09T13:56Z | graphs: window meters, burn bars, token mix, lease bars | `2026-12-09T13-52-30Z-overhaul-layout-after.png` | `2026-12-09T13-56-23Z-overhaul-graphs-after.png` |
| 2026-12-09T13:57Z | final pass on the plates and readings | `2026-12-09T13-56-23Z-overhaul-graphs-after.png` | `2026-12-09T13-57-30Z-overhaul-final-after.png` |
| 2026-12-09T14:02Z | verified after restart: shared claims file, full-height capture | `2026-12-09T13-57-30Z-overhaul-final-after.png` | `2026-12-09T14-02-57Z-overhaul-verified-after.png` |
| 2026-12-09T14:17Z | window pace: weekly meters split into seven labelled days, the marker now shows where an even pace would be, and a line says over or under pace and when the quota runs out at this pace; the credit runway now uses this UTC week's daily rate (it was "about 16 weeks", which divided a Monday-to-Wednesday spend by a full week) | `2026-12-09T14-02-57Z-overhaul-verified-after.png` | `2026-12-09T14-17-50Z-window-pace-after.png` |
| 2026-12-09T14:24Z | USD and month on the credits cell, “Reserve” instead of “Lease” | `2026-12-09T14-17-50Z-window-pace-after.png` | `2026-12-09T14-24-54Z-currency-month-after.png` |
| 2026-12-09T14:28Z | the section follows the action: Reservations, not Leases | `2026-12-09T14-24-54Z-currency-month-after.png` | `2026-12-09T14-26-05Z-reservations-rename-after.png` |
| 2026-12-09T16:27Z | night console redesign: dark blue panels, a ring dial per account (waiting accounts show their return time in amber), a burn-up chart with the even pace, now and the projected run-out for windows, runway as a large figure for credits; the flat light table read as dated | `2026-12-09T16-16-46Z-studio-redesign-before.png` | `2026-12-09T16-27-14Z-night-console-after.png` |
| 2026-12-09T16:34Z | status from `.Status`: codex is red “Closed” (out of quota), amber is kept for a rate limit; the reserve form and reservations are gone because `pick` only recommends, and a line says `cpami next` or `GET /api/pick`; the page swaps `/fragment` in place instead of reloading; fluid `clamp()` columns with fixed figure columns | `2026-12-09T16-27-14Z-night-console-after.png` | `2026-12-09T16-34-07Z-status-fragment-after.png` |
| 2026-12-09T16:58Z | sign-in panels: a `signed-out` account is red “Signed out” with “Sign in again” (link, pasted code, status poll, cancel); the OpenScale panel says “Live lanes not reported” with “Sign in to OpenScale” (link, large code, status poll, sign out); the 20-second swap pauses while a sign-in is open | `2026-12-09T16-34-07Z-status-fragment-after.png` | `2026-12-09T16-57-53Z-sign-in-panels-after.png` |
| 2026-12-09T17:09Z | the sign-in page joins the night console (one panel, same palette and type), the footer gains a “Sign in” link, and its line now reads “Signing in is the only thing it writes.” The live accounts are all ready, so neither the signed-out panel nor the OpenScale sign-in flow is in these shots | `2026-12-09T17-08-44Z-login-console-before.png` | `2026-12-09T17-09-19Z-login-console-after.png`, `2026-12-09T17-09-19Z-footer-sign-in-after.png` |
