---
name: Conduit
description: The pool, read in one look. A one-page dashboard for pooled AI subscriptions, built on the Iris design system.
colors:
  accent: "#50236d"
  accent-deep: "#35134f"
  accent-weak: "#e5dbea"
  on-accent: "#ffffff"
  weekly-quiet: "color-mix(in oklab, #50236d 82%, #e6e2e9)"
  session: "#b44417"
  session-quiet: "color-mix(in oklab, #b44417 92%, #e6e2e9)"
  identity-purple: "#35134f"
  identity-red: "#cf303e"
  identity-orange: "#e66d17"
  identity-gold: "#c38307"
  ok: "#24704c"
  warn: "#865511"
  danger: "#b32342"
  note: "#355cac"
  band: "#17141d"
  band-track: "color-mix(in oklab, #eee9f1 14%, #17141d)"
  band-match: "#e9e6ec"
  canvas: "#f0eff1"
  panel: "#f7f6f7"
  panel-2: "#e6e2e9"
  border: "#dcd7df"
  border-strong: "#9a929c"
  text: "#27222b"
  text-2: "#68616e"
  dark-accent: "#c5a8dd"
  dark-accent-deep: "#dcc4ed"
  dark-accent-weak: "#3b2a4a"
  dark-on-accent: "#2d173d"
  dark-session: "#ef9b63"
  dark-identity-purple: "#825aa5"
  dark-canvas: "#1a1720"
  dark-panel: "#25202d"
  dark-panel-2: "#33293e"
  dark-border: "#3a3142"
  dark-border-strong: "#6c6672"
  dark-text: "#eee9f1"
  dark-text-2: "#b5aabb"
  dark-ok: "#91c9ab"
  dark-warn: "#f5c87b"
  dark-danger: "#ff8ca3"
  accent-indigo: "#4340bd"
  accent-cobalt: "#275ac7"
  accent-ocean: "#006387"
  accent-magenta: "#8b2395"
  accent-graphite: "#3f434c"
typography:
  verdict:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "40px"
    fontWeight: 650
    lineHeight: 1.08
    letterSpacing: "-0.028em"
  kpi:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "30px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.03em"
  dial:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "28px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.035em"
  figure:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "26px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.025em"
  stat:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "22px"
    fontWeight: 650
    letterSpacing: "-0.02em"
  section:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "18px"
    fontWeight: 650
    letterSpacing: "-0.015em"
  wordmark:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 700
    letterSpacing: "-0.015em"
  name:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 650
    letterSpacing: "-0.01em"
  copy:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 400
    lineHeight: 1.55
  body:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 400
    lineHeight: 1.45
  control:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14px"
    fontWeight: 600
    lineHeight: 1
  tab:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 600
    lineHeight: 1
  caption:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: 1.4
  caption-sm:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "12px"
    fontWeight: 400
    lineHeight: 1.3
  mono:
    fontFamily: "ui-monospace, SF Mono, Menlo, Consolas, Liberation Mono, monospace"
    fontSize: "12.5px"
    fontWeight: 400
    lineHeight: 1.6
rounded:
  column: "4px"
  sm: "6px"
  cell: "6px"
  md: "12px"
  row: "14px"
  lg: "18px"
  pill: "999px"
spacing:
  s-1: "4px"
  s-2: "8px"
  s-3: "12px"
  s-4: "16px"
  cell-gap: "4px"
  row-pad: "16px"
  gutter: "clamp(16px, 4vw, 40px)"
  page-max: "1240px"
  bar-h: "60px"
  dial-size: "116px"
  plot-h: "150px"
  column-w: "26px"
  column-w-thin: "11px"
  cell-h: "20px"
  lane-h: "28px"
