---
name: Conduit
description: How much is left, in one look. A dashboard for pooled AI subscriptions, built on Iris.
colors:
  accent: "#50236d"
  accent-deep: "#35134f"
  accent-weak: "#e5dbea"
  on-accent: "#ffffff"
  weekly-quiet: "oklch(from #50236d 0.57 calc(c * 0.62) h)"
  river-use: "oklch(from #50236d min(calc(l + 0.1), 0.51) calc(c * 0.9) h)"
  river-wait: "color-mix(in oklab, #50236d 27%, #f0eff1)"
  session: "#b44417"
  session-quiet: "oklch(from #b44417 0.585 calc(c * 0.62) h)"
  identity-purple: "#35134f"
  identity-red: "#cf303e"
  identity-orange: "#e66d17"
  identity-gold: "#c38307"
  ok: "#24704c"
  warn: "#865511"
  danger: "#b32342"
  canvas: "#f0eff1"
  panel: "#f7f6f7"
  panel-2: "#e6e2e9"
  border: "#dcd7df"
  border-strong: "#9a929c"
  text: "#27222b"
  text-2: "#68616e"
  track: "color-mix(in oklab, #27222b 9%, #f0eff1)"
  parked: "color-mix(in oklab, #27222b 55%, #f0eff1)"
  outline: "color-mix(in oklab, #27222b 54%, #f0eff1)"
  dark-accent: "#c5a8dd"
  dark-accent-deep: "#dcc4ed"
  dark-accent-weak: "#3b2a4a"
  dark-on-accent: "#2d173d"
  dark-weekly-quiet: "color-mix(in oklab, #c5a8dd 66%, #1a1720)"
  dark-river-use: "color-mix(in oklab, #c5a8dd 76%, #1a1720)"
  dark-river-wait: "color-mix(in oklab, #c5a8dd 33%, #1a1720)"
  dark-session: "#ef9b63"
  dark-session-quiet: "color-mix(in oklab, #ef9b63 72%, #1a1720)"
  dark-identity-purple: "#825aa5"
  dark-ok: "#91c9ab"
  dark-warn: "#f5c87b"
  dark-danger: "#ff8ca3"
  dark-canvas: "#1a1720"
  dark-panel: "#25202d"
  dark-panel-2: "#33293e"
  dark-border: "#3a3142"
  dark-border-strong: "#6c6672"
  dark-text: "#eee9f1"
  dark-text-2: "#b5aabb"
  dark-track: "color-mix(in oklab, #eee9f1 14%, #1a1720)"
  dark-parked: "color-mix(in oklab, #eee9f1 55%, #1a1720)"
  dark-outline: "color-mix(in oklab, #eee9f1 54%, #1a1720)"
typography:
  dial:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "58px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.045em"
  figure:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "40px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.045em"
  verdict:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "34px"
    fontWeight: 650
    lineHeight: 1.08
    letterSpacing: "-0.028em"
  page:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "28px"
    fontWeight: 650
    lineHeight: 1.12
    letterSpacing: "-0.024em"
  kpi:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "26px"
    fontWeight: 650
    lineHeight: 1
    letterSpacing: "-0.03em"
  section:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "18px"
    fontWeight: 650
    letterSpacing: "-0.015em"
  brand:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 700
    letterSpacing: "-0.015em"
  name:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 650
    letterSpacing: "-0.015em"
  value:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "17px"
    fontWeight: 650
    letterSpacing: "-0.02em"
  copy:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "15px"
    fontWeight: 400
    lineHeight: 1.5
  row:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "14.5px"
    fontWeight: 600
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
  caption:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "13px"
    fontWeight: 400
    lineHeight: 1.45
  caption-sm:
    fontFamily: "Figtree, ui-sans-serif, system-ui, -apple-system, Segoe UI, Roboto, sans-serif"
    fontSize: "12.5px"
    fontWeight: 400
  mono:
    fontFamily: "ui-monospace, SF Mono, Menlo, Consolas, Liberation Mono, monospace"
    fontSize: "12.5px"
    fontWeight: 400
rounded:
  table-bar: "4px"
  bar: "5px"
  river: "6px"
  sm: "10px"
  md: "12px"
  lg: "16px"
  pill: "999px"
