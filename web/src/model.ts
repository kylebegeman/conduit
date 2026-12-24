// Everything the page derives from the dashboard payload lives here, as plain functions.
// Components read these results; none of them reach into the raw payload for arithmetic.
import {
  PROVIDER_ORDER,
  accountShortName,
  accountTitle,
  providerLabel,
  retryDeadline,
} from "./format.ts";
import { currentLimit, hasFreshUsage, limitsFor, openLimit, planLimit, sharedLimit, validPercent, type Limit } from "./limits.ts";
import { settingsLabel } from "./settings/meta.ts";
import type {
  AccountStatus, CooldownInfo, DashboardPayload, ModelAccountDecision, ModelAvailability, Provider, ProviderNames,
  RequestRecord, ThreadSummary, TrafficInsights,
} from "./types";

/** At or below this much left, an allowance reads as running low. */
export const LOW_PERCENT = 15;
/** An account steps behind the others once this little of its 5-hour window is left. */
export const RESTING_PERCENT = 10;

export type CellTone = "normal" | "low" | "empty" | "blocked" | "unknown";

/** One account inside its provider's pool. */
export interface PoolCell {
  account: AccountStatus;
  /** The outer drawing uses a monthly or model allowance on plans without a week. */
  plan?: Limit;
  session?: Limit;
  sessionIdle: boolean;
  fable?: Limit;
  fableLeft: number | null;
  nextLimit?: Limit;
  /** Percent of the plan allowance left, or null when there is no reading. */
  weeklyLeft: number | null;
  /** Percent of the 5-hour window left, or null when the provider has none or it is unread. */
  sessionLeft: number | null;
  weeklyResetAt: number | null;
  sessionResetAt: number | null;
  /**
   * How much of the window's time is still ahead, 0 to 100, or null when unknown. Set beside
   * the allowance left, it says whether the allowance will outlast the window.
   */
  weeklyTimeLeft: number | null;
  sessionTimeLeft: number | null;
  /** True for the account new work is being sent to. */
  burning: boolean;
  /** True for the account whose paid credits are carrying a provider with nothing ready. */
  carrying: boolean;
  /** Taken out of rotation by a manual rule: paused, or set aside by a pin on another account. */
  parked: boolean;
  /** The one account its provider is pinned to. */
  pinned: boolean;
  /** Some model can run on it now, within its allowance. */
  able: boolean;
  /** Models can run on it, but only by spending paid credits. */
  spends: boolean;
  /** Its 5-hour window is nearly full, so the others go first until `restsUntil`. */
  nearlyFull: boolean;
  restsUntil: number | null;
  /** Limits that are used up while the account goes on with other models. */
  spent: readonly Limit[];
  /** Why no model can run on it, in the gateway's own terms. */
  blockedBy?: ModelAccountDecision;
  tone: CellTone;
}

/** The two windows every view draws, by length. */
export const WEEK_MS = 7 * 24 * 60 * 60 * 1000;
export const SESSION_MS = 5 * 60 * 60 * 1000;

const timeLeft = (resetsAt: number | null | undefined, length: number, now: number) =>
  resetsAt ? Math.min(100, Math.max(0, ((resetsAt - now) / length) * 100)) : null;

/** A provider's accounts in burn order, with what is left across them. */
export interface ProviderPool {
  provider: Provider;
  label: string;
  cells: PoolCell[];
  burning: PoolCell | null;
  /** With nothing ready, the account whose paid credits are carrying the provider. */
  onCredits: PoolCell | null;
  /** Nothing is ready because a guard is holding every usable account, not for lack of allowance. */
  held: boolean;
  /**
   * Average weekly allowance left across the accounts in play that have a reading.
   * Accounts the reader has parked are left out, so the figure agrees with the rule in force.
   */
  weeklyLeft: number | null;
  /** How many of the accounts are in play: not paused, and not set aside by a pin. */
  inPlay: number;
  nextReset: UpcomingReset | null;
}

