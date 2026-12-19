// One shared state for the whole dashboard. Any component can call useConduit() to read
// the latest payload, the derived pools and verdict, and the actions that change the page.
import { createContext, startTransition, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import * as api from "./api";
import { retryDeadline, retryTime } from "./format";
import { ToastRegion, useToast, type ToastOptions } from "./iris/react";
import { activeCooldowns, buildPools, buildVerdict, modelRows, type ModelRow, type ProviderPool, type Verdict } from "./model";
import { applyLayout, normalizeLayout } from "./prefs";
import type { CooldownInfo, DashboardPayload, LayoutConfig, Override, OverrideRequest, Provider } from "./types";

/** How often the page re-reads Conduit's cached state. This never contacts a provider. */
const POLL_MS = 15_000;

type SettingsState = "clean" | "dirty" | "saving";

export interface Conduit {
  data: DashboardPayload;
  pools: ProviderPool[];
  models: readonly ModelRow[];
  cooldowns: ReadonlyMap<string, CooldownInfo>;
  verdict: Verdict;
  layout: LayoutConfig;
  now: number;
  /** True while the last read failed and the page is showing an older payload. */
  offline: boolean;
  /** Demo scenario from the address bar, when running `conduit serve --demo`. */
  scenario: string | undefined;
  setScenario: (scenario: string | undefined) => void;
  tab: string | null;
  setTab: (tab: string) => void;
  /** The provider every tab is narrowed to, or null for all of them. */
  scope: Provider | null;
  setScope: (provider: Provider | null) => void;
  accountId: string | null;
  openAccount: (id: string | null) => void;
  modelId: string | null;
  openModel: (id: string | null) => void;
  /** The open settings section, or null while the settings window is closed. */
  settings: string | null;
  openSettings: (section?: string) => void;
  closeSettings: () => void;
  setSettingsState: (state: SettingsState) => void;
  paletteOpen: boolean;
  setPaletteOpen: (open: boolean) => void;
  reload: () => Promise<void>;
  checking: boolean;
  /** Asks the providers for fresh usage. Rate-limited by Conduit. */
  checkUsage: () => Promise<void>;
  saveLayout: (next: LayoutConfig) => Promise<void>;
  /** The manual routing rules in force: pins and pauses set by the reader, an agent or the CLI. */
  overrides: Override[];
  /** Sets or removes a manual routing rule, then says what changed. Resolves true when it took. */
  route: (request: OverrideRequest) => Promise<boolean>;
  rename: (target: api.NameTarget, displayName: string) => Promise<void>;
  changeArchive: (account: string, action: "archive" | "restore") => Promise<void>;
  notify: (options: ToastOptions) => void;
  copy: (text: string, what: string) => Promise<boolean>;
}

export type ConduitNav = Pick<Conduit, "tab" | "accountId" | "modelId" | "settings" | "paletteOpen">;
export type ConduitData = Omit<Conduit, keyof ConduitNav>;

const DataContext = createContext<ConduitData | null>(null);
const NavContext = createContext<ConduitNav | null>(null);

export function useConduitData(): ConduitData {
  const value = useContext(DataContext);
  if (!value) throw new Error("useConduitData must be used inside <ConduitProvider>");
  return value;
}

export function useConduitNav(): ConduitNav {
  const value = useContext(NavContext);
  if (!value) throw new Error("useConduitNav must be used inside <ConduitProvider>");
  return value;
}

export function useConduit(): Conduit {
  const data = useConduitData();
  const nav = useConduitNav();
  return useMemo(() => ({ ...data, ...nav }), [data, nav]);
}

const param = (name: string) => new URLSearchParams(location.search).get(name);

function writeParams(values: Record<string, string | null | undefined>) {
  const url = new URL(location.href);
  for (const [name, value] of Object.entries(values)) {
    if (value) url.searchParams.set(name, value);
    else url.searchParams.delete(name);
  }
  history.replaceState(null, "", url);
}

export function ConduitProvider({
  children,
  loading,
  failed,
}: {
  children: ReactNode;
  loading: ReactNode;
  failed: (message: string, retry: () => void) => ReactNode;
}) {
  const [data, setData] = useState<DashboardPayload | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [offline, setOffline] = useState(false);
  const [now, setNow] = useState(() => Date.now());
  const [scenario, setScenarioState] = useState<string | undefined>(() => param("scenario") ?? undefined);
  const [tab, setTabState] = useState<string | null>(() => param("tab"));
  const [scope, setScopeState] = useState<Provider | null>(() => param("provider") as Provider | null);
  const [settings, setSettings] = useState<string | null>(() => param("settings"));
  const settingsRef = useRef(settings);
  const settingsState = useRef<SettingsState>("clean");
  const setSettingsState = useCallback((state: SettingsState) => { settingsState.current = state; }, []);
  const [accountId, setAccountId] = useState<string | null>(() => param("account"));
  const [modelId, setModelId] = useState<string | null>(() => param("model"));
  const [paletteOpen, setPaletteOpenState] = useState(false);
  const setPaletteOpen = useCallback((open: boolean) => {
    startTransition(() => setPaletteOpenState(open));
  }, []);
  const [checking, setChecking] = useState(false);
  const [draftLayout, setDraftLayout] = useState<LayoutConfig | null>(null);
  const toasts = useToast();
  const hasData = useRef(false);
  // Reads are numbered so an older one can never overwrite a newer one. Without this, a
  // poll that started just before a save could land after it and undo the change on screen.
  const lastRequest = useRef(0);
  const lastApplied = useRef(0);
  // Layout writes are independent of polling. Serialize them so a slow save cannot
  // land on disk after a later edit, or leave a permanent draft when a poll wins.
  const layoutSaves = useRef(Promise.resolve());
  const layoutSavedAt = useRef(0);

  const load = useCallback(async () => {
    const request = ++lastRequest.current;
    try {
      const next = await api.fetchDashboard(scenario);
      if (request < lastApplied.current) return;
      lastApplied.current = request;
      const wasLoaded = hasData.current;
      hasData.current = true;
      const apply = () => {
        // A poll started before the layout write may still carry fresher routing,
        // client or usage data. Only preserve the layout field that was just saved.
        if (request < layoutSavedAt.current) {
          setData((current) => current ? { ...next, ui: { ...next.ui, layout: current.ui.layout } } : next);
        } else {
          setData(next);
        }
        setOffline(false);
        setError(null);
        setNow(Date.now());
      };
      if (wasLoaded) startTransition(apply);
      else apply();
    } catch (cause) {
      if (request < lastApplied.current) return;
      setOffline(true);
      if (!hasData.current) setError(cause instanceof Error ? cause.message : "Conduit did not answer.");
      setNow(Date.now());
    }
  }, [scenario]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => {
      if (!document.hidden) void load();
    }, POLL_MS);
    const onVisible = () => {
      if (!document.hidden) void load();
    };
    document.addEventListener("visibilitychange", onVisible);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", onVisible);
    };
  }, [load]);

  const layout = useMemo(() => draftLayout ?? normalizeLayout(data?.ui.layout), [draftLayout, data?.ui.layout]);
  const rememberAppearance = data != null && !data.readOnly && draftLayout == null;
  useEffect(() => applyLayout(layout, rememberAppearance), [layout, rememberAppearance]);

  const cooldowns = useMemo(() => activeCooldowns(data?.cooldowns, now), [data?.cooldowns, now]);
  useEffect(() => {
    // Retire short holds between cached polls without polling the provider.
    if (!cooldowns.size) return;
    let first = Infinity;
    for (const hold of cooldowns.values()) first = Math.min(first, retryDeadline(hold.until));
    const timer = window.setTimeout(() => setNow(Date.now()), Math.min(2_147_483_647, Math.max(1, first - Date.now())));
    return () => window.clearTimeout(timer);
  }, [cooldowns]);

  const models = useMemo(() => modelRows(data?.availability ?? [], cooldowns), [data?.availability, cooldowns]);
  const pools = useMemo(() => (data ? buildPools(data.pool.accounts, now, offline || data.pool.health.stale, data.pool.providerNames) : []), [data, now, offline]);
  useEffect(() => {
    // Drop an empty filter after archiving the provider's last account. A
    // first check with no results yet should leave bookmarked filters intact.
    if (scope && data?.pool.archivedAccounts?.some((a) => a.provider === scope) && !pools.some((pool) => pool.provider === scope)) {
      writeParams({ provider: null });
      setScopeState(null);
    }
  }, [scope, data, pools]);
  const verdict = useMemo<Verdict>(
    () => (data ? buildVerdict(data, pools, now, cooldowns.size) : { tone: "unknown", headline: "", detail: "" }),
    [data, pools, now, cooldowns.size],
  );

  const notify = toasts.show;

  // Navigation setters stay referentially stable so tab/dialog changes never
  // re-render the masthead or allowance charts, and transitions keep the active
  // view responsive while a lazy tab or dialog chunk loads.
  const goToSettings = useCallback((next: string | null) => {
    const current = settingsRef.current;
    if (next === current) return;
    if (current && settingsState.current === "saving") {
      notify({ message: "Wait for the save to finish." });
      return;
    }
    if (current && settingsState.current === "dirty" && !window.confirm("Discard your unsaved changes?")) return;
    writeParams({ settings: next });
    settingsRef.current = next;
    // Retire an editor immediately after its discard guard. Leaving it usable
    // while the next section loads could silently drop a subsequent edit.
    if (current === null) startTransition(() => setSettings(next));
    else setSettings(next);
  }, [notify]);

  const setScenario = useCallback((next: string | undefined) => {
    writeParams({ scenario: next });
    setScenarioState(next);
  }, []);

  const setTab = useCallback((next: string) => {
    writeParams({ tab: next });
    startTransition(() => setTabState(next));
  }, []);

  const setScope = useCallback((next: Provider | null) => {
    writeParams({ provider: next });
    setScopeState(next);
  }, []);

  const openAccount = useCallback((id: string | null) => {
    writeParams({ account: id });
    startTransition(() => setAccountId(id));
  }, []);

  const openModel = useCallback((id: string | null) => {
    writeParams({ model: id });
    startTransition(() => setModelId(id));
  }, []);

  const openSettings = useCallback((section = "general") => goToSettings(section), [goToSettings]);
  const closeSettings = useCallback(() => goToSettings(null), [goToSettings]);

  const navValue = useMemo<ConduitNav>(
    () => ({ tab, accountId, modelId, settings, paletteOpen }),
    [tab, accountId, modelId, settings, paletteOpen],
  );

  const dataValue = useMemo<ConduitData | null>(() => {
    if (!data) return null;
    return {
      data,
      pools,
      models,
      cooldowns,
      verdict,
      layout,
      now,
      offline,
      scenario,
      setScenario,
      setTab,
      scope: scope && pools.some((pool) => pool.provider === scope) ? scope : null,
      setScope,
      openAccount,
      openModel,
      setSettingsState,
      openSettings,
      closeSettings,
      setPaletteOpen,
      reload: load,
      checking,
      checkUsage: async () => {
        if (data.readOnly) return load();
        setChecking(true);
        try {
          const result = await api.requestRefresh(data.csrfToken, scenario);
          if (result.accepted) {
            // Readings arrive a moment after the request is accepted.
            await new Promise((resolve) => window.setTimeout(resolve, 1200));
            await load();
            notify({ message: "Usage checked with your providers", tone: "ok" });
          } else {
            notify({
              message: "Usage was checked a moment ago",
              description: result.nextAllowedAt
                ? `Conduit spaces out checks. The next one is allowed at ${retryTime(result.nextAllowedAt)}.`
                : "Conduit spaces out checks so providers are not asked too often.",
            });
          }
        } catch (cause) {
          notify({
            message: "Could not check usage",
            description: cause instanceof Error ? cause.message : undefined,
            tone: "danger",
          });
        } finally {
          setChecking(false);
        }
      },
      saveLayout: (next) => {
        // The next preference change must see this choice, even if a chart
        // is still loading. Only the chart itself can lag behind.
        setDraftLayout(next);
        if (data.readOnly) return Promise.resolve();
        const write = layoutSaves.current.then(async () => {
          try {
            const saved = await api.saveUIConfig(data.csrfToken, { layout: next });
            if (layoutSaves.current !== write) return;
            layoutSavedAt.current = ++lastRequest.current;
            startTransition(() => {
              setData((current) => current ? { ...current, ui: { ...current.ui, layout: saved.layout } } : current);
              setDraftLayout(null);
            });
          } catch (cause) {
            if (layoutSaves.current !== write) return;
            notify({
              message: "Applied for this session only",
              description: cause instanceof Error ? cause.message : "The layout could not be saved to disk.",
              tone: "warn",
            });
          }
        });
        layoutSaves.current = write;
        return write;
      },
      overrides: data.overrides ?? [],
      rename: async (target, displayName) => {
        if (data.readOnly) throw new Error("This dashboard is read only.");
        await api.rename(data.csrfToken, target, displayName, scenario);
        await load();
        const subject = "provider" in target ? "Provider" : "Account";
        notify({ message: displayName ? `${subject} renamed` : `${subject} name reset`, tone: "ok", duration: 2200 });
      },
      changeArchive: async (account, action) => {
        if (data.readOnly) throw new Error("This dashboard is read only.");
        try {
          await api.changeArchive(data.csrfToken, account, action, scenario);
        } finally {
          // A concurrent CLI change or a lost reply can also change membership.
          await load();
        }
        notify({ message: action === "archive" ? "Account archived" : "Account restored", tone: "ok", duration: 2200 });
      },
      route: async (request) => {
        if (data.readOnly) return false;
        try {
          const result = await api.sendOverride(data.csrfToken, request, scenario);
          await load();
          notify({
            message: result.changed ? (result.summary ?? "Routing updated") : "Routing is already automatic",
            tone: "ok",
          });
          return true;
        } catch (cause) {
          notify({
            message: "Could not change routing",
            description: cause instanceof Error ? cause.message : undefined,
            tone: "danger",
          });
          return false;
        }
      },
      notify,
      copy: async (text, what) => {
        try {
          await navigator.clipboard.writeText(text);
          notify({ message: `Copied ${what}`, tone: "ok", duration: 2500 });
          return true;
        } catch {
          notify({ message: "Could not copy", description: "Select the text and copy it by hand.", tone: "warn" });
          return false;
        }
      },
    };
  }, [
    data, pools, models, cooldowns, verdict, layout, now, offline, scenario, scope, checking, load, notify,
    setScenario, setTab, setScope, openAccount, openModel, setSettingsState, openSettings, closeSettings,
    setPaletteOpen,
  ]);

  return (
    <>
      {dataValue ? (
        <DataContext.Provider value={dataValue}>
          <NavContext.Provider value={navValue}>{children}</NavContext.Provider>
        </DataContext.Provider>
      ) : error ? failed(error, () => void load()) : loading}
      <ToastRegion items={toasts.items} onDismiss={toasts.dismiss} />
    </>
  );
}
