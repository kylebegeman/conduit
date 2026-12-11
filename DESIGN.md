---
name: Conduit
description: The pool, read in one look. A one-page dashboard for pooled AI subscriptions, built on the Iris design system.
colors:
  accent: "#50236d"
  accent-deep: "#35134f"
  accent-weak: "#e5dbea"
  on-accent: "#ffffff"
  canvas: "#f0eff1"
  panel: "#f7f6f7"
  panel-2: "#e6e2e9"
  border: "#dcd7df"
  border-strong: "#9a929c"
  text: "#27222b"
  text-2: "#68616e"
  ok: "#24704c"
  warn: "#865511"
  danger: "#b32342"
  note: "#355cac"
  cell-fill-queued: "color-mix(in oklab, #50236d 76%, #e6e2e9)"
  dark-accent: "#c5a8dd"
  dark-accent-deep: "#dcc4ed"
  dark-accent-weak: "#3b2a4a"
  dark-on-accent: "#2d173d"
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
    fontSize: "32px"
    fontWeight: 650
    lineHeight: 1.15
    letterSpacing: "-0.022em"
  figure:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "26px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.02em"
  stat:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "22px"
    fontWeight: 650
    letterSpacing: "-0.02em"
  wordmark:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 700
    letterSpacing: "-0.015em"
  name:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "16px"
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
  sm: "6px"
  cell: "6px"
  md: "12px"
  row: "13px"
  lg: "18px"
  pill: "999px"
spacing:
  s-1: "4px"
  s-2: "8px"
  s-3: "12px"
  s-4: "16px"
  cell-gap: "4px"
  row-pad: "16px"
  page-gap: "28px"
  gutter: "clamp(16px, 4vw, 40px)"
  page-max: "1240px"
  bar-h: "60px"
components:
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
  board:
    backgroundColor: "{colors.panel}"
    rounded: "{rounded.lg}"
    padding: "6px"
  pool-row:
    textColor: "{colors.text}"
    rounded: "{rounded.row}"
    padding: "16px 18px"
  pool-row-selected:
    backgroundColor: "{colors.accent-weak}"
  cell-track:
    backgroundColor: "{colors.panel-2}"
    rounded: "{rounded.cell}"
    height: "20px"
  cell-fill:
    backgroundColor: "{colors.cell-fill-queued}"
    rounded: "{rounded.cell}"
  cell-fill-burning:
    backgroundColor: "{colors.accent}"
  cell-fill-low:
    backgroundColor: "{colors.warn}"
  meter-track:
    backgroundColor: "{colors.panel-2}"
    rounded: "{rounded.pill}"
    width: "72px"
    height: "6px"
  panel:
    backgroundColor: "{colors.panel}"
    rounded: "{rounded.lg}"
    padding: "8px 12px 12px"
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

Conduit's dashboard is a single working page whose whole job is to answer "how much is left" before the reader has finished glancing at it. The page owns one drawing, the pool board, where every provider is a row and every account is a cell filled by what it has left, in the order Conduit will burn them. Everything else on the page is quiet on purpose so that drawing reads first: a plain-language verdict above it, one tabbed panel below it, and a Settings window for anything that is not data.

The visual world is Iris, copied into the repository under `web/src/iris/` and treated as read-only. Iris supplies the palettes, both themes, the semantic roles (`--iris-ui-*`) and the components. Conduit adds a thin layer on top: its own tokens (prefix `--cd-`), an accent builder that derives a whole color family from one user-chosen color, layout rules (classes prefixed `cd-`), and Figtree as the bundled face. The feel is softly gray shell surfaces with paper panels, neutral hairline boundaries, generous radii, one friendly geometric sans throughout, and sliding-pill tabs and segmented controls.

The system is built to be changed. Accent, appearance, density, tab order and visibility, and any token can be changed at runtime from `~/.config/conduit/ui/` without a rebuild, so no value here should be read as a fixed brand color. Purple is the default accent, not the brand. The dashboard refuses the category default of a KPI card grid beside a sidebar of many views: it shows one data view at a time and puts detail in dialogs.

