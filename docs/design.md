# The current design

This file records what the page looks like now and why. It is a description,
not a rule: a redesign may change any of it, as long as the change leaves a
screenshot pair in `docs/history/` and updates this file.

## What the page is for

One operator's inference accounts, read at a glance: which account can take work
now, when a blocked one returns, and how fast each quota is being spent. The
dashboard only reads. The Accounts page also manages: enable or disable, refresh,
delete and add an account. CPAMI records nothing of its own.

## Requirements that outlast the look

- The page answers three things first: which account can take work now, when a
  blocked one returns, and how to pick an account (`cpami next`).
- Only real data. No placeholder values or invented figures; when a provider
  does not report something, the page says so.
- Lanes belong to plan accounts only, so they live inside the plan's quota, never
  as a column. A window is named by `window.label`, never `window.name`.
- Works at 360px wide, with visible keyboard focus, accessible contrast,
  `prefers-reduced-motion` respected, and no motion on hover.
- Copy is sentence case and active voice, and says what happened and when it
  will change: "Back in 17 h 41 min", not "unavailable".

## Structure

- Every page has the same top bar: `CPAMI` (a link home), the sections
  Dashboard and Accounts with the current one marked, and on the right the
  as-of time, the refresh note, and Sign in or Sign out. Pages use the full
  screen width with a fluid side padding.
- **Dashboard (`/`):** the first screen and the visual overview: the headline
  answer ("3 of 4 accounts can take work now"), the line for each blocked
  account's return, the `cpami next` line, then one panel per account, ready
  accounts first: the dial, the account and its status, then its graphs and
  sign-in panels.
- **Accounts (`/accounts`):** the list. One compact table: status, account,
  the one quota figure, how fast it is spending (pace or runway), when it is
  back, and the warning when it cannot take work. Each name links to its panel
  on the dashboard. No charts. A last Manage column holds the controls of a
  credential file (Disable or Enable, Refresh, Delete) and, for an API-key
  account, a quiet line saying it comes from the gateway config. Delete asks a
  second time and names the account. "Add an account" sits in the page heading
  and opens a small form: Claude or Codex, then the sign-in flow. These controls
  have square corners (at most .25rem), the console's type scale, no hover
  change, and Delete is the red of Closed. A failure shows in the row.
- Shared parts (head, styles, top bar, footer, scripts) live in
  `templates/console.html`.
- Every 20 seconds each page fetches `/fragment?page=<page>` and swaps its own
  regions in place by id. It never reloads, so nothing flickers, and focus,
  selection, scroll and an open sign-in panel or delete confirm are left alone:
  the swap waits while one is open.

## The bold element

The dial. Each account has a ring of what is used, split into the window's own
chunks (seven days for a weekly window), with a tick outside the ring where an
even pace would be. A closed account's ring turns red and a waiting one's
amber, and the centre shows the return time in large figures, so it reads at
2am.

## Palette

A night console: a deep blue room lit by its instruments.

| Name | Hex | Use |
|---|---|---|
| night | `#0f1a33` | page |
| deck | `#16233f` | panels |
| edge | `#253760` | panel borders |
| track | `#2d4069` | empty rings and bar tracks |
| mist | `#a6b3d3` | secondary text |
| paper | `#eef2fb` | text |
| use | `#8da6ff` | every graph fill |
| ready | `#4fd8a4` | ready status, on-pace chip |
| closed | `#ff6b72` | closed status and ring, run-out marker |
| wait | `#ffa36c` | waiting status and ring, over-pace chip |
| muted | `#7d8bab` | disabled and not-reported status |

## Type

Bricolage Grotesque for figures, names and the headline; Instrument Sans for
text. Scale: 13, 15, 18, 24, 40 and 56 px. Column widths come from `clamp()`
on the viewport, and every figure beside a bar sits in a fixed, right-aligned
column with tabular numerals, so a value never resizes its bar.

## Graphs

- **Windows:** a burn-up chart with time across the window and quota up the
  side. The dotted diagonal is an even pace, the dot is now, and a dashed line
  carries this window's average pace forward to where the quota runs out,
  marked with its day, or to the reset. Under it: an over, under or on pace
  chip with the rate, the run-out time or what is left at the reset, and how
  much of the window has gone.
- **Credits:** the runway at this UTC week's daily rate as a large figure, the
  share of the balance used, and today's, this week's and this month's spend as
  bars measured against what is left.
- **Plans:** the busiest minute against the request and token limits, the lanes
  as pills, and the 30-day tokens split by kind and by model.

## Motion

The dials sweep and the bars fill once per browser tab when the page loads, not
on every 20-second reload, and not at all under `prefers-reduced-motion`.
Nothing changes on hover.

## No page without a session

There is no read exemption, not even over loopback. A request that is not signed
in gets the sign-in card and nothing else: no page shell, no navigation, no
account row, no dimmed panel. The signed-out dashboard does not exist, so no
component that knows about an account can be on screen before the key is accepted.
