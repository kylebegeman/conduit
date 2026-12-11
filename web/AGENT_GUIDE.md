# Conduit Dashboard — Agent Customization Guide

Conduit's dashboard is deliberately minimal, dependency-free (React + TypeScript + semantic CSS variables), and engineered so coding agents can reskin, rearrange, or extend it in seconds.

## 1. Zero-Rebuild Runtime Overrides (`~/.config/conduit/ui/`)

Edit these files directly (or via `POST /api/ui/config`) — refresh the browser to apply immediately with **zero compilation**:

| File | Purpose |
| --- | --- |
| `~/.config/conduit/ui/theme.css` | Override any CSS variable from `web/src/tokens.css` (colors, accent, radius, font, spacing) |
| `~/.config/conduit/ui/layout.json` | Control title, subtitle, `appearance` (`system`/`light`/`dark`), `density` (`comfortable`/`compact`), `showRemaining`, `navOrder`, `hiddenViews`, and `overviewGrid` widget order + 12-col `span` |
| `~/.config/conduit/ui/custom.css` | Arbitrary CSS rules scoped cleanly to `.cd-*` classes |

Example `theme.css`:
```css
:root {
  --accent: #f59e0b;
  --radius: 4px;
}
```

Example `layout.json` overview grid:
```json
{
  "version": 1,
  "title": "My Pool",
  "density": "compact",
  "appearance": "dark",
  "showRemaining": true,
  "navOrder": ["overview", "limits", "resets", "models", "traffic", "clients", "connect", "settings"],
  "hiddenViews": [],
  "overviewGrid": [
    { "id": "pool-summary", "span": 12, "enabled": true },
    { "id": "burn-order", "span": 8, "enabled": true },
    { "id": "reset-alerts", "span": 4, "enabled": true },
    { "id": "traffic-summary", "span": 12, "enabled": true }
  ]
}
```

## 2. Source Architecture (`web/src/`)

| File | Role |
| --- | --- |
| `src/tokens.css` | All semantic design tokens (light + dark + compact density) |
| `src/base.css` | Minimalist layout, cards, dials, tables, badges, command palette |
| `src/registry.ts` | Single typed registry of all **Views** and **Overview Widgets** |
| `src/widgets/*.tsx` | Self-contained single-purpose Overview widgets |
| `src/views/*.tsx` | Page views (`Overview`, `Limits`, `Resets`, `Models`, `Traffic`, `Clients`, `Connect`, `Settings`) |
| `src/api.ts` | Typed client for `/api/dashboard`, `/api/traffic`, `/api/policy`, `/api/clients`, `/api/ui/config` |

### Adding a New Widget (2 steps)
1. Create `web/src/widgets/MyWidget.tsx` accepting `WidgetProps`.
2. Register its ID and component in `web/src/registry.ts` (`WIDGET_REGISTRY`).

### Adding a New View (2 steps)
1. Create `web/src/views/MyView.tsx` accepting `ViewProps`.
2. Register it in `web/src/registry.ts` (`VIEW_REGISTRY`).

## 3. Fast Local Iteration (No Real Subscriptions Needed)

```sh
# Terminal 1: start Conduit with synthetic multi-provider demo data
go run ./cmd/conduit serve --demo

# Terminal 2: live HMR dashboard dev server on http://127.0.0.1:8319
npm --prefix web run dev

# Build into Go binary's embedded filesystem (internal/ui/dist)
npm --prefix web run build
```