**Key Characteristics:**
- One drawing on the page: the pool board. Nothing else competes with it.
- One family, fixed sizes. A working screen does not grow with the window.
- Accent is the user's choice, and it lives inside fills, icons and text, never on an edge.
- State colors (ok, warn, danger) appear only where state exists.
- Unknown is drawn as its own state: a dashed, empty track and the word Unknown. Never a zero.
- One data view at a time. Detail opens in a dialog, settings in a window.
- Light and dark are equal citizens, followed from the system until the header swap is pressed.

## Colors

A softly tinted gray shell with paper panels, one accent that the user picks, and three state colors that are kept out of decoration.

All color is consumed through Iris's semantic roles (`--iris-ui-canvas`, `--iris-ui-panel`, `--iris-ui-panel-2`, `--iris-ui-border`, `--iris-ui-border-strong`, `--iris-ui-text`, `--iris-ui-text-2`, `--iris-ui-accent`, `--iris-ui-accent-deep`, `--iris-ui-accent-weak`, `--iris-ui-on-accent`, `--iris-ui-ok`, `--iris-ui-warn`, `--iris-ui-danger`). Components and `app.css` never write a hex value. The frontmatter records the default plum palette in the light theme, with the dark theme under `dark-` keys.

### Primary
- **Plum** (`accent`, dark theme `dark-accent`): the default accent. It fills the primary button (Settings in the top bar), the burning cell on the pool board, the table meters, the checked switch, the wordmark's mark, and the focus outline. The browser-tab icon is the same mark, redrawn in the chosen accent whenever the accent changes. In the dark theme the accent becomes a pale tint and its ink turns dark, so text on the accent keeps its contrast.
- **Plum Deep** (`accent-deep`): the hover fill of the primary button.
- **Plum Wash** (`accent-weak`): the background of the selected pool row and of pressed icon buttons, and the text selection color.
- **Queued Fill** (`cell-fill-queued`): the accent mixed 76% into the empty track, in oklab. It fills the cells of accounts that are waiting their turn, so the burning cell is the strongest mark in its row while queued cells keep at least 3:1 against the track.

### Secondary
The accent is selectable, so the other accents are alternates of Primary, not a second voice on the page. Only one is ever on screen.
- **Cobalt** (`accent-cobalt`): Iris's second native palette, with its own cooler neutrals in both themes (`data-palette="cobalt"`).
- **Indigo, Ocean, Magenta, Graphite** (`accent-indigo`, `accent-ocean`, `accent-magenta`, `accent-graphite`): the plain-color presets offered in Settings beside Plum and Cobalt. Any other `#rrggbb` works the same way.

### Tertiary
State colors. They are reserved for state and are never used as accents or decoration.
- **Ready Green** (`ok`, `dark-ok`): the verdict dot and status labels when everything is ready.
- **Warning Amber** (`warn`, `dark-warn`): a cell at or under 15% left, a stale freshness line, a provider running on credits or held back, and the outline of the credit-carrying cell.
- **Blocked Red** (`danger`, `dark-danger`): an account that cannot be used until the person signs in again, a provider with no account ready, and failure notices.
- **Note Blue** (`note`): Iris's informational tone, available to notices.

### Neutral
- **Shell Gray** (`canvas`, `dark-canvas`): the page background and the sticky top bar.
- **Paper** (`panel`, `dark-panel`): the pool board, the tab panel, dialogs, fields, and the sliding thumb in tabs and segmented controls.
- **Soft Fill** (`panel-2`, `dark-panel-2`): empty cell and meter tracks, the tab list trough, and hover fills.
- **Hairline** (`border`, `dark-border`): every container boundary and row divider.
- **Strong Hairline** (`border-strong`, `dark-border-strong`): field and outline-button borders, and the dashed track of an unknown reading.
- **Ink** (`text`, `dark-text`): primary text.
- **Quiet Ink** (`text-2`, `dark-text-2`): secondary text, captions, table headers, resting icons.

### The chosen accent
One color goes in (`accent` in `layout.json`, or the picker in Settings) and the whole accent family and the neutrals come out, for both themes. `plum` and `cobalt` switch Iris's own palettes and are untouched. Any other hex is rebuilt in `web/src/styles/accent.css`:
- Only the hue and the strength (chroma) of the chosen color are kept. Lightness is set per role.
- Light theme accent: lightness clamped to 0.30 through 0.47, chroma capped at 0.19, so white text always sits on it. Dark theme accent: lightness fixed at 0.79, chroma capped at 0.11, with a dark ink of the same hue at 0.25.
- Hover is 0.08 darker in light and 0.86 in dark. The wash is 0.905 in light and 0.32 in dark.
- Each neutral copies the lightness of the Iris plum token it replaces and takes a small fraction of the accent's chroma, so a gray accent gives gray surfaces and a vivid accent gives a faint tint.
- A browser without relative colors or `light-dark()` skips the file and keeps plum.