components:
  band:
    backgroundColor: "{colors.band}"
    textColor: "{colors.dark-text}"
  band-matching-page:
    backgroundColor: "{colors.band-match}"
    textColor: "{colors.text}"
  top-bar:
    backgroundColor: "{colors.band}"
    typography: "{typography.wordmark}"
    height: "60px"
  verdict:
    textColor: "{colors.dark-text}"
    typography: "{typography.verdict}"
  kpi:
    textColor: "{colors.dark-text}"
    typography: "{typography.kpi}"
    padding: "2px 0 2px 20px"
  button-primary:
    backgroundColor: "{colors.accent}"
    textColor: "{colors.on-accent}"
    typography: "{typography.control}"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "36px"
  button-primary-hover:
    backgroundColor: "{colors.accent-deep}"
    textColor: "{colors.on-accent}"
  button-outline:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    typography: "{typography.control}"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "36px"
  button-outline-hover:
    backgroundColor: "{colors.panel-2}"
  button-sm:
    typography: "{typography.caption}"
    rounded: "{rounded.pill}"
    padding: "0 10px"
    height: "30px"
  icon-button:
    textColor: "{colors.text-2}"
    rounded: "10px"
    size: "32px"
  icon-button-hover:
    backgroundColor: "{colors.panel-2}"
    textColor: "{colors.text}"
  tab-list:
    backgroundColor: "{colors.panel-2}"
    textColor: "{colors.text-2}"
    typography: "{typography.tab}"
    rounded: "{rounded.pill}"
    padding: "3px"
  tab-selected:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "30px"
  identity-disc:
    backgroundColor: "{colors.identity-purple}"
    textColor: "{colors.on-accent}"
    rounded: "{rounded.pill}"
    size: "34px"
  identity-disc-sm:
    rounded: "{rounded.pill}"
    size: "26px"
  provider-group:
    rounded: "{rounded.row}"
    padding: "12px 22px 6px"
  provider-group-selected:
    backgroundColor: "{colors.dark-accent-weak}"
    rounded: "{rounded.row}"
  account-slot:
    typography: "{typography.caption}"
    rounded: "{rounded.md}"
    padding: "8px 4px 10px"
  dial:
    typography: "{typography.dial}"
    size: "116px"
  dial-track:
    backgroundColor: "{colors.band-track}"
  dial-arc-weekly:
    backgroundColor: "{colors.dark-accent}"
  dial-arc-session:
    backgroundColor: "{colors.dark-session}"
  column-weekly:
    backgroundColor: "{colors.dark-accent}"
    rounded: "{rounded.column}"
    width: "26px"
  column-session:
    backgroundColor: "{colors.dark-session}"
    rounded: "{rounded.column}"
    width: "11px"
  pool-row:
    rounded: "{rounded.row}"
    padding: "16px 18px"
  cell-track:
    backgroundColor: "{colors.band-track}"
    rounded: "{rounded.cell}"
    height: "20px"
  cell-fill:
    backgroundColor: "{colors.weekly-quiet}"
    rounded: "{rounded.cell}"
  cell-fill-burning:
    backgroundColor: "{colors.accent}"
  cell-fill-low:
    backgroundColor: "{colors.danger}"
  timeline-bar:
    backgroundColor: "{colors.band-track}"
    rounded: "{rounded.column}"
    height: "12px"
  timeline-bar-session:
    backgroundColor: "{colors.band-track}"
    rounded: "3px"
    height: "5px"
  meter-track:
    backgroundColor: "{colors.panel-2}"
    rounded: "{rounded.pill}"
    width: "72px"
    height: "6px"
  field:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.md}"
    padding: "8px 10px"
    height: "36px"
  dialog:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    rounded: "{rounded.lg}"
    width: "560px"
  settings-window:
    backgroundColor: "{colors.panel}"
    rounded: "{rounded.lg}"
    width: "960px"
    height: "min(780px, 92vh)"
---

# Design System: Conduit

## Overview

**Creative North Star: "The One-Look Gauge"**

Conduit's dashboard is a single working page whose whole job is to answer "how much is left" before the reader has finished glancing at it. The top of the page is one full-width band of instruments: a verdict in a sentence, four headline figures, and the allowance, where every account is drawn and not listed. The reader chooses how it is drawn: as dials, bars, cells or a timeline. Below the band, one tab at a time sits on the open page as ruled rows, and a Settings window holds everything that is not data.

The visual world is Iris, copied into the repository under `web/src/iris/` and treated as read-only. Iris supplies the palettes, both themes, the semantic roles (`--iris-ui-*`), the ember companion color, the identity ramp and the components. Conduit adds a thin layer on top: its own tokens (prefix `--cd-`), an accent builder that derives a whole color family from one user-chosen color, layout rules and drawings (classes prefixed `cd-`), and Figtree as the bundled face. The band is dark in either page theme by default, built as a nested Iris dark theme with a wash of the accent rising from its corner, so the drawings read like lit instruments. The page beneath it follows the reader's theme. Nothing on the page sits in a box: zones are told apart by the band, by space and by neutral hairlines.

The system is built to be changed. Accent, appearance, the allowance view, the band, density, tab order and visibility, and any token can be changed at runtime from `~/.config/conduit/ui/` without a rebuild, so no value here should be read as a fixed brand color. Purple is the default accent, not the brand. The dashboard refuses both the category default of a KPI card grid and a wall of text: it draws the allowance, shows one data view at a time, and puts detail in dialogs.

**Key Characteristics:**
- One band of instruments at the top: verdict, four figures, and every account's allowance drawn in the view the reader chose.
- Four interchangeable drawings of the same data (Dials, Bars, Cells, Timeline), with shared headings, wording and colors.
- Two data colors: the accent for the weekly allowance, ember for the 5-hour window. The account being burned is full strength; queued accounts are quieter.
- Identity discs say whose something is, one color per provider. They never say how it is doing.
- No boxes on the page. The band, space and neutral hairlines do the separating.
- Unknown is drawn as unknown and signed out as Off. Never a zero.
- One family, fixed sizes, large numerals.
- Light and dark are equal citizens for the page; the band stays dark unless the reader sets it to match.

