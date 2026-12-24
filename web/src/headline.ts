// The page's answer in one sentence, and the figures beside it. Worst news first: each
// problem names what is true, why, and the one thing that fixes it.
import type { Ahead, AheadByProvider } from "./ahead.ts";
import { accountShortName, accountTitle, formatAbout, formatAgo, formatCount, formatDay, formatDuration, formatPercent, formatShort, formatTokens, formatUntil, formatWhen, plural, providerLabel, retryTime } from "./format.ts";
import { backAt, nextRoom } from "./line.ts";
import { LOW_PERCENT, WEEK_MS, activeCooldowns, gatewayOnly, isBlocked, isHeld, type PoolCell, type ProviderPool } from "./model.ts";
import type { DashboardPayload, Provider } from "./types";

export type HeadlineAction =
  | { do: "check" | "automatic" | "archived"; label: string }
  | { do: "sign-in"; label: string; provider: Provider; account?: string }
  | { do: "settings"; label: string; section: string }
  | { do: "model"; label: string; model: string }
  | { do: "tab"; label: string; tab: string };

export interface Headline {
  tone: "ok" | "warn" | "danger" | "unknown";
  title: string;
  detail: string;
  action?: HeadlineAction;
}

/** A forecast further out than this is a guess about next week, not news. */
const NEWS_MS = 48 * 3_600_000;

export function buildHeadline(
  data: DashboardPayload, pools: readonly ProviderPool[],
  { now = Date.now(), ahead = new Map(), offline = false }: { now?: number; ahead?: AheadByProvider; offline?: boolean } = {},
): Headline {
  const { accounts, health, archivedAccounts } = data.pool;
  const names = data.pool.providerNames;
  const holds = activeCooldowns(data.cooldowns, now);
  const read = health.lastSuccessAt ? formatAgo(health.lastSuccessAt, now) : null;
  if (offline) {
    return {
      tone: "warn", title: "Conduit is not answering",
      detail: `${read ? `This is the last reading, from ${read}. ` : ""}Start it with conduit serve, or run conduit doctor to see what is wrong.`,
    };
  }
  if (accounts.length === 0) return withoutAccounts(data, archivedAccounts?.length ?? 0, holds.size);

  const stopped = pools.filter((pool) => !pool.burning && !pool.onCredits);
  if (health.stale || accounts.every((account) => account.stale)) {
    const check: HeadlineAction = { do: "check", label: "Check usage" };
    const age = read ? `The last readings are from ${read}` : "Conduit has no readings";
    if (stopped.length === pools.length) {
      return { tone: "danger", title: "Nothing can run until usage is checked", detail: `${age}. Conduit does not route on a reading older than 30 minutes.`, action: check };
    }
    return {
      tone: "warn", title: "Usage readings are out of date",
      detail: stopped.length
        ? `${words(stopped.map(label))} ${stopped.length === 1 ? "waits" : "wait"} for a fresh one. The rest carries on with the last.`
        : `${age}. Conduit is routing on them for now.`,
      action: check,
    };
  }
  if (stopped.length) return whyStopped(stopped, now, data.readOnly);

  const paying = pools.filter((pool) => pool.onCredits);
  if (paying.length) {
    const [pool] = paying as [ProviderPool];
    const cell = pool.onCredits!;
    const room = nextRoom(pool, now);
    const models = data.pool.settings.codexCreditModels;
    const allowed = cell.account.manual?.allowCredits
      ? `${short(cell)} may spend them on every model, as you allowed.`
      : models.includes("*") ? "Every model may spend them." : `Only ${words(models)} may spend them.`;
    return {
      tone: "warn", title: `${words(paying.map(label))} ${paying.length === 1 ? "is" : "are"} running on credits`,
      detail: `${allowed}${room ? ` The week resets ${formatUntil(room.at, now)}, first on ${short(room.cell)}.` : ""}`,
      action: { do: "settings", label: "Review spending", section: "routing" },
    };
  }
  const out = accounts.filter(isBlocked);
  if (out.length) {
    const [first] = out as [typeof out[number]];
    const others = accounts.filter((account) => account.provider === first.provider && !isBlocked(account)).length;
    const provider = providerLabel(first.provider, names);
    return {
      tone: "warn",
      title: out.length === 1 ? `${accountTitle(first)} needs you to sign in again` : `${out.length} accounts need you to sign in again`,
      detail: others ? `${others === 1 ? `The other ${provider} account carries` : `The other ${others} ${provider} accounts carry`} on without it.` : "",
      action: { do: "sign-in", label: "Sign in again", provider: first.provider, account: first.id },
    };
  }
  if (holds.size) {
    const [hold] = [...holds.values()] as [ReturnType<typeof holds.get> & object];
    return {
      tone: "warn", title: `${plural(holds.size, "model")} cooling down`, detail: `${hold.model} can be tried again at ${retryTime(hold.until)}.`,
      action: { do: "model", label: "Show the model", model: hold.model },
    };
  }
  return whetherItLasts(pools, ahead, now);
}