export interface UpcomingReset {
  id: string;
  account: AccountStatus;
  kind: "session" | "weekly" | "monthly" | "scoped";
  /** "5-hour", "Weekly", or the model a scoped limit covers. */
  window: string;
  at: number;
  /** Percent of the window that will go unused if nothing more is spent. */
  unused: number;
  /** Conduit flagged this window as worth spending before it resets. */
  expiring: boolean;
}

const left = (used: number | null | undefined) =>
  used === null || used === undefined || !Number.isFinite(used) ? null : Math.min(100, Math.max(0, 100 - used));

export const isBlocked = (account: AccountStatus) => Boolean(account.loginRejected) || account.state === "signed-out";

/** Taken out of rotation by a manual rule: paused, or set aside while another account is pinned. */
export const isParked = (account: AccountStatus) => account.manual?.kind === "paused" || account.manual?.kind === "sidelined";

/**
 * Ready on paper, but a guard has excluded every model, so it serves nothing for now.
 * An account the reader parked on purpose is not held: nothing is wrong with it.
 */
export const isHeld = (account: AccountStatus) =>
  account.state === "ready" && account.excludedModels.includes("*") && !isParked(account);

/**
 * Whether paid credits would carry a Codex account once its allowance is used up: it has some,
 * and a rule lets at least one model spend them.
 */
function canSpendCredits({ provider, usage, manual }: AccountStatus, models: readonly string[]): boolean {
  const credits = usage?.credits;
  if (provider !== "codex" || !credits || credits.overageLimitReached || !(models.length || manual?.allowCredits)) return false;
  return credits.unlimited || (credits.hasCredits && (credits.balance === null || credits.balance > 0));
}

/** Whether a provider goes on by spending once its allowance is used up. */
export const paysOn = (pool: ProviderPool, models: readonly string[] = []) =>
  pool.cells.some((cell) => !cell.parked && canSpendCredits(cell.account, models));

function cellTone(account: AccountStatus, weeklyLeft: number | null): CellTone {
  if (isBlocked(account)) return "blocked";
  if (account.state === "exhausted" || account.state === "credits") return "empty";
  if (weeklyLeft === null) return "unknown";
  if (weeklyLeft <= 0) return "empty";
  return weeklyLeft <= LOW_PERCENT ? "low" : "normal";
}

/** Who can take a provider's requests, from the gateway's decision for each model. */
export interface Service {
  /** The account serving most of the provider's models, or null when none can run. */
  leader: string | null;
  /** True when the leader can only spend paid credits. */
  credit: boolean;
  /** Accounts that can run something within their allowance, and those that can only by spending. */
  able: ReadonlySet<string>;
  spends: ReadonlySet<string>;
  /** Accounts that can serve no model at all, with the reason that says most. */
  blocked: ReadonlyMap<string, ModelAccountDecision>;
}

/** The gateway lists every model it knows. A provider that is not in the list can run nothing. */
const NOBODY: Service = { leader: null, credit: false, able: new Set(), spends: new Set(), blocked: new Map() };

/**
 * Of two reasons that keep the same account out, whether the first says more. That a plan lacks
 * one model says nothing about the account, and a break it was asked to take matters less than
 * an allowance that is used up. Between equals, the one that ends first lets it run again.
 */
function saysMore(a: ModelAccountDecision, b: ModelAccountDecision, now: number): boolean {
  const weight = ({ reasonCode, state }: ModelAccountDecision) =>
    reasonCode === "model-unsupported" ? 2 : reasonCode === "proxy-cooldown" && state !== undefined && state !== "ready" ? 1 : 0;
  const ends = ({ resetsAt }: ModelAccountDecision) => resetsAt && resetsAt > now ? resetsAt : Infinity;
  return weight(a) !== weight(b) ? weight(a) < weight(b) : ends(a) < ends(b);
}

/**
 * Rank says who should go first. Whether an account can go at all depends on holds, the age
 * of its reading, guards and model lists, which the gateway decides per model. A model with
 * its own limit can be served elsewhere, so the account serving most models leads.
 */