## Colors

A softly tinted gray page under a near-black band, one accent that the user picks, ember as its companion in the drawings, a four-color identity ramp for providers, and three state colors kept out of decoration.

All color is consumed through Iris's roles (`--iris-ui-canvas`, `--iris-ui-panel`, `--iris-ui-panel-2`, `--iris-ui-border`, `--iris-ui-border-strong`, `--iris-ui-text`, `--iris-ui-text-2`, `--iris-ui-accent` and its family, `--iris-ui-ok`, `--iris-ui-warn`, `--iris-ui-danger`) and Conduit's data tokens in `web/src/styles/theme.css` (`--cd-weekly`, `--cd-weekly-quiet`, `--cd-session`, `--cd-session-quiet`, `--cd-track`, `--cd-critical`). The data tokens are declared on the page, on every nested Iris theme and on the band, so each scope works them out from its own colors. Components and `app.css` never write a hex value. The frontmatter records the default plum palette in the light theme, with the dark theme under `dark-` keys. Inside the default dark band every role resolves to its `dark-` value.

### Primary
- **Plum** (`accent`, dark theme and band `dark-accent`): the default accent, and the weekly allowance in every drawing (`--cd-weekly`). It also fills the primary button, the table meters, the checked switch, the wordmark's mark and the focus outline, colors the "Burning now" line, and washes the band's corner at 20% strength. The browser-tab icon is the same mark, redrawn in the chosen accent. In the dark theme and in the band the accent becomes a pale tint and its ink turns dark.
- **Plum Deep** (`accent-deep`): the hover fill of the primary button.
- **Plum Wash** (`accent-weak`): the full tint behind the provider the tabs are narrowed to, pressed icon buttons, and text selection.
- **Queued Weekly** (`weekly-quiet`): the accent mixed 82% into the track, in oklab. It draws the weekly allowance of accounts waiting their turn, so the burning account is the strongest mark in its group while queued marks keep at least 3:1 against the track.

### Secondary
- **Ember** (`session`, dark theme and band `dark-session`): Iris's ember, the accent's companion. It draws the 5-hour window in every view: the inner arc of a dial, the narrow column, the thin timeline bar. It is a data color and never a state.
- **Queued Ember** (`session-quiet`): ember mixed 92% into the track, for the 5-hour window of accounts that are not being burned.

The accent itself is selectable. Only one accent is on screen at a time:
- **Cobalt** (`accent-cobalt`): Iris's second native palette, with its own cooler neutrals and its own ember in both themes (`data-palette="cobalt"`).
- **Indigo, Ocean, Magenta, Graphite** (`accent-indigo`, `accent-ocean`, `accent-magenta`, `accent-graphite`): the plain-color presets offered in Settings beside Plum and Cobalt. Any other `#rrggbb` works the same way.

### Tertiary
Identity colors, from the Iris identity ramp. Each provider keeps one, sampled by its position in the provider order, and its accounts share it.
- **Identity Purple, Red, Orange, Gold** (`identity-purple`, `identity-red`, `identity-orange`, `identity-gold`; purple lightens to `dark-identity-purple` in dark scopes): the fill of identity discs, with white initials. They appear nowhere else.

State colors. They are reserved for state and are never used as accents or decoration.
- **Ready Green** (`ok`, `dark-ok`): the verdict dot and status labels when everything is ready.
- **Warning Amber** (`warn`, `dark-warn`): on credits, held back, a stale freshness line, a headline figure that needs attention, and the mark of the credit-carrying account.
- **Critical Red** (`danger`, `dark-danger`, also `--cd-critical`): a weekly allowance at or under 15% left, a signed-out account, a provider with nothing ready, and failure notices.
- **Note Blue** (`note`): Iris's informational tone, available to notices.

### Neutral
- **Band Black** (`band`): the surface of the top bar and hero when the band is dark, Iris's dark band color. With `masthead: "match"` the band takes the page theme's shell color instead (`band-match` in light).
- **Band Track** (`band-track`): the empty part of any drawing in the band, the band's ink mixed 14% into its own surface (8% when the band matches a light page), so every mark keeps 3:1 against it. Outside the band the track is Soft Fill.
- **Shell Gray** (`canvas`, `dark-canvas`): the page background, and the background of sticky table headers.
- **Paper** (`panel`, `dark-panel`): dialogs, the Settings window, fields, and the sliding thumb in tabs and segmented controls. Nothing on the page itself is paper.
- **Soft Fill** (`panel-2`, `dark-panel-2`): meter tracks, the tab list trough, and hover fills.
- **Hairline** (`border`, `dark-border`): row dividers, the lines between providers and between headline figures, the edges of the band, and plot gridlines.
- **Strong Hairline** (`border-strong`, `dark-border-strong`): the rule under a table header, the top of a ruled list, a plot's baseline, field and outline-button borders, and the dashed outline of a missing reading.
- **Ink** (`text`, `dark-text`): primary text and the pace tick.
- **Quiet Ink** (`text-2`, `dark-text-2`): secondary text, captions, table headers, resting icons.