const label = (pool: ProviderPool) => pool.label;
const short = (cell: PoolCell) => accountShortName(cell.account);

export function words(list: readonly string[]): string {
  return list.length <= 1 ? list[0] ?? "" : `${list.slice(0, -1).join(", ")} and ${list.at(-1)}`;
}

function withoutAccounts(data: DashboardPayload, archived: number, cooling: number): Headline {
  if (archived) {
    return {
      tone: "unknown", title: "All accounts are archived",
      detail: data.readOnly ? "Restore an account from a writable dashboard to use it again." : "Restore one to use it again.",
      action: { do: "archived", label: "View archived accounts" },
    };
  }
  if (gatewayOnly(data)) {
    return cooling
      ? { tone: "warn", title: `${plural(cooling, "model")} cooling down`, detail: "Models shows when each one can be tried again.", action: { do: "tab", label: "Show models", tab: "models" } }
      : { tone: "unknown", title: `${plural(data.upstreams.length, "server")} configured`, detail: `Requests go straight to ${words(data.upstreams.map((up) => up.name))}.` };
  }
  return { tone: "unknown", title: "No accounts connected yet", detail: "Connect a subscription to start." };
}

/** Why a provider can take no request, in the order someone could do something about it. */
function whyStopped(stopped: readonly ProviderPool[], now: number, readOnly?: boolean): Headline {
  const [pool] = stopped as [ProviderPool];
  const many = stopped.length > 1;
  const who = words(stopped.map(label));
  const cells = pool.cells;
  const back = backAt(pool, now);
  if (cells.some((cell) => cell.parked && cell.account.state === "ready")) {
    return {
      tone: "warn", title: `${who} ${many ? "are" : "is"} stopped by your own rule`,
      detail: "Accounts with allowance left are paused or set aside.",
      action: readOnly ? undefined : { do: "automatic", label: "Back to automatic" },
    };
  }
  if (cells.every((cell) => isBlocked(cell.account))) {
    return {
      tone: "danger", title: `${who} ${many ? "need" : "needs"} you to sign in again`, detail: `No ${pool.label} account can take requests until then.`,
      action: { do: "sign-in", label: "Sign in again", provider: pool.provider, account: cells[0]!.account.id },
    };
  }
  if (cells.every((cell) => !cell.account.usageAt)) {
    // Just connected, or never answered. Neither is a fault of the reader's.
    const waits = cells.map((cell) => Date.parse(cell.account.pausedUntil ?? "")).filter((at) => at > now).sort((a, b) => a - b)[0];
    const failed = cells.find((cell) => cell.account.error)?.account.error;
    return waits || failed
      ? { tone: "warn", title: `${who} ${many ? "have" : "has"} not been read yet`, detail: waits ? `${pool.label} asked Conduit to wait. The next try is at ${formatWhen(waits, now)}.` : failed!, action: { do: "check", label: "Check usage" } }
      : { tone: "unknown", title: `Reading what ${who} ${many ? "have" : "has"} left`, detail: "This takes a few seconds after a sign-in." };
  }
  if (cells.some((cell) => isHeld(cell.account))) {
    const extra = cells.some((cell) => cell.account.usage?.extraUsageEnabled === true);
    return {
      tone: "warn", title: `${who} ${many ? "are" : "is"} held back`,
      detail: pool.provider === "claude"
        ? extra ? "Paid extra usage is on, and your rules keep Conduit from spending it." : "Conduit cannot confirm that paid extra usage is off."
        : "Conduit cannot confirm what these accounts may run.",
      action: { do: "settings", label: "Review spending", section: "routing" },
    };
  }
  const paid = cells.filter((cell) => cell.account.state === "credits");
  const balance = paid.reduce((sum, cell) => sum + (cell.account.usage?.credits?.balance ?? 0), 0);
  const title = back && !many ? `${who} is out until ${formatWhen(back.at, now)}` : `${who} cannot take requests`;
  if (paid.length) {
    return {
      tone: "danger", title,
      detail: `${balance ? `${formatCount(Math.round(balance))} credits are on hand, but no model` : "No model"} may spend credits.${back ? ` ${short(back.cell)} resets first.` : ""}`,
      action: { do: "settings", label: "Choose models", section: "routing" },
    };
  }
  return {
    tone: "danger", title,
    detail: back ? `${short(back.cell)} comes back first${many ? `, ${formatUntil(back.at, now)}` : ""}.` : `No ${pool.label} account is ready.`,
  };
}

