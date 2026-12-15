# Conduit dashboard: guide for agents

The dashboard is one page (React, TypeScript, Vite) embedded in the Conduit binary.
It is built to be changed. Most changes need no code at all.

## 1. Change it without rebuilding

Conduit reads three plain files from `~/.config/conduit/ui/` on every page load.
Edit them directly, or through `POST /api/ui/config`, then reload the browser.

| File | What it controls |
| --- | --- |
| `layout.json` | Title, theme, accent color, allowance view, top band, density, left or used figures, tab order and visibility |
| `theme.css` | Design tokens: any `--iris-*` or `--cd-*` custom property |
| `custom.css` | Any other CSS. Loaded last, so it wins |

`layout.json`:

```json
{
  "version": 3,
  "title": "Conduit",
  "appearance": "system",
  "accent": "plum",
  "density": "comfortable",
  "view": "dials",
  "masthead": "match",
  "showRemaining": true,
  "tabs": ["accounts", "models", "resets", "traffic", "activity"],
  "hiddenTabs": [],
  "defaultTab": "accounts"
}
```

`appearance` is `system`, `light` or `dark`. `accent` is `plum`, `cobalt` or any color
written as `#rrggbb`. `density` is `comfortable` or `compact`. `view` is how the allowance
is drawn: `dials`, `bars`, `cells` or `timeline`. `masthead` is `match` (the top of the
page follows the theme) or `dark` (it stays dark in either theme). Any field may be left out. Tab ids the dashboard does not
know are ignored, and tabs missing from `tabs` are appended.

`theme.css`:

```css
:root {
  --iris-accent: #0a6b5c;      /* accent color, light theme */
  --iris-radius-lg: 10px;      /* panel corners */
  --iris-font-body: "Satoshi", sans-serif;
  --cd-page-max: 1440px;       /* page width */
  --cd-t-verdict: 40px;        /* headline size */
  --cd-dial-size: 160px;       /* largest a dial may be */
}
```

### Accent color

`"accent": "#006387"` in `layout.json` recolors the whole dashboard from one color:
buttons, selection, the pool board, and a faint tint in the surfaces. `plum` (the
default) and `cobalt` are Iris's own palettes. Any other color keeps its hue and
strength, while lightness is set per role so text stays readable in both themes; the
rules are in `src/styles/accent.css`. Presets shown in Settings are the `ACCENTS` list
in `src/prefs.ts`. Green, amber and red mark status, so they make poor accents.

To set exact colors instead, override the tokens themselves in `theme.css`:
`--iris-accent`, `--iris-accent-hover`, `--iris-accent-soft` and `--iris-accent-ink`.

Iris tokens are listed in `src/iris/tokens.css` (light, dark and cobalt blocks).
Conduit's own tokens are in `src/styles/theme.css`.

## 2. Addresses

Every view can be linked:

| Address | Opens |
| --- | --- |
| `/?tab=traffic` | A tab |
| `/?provider=claude` | Every tab narrowed to one provider |
| `/?settings=routing` | The Settings window at a section |
| `/?settings=providers` | Provider names and archived accounts |
| `/?settings=alerts` | [Alert rules, webhooks and history](../docs/alerts.md). Demo mode simulates all deliveries. |
| `/?account=<id>` or `/?model=<id>` | An active or archived account, or a model detail |
| `/?scenario=attention` | A demo scenario (`healthy`, `credits`, `attention`, `stale`, `empty`) |
| `/?scenario=fleet` | A large demo pool: `many` (24 accounts), `fleet` (40), `swarm` (64) |

## 3. Where things live

```
web/
  index.html              Applies saved appearance before first paint
  src/
    main.tsx              Stylesheet order, then <App />
    App.tsx               The page: TopBar, Hero, tabs
    store.tsx             useConduit(): the payload, derived data and every action
    model.ts              Pure functions: pools, burn order, verdict, headline figures
    format.ts             Names, percentages, times, token counts
    prefs.ts              layout.json defaults, the accent presets, the list of views
    api.ts, types.ts      The control API and its shapes
    components/
      TopBar, Hero        The band at the top: bar, verdict, headline figures, allowance
      Allowance.tsx       The view switch and which view is drawn
      Kpis, Verdict       The headline figures and the one-sentence answer
      RoutingNotice.tsx   The line in the band while a manual routing rule is on
      Identity.tsx        The colored discs that say whose something is
      RowList, Meter      Phone rows and the small table meter
      Palette, Mark       Command-K and the Conduit mark
    views/                One file per allowance view: Dials, Bars, Cells, Timeline
    tabs/                 One file per tab, listed in tabs/index.ts
    settings/             One file per section, listed in settings/index.ts
    dialogs/              Account and model detail; AccountRouting.tsx holds pin and pause
    styles/theme.css      Conduit's tokens: sizes, and the colors of the drawings
    styles/accent.css     Builds the accent family and neutrals from one chosen color
    styles/app.css        Layout and drawing rules, in page order, all prefixed cd-
    styles/fonts.css      Figtree (SIL OFL), files in src/fonts/
    iris/                 Iris, copied in. Read-only except react.tsx
```

