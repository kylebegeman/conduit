---
version: 1
slug: "web-src-app-tsx"
primary_target: "web/src/App.tsx"
related_targets: []
---

# Dashboard

Scope: the whole Conduit dashboard (`web/`), one page plus its settings window. Mode: Operate.

## Audience and job

A developer with several AI subscriptions, glancing between tasks. The job is to answer
"how much is left" in one look, then get one level of detail on demand. Confirmed lead:
remaining allowance per provider. Confirmed structure: summary on top, tabs below, and
everything that is not data inside a settings window.

## Content

- Top bar: wordmark, freshness, search, a light/dark swap, Check usage, Settings.
- Hero band: a verdict sentence, four headline figures, and the allowance.
- The allowance has four views the reader switches between: Dials, Bars, Cells, Timeline.
- Tabs: Accounts, Models, Resets, Traffic, Activity.
- Settings window: General, Routing, Clients, Connect, Customize, About.

## Constraints

- Second round of direction, in the user's words: the first build was "pretty bland, kind
  of like it's just a wall of text"; "Not a fan of the card structures. I think cards are
  overused"; "allow you to view it as dials, view it as bar graphs, view it as other
  different items ... and let the user choose between them"; "more rich visually"; with
  Switchboard's dashboard as the example of richness.
- No boxed panels on the page. Zones are told apart by the band, space and hairlines.
- Unknown and stale readings are shown as such, never as zero. A signed-out account is
  shown as off, not as empty.
- Refresh never contacts a provider; Check usage is the only action that does.
- The accent color, allowance view, top band, tabs, appearance and density are
  runtime-customizable. Purple is the default accent.
- A single header button swaps light and dark; the theme follows the system until pressed.
- No decorative accent lines on edges. No em dashes in copy.

## Direction contract

THESIS: The allowance as instruments. The top of the page is one band, in the page theme or dark on request, where every
account is drawn, not listed: a gauge, a column, a cell or a lane, the reader's choice.
It refuses both the card grid of its predecessor and the text table it first shipped as.

OWN-WORLD: Iris, copied in. A full-width band that follows the theme (or stays dark as a nested Iris dark theme) with a
wash of the chosen accent; below it the page in the reader's theme. Two data colors: the
accent for the weekly allowance, Iris's ember for the 5-hour window. Identity discs in the
Iris identity ramp (purple, red, orange, gold) per provider. Large numerals in one
geometric sans, neutral hairlines, no boxes. State colors only where state exists.

STORY: The visitor reads the verdict and four figures, sees every account's allowance at
once in the view they prefer, spots the one being burned, then opens a tab for detail or
Settings to change the rules.

FIRST VIEWPORT: A 60px top bar and the hero share one band. Left, the verdict at
44px with one line of detail; right, four headline figures parted by hairlines. Under a
rule, "Allowance left" with a legend and the view switch (Dials, Bars, Cells, Timeline),
then the drawing: providers side by side, each with its identity disc, name and pooled
figure over one drawing per account. Below the band, the tab row and the first table
rows on the open page. Primary action: Settings, top right. Signature interaction: the
view switch redraws the allowance; a provider's heading scopes every tab to it.

FORM: Band of instruments over open tables, with a view switch. seed: none (pinned) "view
it as dials, view it as bar graphs, view it as other different items ... and let the user
choose between them", "Not a fan of the card structures", "more rich visually", "similar
to Switchboard where we have different view options".

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance

## Open

- No logo or mark beyond the drawn Conduit mark; the wordmark is set in type.
