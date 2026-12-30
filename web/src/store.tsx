// One shared state for the whole dashboard. Any component can call useConduit() to read the
// latest payload, everything derived from it, and the actions that change something.
import { createContext, startTransition, useCallback, useContext, useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { lookAhead, type AheadByProvider, type Rates } from "./ahead";
import * as api from "./api";
import { leadLabel } from "./banked";
import { capacityForecast, gapFor, LOOKBACK_HOURS, providerPaces, type Forecast } from "./capacity";
import { skewOf } from "./clock";
import { accountTitle, nameUnnamed, retryDeadline, retryTime } from "./format";
import { buildFacts, buildHeadline, lostSoon as buildLostSoon, words, type Fact, type Headline } from "./headline";
import { nextCheckOf, pauseUntilCheck } from "./hold";
import { ToastRegion, useToast, type ToastOptions } from "./iris/react";
import type { Scene } from "./line";
import { activeCooldowns, buildPools, findAccount, modelRows, type ModelRow, type ProviderPool } from "./model";
import { checkResult, routeResult, runsAgain, signInResult } from "./notices";
import { NOTHING_OPEN, placeUrl, readPlace, samePlace, type Place } from "./place";
import { applyLayout, keepHere, normalizeLayout, withHere, type HereKey } from "./prefs";
import type { CooldownInfo, DashboardPayload, HistoryPoint, LayoutConfig, Override, OverrideRequest, Provider } from "./types";

/** How often the page re-reads Conduit's cached state. This never contacts a provider. */
const POLL_MS = 15_000;
/** How long "Check usage" follows a check before it leaves the rest to the next poll. */
const CHECK_MS = 25_000;

export interface ConduitData {
  data: DashboardPayload;
  pools: ProviderPool[];
  models: readonly ModelRow[];
  cooldowns: ReadonlyMap<string, CooldownInfo>;
  headline: Headline;
  /** A banked reset that is about to expire unused, said beside the headline. */
  lostSoon: ReturnType<typeof buildLostSoon>;
  facts: Fact[];
  /** How long each allowance lasts at the pace of the last few hours. */
  forecasts: readonly Forecast[];
  /** The pace of everything, for playing the line forward. See ahead.ts. */
  rates: Rates;
  /** How each provider's line plays out from here, at that pace. */
  ahead: AheadByProvider;
  /** Readings of the last few hours, or null until they have been read. */
  history: readonly HistoryPoint[] | null;
  historyFailed: boolean;
  retryHistory: () => void;
  /** What the words about an account depend on besides the account. See line.ts. */
  scene: Scene;
  layout: LayoutConfig;
  now: number;
  /** True while the last read failed and the page is showing an older payload. */
  offline: boolean;
  /** Demo scenario from the address bar, when running `conduit serve --demo`. */
  scenario: string | undefined;
  setScenario: (scenario: string | undefined) => void;
  /** Opens a page, and one of its lists where it has several. See Place.show. */
  setTab: (tab: string, show?: string) => void;
  /** Changes which list the open page shows. */
  setShow: (show: string | null) => void;
  setScope: (provider: Provider | null) => void;
  openAccount: (id: string) => void;
  openModel: (id: string) => void;
  openRequest: (id: string) => void;
  /** Starts a sign-in: to one provider, or with the choice still open. */
  openConnect: (provider?: Provider) => void;
  /** Closes whatever is open beside the page. */
  closePanel: () => void;
  openSettings: (section?: string) => void;
  closeSettings: () => void;
  /** An editor in Settings says whether it holds something unsaved. Null once it does not. */
  setEditor: (id: string, state: "dirty" | "saving" | null) => void;
  setPaletteOpen: (open: boolean) => void;
  reload: () => Promise<void>;
  checking: boolean;
  /** Asks the providers for fresh usage and waits for the answer. Rate-limited by Conduit. */
  checkUsage: () => Promise<void>;
  /** Tries the sign-in of an account that was turned away, and says what came of it. */
  checkSignIn: (account: string) => Promise<void>;
  /** The saved layout, before this device's own choices. Settings edits this one. */
  shared: LayoutConfig;
  /** Saves the given choices for every device. Anything left out stays as it is. */
  saveLayout: (patch: Partial<LayoutConfig>) => Promise<void>;
  /** Changes how this device shows the page, and nothing else. */
  showHere: (patch: Partial<Pick<LayoutConfig, HereKey>>) => void;
  /** The manual routing rules in force: pins and pauses set by the reader, an agent or the CLI. */
  overrides: Override[];
  /** Sets or removes a manual routing rule, then says what changed and offers to undo it. */
  route: (request: OverrideRequest) => Promise<boolean>;
  /** Uses one banked reset of an account, by its ID, and says what came of it. Nothing can take that back, so there is no Undo. */
  refill: (account: string, reset: string) => Promise<boolean>;
  /** Lets Conduit use banked resets by itself from now on. Settings has the switch to stop it. */
  /** Resolves to the accounts that somebody has to hear about first, because it would refill them at once. */
  automateResets: (named: readonly string[]) => Promise<string[]>;
  rename: (target: api.NameTarget, displayName: string) => Promise<void>;
  changeArchive: (account: string, action: "archive" | "restore") => Promise<void>;
  notify: (options: ToastOptions) => void;
  copy: (text: string, what: string) => Promise<boolean>;
}

export type ConduitNav = Place & { paletteOpen: boolean };
export type Conduit = ConduitData & ConduitNav;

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

/** The reader's place, in step with the address and the Back button. */
function usePlace(mayLeave: (from: Place, to: Place) => boolean) {
  const [place, setPlace] = useState(readPlace);
  const current = useRef(place);
  const guard = useRef(mayLeave);
  guard.current = mayLeave;

  const go = useCallback((patch: Partial<Place>, how: "push" | "replace" = "push") => {
    const from = current.current;
    const to = { ...from, ...patch };
    if (samePlace(from, to) || !guard.current(from, to)) return false;
    // Something opened over a page is one step back. Swapping it for another is not.
    const opened = how === "push" ? !wasOpen(from) && wasOpen(to) : Boolean(history.state?.opened);
    if (how === "push") history.pushState({ opened }, "", placeUrl(to));
    else history.replaceState({ opened }, "", placeUrl(to));
    current.current = to;
    // Leaving an editor retires it at once: an edit made while the next page loads would be lost.
    if (from.settings) setPlace(to);
    else startTransition(() => setPlace(to));
    return true;
  }, []);

  useEffect(() => {
    const onPop = () => {
      const from = current.current;
      const to = readPlace();
      if (!guard.current(from, to)) {
        history.pushState({ opened: wasOpen(from) }, "", placeUrl(from));
        return;
      }
      current.current = to;
      setPlace(to);
    };
    window.addEventListener("popstate", onPop);
    return () => window.removeEventListener("popstate", onPop);
  }, []);

  return { place, current, go };
}

const wasOpen = (place: Place) => Boolean(place.accountId || place.modelId || place.requestId || place.connect);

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
  const skew = useRef(0);
  const clock = useCallback(() => Date.now() + skew.current, []);
  const [scenario, setScenarioState] = useState<string | undefined>(() => new URLSearchParams(location.search).get("scenario") ?? undefined);
  const [paletteOpen, setPaletteOpenState] = useState(false);
  const setPaletteOpen = useCallback((open: boolean) => { startTransition(() => setPaletteOpenState(open)); }, []);
  const [checking, setChecking] = useState(false);
  const [draftLayout, setDraftLayout] = useState<LayoutConfig | null>(null);
  const toasts = useToast();
  const show = toasts.show, dismiss = toasts.dismiss;
  // A failure stays until it has been read. Only good news leaves by itself.
  const notify = useCallback((options: ToastOptions) => { show(options.tone === "danger" ? { duration: null, ...options } : options); }, [show]);

  // One page can hold several editors, and each keeps its own unsaved edit.
  const editors = useRef(new Map<string, "dirty" | "saving">());
  const setEditor = useCallback((id: string, state: "dirty" | "saving" | null) => {
    if (state) editors.current.set(id, state);
    else editors.current.delete(id);
  }, []);
  const { place, current, go } = usePlace((from, to) => {
    if (!from.settings || to.settings === from.settings) return true;
    if ([...editors.current.values()].includes("saving")) {
      notify({ message: "Wait for the save to finish." });
      return false;
    }
    return !editors.current.size || window.confirm("Discard your unsaved changes?");
  });

  const hasData = useRef(false);
  const latest = useRef<DashboardPayload | null>(null);
  latest.current = data;
  // Reads are numbered so an older one can never overwrite a newer one. Without this, a
  // poll that started just before a save could land after it and undo the change on screen.
  const lastRequest = useRef(0);
  const lastApplied = useRef(0);
  const pending = useRef(0);
  // Layout writes are independent of polling. Serialize them so a slow save cannot
  // land on disk after a later edit, or leave a permanent draft when a poll wins.
  const layoutSaves = useRef(Promise.resolve());
  const layoutSavedAt = useRef(0);
  /** The message about the last new name. */
  const renamed = useRef("");

  const load = useCallback(async () => {
    const request = ++lastRequest.current;
    pending.current += 1;
    try {
      const next = await api.fetchDashboard(scenario);
      if (request < lastApplied.current) return;
      nameUnnamed(next.pool);
      pauseUntilCheck(next.pool);
      lastApplied.current = request;
      const wasLoaded = hasData.current;
      hasData.current = true;
      skew.current = skewOf(next.evaluatedAt, Date.now());
      const apply = () => {
        // A poll started before the layout write may still carry fresher routing,
        // client or usage data. Only preserve the layout field that was just saved.
        if (request < layoutSavedAt.current) {
          setData((shown) => shown ? { ...next, ui: { ...next.ui, layout: shown.ui.layout } } : next);
        } else {
          setData(next);
        }
        latest.current = next;
        setOffline(false);
        setError(null);
        setNow(clock());
      };
      if (wasLoaded) startTransition(apply);
      else apply();
    } catch (cause) {
      if (request < lastApplied.current) return;
      setOffline(true);
      if (!hasData.current) setError(cause instanceof Error ? cause.message : "Conduit did not answer.");
      setNow(clock());
    } finally {
      pending.current -= 1;
    }
  }, [scenario, clock]);

  useEffect(() => {
    void load();
    const poll = () => {
      if (document.hidden) return;
      // The clock moves by itself: a stalled read must not freeze the ages on the page.
      setNow(clock());
      if (!pending.current) void load();
    };
    const timer = window.setInterval(poll, POLL_MS);
    document.addEventListener("visibilitychange", poll);
    return () => {
      window.clearInterval(timer);
      document.removeEventListener("visibilitychange", poll);
    };
  }, [load, clock]);

  const shared = useMemo(() => draftLayout ?? normalizeLayout(data?.ui.layout), [draftLayout, data?.ui.layout]);
  const [hereEdits, setHereEdits] = useState<Partial<Pick<LayoutConfig, HereKey>>>({});
  // Read again after each choice made here. The unsaved copy covers a browser that stores nothing.
  const layout = useMemo(() => normalizeLayout({ ...withHere(shared), ...hereEdits }), [shared, hereEdits]);
  const rememberAppearance = data != null && draftLayout == null;
  useEffect(() => applyLayout(layout, rememberAppearance), [layout, rememberAppearance]);

  const cooldowns = useMemo(() => activeCooldowns(data?.cooldowns, now), [data?.cooldowns, now]);
  useEffect(() => {
    // Retire short holds between cached polls without polling the provider.
    if (!cooldowns.size) return;
    let first = Infinity;
    for (const hold of cooldowns.values()) first = Math.min(first, retryDeadline(hold.until));
    const timer = window.setTimeout(() => setNow(clock()), Math.min(2_147_483_647, Math.max(1, first - clock())));
    return () => window.clearTimeout(timer);
  }, [cooldowns, clock]);

  // One read of the last few hours per usage check. Every forecast on the page comes from it.
  const [history, setHistory] = useState<readonly HistoryPoint[] | null>(null);
  const [historyFailed, setHistoryFailed] = useState(false);
  const [historyTry, setHistoryTry] = useState(0);
  const stale = offline || Boolean(data?.pool.health.stale);
  const empty = !data?.pool.accounts.length;
  const checkedAt = data?.pool.updatedAt;
  useEffect(() => {
    if (empty || stale) return;
    let cancelled = false;
    api.fetchLimitsHistory("", LOOKBACK_HOURS, scenario).then(
      (points) => { if (!cancelled) startTransition(() => { setHistory(points); setHistoryFailed(false); }); },
      () => { if (!cancelled) { setHistory(null); setHistoryFailed(true); } },
    );
    return () => { cancelled = true; };
  }, [scenario, checkedAt, empty, stale, historyTry]);
  const retryHistory = useCallback(() => { setHistoryFailed(false); setHistoryTry((value) => value + 1); }, []);

  const names = data?.pool.providerNames;
  const models = useMemo(() => modelRows(data?.availability ?? [], cooldowns), [data?.availability, cooldowns]);
  const pools = useMemo(
    // When Conduit stops answering, the headline says so. The last figures stay, each until its own reading is too old.
    () => data ? buildPools(data.pool.accounts, now, data.pool.health.stale, names, data.availability) : [],
    [data, names, now],
  );
  const rates = useMemo<Rates & { forecasts: readonly Forecast[] }>(() => {
    const accounts = pools.flatMap((pool) => pool.cells.map((cell) => cell.account)), seen = stale ? [] : history ?? [];
    const gap = gapFor(data?.pool.settings.intervalSeconds);
    return {
      forecasts: capacityForecast(accounts, seen, now, { hours: 24, multiplier: 1 }, gap),
      paces: providerPaces(accounts, seen, now, gap),
      nextCheckAt: data ? nextCheckOf(data.pool.health) : null,
      lead: data ? data.pool.settings.bankedResetLeadMinutes * 60_000 : undefined,
    };
  }, [data, pools, history, now, stale]);
  const { forecasts } = rates;
  const ahead = useMemo<AheadByProvider>(() => new Map(pools.map((pool) => [pool.provider, lookAhead(pool, rates, now)])), [pools, rates, now]);
  const scene = useMemo<Scene>(() => ({
    now, names, served: data?.served, forecasts, ahead, nextCheckAt: rates.nextCheckAt, creditModels: data?.pool.settings.codexCreditModels,
  }), [now, names, data, forecasts, ahead, rates]);
  const { scope } = place;
  // Narrowed to one provider, the page's first line and figures speak for that one. Trouble
  // anywhere else still leads, because the reader could not see it otherwise.
  const seen = useMemo(() => scope ? pools.filter((pool) => pool.provider === scope) : pools, [pools, scope]);
  const headline = useMemo<Headline>(() => {
    if (!data) return { tone: "unknown", title: "", detail: "" };
    const all = buildHeadline(data, pools, { now, ahead, offline, historyFailed });
    return seen.length && seen.length < pools.length && all.tone === "ok" ? buildHeadline(data, seen, { now, ahead, offline, historyFailed }) : all;
  }, [data, pools, seen, now, ahead, offline, historyFailed]);
  const lostSoon = useMemo(() => data && !offline ? buildLostSoon(data, seen.length ? seen : pools, now) : null, [data, pools, seen, now, offline]);
  const facts = useMemo(() => data ? buildFacts(data, seen.length ? seen : pools, ahead, now) : [], [data, pools, seen, ahead, now]);

  useEffect(() => {
    // Drop an empty filter after archiving the provider's last account. A
    // first check with no results yet should leave bookmarked filters intact.
    if (scope && data?.pool.archivedAccounts?.some((a) => a.provider === scope) && !pools.some((pool) => pool.provider === scope)) {
      go({ scope: null }, "replace");
    }
  }, [scope, data, pools, go]);

  // A watch ends by itself once its model can run, and the page is where it was asked for.
  const watched = useRef<readonly string[] | null>(null);
  const openModel = useCallback((modelId: string) => { go({ ...NOTHING_OPEN, modelId }, wasOpen(current.current) ? "replace" : "push"); }, [go, current]);
  useEffect(() => {
    if (!data) return;
    const before = watched.current;
    watched.current = (data.watches ?? []).map((watch) => watch.model);
    for (const model of runsAgain(before ?? [], data, cooldowns)) {
      notify({ message: `${model} can run again`, tone: "ok", duration: null, action: { label: "Show it", onAction: () => openModel(model) } });
    }
    // Only a new reading can end a watch.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [data]);

  const setScenario = useCallback((next: string | undefined) => {
    history_replaceScenario(current.current, next);
    setHistory(null);
    watched.current = null;
    setScenarioState(next);
  }, [current]);

  const nav = useMemo(() => {
    const open = (patch: Partial<Place>) => { go({ ...NOTHING_OPEN, ...patch }, wasOpen(current.current) ? "replace" : "push"); };
    const close = () => {
      if (!wasOpen(current.current)) return;
      if (history_wasOpenedHere()) window.history.back();
      else go(NOTHING_OPEN, "replace");
    };
    return {
      setTab: (tab: string, show?: string) => { if (go({ ...NOTHING_OPEN, tab, show: show ?? null, settings: null })) window.scrollTo(0, 0); },
      setShow: (show: string | null) => { go({ show }, "replace"); },
      setScope: (provider: Provider | null) => {
        go({ scope: provider });
        // On a small screen what changed can be above the part being looked at.
        const area = document.querySelector(".cd-allowance");
        if (provider && area && area.getBoundingClientRect().top < 0) area.scrollIntoView({ block: "start" });
      },
      openAccount: (accountId: string) => open({ accountId }),
      openModel,
      openRequest: (requestId: string) => open({ requestId }),
      openConnect: (provider?: Provider) => open({ connect: provider ?? "new" }),
      closePanel: close,
      openSettings: (section = "general") => { if (go({ ...NOTHING_OPEN, settings: section }, current.current.settings ? "replace" : "push")) window.scrollTo(0, 0); },
      closeSettings: () => { if (go({ settings: null })) window.scrollTo(0, 0); },
    };
  }, [go, current, openModel]);

  const navValue = useMemo<ConduitNav>(() => ({
    ...place, paletteOpen,
    scope: place.scope && pools.some((pool) => pool.provider === place.scope) ? place.scope : null,
  }), [place, paletteOpen, pools]);

  const dataValue = useMemo<ConduitData | null>(() => {
    if (!data) return null;
    const send = async (request: OverrideRequest) => api.sendOverride(data.csrfToken, request, scenario);
    /** Sets rules again, each for the time it still had. Returns those that could not be set, and why. */
    const again = async (rules: readonly Override[]) => {
      const missed: { account: string; why?: string }[] = [];
      for (const rule of rules) {
        const left = rule.until ? Date.parse(rule.until) - clock() : null;
        if (left !== null && left <= 0) continue;
        try {
          await send({ op: rule.kind, account: rule.account, allowCredits: rule.allowCredits, minutes: left === null ? undefined : Math.ceil(left / 60_000) });
        } catch (cause) {
          missed.push({ account: rule.account ?? "", why: message(cause) });
        }
      }
      return missed;
    };
    /** Brings an archived account back with the rules it had. A pin made since then stays. */
    const unarchive = async (account: string, rules: readonly Override[]) => {
      try {
        await api.changeArchive(data.csrfToken, account, "restore", scenario);
        const pinned = (latest.current?.overrides ?? []).filter((rule) => rule.kind === "pin").map((rule) => rule.provider);
        const [missed] = await again(rules.filter((rule) => rule.kind !== "pin" || !pinned.includes(rule.provider)));
        if (missed) throw new Error(missed.why);
      } finally {
        await load();
      }
    };
    /**
     * Puts back the rules that one provider had, or every provider that had some, whatever is in
     * force there now. What was there comes first and the rest goes after that: with no rule in
     * between, a used up account would be in line for a moment, and could be refilled by a banked reset.
     */
    const restore = async (provider: Provider | undefined, before: readonly Override[]) => {
      const same = (a: Override, b: Override) => a.kind === b.kind && a.account === b.account;
      // A newer rule elsewhere stays.
      const inForce = () => (latest.current?.overrides ?? []).filter((rule) => provider ? rule.provider === provider : before.some((other) => other.provider === rule.provider));
      try {
        await load();
        const held = inForce();
        const missed = await again(before.filter((rule) => !held.some((other) => same(rule, other) && !other.allowCredits === !rule.allowCredits && other.until === rule.until)));
        await load();
        for (const rule of inForce()) {
          if (!before.some((other) => same(rule, other))) await send(rule.kind === "pin" ? { op: "unpin", provider: rule.provider } : { op: "resume", account: rule.account });
        }
        const names = missed.map(({ account }) => accountTitle(findAccount(latest.current ?? data, account) ?? findAccount(data, account) ?? { name: account }));
        notify(missed.length ? { message: `Could not put back the rule for ${words(names)}`, description: missed[0]!.why, tone: "danger" } : { message: "Put back as it was", tone: "ok", duration: 2500 });
      } catch (cause) {
        notify({ message: "Could not put it back", description: message(cause), tone: "danger" });
      }
      await load();
    };
    /** Reads the page again until Conduit says that the check it began has finished. */
    const follow = async (before: string | undefined) => {
      const deadline = Date.now() + (data.demo ? 0 : CHECK_MS);
      do {
        await new Promise((resolve) => window.setTimeout(resolve, 700));
        await load();
      } while (Date.now() < deadline && (latest.current?.pool.health.inFlight || latest.current?.pool.health.lastCompletedAt === before));
    };
    return {
      data, pools, models, cooldowns, headline, lostSoon, facts, forecasts, rates, ahead, history, historyFailed, retryHistory, scene, layout, now, offline,
      scenario, setScenario, ...nav, setEditor, setPaletteOpen, reload: load, checking,
      checkUsage: async () => {
        if (data.readOnly || offline) return load();
        setChecking(true);
        const before = data.pool.health.lastCompletedAt;
        try {
          const result = await api.requestRefresh(data.csrfToken, scenario);
          if (!result.accepted) {
            notify({
              message: "Usage was checked a moment ago",
              description: result.nextAllowedAt ? `The next check is allowed at ${retryTime(result.nextAllowedAt)}.` : undefined,
            });
            return;
          }
          await follow(before);
          notify(checkResult(latest.current!, before, clock()));
        } catch (cause) {
          notify({ message: "Could not check usage", description: message(cause), tone: "danger" });
        } finally {
          setChecking(false);
        }
      },
      checkSignIn: async (account) => {
        const before = data.pool.health.lastCompletedAt;
        try {
          const result = await api.requestRecheck(data.csrfToken, account, scenario);
          if (!result.accepted) {
            notify({
              message: "This sign-in was tried a moment ago",
              description: result.nextAllowedAt ? `The next try is allowed at ${retryTime(result.nextAllowedAt)}. Signing in again works at any time.` : undefined,
            });
            return;
          }
          await follow(before);
          notify(signInResult(latest.current!, account, before));
        } catch (cause) {
          notify({ message: "Could not check the sign-in", description: message(cause), tone: "danger" });
        }
      },
      shared,
      showHere: (patch) => {
        const refused: Partial<Pick<LayoutConfig, HereKey>> = {};
        if (patch.appearance && !keepHere("appearance", patch.appearance, shared)) refused.appearance = patch.appearance;
        if (patch.view && !keepHere("view", patch.view, shared)) refused.view = patch.view;
        setHereEdits((edits) => ({ ...without(edits, patch), ...refused }));
      },
      saveLayout: (patch) => {
        // A choice for every device replaces the one made on this device.
        if (patch.appearance) keepHere("appearance", patch.appearance, { ...shared, appearance: patch.appearance });
        if (patch.view) keepHere("view", patch.view, { ...shared, view: patch.view });
        setHereEdits((edits) => without(edits, patch));
        // The next preference change must see this choice, even if a chart
        // is still loading. Only the chart itself can lag behind.
        setDraftLayout((draft) => normalizeLayout({ ...(draft ?? shared), ...patch }));
        if (data.readOnly) return Promise.resolve();
        const write = layoutSaves.current.then(async () => {
          try {
            // Before version 4 the gateway reset whatever a save left out. This page may outlive a rollback.
            const server = latest.current?.ui.layout;
            const saved = await api.saveUIConfig(data.csrfToken, { layout: server && server.version < 4 ? { ...server, ...patch } : patch });
            layoutSavedAt.current = ++lastRequest.current;
            setData((shown) => shown ? { ...shown, ui: { ...shown.ui, layout: saved.layout, layoutError: undefined } } : shown);
            if (layoutSaves.current === write) setDraftLayout(null);
          } catch (cause) {
            if (layoutSaves.current !== write) return;
            notify({ message: "Applied for this session only", description: message(cause), tone: "warn" });
          }
        });
        layoutSaves.current = write;
        return write;
      },
      overrides: data.overrides ?? [],
      rename: async (target, displayName) => {
        if (data.readOnly) throw new Error("This dashboard is read only.");
        const was = ("provider" in target ? names?.[target.provider] : findAccount(data, target.account)?.displayName) ?? "";
        const name = async (value: string) => { await api.rename(data.csrfToken, target, value, scenario); await load(); };
        await name(displayName);
        // One at a time, or nobody could tell which Undo belongs to which name.
        dismiss(renamed.current);
        renamed.current = show({
          message: displayName ? `Renamed to ${displayName}` : "Back to its default name", tone: "ok", duration: 6000,
          action: was === displayName ? undefined : { label: "Undo", onAction: () => name(was) },
        });
      },
      changeArchive: async (account, action) => {
        if (data.readOnly) throw new Error("This dashboard is read only.");
        // The gateway drops the rules of an account it archives, so Undo has to set them again.
        const held = findAccount(data, account);
        const rules = (latest.current?.overrides ?? []).filter((rule) => rule.account === held?.name || rule.account === held?.id);
        try {
          await api.changeArchive(data.csrfToken, account, action, scenario);
        } finally {
          // A concurrent CLI change or a lost reply can also change membership.
          await load();
        }
        const name = accountTitle([...data.pool.accounts, ...(data.pool.archivedAccounts ?? [])].find((item) => item.id === account) ?? { name: account });
        notify(action === "restore" ? { message: `${name} is back in the pool`, tone: "ok", duration: 3000 } : {
          message: `${name} is archived`, description: "Its sign-in and history are kept.", tone: "ok", duration: 8000,
          action: { label: "Undo", onAction: () => unarchive(account, rules) },
        });
      },
      route: async function steer(request) {
        if (data.readOnly) return false;
        const rules = latest.current?.overrides ?? [];
        const provider = request.provider ?? data.pool.accounts.find((a) => a.id === request.account || a.name === request.account)?.provider;
        try {
          const result = await send(request);
          await load();
          const before = provider ? rules.filter((rule) => rule.provider === provider) : rules;
          notify({
            ...(result.changed ? routeResult(request, result.summary, data, latest.current!, clock()) : { message: "Routing is already automatic", tone: "ok" as const, duration: 8000 }),
            action: result.changed ? { label: "Undo", onAction: () => restore(provider, before) } : undefined,
          });
          return true;
        } catch (cause) {
          if (cause instanceof api.NeedsYes) {
            const { accounts } = cause;
            notify({
              message: "Nothing has changed yet", description: cause.message, tone: "warn", duration: null,
              action: { label: "Go ahead", onAction: async () => { await steer({ ...request, named: accounts }); } },
            });
            return false;
          }
          notify({
            message: "Could not change routing", description: message(cause), tone: "danger",
            action: { label: "Try again", onAction: async () => { await send(request); await load(); } },
          });
          return false;
        }
      },
      refill: async (account, reset) => {
        if (data.readOnly) return false;
        try {
          const { summary, detail } = await api.redeemReset(data.csrfToken, account, reset, scenario);
          await load();
          notify({ message: summary, description: detail, tone: "ok", duration: 8000 });
          return true;
        } catch (cause) {
          await load();
          // An answer that got lost says nothing about the reset, and nobody should use a second one because of it.
          notify({ message: cause instanceof api.Unanswered ? "The reset may have been used" : "Could not use the reset", description: message(cause), tone: "danger" });
          return false;
        }
      },
      automateResets: async (named) => {
        if (data.readOnly) return [];
        try {
          const { summary, leadMinutes } = await api.automateResets(data.csrfToken, true, named, scenario);
          await load();
          notify({
            message: summary, description: `${leadLabel(leadMinutes)} before that, if it gives something back.`, tone: "ok", duration: 8000,
            action: { label: "Settings", onAction: () => nav.openSettings("routing") },
          });
        } catch (cause) {
          if (cause instanceof api.NeedsYes) return cause.accounts;
          notify({ message: "Could not turn it on", description: message(cause), tone: "danger" });
        }
        return [];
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
    data, pools, models, cooldowns, headline, lostSoon, facts, forecasts, rates, ahead, history, historyFailed, retryHistory, scene, layout, shared, now, offline,
    scenario, setScenario, nav, setEditor, setPaletteOpen, load, checking, notify, show, dismiss, clock,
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

const message = (cause: unknown) => cause instanceof Error ? cause.message : undefined;

/** The choices that a newer one does not replace. */
const without = <T extends object>(edits: T, newer: object) => Object.fromEntries(Object.entries(edits).filter(([key]) => !(key in newer))) as T;

// `history` is also the name of the usage history above, so the browser's is reached here.
const history_wasOpenedHere = () => Boolean(window.history.state?.opened);
const history_replaceScenario = (place: Place, scenario: string | undefined) =>
  window.history.replaceState(window.history.state, "", placeUrl(place, { scenario }));
