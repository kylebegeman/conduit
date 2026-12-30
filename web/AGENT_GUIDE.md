# Conduit dashboard: guide for agents

The dashboard is a small React app (TypeScript, Vite) embedded in the Conduit binary.
It is built to be changed. Most changes need no code at all.

## 1. Change it without rebuilding

Conduit reads three plain files from `~/.config/conduit/ui/` on every page load.
Edit them directly, or through `POST /api/ui/config`, then reload the browser.

| File | What it controls |
| --- | --- |
| `layout.json` | Name, theme, accent color, first drawing, density, left or used, pages and their order |
| `theme.css` | Design tokens: any `--iris-*` or `--cd-*` custom property |
| `custom.css` | Any other CSS. Loaded last, so it wins |

`layout.json`:

```json
{
  "version": 4,
  "title": "Conduit",
  "appearance": "system",
  "accent": "plum",
  "density": "comfortable",
  "view": "dials",
  "masthead": "match",
  "showRemaining": true,
  "tabs": ["accounts", "resets", "models", "traffic", "activity"],
  "hiddenTabs": [],
  "defaultTab": "accounts"
}
```

`appearance` is `system`, `light` or `dark`. `accent` is `plum`, `cobalt` or any color
written as `#rrggbb`. `density` is `comfortable` or `compact`. `view` is the first drawing:
`dials`, `bars`, `cells`, `timeline` or `table`. `masthead` is `match` or `dark`, which keeps
the drawings on a dark band in either theme. Any field may be left out, and a `POST` with
some of the fields changes only those. Page ids the dashboard does not know are ignored, and
pages missing from `tabs` are appended. A `layout.json` with a mistake in it is reported in
Settings and never written over, so nothing can be saved there until it is corrected or deleted.

`layout.json` is shared by every device. The theme button and the drawing switch on the page
change only the device they are pressed on. That choice stands until the shared value it was
made against changes, so an edit to `layout.json` is always seen.

`theme.css` (`.iris-theme` is the drawing area while Settings keeps it dark; without it, that area
keeps its own colors):

```css
:root, .iris-theme {
  --iris-accent: light-dark(#0a6b5c, #7fd1c0); /* accent color, light and dark theme */
  --iris-radius-lg: 10px;
  --iris-font-body: "Satoshi", sans-serif;
  --cd-page-max: 1440px;       /* page width */
  --cd-t-verdict: 40px;        /* headline size */
  --cd-dial-size: 220px;       /* a provider's gauge */
}
```

Everything built in sits in a CSS cascade layer and these two files do not, so whatever they
set wins in both themes, without `!important`.

### Accent color

`"accent": "#006387"` in `layout.json` recolors the whole dashboard from one color: buttons,
selection, the drawings, and a faint tint in the surfaces. `plum` (the default) and `cobalt`
are Iris's own palettes. Any other color keeps its hue and strength, while lightness is set
per role so text and drawings stay readable in both themes; the rules are in
`src/styles/accent.css` and `src/styles/theme.css`. The presets in Settings are the `ACCENTS`
list in `src/prefs.ts`. Green, amber, orange and red already mean something, so they make poor
accents, and Settings says so when one is picked (`accentClash`).

To set exact colors instead, override the tokens themselves in `theme.css`, on
`:root, .iris-theme`:
`--iris-accent`, `--iris-accent-hover`, `--iris-accent-soft` and `--iris-accent-ink`.

Iris tokens are listed in `src/iris/tokens.css`. Conduit's own are in `src/styles/theme.css`.

## 2. Addresses

Everything can be linked, and Back returns to where the reader was:

| Address | Opens |
| --- | --- |
| `/?tab=traffic` | A page: `accounts` (Pool), `resets` (Forecast), `models`, `traffic`, `activity` |
| `/?tab=traffic&show=problems` | One of a page's lists. Traffic has `problems` and `threads` |
| `/?provider=claude` | Every page narrowed to one provider |
| `/?account=<id>`, `/?model=<id>`, `/?request=<id>` | An account, a model or a request in the panel beside the page |
| `/?connect=claude` or `/?connect=new` | A sign-in, or the choice of provider |
| `/?settings=routing` | A section of Settings: `general`, `providers`, `routing`, `clients`, `connect`, `alerts`, `about` |
| `/?scenario=attention` | A demo situation: `healthy`, `credits`, `attention`, `stale`, `empty` (the first visit) |
| `/?scenario=fleet` | A large demo pool: `many` (24 accounts), `fleet` (40), `swarm` (64) |