export function serviceByProvider(models: readonly ModelAvailability[] = [], now = Date.now()): Map<Provider, Service> {
  const tallies = new Map<Provider, { plan: Map<string, number>; credit: Map<string, number>; able: Set<string>; spends: Set<string>; blocked: Map<string, ModelAccountDecision> }>();
  for (const model of models) {
    let tally = tallies.get(model.provider);
    if (!tally) tallies.set(model.provider, (tally = { plan: new Map(), credit: new Map(), able: new Set(), spends: new Set(), blocked: new Map() }));
    if (model.primaryAccount) {
      const side = model.eligibleCount > 0 ? tally.plan : tally.credit;
      side.set(model.primaryAccount, (side.get(model.primaryAccount) ?? 0) + 1);
    }
    for (const decision of model.accounts ?? []) {
      if (decision.eligible) (decision.creditOnly ? tally.spends : tally.able).add(decision.account);
      else {
        const known = tally.blocked.get(decision.account);
        if (!known || saysMore(decision, known, now)) tally.blocked.set(decision.account, decision);
      }
    }
  }
  const out = new Map<Provider, Service>();
  for (const [provider, { plan, credit, able, spends, blocked }] of tallies) {
    const side = plan.size ? plan : credit;
    let leader: string | null = null;
    for (const [account, count] of side) {
      const best = leader === null ? -1 : side.get(leader)!;
      if (count > best || (count === best && account < leader!)) leader = account;
    }
    for (const account of [...able, ...spends]) blocked.delete(account);
    out.set(provider, { leader, credit: !plan.size && credit.size > 0, able, spends, blocked });
  }
  return out;
}

const collator = new Intl.Collator();

/** Whether an account has a 5-hour window at all. Every Claude account does, also while it cannot be read. */
export const hasFiveHours = (cell: Pick<PoolCell, "account" | "session" | "sessionIdle">) => Boolean(cell.session) || cell.sessionIdle || cell.account.provider === "claude";

/**
 * Accounts grouped by provider, each group in burn order. With the gateway's availability the
 * account that is really first in line leads its group; without it, the first ready one does.
 */