spacing:
  row-pad: "7px"
  row-bleed: "9px"
  s-3: "12px"
  s-4: "16px"
  section: "26px"
  provider-gap: "56px"
  gutter: "clamp(16px, 4vw, 40px)"
  page-max: "1360px"
  bar-h: "60px"
  panel-w: "460px"
  dial-size: "236px"
  mini: "36px"
  plot-h: "176px"
  cell-h: "18px"
  cell-h-thin: "5px"
components:
  header:
    backgroundColor: "{colors.canvas}"
    textColor: "{colors.text}"
    height: "60px"
  nav-item:
    textColor: "{colors.text-2}"
    rounded: "{rounded.pill}"
    padding: "0 13px"
    height: "36px"
  nav-item-current:
    backgroundColor: "{colors.panel-2}"
    textColor: "{colors.text}"
    rounded: "{rounded.pill}"
  nav-item-hover:
    backgroundColor: "{colors.panel-2}"
    textColor: "{colors.text}"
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
  segmented:
    backgroundColor: "{colors.panel-2}"
    textColor: "{colors.text-2}"
    typography: "{typography.caption}"
    rounded: "{rounded.pill}"
    padding: "3px"
  segmented-chosen:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    rounded: "{rounded.pill}"
    padding: "0 14px"
    height: "30px"
  gauge:
    typography: "{typography.dial}"
    textColor: "{colors.text}"
    size: "236px"
  gauge-first:
    backgroundColor: "{colors.accent}"
  gauge-rest:
    backgroundColor: "{colors.weekly-quiet}"
  gauge-parked:
    backgroundColor: "{colors.parked}"
  gauge-five:
    backgroundColor: "{colors.session}"
  account-row:
    textColor: "{colors.text}"
    typography: "{typography.row}"
    rounded: "{rounded.md}"
    padding: "7px 9px"
  account-row-hover:
    backgroundColor: "{colors.panel-2}"
  steer-pinned:
    backgroundColor: "{colors.accent-weak}"
    textColor: "{colors.accent}"
    rounded: "{rounded.pill}"
    padding: "0 10px"
    height: "30px"
  menu:
    backgroundColor: "{colors.panel}"
    rounded: "{rounded.lg}"
    width: "min(340px, calc(100vw - 32px))"
  side-panel:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    width: "460px"
  save-bar:
    backgroundColor: "{colors.panel}"
    rounded: "{rounded.lg}"
    padding: "12px 14px 12px 18px"
  field:
    backgroundColor: "{colors.panel}"
    textColor: "{colors.text}"
    typography: "{typography.body}"
    rounded: "{rounded.md}"
    padding: "8px 10px"
    height: "36px"
  identity-disc:
    backgroundColor: "{colors.identity-purple}"
    textColor: "{colors.on-accent}"
    rounded: "{rounded.pill}"
    size: "30px"
---

# Design System: Conduit

## Overview

**Creative North Star: "The Fuel Gauge"**

Conduit pools several AI subscriptions, and its dashboard answers one question first: how much is left. Each provider is one continuous gauge. Every account adds what it has left, so the fill is the pooled figure. The account in use is the tip, and the gauge burns down from there. Beneath it the accounts stand in line order, the order Conduit will use them in.

The page is calm and flat. A sentence gives the answer, up to four figures support it, and one drawing carries the page. Space and neutral hairlines separate things. The pool can be drawn five ways, and switching swaps the drawing without moving the header, the answer or the controls. Time has its own picture: the week played forward as a river, with the pooled figure standing in it. Detail opens in one panel beside the page. Settings is a page.

The palettes, both themes and the base components come from Iris, copied into `web/src/iris/`. Conduit adds a thin layer of `--cd-*` tokens in `web/src/styles/theme.css`, the bundled Figtree face, and its own drawings. Every built-in rule sits in a cascade layer (`tokens, base, ui, app`), so a reader's `theme.css` and `custom.css` always win. Plum is the default accent, not a brand color.