## 3. Where things live

```
web/
  index.html              Applies the saved appearance before first paint
  src/
    App.tsx               The shell: header, one page, the panel beside it, search
    store.tsx             useConduit(): the payload, everything derived from it, every action
    place.ts              Where the reader is, kept in the address
    prefs.ts              layout.json defaults, this device's own choices, accents, drawings
    api.ts, types.ts      The control API and its shapes
    traffic.ts            Recent requests, read once for the whole page

    model.ts              Pools and cells: the payload as providers and accounts in line
    limits.ts             What a provider reports: the plan, 5-hour windows, limits per model
    line.ts               Where an account stands and why, who is next, the gauge's pieces
    capacity.ts           The pace of a provider and of each limit, from the last hours of readings
    banked.ts             Banked resets: when using one pays off, what to advise, and the words for it
    ahead.ts              The week played forward by the routing rules
    outlook.ts            That week in words: does it last, and what happens when it does not
    hold.ts               Why an account or a whole provider cannot take requests, one cause each
    headline.ts           The page's answer in one sentence, and the figures beside it
    words.ts              What a model can do and what became of a request, in plain words
    notices.ts            What a message says after an action
    format.ts             Names, percentages, times, token counts
    steer.ts, search.ts   Which routing changes are offered; how search finds things
    clock.ts              How far this device's clock is off, so a new reading is never in its future
    focus.ts              Keeps the keyboard's place when the pressed button goes away

    components/           Shared pieces: Gauge, ProviderColumns, River, Table, SteerMenu, BankedReset, ...
    views/                One file per drawing: Dials, Bars, Cells, Timeline, Table
    tabs/                 One file per page, listed in tabs/index.ts and tabs/meta.ts
    panel/                What opens beside the page: account, model, request, sign-in
    connect/              Signing in, the first visit, and setting up a tool. The rules in
                          providers.ts are repeated in cmd/conduit/rules.go; a Go test compares them
    settings/             One file per section, listed in settings/index.ts and settings/meta.ts
    styles/               index.css sets the layers; theme.css holds the tokens; then one file
                          per area: shell, pool, pages, panel, settings, start
    iris/                 Iris, copied in. Read-only except react.tsx
```

All of these except `focus.ts`, and `prefs.ts` too, are plain functions with tests in `test/`.
Change behavior there first. `test/browser.mjs` then drives the compiled program.

Rules of the road:

- Components get everything from `useConduit()`. Use `useConduitData()` in one that does not
  depend on the address, so it does not redraw when a panel opens.
- The order of accounts is the server's. Never sort or rank them in the page.
- One thing has one name everywhere: first in line, in use, next, resting, paused, set
  aside, held back, used up, left, resets, banked reset. `line.ts` is where those words come
  from. What became of a request has the same words in the terminal: change `requestCause` in
  `words.ts` together with the one in `cmd/conduit/cli_ops.go`.
- An account is "in use" only when it answered a request in the last 15 minutes.
- Colors come from tokens. Never write a hex value in a component or a style sheet.
- A missing reading is shown as unknown, never as zero: a dashed outline in `--cd-outline`
  and a word or a question mark where the figure would be.
- The weekly allowance is the accent and the 5-hour window is ember (`--cd-weekly`,
  `--cd-session`), in every drawing. Full strength is the account first in line, the quiet
  tone is the rest of the line, neutral is an account the reader has parked, red is nearly
  gone. Every tone keeps 3:1 against its track in every accent.
- Identity discs say whose something is, never how it is doing.
- No accent-colored lines or stripes along an edge. Boundaries are neutral hairlines.
- Nothing sits in a box, and there are no gradients. Zones are told apart by space.
- Estimates name an hour, never a minute (`formatAbout`). A reset is on the clock and does.
- A name never changes routing. In search, an account's name opens it, and a pin or a pause
  shows only after a verb.
- Routing changes go through `route()`, which offers Undo and warns when a rule leaves a
  provider with nobody.