### The chosen accent
One color goes in (`accent` in `layout.json`, or the picker in Settings) and the whole accent family and the neutrals come out, for both themes and for the band. `plum` and `cobalt` switch Iris's own palettes and are untouched. Any other hex is rebuilt in `web/src/styles/accent.css`:
- Only the hue and the strength (chroma) of the chosen color are kept. Lightness is set per role.
- Light theme accent: lightness clamped to 0.30 through 0.47, chroma capped at 0.19, so white text always sits on it. Dark theme accent: lightness fixed at 0.79, chroma capped at 0.11, with a dark ink of the same hue at 0.25.
- Hover is 0.08 darker in light and 0.86 in dark. The wash is 0.905 in light and 0.32 in dark.
- Each neutral, the band included, copies the lightness of the Iris plum token it replaces and takes a small fraction of the accent's chroma, so a gray accent gives gray surfaces and a vivid accent gives a faint tint.
- A browser without relative colors or `light-dark()` skips the file and keeps plum.

### Named Rules
**The Chosen Accent Rule.** Purple is a default, not a brand color. Never hard-code the accent; always go through `--iris-ui-accent` and its family so any chosen color works in both themes and in the band.

**The Two Data Colors Rule.** The accent is the weekly allowance and ember is the 5-hour window, in every view and in the legend. Strength says who is working: full strength for the account being burned, the quieter mix for accounts waiting. Do not add a third data color, and do not swap the two.

**The State Only Rule.** Green, amber and red mean ready, warning and critical. They are left out of the accent presets on purpose and are never used to decorate. Ember is not a state: it never marks a warning, and a warning is never drawn in ember.

**The Identity Rule.** A disc names who something belongs to, one identity color per provider. It never changes with how the account is doing; state has its own colors and its own words.

**The Neutral Boundary Rule.** No decorative accent lines or stripes along any view, group or component edge. Accent stays inside content, icons and filled surfaces; boundaries are neutral hairlines. A selected provider is a full tint, never an edge. Focus outlines and the focused field edge are the system's focus mark, not decoration, and the amber outline on a credit-carrying cell and the dashed red outline on a signed-out cell are state on a whole mark, not accent.

## Typography

**Display Font:** Figtree (with ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif)
**Body Font:** Figtree, the same family
**Label/Mono Font:** the system monospace stack (ui-monospace, SF Mono, Menlo, Consolas), used only for model ids, keys, addresses and the CSS editors

**Character:** One friendly geometric sans for everything, set large where it carries a number, so hierarchy comes from size and weight alone. Figtree is a variable font bundled under the SIL Open Font License; Iris's preferred face, Satoshi, cannot be redistributed, so it is not shipped. A person who has Satoshi installed can set `--iris-font-body` in their runtime `theme.css`.

### Hierarchy
- **Verdict** (650, 40px, line-height 1.08, tracking -0.028em, balanced wrap): the page's one headline, the answer in a sentence. 30px at 760px and under; 32px in compact density.
- **Headline Figure** (650, 30px, line-height 1, tracking -0.03em): the four figures beside the verdict. 22px at 760px and under; 24px in compact density.
- **Dial Reading** (650, 28px, line-height 1, tracking -0.035em): the numeral in the middle of a dial, with a 13px percent sign at weight 600. 24px at 760px and under and in compact density.
- **Figure** (650, 26px, line-height 1, tracking -0.025em): the pooled percent beside a provider's heading and in a Cells row. 22px in compact density.
- **Stat** (650, 22px, tracking -0.02em): a tab's own summary figures, the same open row as the hero's a size down. 19px at 520px and under.
- **Section** (650, 18px, tracking -0.015em): "Allowance left", the one section heading in the band.
- **Wordmark** (700, 17px, tracking -0.015em): the product name in the top bar, set in type beside the mark.
- **Name** (650, 15px, tracking -0.01em): provider names in a heading.
- **Copy** (400, 15px, line-height 1.55, max 62ch): the verdict's supporting sentence.
- **Body** (400, 14px, line-height 1.45): the document default and table cells. Emphasis inside rows is 600 or 650.
- **Control** (600, 14px): button labels. Tabs and segments are 600 at 13px.
- **Caption** (400, 13px): secondary lines, tab introductions, table headers, freshness. Headline figure labels and account names under a drawing are 600; the value above a column is 650.
- **Caption Small** (400, 12px, line-height 1.3): an account's status line, legend entries, figure captions, timeline day labels. "Burning now" is 650.
- **Mono** (12.5px, line-height 1.6 in editors): code, ids and addresses only.