**Key Characteristics:**
- One gauge per provider, burning down from the account in use, with its accounts beneath in line order.
- Five drawings of the same pool: Dials, Bars, Cells, Timeline and Table.
- The accent is the week and ember is the 5-hour window, in every drawing.
- Large figures, one type family, fixed sizes.
- Space and hairlines where other dashboards use cards.
- One panel beside the page, which leaves the page usable.
- A missing reading is dashed and named. It is never a zero.
- Light and dark are equal, and any accent color works in both.

## Colors

A faintly tinted gray page, one accent the reader chooses, ember as its companion, and neutrals for everything else. The frontmatter records the default plum palette in light, with dark values under `dark-` keys.

Components use Iris roles (`--iris-ui-*`) and Conduit's data tokens (`--cd-*`), never a hex value. A color derived from Iris tokens is declared on `:root, .iris-theme`, so a nested dark area works it out from its own palette.

### Primary
- **Plum** (`accent`, `--cd-weekly`): the weekly allowance of the account first in line. Also the primary button, the checked switch, the words "In use" and "First in line", and the focus outline.
- **Plum Deep** (`accent-deep`): the primary button under the pointer.
- **Plum Soft** (`accent-weak`): a solid fill behind a pin in force, the one-provider filter, the chosen steering row and selected text.
- **Quiet Plum** (`weekly-quiet`, `--cd-weekly-quiet`): the week of every account further down the line. In light it is set by lightness (0.57) with 62% of the accent's chroma. In dark it is the accent mixed at 66% into the surface.
- **River tones** (`river-use`, `river-wait`): in use ahead, and waiting in line. The past is drawn in the full accent.

### Secondary
- **Ember** (`session`, `--cd-session`): the 5-hour window of the first account, everywhere that window is drawn. It is a data color, never a state.
- **Quiet Ember** (`session-quiet`, `--cd-session-quiet`): the 5-hour window of the rest of the line. In light its lightness is 0.585 with 62% of ember's chroma. In dark it is mixed at 72%.
- Cobalt's light ember is turned 22 degrees toward red (`--cd-ember`), because Iris's own is nearly its warning color.

### Tertiary
- **Identity Purple, Red, Orange, Gold** (`identity-purple`, `identity-red`, `identity-orange`, `identity-gold`): one per provider, in the provider's fixed order. They fill identity discs and nothing else. Each disc also carries two letters: Cl, Cx, Go, xA.
- **Ready Green** (`ok`): the headline dot when all is well, and the check beside "Lasts the week".
- **Warning Amber** (`warn`): credits, held back, waiting for a reading, a low figure in text, and an old reading in the header.
- **Critical Red** (`danger`, `--cd-critical`): in an allowance drawing, 15% or less of the week left. Outside those drawings it marks a hard stop: signed out, used up, a failed request, a spent daily budget, and the pale span of a river where nobody can take requests.

### Neutral
- **Page Gray** (`canvas`) is the page and header. **Paper** (`panel`) is the side panel, menus, fields and the river's ground. **Soft Fill** (`panel-2`) is hover, the current page and a control's trough.
- **Ink** (`text`) and **Quiet Ink** (`text-2`) are the only two text neutrals.
- **Hairline** (`border`) divides. **Strong Hairline** (`border-strong`) is a table head, a baseline, or a control's edge.
- **Track** (`track`) is the empty part of a drawing.
- **Parked** (`parked`) is an account the reader paused or set aside. **Outline** (`outline`) is the dashed line that means no reading.

### Accents
Settings offers Plum, Indigo (`#4340bd`), Cobalt (`#275ac7`), Ocean (`#006387`), Magenta (`#8b2395`) and Graphite (`#3f434c`), plus any `#rrggbb`. Plum and Cobalt are Iris palettes. For any other color, `accent.css` keeps the hue and strength and sets lightness per role: 0.30 to 0.47 in light, 0.79 in dark. Green, amber and red are left out of the presets because they mean something.

### Named Rules
**The Two Series Rule.** The week is the accent and the 5-hour window is ember. No drawing swaps them, and neither is used for status.

**The Line Strength Rule.** Full strength is first in line, quiet is behind it, neutral is parked. Strength is place in line, never quality.