export function buildPools(
  accounts: readonly AccountStatus[], now = Date.now(), poolStale = false, names?: ProviderNames,
  availability?: readonly ModelAvailability[],
): ProviderPool[] {
  const services = availability ? serviceByProvider(availability, now) : null;
  const byProvider = new Map<Provider, AccountStatus[]>();
  for (let i = 0; i < accounts.length; i += 1) {
    const account = accounts[i]!;
    let group = byProvider.get(account.provider);
    if (!group) {
      group = [];
      byProvider.set(account.provider, group);
    }
    group.push(account);
  }
  const providers = [...byProvider.keys()].sort((a, b) => rank(a) - rank(b) || collator.compare(a, b));
  const pools: ProviderPool[] = new Array(providers.length);

  for (let p = 0; p < providers.length; p += 1) {
    const provider = providers[p]!;
    const ordered = byProvider.get(provider)!;
    if (ordered.length > 1) {
      ordered.sort((a, b) => b.priority - a.priority || collator.compare(accountTitle(a), accountTitle(b)));
    }
    const service = services ? services.get(provider) ?? NOBODY : undefined;
    const lead = service?.leader ? ordered.findIndex((account) => account.name === service.leader || account.id === service.leader) : -1;
    // Someone ahead in rank can be on hold. Whoever takes the requests stands in front.
    if (lead > 0) ordered.unshift(...ordered.splice(lead, 1));

    const cells: PoolCell[] = new Array(ordered.length);
    let burningCell: PoolCell | null = null;
    let creditCell: PoolCell | null = null;
    let hasHeld = false;
    let inPlayCount = 0;
    let inPlaySum = 0;
    let inPlayKnown = 0;
    let allSum = 0;
    let allKnown = 0;

    let bestAt = Infinity;
    let bestAccount: AccountStatus | null = null;
    let bestKind: UpcomingReset["kind"] = "session";
    let bestWindow = "";
    let bestUsed = 0;

    for (let i = 0; i < ordered.length; i += 1) {
      const account = ordered[i]!;
      const blocked = isBlocked(account);
      const parked = isParked(account);
      const held = !parked && account.state === "ready" && account.excludedModels.includes("*");
      if (held) hasHeld = true;
      const usable = !blocked && !held && !parked;
      const usage = account.usage;
      const limits = limitsFor(usage);
      const claude = provider === "claude";
      const fullest = sharedLimit(limits, "session");
      // Once its 5-hour window has reset, an account waits for a new reading. What was read of
      // its week a few minutes ago still holds.
      const lapsed = Boolean(fullest?.resetsAt && fullest.resetsAt <= now);
      const fresh = !claude || (!poolStale && hasFreshUsage(lapsed ? { ...account, stale: false } : account, now));
      const readable = (limit: Limit | undefined) =>
        limit && fresh && (!claude || currentLimit(limit, now)) ? limit : undefined;
      const plan = readable(planLimit(usage, limits));
      const session = readable(openLimit(limits.filter((limit) => limit.kind === "session")));
      // The Claude parser accepts a null five_hour only for an unstarted window.
      const sessionIdle = claude && fresh && !fullest;
      const fable = claude ? limits.find((limit) => limit.kind === "model" && limit.id.toLowerCase() === "fable") : undefined;
      const fableLeft = left(readable(fable)?.usedPercent);
      let nextLimit: Limit | undefined;
      for (const limit of [session, plan, fableLeft === null ? undefined : fable]) {
        if (limit?.resetsAt && limit.resetsAt > now && (!nextLimit?.resetsAt || limit.resetsAt < nextLimit.resetsAt)) {
          nextLimit = limit;
        }
      }
      const weeklyLeft = blocked ? null : left(plan?.usedPercent);
      const weeklyResetAt = plan?.resetsAt ?? null;
      const sessionResetAt = session?.resetsAt ?? null;

      const able = service ? service.able.has(account.name) || service.able.has(account.id) : account.state === "ready" && usable && !account.stale && !account.error;
      const spends = service ? service.spends.has(account.name) || service.spends.has(account.id) : account.state === "credits" && usable && !account.excludedModels.includes("*");
      const leads = service ? i === 0 && lead >= 0 : undefined;
      const burning = burningCell === null && (leads === undefined ? able : leads && !service!.credit);
      const nearlyFull = !blocked && !lapsed && Boolean(fullest && readable(fullest) && fullest.usedPercent >= 100 - RESTING_PERCENT);
      const full = plan && plan.usedPercent < 100 ? limits.filter((limit) => limit !== fable && limit.kind !== "session" && limit.usedPercent >= 100 && currentLimit(limit, now)) : [];

      const cell: PoolCell = {
        account,
        plan,
        session,
        sessionIdle,
        fable,
        fableLeft,
        nextLimit,
        weeklyLeft,
        sessionLeft: blocked ? null : left(session?.usedPercent),
        weeklyResetAt,
        sessionResetAt,
        weeklyTimeLeft: plan?.kind === "weekly" ? timeLeft(weeklyResetAt, WEEK_MS, now) : null,
        sessionTimeLeft: timeLeft(sessionResetAt, SESSION_MS, now),
        burning,
        carrying: false,
        parked,
        pinned: account.manual?.kind === "pinned",
        able,
        spends,
        nearlyFull,
        restsUntil: nearlyFull ? fullest!.resetsAt : null,
        // A family of models speaks for the models in it.
        spent: full.some((limit) => limit.kind === "weekly") ? full.filter((limit) => limit.kind === "weekly") : full,
        blockedBy: burning ? undefined : service?.blocked.get(account.name) ?? service?.blocked.get(account.id),
        tone: cellTone(account, weeklyLeft),
      };
      if (burning) {
        burningCell = cell;
      } else if (creditCell === null && (leads === undefined ? spends : leads && service!.credit)) {
        creditCell = cell;
      }
      if (!parked) {
        inPlayCount += 1;
        if (weeklyLeft !== null) {
          inPlaySum += weeklyLeft;
          inPlayKnown += 1;
        }
      }
      if (weeklyLeft !== null) {
        allSum += weeklyLeft;
        allKnown += 1;
      }
      cells[i] = cell;

      if (blocked || account.stale || !fresh) continue;
      for (const limit of limits) {
        const at = limit.resetsAt;
        if (!at || at <= now || at >= bestAt || !validPercent(limit.usedPercent)) continue;
        bestAt = at;
        bestAccount = account;
        bestKind = limit.kind === "model" ? "scoped" : limit.kind;
        bestWindow = limit.label;
        bestUsed = limit.usedPercent;
      }
    }

    if (burningCell !== null) {
      creditCell = null;
    } else if (creditCell !== null) {
      creditCell.carrying = true;
    }

    const weeklyAvg =
      inPlayCount > 0
        ? inPlayKnown > 0
          ? inPlaySum / inPlayKnown
          : null
        : allKnown > 0
          ? allSum / allKnown
          : null;

    const nextReset: UpcomingReset | null = bestAccount
      ? {
          id: `${bestAccount.id}:${bestKind}:${bestWindow}`,
          account: bestAccount,
          kind: bestKind,
          window: bestWindow,
          at: bestAt,
          unused: left(bestUsed) ?? 0,
          expiring: false,
        }
      : null;

    pools[p] = {
      provider,
      label: providerLabel(provider, names),
      cells,
      burning: burningCell,
      onCredits: creditCell,
      held: burningCell === null && creditCell === null && hasHeld,
      weeklyLeft: weeklyAvg,
      inPlay: inPlayCount,
      nextReset,
    };
  }
  return pools;
}