### Named Rules
**The Fixed Scale Rule.** Sizes are fixed pixels. Nothing scales with the viewport; the only changes are the stepped ones at narrow widths and in compact density. Every size is a token: Conduit's own are `--cd-t-verdict`, `--cd-t-kpi`, `--cd-t-dial`, `--cd-t-figure`, `--cd-t-stat`, `--cd-t-stat-phone`, `--cd-t-section`, `--cd-t-brand`, `--cd-t-name` and `--cd-t-code`, and the rest are Iris's `--iris-t-*`.

**The Tabular Figures Rule.** Numbers that sit in columns or update in place (percentages, positions, meter values, column values, budgets) use tabular figures.

**The One Family Rule.** No second display face and no serif. Weight 650 is the heading and numeral weight; 700 is reserved for the wordmark.

## Layout

Two zones, both centered on a column at most 1240px wide with a fluid gutter of `clamp(16px, 4vw, 40px)`.

1. **The band** runs the full width of the window and holds two parts on one surface.
   - **Top bar**, 60px, sticky, with a hairline beneath. Wordmark and mark on the left (with a Demo badge in demo mode); on the right the freshness line, then search, the light and dark swap, Check usage (outline) and Settings (primary).
   - **Hero**, padded 38px above and 26px below, with a hairline beneath and 30px between its rows. The first row is the verdict on the left (0.78 of the width) and four headline figures on the right (1.22), aligned to their bottoms. Under a hairline rule comes the allowance: a head row with "Allowance left", the legend and the view switch, then the drawing.
2. **The page** below the band, padded 30px above and 80px below: the tab list (Accounts, Models, Resets, Traffic, Activity), then exactly one tab's content, sitting directly on the page. When a provider is chosen in the band, a small scope line ("Showing Claude only" and a Show every provider button) sits level with the tab list on wide screens and above it at 760px and under.

In Dials and Bars, providers sit side by side, each as wide as its number of accounts (never under 190px), parted by a vertical hairline, with up to four accounts across inside a provider. Past nine accounts in total the providers wrap two to a row. Cells and Timeline stack providers as rows parted by a horizontal hairline. Every provider's heading has one height (46px) so drawings line up across providers.

Detail never expands the page. An account or a model opens a dialog; Settings opens a fixed-height window (960px wide, `min(780px, 92vh)` tall) with its sections as vertical tabs down the side (General, Routing, Clients, Connect, Customize, About) and only the section panel scrolling. Sections that change the layout save as you go; sections that change routing or clients keep a draft and show a save bar resting on the window's bottom edge.

Spacing is tight and regular: Iris's 4, 8, 12 and 16px steps inside components, 12px between the tab list and its content, 18px to 22px of inset inside a provider group or row.

### Density
`data-density="compact"` steps the verdict to 32px, headline figures to 24px, the figure to 22px, the dial reading to 24px, the dial to 98px, the bar plot to 118px, row padding to 10px, cell height to 14px and the timeline lane to 24px.

### Narrow layouts
- **Hero (1120px and under):** the headline figures move under the verdict, and the first one loses its leading hairline.
- **Dials and Bars (1040px and under):** two providers to a row. **At 680px and under:** one to a row with the dividing hairline above each, at most three accounts across, and a provider with one account sets its heading beside its drawing.
- **Cells (1040px and under):** name, cells and figure on the first line; the burning account and its sentence inline on a second line. **At 680px and under:** name and figure, then full-width cells, then the burning account with its text allowed to wrap.
- **Timeline (860px and under):** the day scale is hidden and each lane becomes name and reading on one line with its track beneath.
- **Headline figures (680px and under):** one strip, figure over label, with captions left to the tabs, so the drawing still starts inside the first screen.
- **View switch (under 560px):** icons only.
- **Tables to rows (under 700px):** tabs stop drawing tables and draw compact rows instead: each item is two short lines, the first saying what it is and its state, the second carrying labelled figures such as "Weekly 38%", with a hairline between items.
- **Tab content (container under 780px):** table cell padding tightens to 10px.
- **Tab row overflow (any width):** a tab row wider than the screen scrolls sideways and fades over its last 40px at each edge where more tabs continue. The fade follows the scroll position and disappears when everything fits or the end is reached.
- **Header (760px and under):** the freshness line is hidden; the verdict steps to 30px, headline figures to 22px, the dial to 112px and the plot to 132px. **At 520px and under:** search steps aside, Check usage keeps its icon and accessible name but drops its label, the Demo badge shortens, tab padding tightens to 9px so all five tabs fit, and the name is never the thing that gives way. **At 380px and under:** Settings drops its word and keeps its place.
- **Settings (under 760px):** section tabs turn horizontal. Two-column forms collapse to one at 600px and under.

### Runtime customization
Customization is part of the system, not an escape hatch. Three plain files in `~/.config/conduit/ui/` are read on every page load and load after every bundled stylesheet:
- `layout.json`: title, appearance (`system`, `light`, `dark`), accent (`plum`, `cobalt` or any `#rrggbb`), the allowance view (`view`: `dials`, `bars`, `cells` or `timeline`), the band (`masthead`: `dark` or `match`), density, left or used figures, tab order, hidden tabs and the default tab.
- `theme.css`: any `--iris-*` or `--cd-*` custom property.
- `custom.css`: any other CSS, loaded last, so it wins.