### Named Rules
**The Chosen Accent Rule.** Purple is a default, not a brand color. Never hard-code the accent; always go through `--iris-ui-accent` and its family so any chosen color works in both themes.

**The State Only Rule.** Green, amber and red mean ready, warning and blocked. They are left out of the accent presets on purpose and are never used to decorate. A second chart series is drawn in quiet ink with dashes, not in Iris's ember orange, because orange reads as a warning on this page.

**The Neutral Boundary Rule.** No decorative accent lines or stripes along any view, card or component edge. Accent stays inside content, icons and filled surfaces; boundaries are neutral hairlines. Focus outlines and the focused field edge are the system's focus mark, not decoration, and state outlines on a whole cell (the amber credit-carrying cell, the dashed red blocked cell) are state, not accent.

## Typography

**Display Font:** Figtree (with ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif)
**Body Font:** Figtree, the same family
**Label/Mono Font:** the system monospace stack (ui-monospace, SF Mono, Menlo, Consolas), used only for model ids, keys, addresses and the CSS editors

**Character:** One friendly geometric sans for everything, so hierarchy comes from size and weight alone. Figtree is a variable font bundled under the SIL Open Font License; Iris's preferred face, Satoshi, cannot be redistributed, so it is not shipped. A person who has Satoshi installed can set `--iris-font-body` in their runtime `theme.css`.

### Hierarchy
- **Verdict** (650, 32px, line-height 1.15, tracking -0.022em, balanced wrap): the page's one headline, the answer in a sentence. Drops to 26px at 760px and under, and in compact density.
- **Figure** (650, 26px, line-height 1, tracking -0.02em): the percent left per provider on the pool board. 22px in compact density.
- **Stat** (650, 22px, tracking -0.02em): the Traffic summary figures, in the same voice as the board figure. 19px at 520px and under.
- **Wordmark** (700, 17px, tracking -0.015em): the product name in the top bar, set in type beside the mark.
- **Name** (650, 16px, tracking -0.01em): provider names on the board.
- **Copy** (400, 15px, line-height 1.55, max 76ch): the verdict's supporting sentence.
- **Body** (400, 14px, line-height 1.45): the document default and table cells. Emphasis inside rows is 600.
- **Control** (600, 14px): button labels. Tabs are 600 at 13px.
- **Caption** (400, 13px): secondary lines, panel introductions, table headers (500), freshness.
- **Caption Small** (400, 12px, line-height 1.3): account names under cells, metric descriptions. The burning account's name is 650.
- **Mono** (12.5px, line-height 1.6 in editors): code, ids and addresses only.

### Named Rules
**The Fixed Scale Rule.** Sizes are fixed pixels. Nothing scales with the viewport; the only changes are the stepped ones at narrow widths and in compact density. Every size is a token: Conduit's own are `--cd-t-verdict`, `--cd-t-figure`, `--cd-t-stat`, `--cd-t-stat-phone`, `--cd-t-brand`, `--cd-t-name` and `--cd-t-code`, and the rest are Iris's `--iris-t-*`. The layout stylesheet holds no hard-coded font size.

**The Tabular Figures Rule.** Numbers that sit in columns or update in place (percentages, positions, meter values, budgets) use tabular figures.

**The One Family Rule.** No second display face and no serif. Weight 650 is the heading weight; 700 is reserved for the wordmark.

## Layout

One centered column, at most 1240px wide, with a fluid gutter of `clamp(16px, 4vw, 40px)`. The page is a single vertical stack with a 28px gap between its parts (20px in compact density), padded 36px above and 72px below:

1. **Top bar**, 60px, sticky, on the shell color with a hairline beneath. Wordmark and mark on the left (with a Demo badge in demo mode); on the right the freshness line, then search, the light and dark swap, Check usage (outline) and Settings (primary).
2. **Verdict**: a status dot, the headline, and one sentence.
3. **Pool board**: one row per provider inside a single paper container.
4. **Tabs**: Accounts, Models, Resets, Traffic, Activity as a sliding-pill tab list, with exactly one panel below it. When a board row is chosen, a small scope line ("Showing Claude only" and a Show every provider button) sits level with the tab list on wide screens and above it at 760px and under.

Detail never expands the page. An account or a model opens a dialog; Settings opens a fixed-height window (960px wide, `min(780px, 92vh)` tall) with its sections as vertical tabs down the side (General, Routing, Clients, Connect, Customize, About) and only the section panel scrolling. Sections that change the layout save as you go; sections that change routing or clients keep a draft and show a save bar resting on the window's bottom edge.

Spacing is tight and regular: Iris's 4, 8, 12 and 16px steps inside components, 12px between the tab list and its panel, 28px column gaps inside a board row.

### Density
`data-density="compact"` tightens the page gap to 20px, board row padding to 10px, cell height to 14px, the verdict to 26px and figures to 22px.

### Narrow layouts
- **Board, wide (over 1020px):** one line per provider in four columns: name, cells, figure, burning account.
- **Board, medium (1020px and under):** name, cells and figure on the first line; the burning account and its sentence run inline on a second line under the cells.
- **Board, phone (640px and under):** name and figure on the first line, cells across the full width on the second, the burning account on the third with its text allowed to wrap.
- **Tables to rows (under 700px):** tabs stop drawing tables and draw compact rows instead: each item is two short lines, the first saying what it is and its state, the second carrying labelled figures such as "Weekly 38%", with a hairline between items.
- **Panel (container under 780px):** table cell padding tightens to 10px.
- **Tab row overflow (any width):** whatever the tabs, their order or their count pills, a tab row wider than the screen scrolls sideways and fades over its last 40px at each edge where more tabs continue: the trailing edge, the leading edge, or both. The fade follows the scroll position and disappears when everything fits or the end is reached.
- **Header (760px and under):** the freshness line is hidden and the verdict steps down. **At 520px and under:** search steps aside, Check usage keeps its icon and accessible name but drops its label, the Demo badge shortens, tab padding tightens to 9px so all five tabs fit, and the name is never the thing that gives way. **At 380px and under:** Settings drops its word and keeps its place.
- **Settings (under 760px):** section tabs turn horizontal. Two-column forms collapse to one at 600px and under.

### Runtime customization
Customization is part of the system, not an escape hatch. Three plain files in `~/.config/conduit/ui/` are read on every page load and load after every bundled stylesheet:
- `layout.json`: title, appearance (`system`, `light`, `dark`), accent (`plum`, `cobalt` or any `#rrggbb`), density, left or used figures, tab order, hidden tabs and the default tab.
- `theme.css`: any `--iris-*` or `--cd-*` custom property.
- `custom.css`: any other CSS, loaded last, so it wins.

Because of this, every visual value must be a custom property, and new layout values belong in `web/src/styles/theme.css` as `--cd-` tokens. Saved appearance is applied before first paint so the page never flashes.

## Elevation & Depth

The page is flat. Depth comes from tonal layering: paper panels on a slightly darker shell, separated by neutral hairlines, with a softer fill for troughs and tracks. Nothing on the page itself casts a shadow at rest.

Shadows are structural and belong only to things that float above the page.

### Shadow Vocabulary
- **Thumb** (`box-shadow: 0 1px 4px rgb(25 20 30 / 0.1)`): the sliding pill in tabs and segmented controls, the one raised element inside the page.
- **Popover** (`--iris-shadow`: `0 1px 2px #1f1d220a, 0 20px 50px -18px #2a1b3a24` in light, `0 24px 60px -20px #000000a6` in dark): dialogs, the Settings window, tooltips and the save bar.
- **Scrim** (`#08060d80` with a 6px backdrop blur): behind an open dialog.

### Named Rules
**The Flat Page Rule.** The board, the panel and their rows are flat. If something on the page needs to stand out, change its fill or its text weight, not its shadow.

## Shapes