function rank(provider: Provider): number {
  const index = PROVIDER_ORDER.indexOf(provider);
  return index < 0 ? PROVIDER_ORDER.length : index;
}

/** Every window that will reset, soonest first. */
export function upcomingResets(
  accounts: readonly AccountStatus[],
  notices: DashboardPayload["resetWindows"],
  now = Date.now(),
): UpcomingReset[] {
  const flagged = new Set(notices.map((notice) => {
    const kind = notice.window === "model" ? "scoped" : notice.window;
    const label = notice.label === "Five-hour" ? "5-hour" : notice.label;
    return `${notice.account}:${kind}:${label}:${notice.resetsAt}`;
  }));
  const out: UpcomingReset[] = [];
  for (const account of accounts) {
    if (account.stale || isBlocked(account)) continue;
    for (const limit of limitsFor(account.usage)) {
      const { resetsAt: at, usedPercent: used, label: window } = limit;
      if (!at || at <= now || !validPercent(used)) continue;
      const kind = limit.kind === "model" ? "scoped" : limit.kind;
      const suffix = `${kind}:${window}`;
      out.push({
        id: `${account.id}:${limit.key}`,
        account,
        kind,
        window,
        at,
        unused: 100 - used,
        expiring: flagged.has(`${account.id}:${suffix}:${at}`) || flagged.has(`${account.name}:${suffix}:${at}`),
      });
    }
  }
  if (out.length > 1) out.sort((a, b) => a.at - b.at);
  return out;
}

/** Gateway holds apply to the exact public ID, independently of account quota. */
export function activeCooldowns(cooldowns: readonly CooldownInfo[] = [], now = Date.now()) {
  const active = new Map<string, CooldownInfo>();
  for (const hold of cooldowns) {
    if (retryDeadline(hold.until) > now) active.set(hold.model, hold);
  }
  return active;
}

export type ModelRow = Omit<ModelAvailability, "provider"> & { provider?: Provider };

/** External routes and new model IDs can have a hold without a pool reading. */
export function modelRows(catalog: readonly ModelAvailability[], cooldowns: ReadonlyMap<string, CooldownInfo>): readonly ModelRow[] {
  if (!cooldowns.size) return catalog;
  const missing = new Map(cooldowns);
  for (const { id } of catalog) missing.delete(id);
  if (!missing.size) return catalog;
  const rows: ModelRow[] = [...catalog];
  for (const [id, hold] of missing) {
    if (!id) continue;
    rows.push({
      id, state: "unknown", reasonCode: "cooldown", reason: hold.reason,
      eligibleCount: 0, creditCount: 0, nextResetAt: null, accounts: [],
    });
  }
  return rows;
}