Because of this, every visual value must be a custom property, and new layout values belong in `web/src/styles/theme.css` as `--cd-` tokens. Saved appearance is applied before first paint so the page never flashes.

## Elevation & Depth

The page is flat and unboxed. Depth comes from one tonal step: the band, a near-black surface above a softly gray page, with a wash of the accent rising from its top left corner (a radial gradient of the accent at 20%, gone by 58%). Inside the band and on the page, nothing has a background of its own at rest. Hover and selection are fills, and structure is hairlines.

Shadows are structural and belong only to things that float above the page.

### Shadow Vocabulary
- **Thumb** (`box-shadow: 0 1px 4px rgb(25 20 30 / 0.1)`): the sliding pill in tabs and segmented controls, the one raised element inside the page.
- **Popover** (`--iris-shadow`: `0 1px 2px #1f1d220a, 0 20px 50px -18px #2a1b3a24` in light, `0 24px 60px -20px #000000a6` in dark): dialogs, the Settings window, tooltips and the save bar.
- **Scrim** (`#08060d80` with a 6px backdrop blur): behind an open dialog.

### Named Rules
**The No Box Rule.** Nothing on the page sits in a bordered or filled container: not a tab's content, not a provider, not a headline figure, not a settings row. Tell zones apart with the band, with space, and with a hairline between neighbors. Paper surfaces are for things that float: dialogs, the Settings window, tooltips.

**The One Band Rule.** The band is the only tinted surface on the page and there is one of it. If something needs to stand out, change its fill strength or its text weight, not its shadow, and do not start a second band.

## Shapes

Rounded and soft, with a clear ladder. Floating surfaces (dialogs, the Settings window) use the large radius (18px). Provider groups and rows take 14px (`--cd-row-radius`), seen only when hovered parts or the selected tint fill them. Fields, account slots and the vertical tab list use the standard radius (12px). Buttons, the tab list, segmented controls, search fields, badges and table meters are full pills. Cells are small rounded blocks (6px); columns have 4px top corners and a square foot on the baseline; timeline bars are 4px and 3px. Identity discs are circles (34px, 26px small). Icon buttons are 32px squares with 10px corners.

Dials are three-quarter rings that open at the bottom, drawn with round caps: a 9-unit outer stroke for the week and a 6-unit inner stroke for the 5-hour window on a 120-unit square, 116px across.

Borders are always 1px neutral hairlines. Dashed borders mean one thing only: no reading. The line between two providers is its own element, so it stays straight where the group has rounded corners for its selected tint, and it steps aside when either neighbor is selected.

## Components

Iris components are used as shipped from `web/src/iris/react.tsx`; reach for one of them before writing a new one. The components below are the ones that define the dashboard.