Rules of the road:

- Components get everything from `useConduit()`. Nothing is passed down as props.
- Arithmetic on the payload belongs in `model.ts`, wording and units in `format.ts`.
- Use Iris components from `src/iris/react.tsx` before writing a new one.
- Colors come from tokens. Never write a hex value in a component or in `app.css`.
- A reading that is missing is shown as unknown, never as zero: a dashed outline in
  `--cd-outline` and a word (Off, Unknown) where the figure would be.
- No accent-colored lines or stripes along an edge. Boundaries are neutral.
- Nothing sits in a box. Zones are told apart by the band, by space and by hairlines.
- The weekly allowance is the accent and the 5-hour window is ember (`--cd-weekly`,
  `--cd-session`), in the drawings, the table meters and the account window alike. Red
  means nearly gone. Identity discs say whose, never how it is doing.
- State is said in words and in the status colors, and only when there is a state to
  report. Under a "ready" verdict the headline figures stay neutral.
- An account the reader has parked (paused, or set aside by a pin) is not a problem: it
  is drawn in neutral (`--cd-parked`) with a plain word, never in a warning color.
- Manual routing goes through `route()` from `useConduit()`, which posts to
  `/api/v1/overrides`, reloads and says what changed. `overrides` lists the rules in force.
- Use `providerLabel(id, data.pool.providerNames)` for display and keep the original ID in URLs, login commands and API requests. Search includes both names and IDs.
- `pool.accounts` drives routing, meters and forecasts. Only account details, history and recovery views should look up `pool.archivedAccounts`. The store exposes `rename()` and `changeArchive()` for edits.
- The top band follows the theme by default. Set to stay dark, it is a nested Iris dark
  theme (`.iris-theme[data-theme="dark"]`). A color
  built from Iris tokens must be declared on `:root, .iris-theme` in `theme.css`, or the
  band will keep the page's value.
- No em dashes in copy.

## 4. Add a tab

1. Create `src/tabs/SpendTab.tsx`:

```tsx
import { useConduit } from "../store";

export function SpendTab() {
  const { data, scope, layout, now } = useConduit();
  return <div className="cd-panel">…</div>;
}
```

2. Add one line to `TABS` in `src/tabs/index.ts`:

```ts
{ id: "spend", label: "Spend", description: "Credits spent this week", component: SpendTab },
```

It now appears in the tab strip, in Settings (order and visibility) and in `Cmd+K`.
Honor `scope` (a provider or `null`) so the pool board can narrow it.

## 5. Add an allowance view

1. Create `src/views/RingsView.tsx`. Read `pools` from `useConduit()`; each pool has its
   accounts as `cells`, already in burn order, with `weeklyLeft`, `sessionLeft`, their
   reset times and `burning`. `views/shared.tsx` has the provider heading, the grouped
   layout that dials and bars use, and the wording helpers. Inside that grouped layout
   `--cd-slot` is the width one account gets, so a drawing sized from it is the same size
   for every provider. `views/layout.ts` decides how providers and accounts are set out
   as the pool grows; `usePoolDensity()` tells a view how crowded the pool is (`roomy`,
   `snug`, `dense`), so it can tighten its own drawing.
2. Add it to `VIEWS` in `src/prefs.ts`, and to `COMPONENTS` and `ICONS` in
   `src/components/Allowance.tsx`.

It appears in the switch beside the allowance, in Settings and in `Cmd+K`, and
`"view": "rings"` in `layout.json` selects it.

## 6. Add a settings section

1. Build the section with `SettingsSection` and `SettingsRow`, as in `src/settings/AlertsSettings.tsx`.
2. Register its label, description and icon in `src/settings/meta.ts` and its component in `src/settings/index.ts`.

Sections that change the layout call `saveLayout()` and save as you go. Sections that
change routing or clients keep a draft and show a `ChangeBar` with Save.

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

In a second terminal at the repository root, start live reload on port 8319.

```bash
CONDUIT_API_TARGET=http://127.0.0.1:8325 npm --prefix web run dev
```

Run the checks before finishing.

```bash
npm --prefix web run build     # type-checks, then writes internal/ui/dist
go vet ./... && go test ./...
```

Look at the result in both themes, in each allowance view, and at phone width (390px).
The views, the tabs and the Settings window all have narrow layouts that are easy to break.
Check a large pool too (`/?scenario=many`, `fleet`, `swarm`): someone with dozens of
accounts should still get a band that fits a screen.