/** A local runner or direct upstream can serve requests without a subscription pool. */
export function gatewayOnly(data: DashboardPayload): boolean {
  return !data.demo && !data.pool.health.enabled && data.upstreams.length > 0
    && data.upstreams.every((upstream) => upstream.origin !== "embedded");
}

/** Which provider serves a model, from the availability list, for scoping traffic and events. */
export function modelProviders(models: readonly ModelAvailability[]): Map<string, Provider> {
  return new Map(models.map((model) => [model.id, model.provider]));
}

/** Resolves a model's provider from cached availability, falling back to well-known prefixes. */
export function inferProviderFromModel(model: string | undefined, known: ReadonlyMap<string, Provider>): Provider | undefined {
  if (!model) return undefined;
  const direct = known.get(model);
  if (direct) return direct;
  const lower = model.toLowerCase();
  if (lower.startsWith("claude-")) return "claude";
  if (lower.startsWith("gpt-") || lower.startsWith("o1") || lower.startsWith("o3") || lower.startsWith("o4") || lower.includes("codex")) return "codex";
  if (lower.startsWith("gemini-")) return "antigravity";
  if (lower.startsWith("grok-")) return "xai";
  return undefined;
}

/** Include intermediate failures even if the final response succeeded. */
export function requestMatches(record: RequestRecord, needle: string): boolean {
  if (!needle) return true;
  const matches = (field?: string) => field?.toLowerCase().includes(needle);
  const fields = [
    record.model, record.client, record.status, record.route, record.reason, record.upstream, record.errorCode,
    record.continuation ? "continuation" : undefined,
    record.recovery && `recovery ${record.recovery}`,
  ];
  if (fields.some(matches) || (record.failovers && matches("failover"))) return true;
  return record.routeAttempts?.some((attempt) =>
    [attempt.upstream, attempt.reason, attempt.errorCode, attempt.status, String(attempt.httpStatus ?? "")].some(matches),
  ) ?? false;
}

/** Position in burn order within the account's provider, starting at 1. */
export function burnPosition(pools: readonly ProviderPool[], accountId: string): { position: number; of: number } | null {
  for (const pool of pools) {
    const index = pool.cells.findIndex((cell) => cell.account.id === accountId);
    if (index >= 0) return { position: index + 1, of: pool.cells.length };
  }
  return null;
}

export function findAccount(data: DashboardPayload, idOrName: string | undefined): AccountStatus | undefined {
  if (!idOrName) return undefined;
  return data.pool.accounts.find((account) => account.id === idOrName || account.name === idOrName);
}

/** History and saved rules keep their labels even while an account is out of the pool. */
export function accountDetails(data: DashboardPayload, idOrName: string | undefined) {
  return findAccount(data, idOrName) ??
    data.pool.archivedAccounts?.find((account) => account.id === idOrName || account.name === idOrName);
}

export function archiveRestriction(data: DashboardPayload, account?: AccountStatus): string | undefined {
  if (account?.runtimeOnly) return "Only accounts with a saved sign-in can be archived. Use Pause to stop routing.";
  if (!data.demo && data.pool.settings.dryRun && !data.upstreams.some((up) => up.origin === "embedded")) {
    return `Turn off dry run in Settings, under ${settingsLabel("routing")}, to archive or restore accounts.`;
  }
}

export function accountLabel(data: DashboardPayload, idOrName: string | undefined, short = false): string {
  const account = accountDetails(data, idOrName);
  if (!account) return idOrName ? idOrName.replace(/\.json$/, "") : "None";
  return short ? accountShortName(account) : accountTitle(account);
}