**The Three to One Rule.** Every resting fill in a gauge, bar or cell keeps at least 3:1 against its track, in every accent and both themes. Quiet light tones are set by lightness for this reason. A river's waiting shapes are paler, so they are parted by lines and named.

**The Whose, Not How Rule.** Identity colors say whose something is. They never say how it is doing.

**The Red Means Stop Rule.** In an allowance drawing, red means nearly gone. Elsewhere it is kept for something that has stopped or failed.

## Typography

**Display and Body Font:** Figtree (with ui-sans-serif, system-ui)
**Mono Font:** the system's own monospace, for model ids, addresses, commands and CSS only

**Character:** one friendly geometric sans does every job. Hierarchy comes from size and weight. Figures use tabular numerals and tight tracking.

### Hierarchy
- **Dial** (650, 58px, 1): what is left in a provider, inside its gauge. The largest type on the Pool page. 72px when one provider stands alone, 38px in a two-up phone gauge.
- **Figure** (650, 40px, 1): the same number in Bars and Cells, 30px on a phone.
- **Verdict** (650, 34px, 1.08): the page's answer in a sentence.
- **Page** (650, 28px, 1.12): the title of every other page.
- **KPI** (650, 26px, 1): the figures beside the verdict.
- **Section** (650, 18px): a section heading.
- **Name** (650, 17px): a provider's name. The wordmark has the same size at 700.
- **Value** (650, 17px): an account's figure in its row.
- **Copy** (400, 15px, 1.5): the sentence under a headline, at most 60ch to 68ch wide.
- **Row** (600, 14.5px): an account's name.
- **Body** (400, 14px, 1.45): the default, and controls at 600.
- **Caption** (400 or 600, 13px): keys, table heads, secondary lines.
- **Caption Small** (400, 12.5px): the line under a name, reset times and axis labels.
- **Mono** (400, 12.5px): code.

A river's figure is sized to what is left: 36px to 78px inside the fill, 32px to 44px on a phone. When the fill is too low to hold it, it stands above the fill in ink. When a figure carries a percent sign, the sign is smaller, about 0.42em to 0.58em.

### Named Rules
**The Fixed Size Rule.** Type does not grow with the window. Only density and the small-screen steps change it.

**The Figure Leads Rule.** What is left is the largest thing on the Pool page. Nothing competes with it.

## Layout

The page is a centered column, at most `--cd-page-max` (1360px), with a gutter of `--cd-gutter` (`clamp(16px, 4vw, 40px)`). The sticky header is 60px. A page starts 30px below it and ends with 72px of room.

The Pool page reads top to bottom: the answer with its figures on the right, a hairline, the key with the view switch, the drawing with its accounts, then Coming up. Timeline leaves Coming up out, because it already shows time.

Rhythm comes from a few gaps: 56px between providers, 26px around a section, 16px to 28px around a hairline, 7px above and below an account row. A row's hover fill reaches 9px past its text, so the text stays on the grid.

### Providers
- **One:** a 300px gauge on the left. From 1100px wide its accounts are a full table beside it. Below that they are a list. Cells keeps its own rows.
- **Two:** two columns, each gauge beside its accounts. At 900px and under, each gauge stands above its accounts.
- **Three or more:** three or four columns, the gauge above its accounts.
- **Large pools:** a provider opens with four accounts and folds the rest into one line that names their states, such as "10 more in line, 2 resting, 2 used up". Five accounts are shown whole.

### Narrower screens
- **1240px:** the figures move under the verdict, and column gaps drop to 40px.
- **1080px:** providers stand two to a row, and header tools become icons. An old reading keeps its words.
- **860px:** the pages move to a fixed bar along the bottom, an icon over one word, 48px tall. Page buttons and fields reach 44px.
- **760px:** the verdict is 27px, the page title 24px and the figures 21px. Account tables become short stacks when their own container is this narrow.
- **719px:** three or four providers stand two gauges to a row, each with the name and place of its first account. Pressing one opens that provider alone, with its line and steering. Two providers stack. One provider gets a 248px gauge. The side panel fills the screen. A river's verdict stays beside its name, and the sentence about who goes first moves beneath.
- **640px of room:** Coming up keeps its axis with ticks only, and lists the moments under it.
- **520px:** controls take the full width, and wide choices wrap. The view switch shows icons only below 560px. At 360px a badge in the header takes the place of the dashboard's name; the mark stays.

