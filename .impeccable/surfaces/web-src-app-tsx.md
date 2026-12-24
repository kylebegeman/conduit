---
version: 1
slug: "web-src-app-tsx"
primary_target: "web/src/App.tsx"
related_targets: []
---

# Dashboard

Scope: the whole Conduit dashboard (`web/`): five pages, one side panel, Settings and the first
visit. Mode: Operate.

## Audience and job

A developer with several AI subscriptions, glancing between tasks. The job is to answer "how
much is left" in one look, then see who is in use, who is next and whether it lasts. The pool
may hold one account or dozens.

## Content

- Header: mark and name, the pages, search, the age of the readings, theme, Settings.
- Pool: the answer in a sentence, up to four figures, the drawing with its accounts in line
  order, then Coming up. The drawing is Dials, Bars, Cells, Timeline or Table.
- Forecast: the week played forward for each provider, with the gaps when it is out or on paid
  credits, a pace control, what goes unused, banked resets, and the next 5 hours.
- Models: which accounts can run each model. Traffic: who is using the pool, and each request.
  Activity: what changed, by day.
- Side panel: one account, model, request or sign-in.
- Settings: Appearance, Accounts, Routing and spending, Clients, Connect a tool, Alerts, System.
- First visit: empty dashed gauges with Sign in, and what happens next.

## Constraints

- The owner's firm rules: no cards or boxed panels, no decorative accent lines or stripes on any
  edge, no gradients or washes, no em dashes in copy, no flashy effects.
- Unknown is dashed and named, never zero. A signed-out account is off, not empty.
- The order of accounts is the server's. A rule can be changed by click or by one command, and a
  change on the page offers Undo.
- Reading the page never contacts a provider. Check usage does.
- Accent, theme, density, first drawing, drawing area, pages and any token can be changed without
  a rebuild. The theme button and the drawing switch change only the device they are pressed on.
- Everything has an address, and Back returns to where the reader was.

## Direction contract

THESIS: The allowance as fuel. Each provider is one continuous gauge that burns down from the
account in use, with its accounts beneath in line order. It refuses the card grid, the wall of
text, and a separate dial for every account at the top of the page.

OWN-WORLD: Iris, copied in, on one flat page in the reader's theme. The accent is the week, ember
is the 5-hour window, and identity discs say whose. Quiet tones are the rest of the line, neutral
is parked. Figtree at fixed sizes, large figures, neutral hairlines, no boxes. A flat dark area
behind the drawings is an option, not the default.

STORY: The visitor reads the answer, sees what each provider has left and who is in use, points at
an account to pick it out, and opens it beside the page. Timeline and Forecast show the same line
played forward, with what a reset will throw away.

FIRST VIEWPORT: A 60px header. The answer at 34px with one line of detail, and up to four figures
on the right. A hairline, then the key, the five-way switch and Add account. Then the gauges side
by side with a 58px figure in each and the accounts beneath. On a phone, two gauges stand to a row
and the pages move to a bar along the bottom. Signature interaction: pointing at an account steps
the others back, and the gauge reads as that account.

FORM: Gauges over their lines, with five drawings that swap without moving the header, answer or
controls. The week is a river with the pooled figure standing in it. Detail is one side panel, and
Settings is a page.

FINISH: Recorded from the shipped code and captures. The system is in DESIGN.md and
.impeccable/design.json.

## Open

- Two things open a modal dialog on purpose: the editor for an alert rule or a webhook, and
  removing an archived account for good. Everything else opens beside the page.
- Conduit reads usage on a timer. After a window resets, its figure waits for the next check, so
  the page can show the old one for up to one interval.
