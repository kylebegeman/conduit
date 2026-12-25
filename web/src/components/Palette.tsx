import { useEffect, useMemo, useState } from "react";
import { endpoint } from "../connection";
import { ownHold } from "../hold";
import { accountTitle, formatUntil, PROVIDER_ORDER, providerKeywords, providerLabel, withArticle } from "../format";
import { CommandPalette, Icon, useMediaQuery, type IconName } from "../iris/react";
import { placeOf } from "../line";
import { aloneWords } from "../outlook";
import { VIEWS } from "../prefs";
import { search, type Entry } from "../search";
import { SETTINGS_META } from "../settings/meta";
import { isLastOne, steerActions } from "../steer";
import { useConduit } from "../store";
import { TAB_META } from "../tabs/meta";
import { modelPlace } from "../words";

type Command = Entry & { icon?: IconName; onSelect: () => void };

const USE = ["use", "only", "pin", "switch", "force"], PAUSE = ["pause", "stop", "skip", "hold"], BACK = ["automatic", "auto", "unpin", "resume", "back", "undo", "clear"];

/**
 * Search. A name opens the thing it names. Routing changes only for someone who types a verb,
 * so an account's name and Enter can never pin or pause it.
 */
export default function Palette() {
  const conduit = useConduit();
  const { data, pools, models, cooldowns, layout, overrides, rates, scope, scene, now, paletteOpen, setPaletteOpen } = conduit;
  const [query, setQuery] = useState("");
  const systemDark = useMediaQuery("(prefers-color-scheme: dark)");
  const dark = layout.appearance === "dark" || (layout.appearance === "system" && systemDark);
  useEffect(() => { if (!paletteOpen) setQuery(""); }, [paletteOpen]);

  const commands = useMemo<Command[]>(() => {
    if (!paletteOpen) return [];
    const { setTab, checkUsage, showHere, saveLayout, route, setScope, openSettings, openAccount, openModel, openConnect, copy } = conduit;
    const names = data.pool.providerNames;
    const write = !data.readOnly;
    const gateway = endpoint(data.gatewayAddr);
    const embedded = data.upstreams.some((up) => up.origin === "embedded"), codex = pools.some((pool) => pool.provider === "codex");
    return [
      ...TAB_META.map((tab): Command => ({ id: `page:${tab.id}`, group: "Pages", label: tab.label, description: tab.description, keywords: tab.keywords, icon: tab.icon, open: true, onSelect: () => setTab(tab.id) })),
      { id: "do:check", group: "Do", label: write ? "Check usage" : "Reload", description: write ? "Ask the providers what is left" : "Read the latest state", keywords: ["refresh", "update", "reload"], icon: "refresh-cw", open: true, onSelect: () => void checkUsage() },
      ...(write ? [{ id: "do:add", group: "Do", label: "Add account", description: "Sign in to a provider", keywords: ["connect", "login", "sign in", "subscription", "new"], icon: "plus" as const, open: true, onSelect: () => openConnect() }] : []),
      ...(write && overrides.length ? [{ id: "do:auto", group: "Do", label: "Back to automatic for everything", description: "Removes every pin and pause", keywords: [...BACK, "routing"], icon: "arrow-down-up" as const, open: true, onSelect: () => void route({ op: "clear" }) }] : []),
      { id: "do:copy", group: "Do", label: "Copy the gateway address", description: gateway, keywords: ["url", "base", "endpoint", "port", "connect"], icon: "copy", open: true, onSelect: () => void copy(gateway, "the gateway address") },
      { id: "do:theme", group: "Do", label: dark ? "Switch to the light theme" : "Switch to the dark theme", keywords: ["appearance", "mode", "night", "day"], icon: dark ? "sun" : "moon", open: true, onSelect: () => showHere({ appearance: dark ? "light" : "dark" }) },
      ...(scope ? [{ id: "do:all", group: "Do", label: "Show every provider", keywords: ["scope", "filter", "all"], open: true, onSelect: () => setScope(null) }] : []),
      ...VIEWS.filter((view) => view.id !== layout.view).map((view): Command => ({ id: `view:${view.id}`, group: "Drawings", label: `Show ${view.label.toLowerCase()}`, description: view.description, keywords: ["view", "allowance", "draw"], onSelect: () => { setTab("accounts"); showHere({ view: view.id }); } })),
      { id: "do:side", group: "Drawings", label: layout.showRemaining ? "Show what is used" : "Show what is left", description: "Turns every figure around, on every device", keywords: ["percent", "remaining", "used", "left"], onSelect: () => void saveLayout({ showRemaining: !layout.showRemaining }) },
      ...(write ? PROVIDER_ORDER.map((provider): Command => ({ id: `add:${provider}`, group: "Do", label: `Add ${withArticle(providerLabel(provider, names))} account`, keywords: ["connect", "login", "sign in", ...providerKeywords(provider, names)], icon: "plus", onSelect: () => openConnect(provider) })) : []),
      ...pools.flatMap((pool) => pool.cells.map((cell): Command => {
        const place = placeOf(cell, pool, scene);
        return {
          id: `account:${cell.account.id}`, group: "Accounts", label: accountTitle(cell.account), description: `${place.text}${cell.weeklyLeft === null ? "" : `, ${Math.round(cell.weeklyLeft)}% left`}`,
          keywords: [...providerKeywords(pool.provider, names), cell.account.name, cell.account.email ?? "", place.word, "account"], icon: "user-round", onSelect: () => openAccount(cell.account.id),
        };
      })),
      ...(data.pool.archivedAccounts ?? []).map((account): Command => ({ id: `account:${account.id}`, group: "Archived accounts", label: accountTitle(account), description: "Archived", keywords: [...providerKeywords(account.provider, names), account.email ?? "", "restore"], icon: "archive", onSelect: () => openAccount(account.id) })),
      ...pools.filter((pool) => pool.provider !== scope).map((pool): Command => ({ id: `scope:${pool.provider}`, group: "Providers", label: `Show only ${pool.label}`, keywords: providerKeywords(pool.provider, names), onSelect: () => setScope(pool.provider) })),
      ...(write ? pools.flatMap((pool) => pool.cells.flatMap((cell): Command[] => {
        const title = accountTitle(cell.account), id = cell.account.id;
        const who = [...providerKeywords(pool.provider, names), cell.account.email ?? ""];
        return steerActions(cell, pool).map((action): Command => {
          switch (action) {
            case "pin": return { id: `pin:${id}`, group: "Routing", label: `Use only ${title}`, description: !cell.burning && ownHold(cell, now) ? aloneWords(pool, cell, rates, now, scene.creditModels) : `For 1 hour. Sets the other ${pool.label} accounts aside`, keywords: [...who, ...USE], verbs: USE, icon: "pin", onSelect: () => void route({ op: "pin", account: id, minutes: 60 }) };
            case "pause": return { id: `pause:${id}`, group: "Routing", label: `Pause ${title}`, description: pool.cells.length === 1 ? `For 1 hour. ${pool.label} can take no requests until then` : isLastOne(cell, pool) ? `For 1 hour. No other ${pool.label} account can take over right now` : "For 1 hour. The others carry on", keywords: [...who, ...PAUSE], verbs: PAUSE, onSelect: () => void route({ op: "pause", account: id, minutes: 60 }) };
            case "resume": return { id: `resume:${id}`, group: "Routing", label: `Resume ${title}`, keywords: [...who, ...BACK], verbs: BACK, onSelect: () => void route({ op: "resume", account: id }) };
            case "automatic": return { id: `auto:${id}`, group: "Routing", label: `Back to automatic for ${pool.label}`, description: cell.account.manual?.until ? `Otherwise it ends ${formatUntil(Date.parse(cell.account.manual.until), now)}` : undefined, keywords: [title, ...who, ...BACK], verbs: BACK, onSelect: () => void route({ op: "unpin", provider: pool.provider }) };
          }
        });
      })).filter((command, index, all) => all.findIndex((other) => other.label === command.label) === index) : []),
      ...models.map((model): Command => {
        const pool = pools.find((item) => item.provider === model.provider);
        const place = modelPlace(model, cooldowns.get(model.id), pool, now);
        return { id: `model:${model.id}`, group: "Models", label: model.id, description: place.text, keywords: ["model", ...(model.provider ? providerKeywords(model.provider, names) : [])], icon: "sparkles", onSelect: () => openModel(model.id) };
      }),
      ...data.clients.map((client): Command => ({ id: `client:${client.name}`, group: "Clients", label: client.name, description: "Its rules and daily limits", keywords: ["client", "budget", "key"], icon: "shield-check", onSelect: () => openSettings("clients") })),
      ...SETTINGS_META.flatMap((section): Command[] => [
        { id: `settings:${section.id}`, group: "Settings", label: section.label, description: section.description, keywords: ["settings", "preferences", "options"], icon: section.icon, open: true, onSelect: () => openSettings(section.id) },
        ...section.finds.filter(([label]) => (label !== "Demo scenario" || data.demo) && (label !== "Dry run" || !embedded || data.pool.settings.dryRun) && (label !== "Use banked resets before they expire" || codex)).map(([label, ...words]): Command => ({ id: `settings:${section.id}:${label}`, group: "Settings", label, description: `In ${section.label}`, keywords: [...words, "settings"], icon: section.icon, onSelect: () => openSettings(label === "Theme tokens and CSS" ? "customize" : section.id) })),
      ]),
    ];
  }, [paletteOpen, conduit, data, pools, models, cooldowns, layout, overrides, rates, scope, scene, now, dark]);

  const items = useMemo(() => search(commands, query).map(({ icon, ...item }) => ({ ...item, icon: icon ? <Icon name={icon} size={16} /> : undefined })), [commands, query]);
  return (
    <CommandPalette
      open={paletteOpen} query={query} onQueryChange={setQuery} items={items} filter={false} onClose={() => setPaletteOpen(false)}
      title="Search" inputLabel="Search accounts, models, pages and settings" placeholder="An account, a model, a page, a setting"
      emptyMessage="Nothing matches. Try an account, a model, or what you want to do."
    />
  );
}