/** Initials for an identity disc: "Pro Max" gives "PM", "Pro #2" gives "P2", "Studio" gives "S". */
export function initials(name: string): string {
  const words = name.replace(/[^\p{L}\p{N}\s]/gu, " ").split(/\s+/).filter(Boolean);
  if (words.length === 0) return "?";
  return words.slice(0, 2).map((word) => [...word][0]).join("").toUpperCase();
}

/** Where a provider sits in the fixed provider order, for its identity color. */
export function providerIndex(provider: Provider): number {
  const index = PROVIDER_ORDER.indexOf(provider);
  return index < 0 ? PROVIDER_ORDER.length - 1 : index;
}


export function computeScopedInsights(records: readonly RequestRecord[]): TrafficInsights {
  let succeeded = 0;
  let failed = 0;
  let refused = 0;
  let aborted = 0;
  let failovers = 0;
  let usageReported = 0;
  let inputTokens = 0;
  let outputTokens = 0;
  let cacheReadTokens = 0;
  let cacheWriteTokens = 0;
  let cacheDenom = 0;
  const latencies: number[] = [];
  const threads = new Map<string, ThreadSummary>();

  for (const r of records) {
    if (r.status === "success") {
      succeeded += 1;
      latencies.push(r.latencyMs);
    } else if (r.status === "failed") {
      failed += 1;
      latencies.push(r.latencyMs);
    } else if (r.status === "refused") {
      refused += 1;
    } else {
      aborted += 1;
    }
    failovers += r.failovers;
    const hasUsage = r.inputTokens !== null || r.outputTokens !== null || r.cacheReadTokens !== null || r.cacheWriteTokens !== null;
    if (hasUsage) usageReported += 1;
    const recIn = r.inputTokens ?? 0;
    const recOut = r.outputTokens ?? 0;
    const recRead = r.cacheReadTokens ?? 0;
    const recWrite = r.cacheWriteTokens ?? 0;
    inputTokens += recIn;
    outputTokens += recOut;
    cacheReadTokens += recRead;
    cacheWriteTokens += recWrite;
    if (recIn > 0 || recRead > 0 || recWrite > 0) {
      cacheDenom += r.route.startsWith("/v1/messages") || recWrite > 0 || recRead > recIn ? recIn + recRead + recWrite : recIn;
    }
    if (r.threadKey) {
      const id = `${r.client}:${r.threadKey}`;
      const existing = threads.get(id) ?? {
        threadKey: r.threadKey,
        client: r.client,
        requests: 0,
        reportedCount: 0,
        inputTokens: 0,
        outputTokens: 0,
        cacheReadTokens: 0,
        cacheWriteTokens: 0,
        lastSeenAt: r.completedAt || r.startedAt,
      };
      existing.requests += 1;
      if (hasUsage) existing.reportedCount += 1;
      existing.inputTokens += recIn;
      existing.outputTokens += recOut;
      existing.cacheReadTokens += recRead;
      existing.cacheWriteTokens += recWrite;
      const seen = r.completedAt || r.startedAt;
      if (seen > existing.lastSeenAt) existing.lastSeenAt = seen;
      threads.set(id, existing);
    }
  }
  latencies.sort((a, b) => a - b);
  const latencyP50Ms = latencies.length ? latencies[Math.floor((latencies.length - 1) * 0.5)]! : null;
  const latencyP95Ms = latencies.length ? latencies[Math.ceil((latencies.length - 1) * 0.95)]! : null;
  const cacheHitRatio = cacheDenom > 0 && cacheReadTokens > 0 ? Math.min(1, cacheReadTokens / cacheDenom) : null;
  const threadList = [...threads.values()]
    .sort((a, b) => b.requests - a.requests || b.lastSeenAt.localeCompare(a.lastSeenAt))
    .slice(0, 25);

  return {
    totalRequests: records.length,
    succeeded,
    failed,
    refused,
    aborted,
    failovers,
    latencyP50Ms,
    latencyP95Ms,
    measuredCount: latencies.length,
    usageReported,
    inputTokens,
    outputTokens,
    cacheReadTokens,
    cacheWriteTokens,
    cacheHitRatio,
    threads: threadList,
  };
}
