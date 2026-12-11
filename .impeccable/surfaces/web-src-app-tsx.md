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

- Top bar: wordmark, freshness, search, a light/dark swap, Check usage (asks providers), Settings.
  The page re-reads Conduit's cached state on its own, so there is no manual refresh.
- Verdict heading in plain language, with the next reset in a sentence.
- Pool board: one row per provider.
- Tabs: Accounts, Models, Resets, Traffic, Activity.
- Settings window: General, Routing, Clients, Connect, Customize, About.

## Constraints

- Must not be overwhelming: one data view at a time, detail in dialogs.
- Unknown and stale readings are shown as such, never as zero.
- Refresh never contacts a provider; Check usage is the only action that does.
- Tabs, their order, accent color, appearance and density are runtime-customizable.
- The accent color is the user's choice. Purple is the default. (Asked for during the build.)
- A single header button swaps light and dark. The theme follows the system until it is
  pressed. (Asked for during the build.)
- No decorative accent lines on edges. No em dashes in copy.

## Direction contract

THESIS: The pool, read in one look. The page owns one idea, allowance drawn as cells:
each provider is a row, each account a cell in burn order, filled by what it has left.
It refuses the category default of a KPI card grid beside a sidebar of eleven views.

OWN-WORLD: Iris, copied in. An accent the user chooses (plum by default) on softly gray
shell surfaces with paper panels, neutral hairline boundaries, 12px radii, one friendly
geometric sans throughout, sliding-pill tabs and segmented controls. State colors appear
only where state exists.

STORY: The visitor learns how much is left per provider, sees which account is burning
and what resets next, then opens one tab for detail or Settings to change the rules.

FIRST VIEWPORT: A 60px top bar: wordmark left; freshness, search, the light/dark swap,
Check usage and a labelled Settings button right. Below it a plain-language verdict heading with the
next reset in a sentence. Then the pool board: one aligned row per provider with its
name, the cell bar, percent left this week and the burning account. Then the tab row and
the first rows of the active table. Primary action: Settings, top right. Signature
interaction: choosing a board row scopes every tab to that provider.

FORM: Summary plus tabs with a T3-style settings window. seed: none (pinned) "a nice
full screen single-page landing page", "a single dashboard page with really simple, nice
tab at the top", "a new modal window, kind of like we have settings in T3", "use the
Iris design system by copying the CSS and components we want over".

FINISH: unreviewed and undocumented is unfinished; this build ends with the finish review, the verdict, DESIGN.md, and every shipping raster carrying its provenance

## Open

- No logo or mark exists; the wordmark is set in type.