### Density
Compact lowers the tokens and changes nothing else: dial 46px, verdict 28px, KPI 22px, figure 32px, gauge 188px, small dial 30px, plot 132px, cells 14px, row padding 3px.

### Named Rules
**The Nothing Else Moves Rule.** Changing the drawing leaves the header, answer and controls where they are.

**The Server's Order Rule.** Accounts stand in the order the server gives. A reader may sort the table; the page never ranks accounts by itself.

## Elevation & Depth

The page is flat. Depth is reserved for things that float above it: the side panel, menus, messages, the save bar and the river's pointer reading. The band that can stay dark is a flat surface too.

### Shadow Vocabulary
- **Floating** (`--iris-shadow`: `0 1px 2px #1f1d220a, 0 20px 50px -18px #2a1b3a24`; dark `0 24px 60px -20px #000000a6`): side panel, steering menu, save bar, messages.
- **Small floating** (`--iris-shadow-sm`: `0 1px 2px #1f1d220a, 0 8px 24px -12px #2a1b3a1f`; dark `0 10px 28px -14px #00000080`): the river's pointer reading.
- **Chosen edge** (`0 0 0 1px var(--iris-ui-border-strong)`): a neutral ring around the chosen segment. It is an edge, not a lift.

### Named Rules
**The Flat Page Rule.** Content on the page has no shadow. If it has one, it floats and can be closed, saved or moved away from.

## Shapes

Gauges are three quarters of a circle, open at the bottom, with round ends. In a 240-unit drawing the week is an 18-unit arc at radius 106 and the 5-hour window a 6-unit arc at radius 87. Accounts are parted by cuts in the surface color, 2.6 units wide, or 1.3 past twelve accounts.

Controls are pills. Hover fills on rows, fields and tiles use 12px, menus and the save bar 16px, small buttons 10px. Bars round only at the top (5px and 3px). Table bars use 4px and the river 6px. Cells are cut square from one strip.

Hatching is diagonal strokes of one color. It means allowance a reset will throw away. The same stroke in neutral marks a model that is held.

Lines are 1px and neutral. A vertical hairline stands in the space between two providers, and the panel has one on its page side.

### Named Rules
**The No Box Rule.** Content is never framed or carded. Fields, code to copy and floating surfaces have a shape because they are controls or objects.

**The Neutral Edge Rule.** No accent-colored line or stripe decorates an edge. Color lives in fills, icons, text and data marks.

## Components

### Gauge (signature)
Conduit's picture of a provider. Pieces are pushed together from the base, and the account in use is the tip. Each account in play has an equal share of the sweep and fills as much as it has left. The inner ring is the 5-hour window of the account in use, or of the one pointed at. Under the opening it says when more arrives: "more in 18h".

- Pointing at an account steps the others back to 30% accent, and the figure, caption and inner ring become that account's. Its row fills at the same time. An open account panel keeps its account picked out.
- Focusing a row does what pointing does. The arcs are hidden from assistive technology, because the rows say everything in words.
- Hit areas are twice as wide as the arcs.
- Parked accounts leave the gauge while others are in play.

### The five drawings
- **Dials:** the gauge above.
- **Bars:** every account on one baseline, first in line on the left. The wide column is the week, the 9px column the 5-hour window, and the ink mark is the time left in the week. Past eight accounts the 5-hour columns drop out. The rest dim to 36% while one is pointed at.
- **Cells:** each account as ten cells, with a thin 5-hour strip beneath.
- **Timeline:** the river.
- **Table:** the figures behind the drawings, as a number over a bar with its reset. Its bars take the gauge's tones: full for the first in line, quiet for the rest, neutral when parked. The 5-hour column is there only when an account has such a window. It adds a filter and archived accounts.

The switch in the page changes this device only. Settings changes the shared default.

### Account row
A small dial, the name, its place in line, and on the right the week's figure over the smaller limits. The whole row opens the account. A pinned account has a pin before its name. A last line says "Nobody takes over from Primary" when there is only one account.

