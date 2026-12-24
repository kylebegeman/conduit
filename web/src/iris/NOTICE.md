# Iris, copied into Conduit

This folder is a copy of part of Iris, Kyle Begeman's design system. Iris itself is a
private repository; its author copied these files here and they ship with Conduit under
Conduit's MIT license.

Source: Iris 0.7.35, commit `d874eac38553bccf1be2a1722c0d895e7f2cc792`.

## What is here

| File | From Iris |
| --- | --- |
| `tokens.css`, `base.css`, `components.css` | `css/` (generated from `tokens.json` and `src/styles/`), unmodified |
| `components/*/index.tsx`, `hooks/`, `internal/` | `src/`, with a local change to the segmented control described below |
| `icons.tsx`, `icon-data.ts`, `tooltip.tsx`, `anchored-popup.tsx`, `dashboard.tsx`, `time-series.tsx`, `instruments.tsx`, `overview.tsx`, `spectrum.ts`, `spectrum-data.ts`, `patterns.tsx`, `command-palette.tsx`, `toast.tsx`, `loading.tsx`, `render-boundary.tsx` | `src/`, unmodified |
| `react.tsx` | Written for Conduit: the list of what is exported |

Conduit adapts [the segmented control](components/segmented/index.tsx) to keep the
selected tab visible when its container resizes. Preserve that behavior when
updating the Iris files.

For visual changes, use `../styles/theme.css` (tokens) and the other files in `../styles/`
(layout), or customize `~/.config/conduit/ui/theme.css` at runtime.

## Third-party material inside Iris

- Component recipes adapted from Loom (T3 Tools Inc.), MIT. See `notices/loom-LICENSE`
  and `notices/current-loom-LICENSE`.
- Icons from Lucide, ISC, with Feather-derived icons under MIT. See
  `notices/lucide-LICENSE`.

## Fonts

Iris prefers Satoshi, which is licensed by Fontshare and may not be redistributed, so no
Satoshi files are here. Conduit bundles Figtree instead, under the SIL Open Font License
(`../fonts/OFL.txt`). To use Satoshi on your own machine, install it and set
`--iris-font-body` in `~/.config/conduit/ui/theme.css`.