Rounded and soft, with a clear ladder. Containers (the board, the tab panel, dialogs) use the large radius (18px). Fields and the vertical tab list use the standard radius (12px). Buttons, the tab list, segmented controls, search fields, badges and table meters are full pills. Board rows nest inside the board at 13px (`--cd-row-radius`), and cells are small rounded blocks (6px), deliberately blocks and not thin bars, because the board is the one drawing on the page. Icon buttons are 32px squares with 10px corners.

Borders are always 1px neutral hairlines. Dashed borders mean one thing only: no reading. Fills animate by scaling from the left edge, never by changing width.

## Components

Iris components are used as shipped from `web/src/iris/react.tsx`; reach for one of them before writing a new one. The components below are the ones that define the dashboard.

### Pool board (signature)
The pool, drawn as cells. One paper container (18px radius, 6px padding, hairline border) holds one row per provider.
- **Row:** provider name with its account count, the cell bar, the figure ("62%" over "left this week"), and the burning account with one sentence about its 5-hour window. The figure counts in place when it changes.
- **Cells:** one per account, left to right in burn order, equal width, 4px apart. Each is a 20px track with a 6px radius, filled from the left by the share of weekly allowance left (or used, if the layout says so), with the account's short name beneath in caption small.
- **Burning:** the account in use now is filled with the full accent and its name is ink at weight 650.
- **Queued:** accounts waiting their turn are filled with the quieter mix (accent 76% into the track) and named in quiet ink.
- **Low:** at or under 15% left, the fill turns warning amber.
- **Credit-carrying:** when nothing is ready and one account is spending credits, its track takes a full 1.5px amber outline on an amber wash and its name goes bold, so the row still says who is working.
- **Unknown or blocked:** no fill at all. The track is transparent with a dashed strong hairline; a blocked account's dashes and name are red. A missing reading is never a bar at zero, and the figure reads "Unknown" over "no reading yet".
- **Selecting a row:** the provider name is a button with a small filter icon. Choosing it tints the whole row with the accent wash, deepens its tracks, swaps the icon for a close mark, and scopes every tab below to that provider. Choosing it again clears the scope.
- **Cells are buttons:** hovering shows a tooltip with the full reading; pressing opens that account's dialog.
- **Motion:** fills ease over 800ms with Iris's ease; reduced motion removes the transition. Forced colors draw a system border on tracks and use Highlight for fills.

### Buttons
- **Shape:** full pills, 36px tall (30px for small), 14px side padding, 600 weight labels, 7px between icon and label.
- **Primary:** accent fill with on-accent text; hover goes to the deep accent. One per view: Settings in the top bar, Try again on the unreachable page, Save in a save bar.
- **Outline:** paper fill with a strong hairline; hover takes the soft fill. Used for Check usage and secondary actions.
- **Plain and danger:** transparent at rest, soft fill on hover; danger uses red text and a red wash on hover.
- **Icon buttons:** 32px squares, 10px corners, quiet ink turning to ink on hover; pressed state takes the accent wash.
- **Focus:** a 2px accent outline, offset 1px, following each control's own radius. Disabled is 50% opacity.

### Tabs and segmented controls
- **Style:** a pill-shaped trough (soft fill, hairline, 3px padding) with a paper thumb that slides under the selected item on a 520ms spring. Items are 30px tall, 13px at weight 600, quiet ink at rest and ink when selected or hovered.
- **Counts:** a small neutral pill beside a tab label (blocked accounts on Accounts, windows expiring soon on Resets).
- **Vertical (Settings):** the trough takes the standard 12px radius, at least 172px wide, each item with a 16px icon.
- **Segmented controls** share the same look and are used for small choices inside panels and settings.

### Panels and tables
- **Panel:** paper, 18px radius, hairline border, padding 8px 12px 12px. One panel per tab. Its head is a single sentence introducing the view (caption, quiet ink, max 76ch) with tools such as a 220px search field on the right.
- **Table:** 14px cells with 16px padding, a hairline under each row, sticky header cells in caption size at weight 500 and quiet ink. The table's caption is kept for screen readers only, since the panel's sentence introduces it.
- **Row link:** the name in a row opens its detail. It reads as plain ink at weight 600 until hovered or focused, then turns accent with an underline.
- **Meter:** a 72px by 6px pill track with an accent fill and a tabular figure beside it; amber at or under 15%, and a dashed empty track with quiet text when the reading is unknown.
- **Absent readings in words:** a provider that has no 5-hour window says "No 5-hour window" in quiet ink, in the table and in phone rows. It is never a figure, a dash or "None". A reading that exists but is missing says "Unknown".
- **Summary strip (Traffic):** three plain figures in a row with a hairline beneath, not a card grid.
- **Phone rows:** see Narrow layouts.