/** With nothing wrong, the useful sentence is how long this lasts. */
function whetherItLasts(pools: readonly ProviderPool[], ahead: AheadByProvider, now: number): Headline {
  const runs = pools.flatMap((pool) => ahead.get(pool.provider) ?? []);
  const known = runs.filter((run) => run.perHour !== null);
  const week = now + WEEK_MS;
  const [dry] = known.filter((run) => run.gaps[0] && run.gaps[0].from < week).sort((a, b) => a.gaps[0]!.from - b.gaps[0]!.from);
  if (dry && dry.gaps[0]!.from - now < NEWS_MS) {
    const { pool } = dry;
    const alone = pool.cells.length === 1;
    return {
      tone: "warn", title: `${pool.label} runs out around ${formatAbout(dry.gaps[0]!.from, now)}`,
      detail: `${alone ? "No other account can take over" : `All ${pool.cells.length} accounts are used up by then`}. ${comesBack(dry, now)}`,
      action: { do: "sign-in", label: `Add a ${pool.label} account`, provider: pool.provider },
    };
  }
  const low = pools.find((pool) => pool.weeklyLeft !== null && pool.weeklyLeft <= LOW_PERCENT);
  if (low) {
    const room = nextRoom(low, now);
    return { tone: "warn", title: `${low.label} is running low`, detail: `${formatPercent(low.weeklyLeft)} is left across its accounts.${room ? ` ${short(room.cell)} resets ${formatUntil(room.at, now)}.` : ""}` };
  }
  if (known.length) {
    // The next thing Conduit does by itself, so the reader sees it coming.
    const [move] = known.filter((run) => run.turns[1] && run.turns[0]!.ends !== "order" && run.turns[0]!.to < week).sort((a, b) => a.turns[0]!.to - b.turns[0]!.to);
    const [turn, then] = move?.turns ?? [];
    const next = !turn || !then || then.cell === turn.cell ? ""
      : turn.ends === "reset" ? `${short(then.cell)} takes over from ${short(turn.cell)} when it resets, ${formatWhen(turn.to, now)}.`
      : `${short(turn.cell)} is used up around ${formatAbout(turn.to, now)}, and ${short(then.cell)} takes over.`;
    if (dry) {
      const at = dry.gaps[0]!.from;
      const first = resetAfter(dry);
      return {
        tone: "ok", title: `Nothing runs out before ${formatDay(at, now)}`,
        detail: `${dry.pool.label} runs out first, around ${formatAbout(at, now)}${first ? `, until ${short(first.cell)} resets ${formatDuration(now + first.from - at, now)} later` : ""}.`,
      };
    }
    const only = pools.length === 1 ? pools[0]!.label : null;
    return known.length === pools.length
      ? { tone: "ok", title: only ? `${only} lasts the week` : "Everything lasts the week", detail: next || "At the pace of the last few hours." }
      : { tone: "ok", title: "Everything can take requests", detail: next || "At the pace of the last few hours nothing runs out this week." };
  }
  return {
    tone: "ok", title: pools.length === 1 ? `${pools[0]!.label} can take requests` : "Everything can take requests",
    detail: pools.some((pool) => pool.burning) ? "Conduit needs about 20 minutes of readings to say how long it lasts." : "",
  };
}