### The band (signature)
One surface for the top bar and the hero. Set to dark it is a nested Iris dark theme (`.iris-theme[data-theme="dark"]` with the page's palette), so every Iris component inside restyles itself without special cases. Set to match it uses the page theme's shell color. Its edges are neutral hairlines, and its only decoration is the accent wash behind the verdict.
- **Verdict:** an 11px status dot in the state color, the headline at 40px, and one sentence in quiet ink. The dot has no color when the state is unknown.
- **Headline figures:** four figures in a row (Ready on plan, Next reset, Use it or lose it, and Credit reserve or Requests today), each a 13px label at weight 600, a 30px figure with an optional 14px unit, and a 12px caption. They are parted by a hairline on the leading side and are never boxed. A figure turns amber or red only when its own state calls for it.
- **Top bar:** the mark is the only accent-colored element at rest besides the Settings button. The freshness line is caption text in quiet ink and turns amber when readings are stale or Conduit is not answering.

### Allowance (signature)
The allowance, drawn the way the reader chose. A head row carries the section heading ("Allowance left" or "Allowance used"), a legend, and the view switch.
- **Legend:** 10px rounded squares for Weekly (accent) and 5-hour window (ember), and in Dials a 2px ink tick for the time left in the week.
- **View switch:** an Iris segmented control with an icon and a label per view (Dials, Bars, Cells, Timeline). Choosing one redraws the allowance and saves `view` in `layout.json`. The same choice is offered in Settings.
- **Provider heading (every view):** the provider's identity disc, its name with a small filter icon, its account count, and on the right the pooled figure over "left this week" (omitted when the provider has one account, whose drawing already shows it). The name is a button: pressing it tints the whole provider with the accent wash, deepens its tracks, swaps the icon for a close mark, and scopes every tab below to that provider. Pressing it again clears the scope.
- **Account (Dials and Bars):** a button holding the drawing, the account's short name (13px, 600) and one status line (12px): "Burning now" in accent at 650, "On credits" or "Held back" in amber, "Signed out" in red, otherwise when it next resets in quiet ink. Hover fills the slot; a tooltip gives the full reading; pressing opens the account's dialog.
- **Shared states:** the burning account is full strength and queued accounts use the quieter mixes. At or under 15% left the weekly mark turns critical red. A missing reading is never a mark at zero.
- **Motion:** drawings ease in from empty on mount and ease to new values over 800ms with Iris's ease; color changes take 520ms. Reduced motion removes the transitions. Forced colors draw system borders on tracks and use Highlight for fills.

### Dials
One gauge per account, 116px across. The outer arc is the weekly allowance and the inner arc the 5-hour window, each over a track; a provider with no 5-hour window has no inner ring. A short ink tick just outside the ring marks how much of the week itself is left, so an arc that runs past its tick has allowance to spare. The reading sits in the middle: a 28px numeral with a small percent sign. With no reading the ring is a dimmed, empty track and the middle says "Unknown" in quiet ink; a signed-out account says "Off" in red. The credit-carrying account's outer track turns amber.

### Bars
Every account on one baseline, so heights compare across providers. Each plot is 150px tall with a strong hairline as its baseline and hairlines at the full and half levels. The weekly allowance is a 26px column with its value above it; the 5-hour window is an 11px column beside it, 5px apart. With no reading, or signed out, the weekly column is a full-height dashed outline with no fill and no value.

### Cells
Each provider as one row: heading, a bar of cells, the pooled figure, and the burning account with one sentence about its 5-hour window. There is one cell per account, left to right in burn order, equal width, 4px apart: a 20px track with a 6px radius, filled from the left, with the account's short name beneath. The burning account's name is ink at 650. The credit-carrying cell takes a full 1.5px amber outline on an amber wash. Unknown and signed-out cells have no fill and a dashed strong hairline; a signed-out cell's dashes and name are red. Rows are parted by a hairline and are not boxed.

### Timeline
The week ahead. A scale across the top reads "Now" and then each weekday, with a hairline running down through the lanes at each midnight. Each account is a lane: a small identity disc, its name and status line on the left; a 12px bar that runs from now to the moment its weekly allowance resets, filled by what is still unspent, with a 5px bar above it for the 5-hour window; and on the right the reading ("62% left") over when it resets. A full bar that ends soon is allowance about to be lost. An account with no known reset says so in words in place of a bar.

### Identity discs
Iris's Avatar with initials, filled from the identity ramp: one color per provider, shared by its accounts. 34px in provider headings and account rows, 26px in table rows and timeline lanes, with white initials at weight 650. They appear in provider headings, the Timeline, and the Accounts, Models and Resets tabs. A disc never changes color with state.

### Buttons
- **Shape:** full pills, 36px tall (30px for small), 14px side padding, 600 weight labels, 7px between icon and label.
- **Primary:** accent fill with on-accent text; hover goes to the deep accent. One per view: Settings in the top bar, Try again on the unreachable page, Save in a save bar.
- **Outline:** paper fill with a strong hairline; hover takes the soft fill. Used for Check usage and secondary actions.
- **Plain and danger:** transparent at rest, soft fill on hover; danger uses red text and a red wash on hover.
- **Icon buttons:** 32px squares, 10px corners, quiet ink turning to ink on hover; pressed state takes the accent wash.
- **Focus:** a 2px accent outline, offset 1px, following each control's own radius. Disabled is 50% opacity.

### Tabs and segmented controls
- **Style:** a pill-shaped trough (soft fill, hairline, 3px padding) with a paper thumb that slides under the selected item on a 520ms spring. Items are 30px tall, 13px at weight 600, quiet ink at rest and ink when selected or hovered.
- **Counts:** a small neutral pill beside a tab label (accounts needing attention on Accounts, windows expiring soon on Resets).
- **Vertical (Settings):** the trough takes the standard 12px radius, at least 172px wide, each item with a 16px icon.
- **Segmented controls** share the same look and are used for the view switch and for small choices in settings.

### Tab content and tables
- **Open page:** a tab's content has no container. It opens with a single sentence introducing the view (caption, quiet ink, max 76ch) with tools such as a 220px search field on the right, then the rows.
- **Table:** 14px cells, a hairline under each row, and sticky header cells on the page color in caption size and quiet ink, with a strong hairline beneath as the strongest line. The table's caption is kept for screen readers only, since the tab's sentence introduces it.
- **Who:** a row that belongs to an account or provider leads with its identity disc, 12px from the name.
- **Row link:** the name in a row opens its detail. It reads as plain ink at weight 600 until hovered or focused, then turns accent with an underline.
- **Meter:** a 72px by 6px pill track with an accent fill and a tabular figure beside it; critical red at or under 15%, and a dashed empty track with quiet text when the reading is unknown.
- **Absent readings in words:** a provider that has no 5-hour window says "No 5-hour window" in quiet ink. It is never a figure, a dash or "None". A reading that exists but is missing says "Unknown".
- **Summary figures:** a tab's own headline figures are the same open row as the hero's, a size down (22px), parted by hairlines with a hairline beneath. Not a card grid.
- **Phone rows:** a ruled list that opens with a strong hairline; see Narrow layouts.

### Inputs and fields
- **Style:** paper fill, strong hairline, 12px radius, 36px tall, 8px by 10px padding. Search fields are pills.
- **Focus:** the edge turns accent and thickens inward to 2px, so nothing draws outside the field.
- **Error and disabled:** a red edge when invalid; 60% opacity when disabled.
- **Switch:** a 34px by 20px pill; checked fills with the accent and the thumb takes the on-accent ink.
- **CSS editors (Customize):** monospace at 12.5px with 1.6 line height.

### Dialogs and the Settings window
- **Style:** paper, 18px radius, hairline border, popover shadow, over a blurred scrim. Default width 560px; Settings is 960px wide with a fixed height so it does not resize as sections change.
- **Content:** account and model dialogs carry a status line, a grid of meters, and sections with small 650 headings. Tables inside dialogs stack into label and value pairs when narrow.
- **Settings rows:** a ruled list, not a box: a strong hairline above the first row, hairlines between rows, nothing around them. Each row is a title, a line of help, and one control on the right.

### Accent picker
A row of 30px round swatches, one per preset, plus a custom swatch that shows a pencil inside a dashed neutral circle until a color is chosen. The selected swatch shows a check and a neutral ring drawn outside the color in ink; hover shows a strong hairline ring.

### States
- **Loading:** skeleton blocks in the page's own shape, never invented numbers.
- **Unreachable:** a centered empty state with one primary Try again button.
- **A failed view:** a danger notice in the tab with a small outline Try again button; the rest of the page keeps working.

## Do's and Don'ts

### Do:
- **Do** route every color through an Iris role (`--iris-ui-*`) or a Conduit data token (`--cd-weekly`, `--cd-session`, `--cd-track`, `--cd-critical`), and every Conduit value through a `--cd-` token, so the chosen accent, both themes, the band and runtime overrides keep working.
- **Do** draw the weekly allowance in the accent and the 5-hour window in ember, in every view, with the burning account at full strength and queued accounts in the quieter mix.
- **Do** give every allowance view the shared provider heading, account wording and states from `web/src/views/shared.tsx`, so switching views changes the drawing and nothing else.
- **Do** draw a missing or stale reading as its own state: a dashed or dimmed empty mark, the word Unknown, or a "stale reading" note. Draw a signed-out account as Off or Signed out.
- **Do** say an absent window in words ("No 5-hour window"), never as a figure or "None".
- **Do** separate zones with the band, space and 1px neutral hairlines in `--iris-ui-border` or `--iris-ui-border-strong`.
- **Do** mark the selected provider with a full accent-wash tint across its whole group.
- **Do** use identity discs to say whose a row or heading is, one identity color per provider.
- **Do** use state colors only for state: red at or under 15% left, signed out or nothing ready; amber for on credits, held back or stale; green for ready.
- **Do** use Figtree at the fixed sizes: 40px verdict, 30px headline figures, 28px dial reading, 26px figure, 18px section, 15px names, 14px body, 13px and 12px captions.
- **Do** keep one data view on screen at a time below the band and open detail in a dialog.
- **Do** check every change in both themes, with the band dark and matching, in each allowance view, with a non-plum accent, in compact density, and at 390px wide.
- **Do** add an allowance view, a tab or a settings section by adding it to its registry, and honor the provider scope in every tab.
- **Do** write product copy in plain sentences without em dashes.

### Don't:
- **Don't** draw decorative accent lines or stripes along any view, group or component edge. Accent stays inside content, icons and filled surfaces.
- **Don't** put anything on the page in a box, a card or a filled panel. Paper surfaces are for dialogs and other things that float.
- **Don't** show an unknown, stale or signed-out reading as zero, as an ordinary empty mark, or as a guess.
- **Don't** use em dashes in product copy.
- **Don't** add a KPI card grid, a sidebar of views, a second band, or a second data view beside the first. The dashboard must not be overwhelming.
- **Don't** add a third data color, use ember for a warning, or use an identity color to show state.
- **Don't** use green, amber or red as an accent or as decoration, and don't offer them as accent presets.
- **Don't** treat purple as the brand color or write its hex in a component or in `app.css`.
- **Don't** add shadows to anything that sits on the page. Shadows belong to dialogs, tooltips, the save bar and the sliding thumb.
- **Don't** edit anything under `web/src/iris/` except `react.tsx`. Change the look in Conduit's own layer or in the runtime files.
- **Don't** scale type with the viewport or introduce a second typeface.
- **Don't** let the product name give way at narrow widths. Labels step aside before the name does.