### Inputs and fields
- **Style:** paper fill, strong hairline, 12px radius, 36px tall, 8px by 10px padding. Search fields are pills.
- **Focus:** the edge turns accent and thickens inward to 2px, so nothing draws outside the field.
- **Error and disabled:** a red edge when invalid; 60% opacity when disabled.
- **Switch:** a 34px by 20px pill; checked fills with the accent and the thumb takes the on-accent ink.
- **CSS editors (Customize):** monospace at 12.5px with 1.6 line height.

### Dialogs and the Settings window
- **Style:** paper, 18px radius, hairline border, popover shadow, over a blurred scrim. Default width 560px; Settings is 960px wide with a fixed height so it does not resize as sections change.
- **Content:** account and model dialogs carry a status line, a grid of meters, and sections with small 650 headings. Tables inside dialogs stack into label and value pairs when narrow.
- **Settings rows:** a title, a line of help, and one control on the right, grouped into sections.

### Accent picker
A row of 30px round swatches, one per preset, plus a custom swatch that shows a pencil inside a dashed neutral circle until a color is chosen. The selected swatch shows a check and a neutral ring drawn outside the color in ink; hover shows a strong hairline ring.

### Top bar and verdict
- **Top bar:** shell color, hairline beneath, sticky. The mark is the only accent-colored element at rest besides the Settings button. The freshness line is caption text in quiet ink and turns amber when readings are stale or Conduit is not answering.
- **Verdict:** a 10px status dot in the state color, the headline, and a sentence in quiet ink. The dot has no color when the state is unknown.

### States
- **Loading:** skeleton blocks in the page's own shape (headline, sentence, board, rows), never invented numbers.
- **Unreachable:** a centered empty state with one primary Try again button.
- **A failed view:** a danger notice inside the panel with a small outline Try again button; the rest of the page keeps working.

## Do's and Don'ts

### Do:
- **Do** route every color through an Iris role (`--iris-ui-*`) and every Conduit value through a `--cd-` token, so the chosen accent, both themes and runtime overrides keep working.
- **Do** keep the pool board the only drawing on the page, with the burning cell the strongest mark in its row.
- **Do** draw a missing or stale reading as its own state: a dashed, empty track, the word Unknown, or a "stale reading" note.
- **Do** say an absent window in words ("No 5-hour window"), never as a figure or "None".
- **Do** keep one data view on screen at a time and open detail in a dialog.
- **Do** use state colors only for state: amber at or under 15% left, on credits, held back or stale; red for blocked or nothing ready; green for ready.
- **Do** use Figtree at the fixed sizes: 32px verdict, 26px figure, 16px names, 14px body, 13px and 12px captions.
- **Do** keep boundaries neutral: 1px hairlines in `--iris-ui-border` or `--iris-ui-border-strong`.
- **Do** check every change in both themes, with a non-plum accent, in compact density, and at 390px wide.
- **Do** add a tab or a settings section by adding one line to its registry, and honor the provider scope in every tab.
- **Do** write product copy in plain sentences without em dashes.

### Don't:
- **Don't** draw decorative accent lines or stripes along any view, card or component edge. Accent stays inside content, icons and filled surfaces.
- **Don't** treat purple as the brand color or write its hex in a component or in `app.css`.
- **Don't** show an unknown or stale reading as zero, as an empty bar, or as a guess.
- **Don't** use em dashes in product copy.
- **Don't** add a KPI card grid, a sidebar of views, or a second data view beside the first. The dashboard must not be overwhelming.
- **Don't** use green, amber or red as an accent or as decoration, and don't offer them as accent presets.
- **Don't** add shadows to anything that sits on the page. Shadows belong to dialogs, tooltips, the save bar and the sliding thumb.
- **Don't** edit anything under `web/src/iris/` except `react.tsx`. Change the look in Conduit's own layer or in the runtime files.
- **Don't** scale type with the viewport or introduce a second typeface.
- **Don't** let the product name give way at narrow widths. Labels step aside before the name does.