### River (signature)
Time runs left to right: the last 48 hours, a line at Now, then seven days. The account in use burns down along the floor, the others wait above it, and each comes back full at its reset. A banked reset that Conduit is going to use does the same earlier, and its label says "refilled" instead of "resets". Hatching is what a reset will throw away. A pale red span is time when nobody can take requests, and a pale amber one is time that runs on paid credits. The key lists those two only when the drawing has them. The axis says "Week left" at its left end, and the pooled figure stands in the past, beside Now.

Each river says who goes first, who takes over and whether it lasts. Pointing reads any moment; pressing a shape opens its account. Names go inside a shape only where there is room. The same facts are a list for assistive technology.

Forecast adds a Pace control from 0 to 4 times the recent pace. Provider discs above it stand where each one would run out. The pace is the provider's own, over all its accounts, so it holds when one account hands over to the next.

### Lanes, lists and Coming up
- **Lanes** draw the next five hours, one ember shape per account. The one in use falls to where its window lands. The others stay flat, because Conduit sends them nothing until their turn. A short ink mark with "Full" stands where a window resets.
- **Goes unused** and **Banked resets** lead with their figure: the share a reset throws away, over a hatched bar, and how many resets are banked, beside when the next one expires. The first to be lost stands first, and past six accounts the list folds to five.
- **Using a banked reset** cannot be undone, so it takes two presses. Its row says what becomes of the reset: when Conduit uses it, why it would leave it alone, or what to do by hand. "Use one now" is a link behind those words. It opens a question in their place: how much comes back, when the week then resets, that there is no way back, and in amber what speaks for waiting. "Use it" and "Cancel" follow. The account panel has the same control, and says what the last one did. While automatic use is off, one line offers to turn it on and names whoever would be refilled at once.
- **Coming up** puts the week's resets on one axis with provider dots, names and times. A banked one says "refilled". Close resets share a label. A short accent tick marks a weekly reset and an ember tick a return from a rest.

### Steering
Each provider with more than one account has a menu that names what is in force: "Automatic" or "Only Studio, in 1h". It offers Automatic or one account, for 1 hour, 4 hours, until its weekly reset, or with no end. A pin in force takes a soft accent fill, so the way back is where the change was made. Every change shows a message with Undo for 8 seconds. If a rule leaves a provider with nobody, the message warns and stays.

### Side panel
One panel, 460px wide, for an account, a model, a request or a sign-in. It starts under the header and leaves the page usable. Escape and Back close it, and focus returns to what opened it. Its sections are parted by hairlines.

### Headline and figures
A dot, a sentence, one line of detail, and one button when there is something to do. The worst news comes first. While Conduit may not use banked resets by itself, one that is worth using and expires within two days ends the detail, as a link to its account. Each figure is a button to the page that explains it, and "likely to go unused" appears only when it applies.

### Header and navigation
The mark and name, the pages, then search, the reading's age, the theme and Settings. The current page has a soft neutral fill. The age is also the button that checks usage. Search opens with Command K or Ctrl K, and the chosen result is the one Enter runs.

### Buttons
- **Primary:** accent fill, on-accent text, pill, 36px, 14px of side padding. Hover uses `accent-deep`.
- **Outline:** paper fill with a strong neutral edge. Hover uses the soft fill.
- **Quiet:** no edge or fill until pointed at. Small buttons are 30px.
- **Link:** ink with a neutral underline, turning accent under the pointer.

### Segmented control
A soft trough with a chosen pill (`--cd-chosen`) in a neutral ring. The pill slides in 520ms. Used for a few choices that are all worth seeing.

### Fields and chips
Fields are paper with a strong neutral edge, 12px corners and 36px height. On focus the edge turns accent and thickens inward to 2px. Chips are toggles: outlined when off, soft accent with a check when on.

### Tables and lists
Rows are ruled, never striped or boxed. Heads stay under the header and sit on a strong hairline. The name is the row's link and its target covers the row. Minor columns leave first as the table narrows.

### Settings
A page with its sections down the side, or in a select below 860px. Rows hold a title, a sentence and one control. Appearance saves as it changes. Routing and client rules wait in a draft: a save bar floats at the foot with Discard and Save, and can show what would change first. It says without being asked whose banked reset saving would use at once.

