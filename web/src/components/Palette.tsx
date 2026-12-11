import { useEffect, useMemo, useState } from "react";
import { accountTitle, providerLabel } from "../format";
import { CommandPalette, Icon, useMediaQuery, type CommandPaletteItem } from "../iris/react";
import { isBlocked } from "../model";
import { VIEWS, visibleTabs } from "../prefs";
import { SETTINGS } from "../settings";
import { useConduit } from "../store";
import { TABS } from "../tabs";

/** Command-K: jump to any tab, settings section, provider, account or model. */
export function Palette() {
  const {
    data,
    pools,
    layout,
    overrides,
    scope,
    paletteOpen,
    setPaletteOpen,
    setTab,
    checkUsage,
    saveLayout,
    route,
    setScope,
    openSettings,
    openAccount,
    openModel,
  } = useConduit();
  const [query, setQuery] = useState("");
  const systemDark = useMediaQuery("(prefers-color-scheme: dark)");
  const dark = layout.appearance === "dark" || (layout.appearance === "system" && systemDark);

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase() === "k") {
        event.preventDefault();
        setPaletteOpen(true);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [setPaletteOpen]);

  useEffect(() => {
    if (!paletteOpen) setQuery("");
  }, [paletteOpen]);

  const items = useMemo<CommandPaletteItem[]>(() => {
    if (!paletteOpen) return [];
    const shown = visibleTabs(layout, TABS.map((tab) => tab.id));
    const providerCounts = new Map(pools.map((pool) => [pool.provider, pool.cells.length]));
    return [
      ...shown.map((id) => TABS.find((tab) => tab.id === id)!).map((tab) => ({
        id: `tab:${tab.id}`,
        group: "Go to",
        label: tab.label,
        description: tab.description,
        onSelect: () => setTab(tab.id),
      })),
      {
        id: "action:check",
        group: "Actions",
        label: "Check usage",
        description: "Ask your providers for fresh usage",
        icon: <Icon name="refresh-cw" size={16} />,
        onSelect: () => void checkUsage(),
      },
      ...VIEWS.filter((view) => view.id !== layout.view).map((view) => ({
        id: `view:${view.id}`,
        group: "Allowance view",
        label: `Show allowance as ${view.label.toLowerCase()}`,
        description: view.description,
        onSelect: () => void saveLayout({ ...layout, view: view.id }),
      })),
      {
        id: "action:theme",
        group: "Actions",
        label: dark ? "Switch to light theme" : "Switch to dark theme",
        icon: <Icon name={dark ? "sun" : "moon"} size={16} />,
        onSelect: () => void saveLayout({ ...layout, appearance: dark ? "light" : "dark" }),
      },
      {
        id: "action:figures",
        group: "Actions",
        label: layout.showRemaining ? "Show allowance used" : "Show allowance left",
        description: "Flip every figure between left and used",
        onSelect: () => void saveLayout({ ...layout, showRemaining: !layout.showRemaining }),
      },
      // Steering: back to automatic when a rule is on, and a pin and a pause for every account.
      ...(overrides.length
        ? [
            {
              id: "route:auto",
              group: "Routing",
              label: "Back to automatic routing",
              description: "Remove every pin and pause",
              icon: <Icon name="pin" size={16} />,
              onSelect: () => void route({ op: "clear" }),
            },
          ]
        : []),
      ...data.pool.accounts
        .filter((account) => !isBlocked(account))
        .flatMap((account) => {
          const alone = (providerCounts.get(account.provider) ?? 1) < 2;
          if (account.manual?.kind === "paused") {
            return [
              {
                id: `route:resume:${account.id}`,
                group: "Routing",
                label: `Resume ${accountTitle(account)}`,
                description: "Put this account back in rotation",
                keywords: ["unpause", "route", account.email ?? ""],
                onSelect: () => void route({ op: "resume", account: account.id }),
              },
            ];
          }
          if (account.manual?.kind === "sidelined") {
            return alone
              ? []
              : [
                  {
                    id: `route:pin:${account.id}`,
                    group: "Routing",
                    label: `Use only ${accountTitle(account)}`,
                    description: `Move the ${providerLabel(account.provider)} pin to this account`,
                    keywords: ["pin", "route", account.email ?? ""],
                    onSelect: () => void route({ op: "pin", account: account.id }),
                  },
                ];
          }
          if (account.manual?.kind === "pinned") return [];
          return [
            ...(alone
              ? []
              : [
                  {
                    id: `route:pin:${account.id}`,
                    group: "Routing",
                    label: `Use only ${accountTitle(account)}`,
                    description: `Set every other ${providerLabel(account.provider)} account aside until you turn it off`,
                    keywords: ["pin", "route", account.email ?? ""],
                    onSelect: () => void route({ op: "pin", account: account.id }),
                  },
                ]),
            {
              id: `route:pause:${account.id}`,
              group: "Routing",
              label: `Pause ${accountTitle(account)}`,
              description: "Take it out of rotation until you turn it off",
              keywords: ["route", account.email ?? ""],
              onSelect: () => void route({ op: "pause", account: account.id }),
            },
          ];
        }),
      ...(scope
        ? [{ id: "scope:all", group: "Providers", label: "Show every provider", onSelect: () => setScope(null) }]
        : []),
      ...pools
        .filter((pool) => pool.provider !== scope)
        .map((pool) => ({
          id: `scope:${pool.provider}`,
          group: "Providers",
          label: `Show only ${pool.label}`,
          onSelect: () => setScope(pool.provider),
        })),
      ...SETTINGS.map((section) => ({
        id: `settings:${section.id}`,
        group: "Settings",
        label: section.label,
        description: section.description,
        icon: <Icon name={section.icon} size={16} />,
        onSelect: () => openSettings(section.id),
      })),
      ...data.pool.accounts.map((account) => ({
        id: `account:${account.id}`,
        group: "Accounts",
        label: accountTitle(account),
        keywords: [providerLabel(account.provider), account.email ?? ""],
        onSelect: () => openAccount(account.id),
      })),
      ...data.availability.map((model) => ({
        id: `model:${model.id}`,
        group: "Models",
        label: model.id,
        keywords: [providerLabel(model.provider)],
        onSelect: () => openModel(model.id),
      })),
    ];
  }, [
    paletteOpen,
    data,
    pools,
    layout,
    dark,
    overrides,
    scope,
    setTab,
    checkUsage,
    saveLayout,
    route,
    setScope,
    openSettings,
    openAccount,
    openModel,
  ]);

  return (
    <CommandPalette
      open={paletteOpen}
      query={query}
      onQueryChange={setQuery}
      items={items}
      onClose={() => setPaletteOpen(false)}
      title="Search Conduit"
      inputLabel="Search tabs, settings, accounts and models"
      placeholder="Search tabs, settings, accounts and models"
      emptyMessage="Nothing matches that."
    />
  );
}