/** The reset that ends a provider's first gap. */
const resetAfter = (run: Ahead) => run.stretches.find((item) => item.fresh && item.from >= run.gaps[0]!.from);

/** "Grok resets 18 hours later." */
function comesBack(run: Ahead, now: number): string {
  const first = resetAfter(run);
  return first ? `${short(first.cell)} resets ${formatDuration(now + first.from - run.gaps[0]!.from, now)} later.` : "";
}

/** One of the figures beside the headline. Each opens the page that explains it. */
export interface Fact {
  id: "reset" | "unused" | "running" | "today";
  value: string;
  label: string;
  caption: string;
  tab: string;
}

export function buildFacts(data: DashboardPayload, pools: readonly ProviderPool[], ahead: AheadByProvider, now: number): Fact[] {
  const facts: Fact[] = [];
  const rooms = pools.map((pool) => nextRoom(pool, now)).filter((room) => room !== null).sort((a, b) => a.at - b.at);
  if (rooms[0]) {
    const at = rooms[0].at;
    // Accounts bought together reset together: name them all while there are only a few.
    const together = pools.flatMap((pool) => pool.cells).filter((cell) => !cell.parked && cell.weeklyResetAt !== null && Math.abs(cell.weeklyResetAt - at) < 60_000);
    facts.push({
      id: "reset", value: formatShort(at, now), label: "next weekly reset", tab: "resets",
      caption: together.length > 2 ? plural(together.length, "account") : words(together.map(short)),
    });
  }
  const waste = likelyUnused(ahead, now).find((item) => pools.some((pool) => pool.provider === item.cell.account.provider));
  if (waste) {
    facts.push({
      id: "unused", value: `${Math.round(waste.percent)}%`, label: "likely to go unused", tab: "resets",
      caption: `${short(waste.cell)}, ${formatUntil(waste.at, now)}`,
    });
  }
  let running = 0, requests = 0, tokens = 0;
  const busy: string[] = [];
  for (const [name, use] of Object.entries(data.ledger?.clients ?? {})) {
    running += use.active;
    requests += use.requests;
    tokens += use.tokens;
    if (use.active) busy.push(name);
  }
  facts.push(
    { id: "running", value: formatCount(running), label: "running now", caption: words(busy.length > 2 ? [busy[0]!, `${busy.length - 1} more`] : busy) || "Nothing at the moment", tab: "traffic" },
    { id: "today", value: formatCount(requests), label: requests === 1 ? "request today" : "requests today", caption: `${formatTokens(tokens)} tokens`, tab: "traffic" },
  );
  return facts;
}

/** Allowance that will probably be lost at a reset within two days, most first. */
export function likelyUnused(ahead: AheadByProvider, now: number, within = NEWS_MS, least = 20) {
  const out: { cell: PoolCell; percent: number; at: number }[] = [];
  for (const run of ahead.values()) {
    if (run.perHour === null) continue;
    for (const { cell, ends, to, lost } of run.stretches) {
      if (ends === "reset" && to - now <= within && lost >= least) out.push({ cell, percent: lost, at: to });
    }
  }
  return out.sort((a, b) => b.percent - a.percent);
}