### First visit
The page as it will be, with every gauge as two dashed rings and a Sign in button inside. Below it, three steps say what happens next. After the first account, the page helps connect a tool and waits for the first request.

### States
- **Unknown:** dashed outline and "?", with the reason under it: "no reading yet", "no fresh reading", "no limit reported" or "signed out". Bars use a full-height dashed column.
- **Signed out:** dashed, with "Off" for the figure and "Signed out" in red.
- **Loading:** skeletons in the page's shape, with no figures. A new account says it is being read.
- **Stale:** the age turns amber. The headline says whether Conduit still routes on the last readings, and offers Check usage.
- **Held back:** amber words, the reason, and a link to spending rules.
- **Low:** 15% or less of the week turns the fill red and adds "Low." in amber. In the pooled gauge this applies only to a provider with one account.
- **Offline:** "Conduit is not answering" with the age of the last reading. The page stays up with the figures it had.

### Motion
- Fills ease in from empty and between values over 800ms (`--iris-t-data`, `cubic-bezier(.22,1,.36,1)`). The 5-hour arc takes 500ms. Figures count with them.
- Hover and color changes take 160ms. The panel enters in 260ms, moving 28px from the side, or 24px up on a phone.
- With reduced motion, fills, figures, the chosen pill, the panel and messages change at once. Only the checking icon still turns, at 3 seconds a turn.

### Accessibility
- Text neutrals reach at least 4.5:1 on the page. Gauge, bar and cell fills reach 3:1 against their track, and the no-reading outline reaches 3:1 on the page.
- Focus is a 2px accent outline, 1px off the control, following its shape. A skip link comes first. When a pressed control changes, moves or goes, focus passes to whatever took its place (`web/src/focus.ts`), never to the top of the page. A question that opens in place takes focus and is read out. Escape takes it back.
- At 860px and under, page buttons, fields and header tools are 44px. View segments and color swatches are 40px.
- Every drawing has its facts in words, in rows or in a hidden list. State is never color alone.
- Forced colors keep each fill with system colors. Tracks become outlines, so empty never looks full.
- Only a change of condition is announced, never the passing minutes.

### Words
One thing has one name everywhere: first in line, in use, next, resting, paused, set aside, held back, used up, on credits, signed out, left, resets, banked reset. An account "resets" by itself and is "refilled" by a banked reset. "In use" means the account answered within the last 15 minutes; otherwise it is "First in line". A resting account has 10% or less of its 5-hour window left. Estimates name an hour with "around". A reset is on the clock and names the minute, and so does a banked one that is planned. One that waits for an account to run out is an estimate.

## Do's and Don'ts

### Do:
- **Do** use `--cd-weekly` for the week and `--cd-session` for the 5-hour window in every drawing.
- **Do** give a missing reading a dashed `--cd-outline` and a word or question mark.
- **Do** part zones with space first, then a 1px neutral hairline.
- **Do** use the shared provider columns for a new provider drawing, so only the drawing changes.
- **Do** keep every gauge, bar and cell fill at 3:1 against its track, checked in all accents and both themes.
- **Do** open detail in the side panel, and keep the page behind it usable.
- **Do** offer Undo after a routing change, and say so when a rule leaves a provider with nobody.
- **Do** ask first, in place and in numbers, before a banked reset is used, and never offer Undo for it.
- **Do** write the answer as a sentence, with the one thing to do about it.
- **Do** check one provider, two, four, a pool of forty and a first visit, at 1440px, 820px and 390px.

### Don't:
- **Don't** use cards or boxed panels for content.
- **Don't** put decorative accent lines or stripes on any edge.
- **Don't** use gradients or color washes. Hard-edged hatching that carries data is not a gradient.
- **Don't** use flashy effects: no glow, blur, bounce or decorative motion.
- **Don't** use em dashes in copy.
- **Don't** show an unknown reading as zero.
- **Don't** use identity colors for state, or state colors for decoration.
- **Don't** write a hex color in a component or style sheet.
- **Don't** reorder accounts in the page.
- **Don't** give an estimate to the minute.