- A banked reset is used through `refill()`, and nothing takes that back. Ask first, send the ID
  of the very reset the question was about, and never offer Undo.
- When a banked reset pays off is the gateway's rule, in `internal/pool/reset_plan.go`. The
  forecast and the advice go by the copy in `banked.ts`. Change both together. An account with a
  `resetPlan` and no `doubt` stands in line by that time when it comes before its own reset, so
  never say that it goes first because its week resets soonest.
- Anything loaded later goes through `later()` (`later.ts`), so it is read ahead while the
  page is idle and still opens after Conduit has stopped.
- Use `providerLabel(id, data.pool.providerNames)` for display and keep the original ID in
  URLs, commands and API requests.
- A color built from Iris tokens is declared on `:root, .iris-theme` in `theme.css`, or the
  always-dark drawing area keeps the page's value.
- No em dashes in copy.

## 4. Add a page

1. Create `src/tabs/SpendTab.tsx` with a default export:

```tsx
import { useConduit } from "../store";

export default function SpendTab() {
  const { data, scope, now } = useConduit();
  return (
    <>
      <header className="cd-pagehead"><div><h1>Spend</h1><p>One sentence that answers it.</p></div></header>
      …
    </>
  );
}
```

2. Describe it in `TAB_META` in `src/tabs/meta.ts` (id, label, icon, description, keywords).
3. Add its component to `PAGES` in `src/tabs/index.ts`:

```ts
spend: later(() => import("./SpendTab")),
```

It now appears in the header, in Settings (order and visibility) and in search. Honor `scope`
(a provider or `null`) so the page can be narrowed.

## 5. Add a drawing

1. Create `src/views/RingsView.tsx`. A drawing of each provider uses `ProviderColumns`, which
   supplies the name, the steering menu and the accounts in line, and calls `draw` with the
   pool and the account being pointed at. Each pool has its accounts as `cells`, in line
   order, with `weeklyLeft`, `sessionLeft`, their reset times and `burning`.
2. Name it in `AllowanceView` (`src/types.ts`) and in `VIEWS` (`src/prefs.ts`), and add its
   component and icon to `src/tabs/PoolTab.tsx`. The server checks the name too: add it to
   `internal/ui/ui.go`.

It appears in the switch, in Settings and in search, and `"view": "rings"` selects it.

## 6. Add a setting or a section

A section is built with `SettingsSection` and `SettingsRow`, described in
`src/settings/meta.ts` and added to `src/settings/index.ts`. List what can be set in `finds`,
so search leads to it. Sections that change the layout call `saveLayout()` with only the
fields that changed, and save as you go. Sections that change routing or clients keep a draft
(`useDraft`) and show a save bar.

## 7. Work with the bundled components

The dashboard includes the Iris components it uses. Import them from
`src/iris/react.tsx`. Build Conduit-specific components in `src/components/`.
See the [Iris notice](src/iris/NOTICE.md) for attribution and local changes.

## 8. Run and check

From the repository root, install the public dependencies and build the dashboard
once so Go can embed it. Start the demo with synthetic accounts and temporary state.

```bash
npm --prefix web ci --ignore-scripts
npm --prefix web run build
CONDUIT_STATE_DIR="$(mktemp -d)" go run ./cmd/conduit serve --demo --control-addr 127.0.0.1:8325
```

In a second terminal at the repository root, start live reload on port 8319. It reads from the
demo. Changes such as a pin are refused there, because they come from another address; use the
demo's own port to try those.

```bash
CONDUIT_API_TARGET=http://127.0.0.1:8325 npm --prefix web run dev
```

Run the checks before finishing.

```bash
npm --prefix web run build     # type-checks, then writes internal/ui/dist
npm --prefix web test          # the plain functions
go vet ./... && go test ./...
go build -o bin/conduit ./cmd/conduit && npm --prefix web run test:browser
```

`test:browser` drives the compiled binary. It uses Playwright's own Chromium, or the one named
in `CONDUIT_TEST_CHROMIUM`.

Look at the result in both themes, in each drawing, and at phone width (390px). Check one
account (`/?provider=xai`), a first visit (`/?scenario=empty`) and a large pool
(`/?scenario=fleet`): someone with dozens of accounts should still see the whole pool on one
screen.
