// The page's answer in one sentence, and the figures beside it. Worst news first: each
// problem names what is true, why, and the one thing that fixes it.
import { fullAgain, type Ahead, type AheadByProvider, type Gap } from "./ahead.ts";
import { bankedResetAdvice, LAST_DAYS, paysOff } from "./banked.ts";
import { runs } from "./connection.ts";
import { accountShortName, accountTitle, clientName, formatAbout, formatAgo, formatCount, formatDay, formatDuration, formatPercent, formatShort, formatTokens, formatUntil, formatWhen, plural, providerLabel, retryTime, withArticle } from "./format.ts";
import { holdOf, nextCheckOf, READING_MS, stopOf, whyFailed, type Stop } from "./hold.ts";
import { periodOf } from "./limits.ts";
import { nextRoom } from "./line.ts";
import { LOW_PERCENT, WEEK_MS, activeCooldowns, gatewayOnly, isBlocked, paysOn, type PoolCell, type ProviderPool } from "./model.ts";
import { tabLabel } from "./tabs/meta.ts";
import type { DashboardPayload, Provider } from "./types";

export type HeadlineAction =
  | { do: "check" | "archived"; label: string }
  | { do: "automatic"; label: string; providers: readonly Provider[] }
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
  { now = Date.now(), ahead = new Map(), offline = false, historyFailed = false }: { now?: number; ahead?: AheadByProvider; offline?: boolean; historyFailed?: boolean } = {},
): Headline {
  const { accounts, health, archivedAccounts } = data.pool;
  const names = data.pool.providerNames;
  const holds = activeCooldowns(data.cooldowns, now);
  const read = health.lastSuccessAt ? formatAgo(health.lastSuccessAt, now) : null;
  if (offline) {
    return {
      tone: "warn", title: "Conduit is not answering",
      detail: `${read ? `This is the last reading, from ${read}. ` : ""}Start it with ${runs(data.command)} serve, or run ${runs(data.command)} doctor to see what is wrong.`,
    };
  }
  if (data.accounting === "unsaved" || data.accounting === "clock_behind") {
    return {
      tone: "danger", title: "Conduit is refusing every request",
      detail: `${data.accounting === "unsaved"
        ? "It cannot save its request counts. Check that the disk has free space. It goes on by itself once it can save again."
        : "The clock of its computer is behind the last day it counted, and a client has a daily limit."} Run ${runs(data.command)} doctor for details.`,
    };
  }
  if (accounts.length === 0) return withoutAccounts(data, archivedAccounts?.length ?? 0, holds.size);

  const stopped = pools.flatMap((pool) => {
    const stop = stopOf(pool, now, nextCheckOf(health));
    return stop ? [{ pool, stop }] : [];
  });
  if (stopped.length) {
    return stopped.length === pools.length && stopped.every(({ stop }) => waitsForCheck(stop, now)) ? nothingRead(data, stopped, now) : whyStopped(stopped, now);
  }
  if (health.stale) {
    return {
      tone: "warn", title: "Usage readings are out of date",
      detail: `${read ? `The last readings are from ${read}` : "Conduit has no readings"}. Conduit is routing on them for now.`,
      action: { do: "check", label: "Check usage" },
    };
  }

  const paying = pools.filter((pool) => pool.onCredits);
  if (paying.length) {
    const [pool] = paying as [ProviderPool];
    const cell = pool.onCredits!;
    const room = nextRoom(pool, now, ahead);
    const models = data.pool.settings.codexCreditModels;
    const allowed = cell.account.manual?.allowCredits
      ? `${short(cell)} may spend them on every model, as you allowed.`
      : models.includes("*") ? "Every model may spend them." : `Only ${words(models)} may spend them.`;
    return {
      tone: "warn", title: `${words(paying.map(label))} ${paying.length === 1 ? "is" : "are"} running on credits`,
      detail: `${allowed}${!room ? "" : room.banked ? ` ${refilled(room, now)}` : ` The ${periodOf(room.cell.plan)} resets ${formatUntil(room.at, now)}, first on ${short(room.cell)}.`}`,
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
  return whetherItLasts(data, pools, ahead, now, historyFailed);
}

const label = (pool: ProviderPool) => pool.label;
const short = (cell: PoolCell) => accountShortName(cell.account);
const refilled = ({ cell, at }: { cell: PoolCell; at: number }, now: number) => `A banked reset refills ${short(cell)} ${formatUntil(at, now)}.`;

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
      ? { tone: "warn", title: `${plural(cooling, "model")} cooling down`, detail: `${tabLabel("models")} shows when each one can be tried again.`, action: { do: "tab", label: "Show models", tab: "models" } }
      : { tone: "unknown", title: `${plural(data.upstreams.length, "server")} configured`, detail: `Requests go straight to ${words(data.upstreams.map((up) => up.name))}.` };
  }
  return { tone: "unknown", title: "No accounts connected yet", detail: "Connect a subscription to start." };
}

export interface Stopped { pool: ProviderPool; stop: Stop }

/** True when nothing is wrong but the reading: it is too old, or there is none and no failure of its own. */
const waitsForCheck = ({ cause, cell }: Stop, now: number) =>
  cause === "unread" || (cause === "reading" && now - Date.parse(cell.account.usageAt ?? "") > READING_MS);

/** With no usable reading anywhere, one sentence covers every provider. */
function nothingRead({ pool: { accounts, health } }: DashboardPayload, stopped: readonly Stopped[], now: number): Headline {
  const ats = accounts.map((account) => Date.parse(account.usageAt ?? "")).filter(Number.isFinite);
  const failing = Boolean(health.error) || health.consecutiveFailures > 0;
  if (!ats.length && !failing) {
    // Just connected or just started. Neither is a fault of the reader's.
    const who = words(stopped.map(({ pool }) => pool.label));
    return { tone: "unknown", title: `Reading what ${who} ${stopped.length > 1 ? "have" : "has"} left`, detail: "This takes a few seconds." };
  }
  const next = nextCheckOf(health);
  return {
    tone: "danger", title: "Nothing can run until usage is checked",
    detail: [
      ats.length ? `The last readings are from ${formatAgo(Math.max(...ats), now)}, and Conduit does not route on a reading older than 30 minutes.` : "Conduit has no readings to route on.",
      failing ? `The last check failed${next && next > now ? `, and the next one is at ${formatWhen(next, now)}` : ""}.` : "",
    ].filter(Boolean).join(" "),
    action: { do: "check", label: "Check usage" },
  };
}

type Trouble = "rule" | "signed-out" | "held" | "failed" | "models" | "out" | "reading" | "unread";
/** What the reader can do something about comes first, and what ends by itself within minutes last. */
const URGENCY: readonly Trouble[] = ["rule", "signed-out", "held", "failed", "models", "out", "reading", "unread"];
const troubleOf = ({ cause }: Stop): Trouble =>
  cause === "empty" || cause === "credits" || cause === "window" || cause === "cooldown" || cause === "paused" || cause === "aside" ? "out" : cause;

/** Trouble in a sentence each, with the providers that share it together: "Codex is out until Sat 3 PM." */
export function troubleWords(stopped: readonly Stopped[], now: number): string[] {
  const said = new Map<string, { labels: string[]; say: [one: string, many: string] }>();
  for (const { pool, stop } of stopped) {
    const say = ((): [string, string] => {
      switch (troubleOf(stop)) {
        case "rule": return ["is stopped by your own rule", "are stopped by your own rules"];
        case "signed-out": return ["needs you to sign in again", "need you to sign in again"];
        case "held": return ["is held back", "are held back"];
        case "failed": return ["could not be read", "could not be read"];
        case "models": return ["waits for its model list", "wait for their model lists"];
        case "out": {
          const when = stop.at ? `out until ${formatWhen(stop.at, now)}` : "out of allowance";
          return [`is ${when}`, `are ${when}`];
        }
        case "reading": return ["waits for a usage check", "wait for a usage check"];
        case "unread": return ["has not been read yet", "have not been read yet"];
      }
    })();
    const same = said.get(say[0]);
    if (same) same.labels.push(pool.label);
    else said.set(say[0], { labels: [pool.label], say });
  }
  return [...said.values()].map(({ labels, say: [one, many] }) => `${words(labels)} ${labels.length === 1 ? one : many}.`);
}

/** Why providers can take no request. The most urgent cause leads, with everyone it stops, and the rest follow in a sentence each. */
function whyStopped(stopped: readonly Stopped[], now: number): Headline {
  const trouble = URGENCY.find((item) => stopped.some(({ stop }) => troubleOf(stop) === item))!;
  const mine = stopped.filter(({ stop }) => troubleOf(stop) === trouble);
  const { detail, ...headline } = troubleHeadline(trouble, mine, now);
  const rest = troubleWords(stopped.filter((item) => !mine.includes(item)), now);
  return { ...headline, detail: [detail, ...rest].filter(Boolean).join(" ") };
}

function troubleHeadline(trouble: Trouble, mine: readonly Stopped[], now: number): Headline {
  const [{ pool, stop }] = mine as [Stopped];
  const many = mine.length > 1;
  const who = words(mine.map((item) => item.pool.label));
  const check: HeadlineAction = { do: "check", label: "Check usage" };
  switch (trouble) {
    case "rule":
      return {
        tone: "warn", title: `${who} ${many ? "are" : "is"} stopped by your own rule`,
        detail: many ? "Accounts with allowance left are paused or set aside." : whatTheRuleDoes(pool, now),
        action: { do: "automatic", label: "Back to automatic", providers: mine.map((item) => item.pool.provider) },
      };
    case "signed-out":
      return {
        tone: "danger", title: `${who} ${many ? "need" : "needs"} you to sign in again`,
        detail: many ? "None of their accounts can take requests until then." : `No ${pool.label} account can take requests until then.`,
        action: { do: "sign-in", label: "Sign in again", provider: pool.provider, account: stop.cell.account.id },
      };
    case "held":
      return {
        tone: "warn", title: `${who} ${many ? "are" : "is"} held back`,
        detail: pool.provider === "codex" ? "Conduit stops before the allowance runs out, so that no paid credits are spent."
          : pool.provider !== "claude" ? `Conduit cannot confirm what ${pool.cells.length > 1 ? "these accounts" : "this account"} may run.`
          : pool.cells.some((cell) => cell.account.usage?.extraUsageEnabled === true) ? "Paid extra usage is on, and your rules keep Conduit from spending it."
          : "Conduit cannot confirm that paid extra usage is off.",
        action: { do: "settings", label: "Review spending", section: "routing" },
      };
    case "failed": {
      const at = Math.min(...mine.map((item) => item.stop.at ?? Infinity));
      const waits = mine.some((item) => item.stop.hold.until !== null);
      return {
        tone: "danger", title: `${who} could not be read`,
        detail: [
          many ? "" : whyFailed(stop.cell.account, pool.label),
          at < Infinity && at > now ? `The next try is at ${formatWhen(at, now)}, and until then Conduit sends ${many ? "them" : "it"} no requests.` : `Conduit sends no requests without a reading.`,
        ].filter(Boolean).join(" "),
        // A check by hand skips an account that Conduit has to leave alone for a while.
        action: waits ? undefined : check,
      };
    }
    case "models":
      return { tone: "warn", title: `${who} ${many ? "wait" : "waits"} for ${many ? "their model lists" : "its model list"}`, detail: `Conduit has not confirmed which models ${many ? "their" : "its"} accounts offer yet.`, action: check };
    case "reading": {
      const read = Date.parse(stop.cell.account.usageAt ?? "");
      const next = stop.at && stop.at > now ? ` at ${formatWhen(stop.at, now)}` : "";
      return {
        tone: "warn", title: `${who} ${many ? "wait" : "waits"} for a usage check`,
        detail: now - read > READING_MS
          ? `The last reading is from ${formatAgo(read, now)}, and Conduit does not route on one older than 30 minutes.`
          : `A window has reset since ${short(stop.cell)} was read. Requests go on after the next check${next}.`,
        action: check,
      };
    }
    case "unread":
      return { tone: "unknown", title: `Reading what ${who} ${many ? "have" : "has"} left`, detail: "This takes a few seconds." };
    case "out":
      return many
        ? { tone: "danger", title: `${who} cannot take requests`, detail: troubleWords(mine, now).join(" ") }
        : whyOut(pool, stop, now);
  }
}

const have = (cells: readonly PoolCell[]) => cells.length === 1 ? "has" : "have";
const are = (cells: readonly PoolCell[]) => cells.length === 1 ? "is" : "are";
/** "Pro and Spare", or "3 other accounts" where names would fill the line. */
const named = (cells: readonly PoolCell[]) => cells.length > 2 ? plural(cells.length, "other account") : words(cells.map(short));

/** What the reader's pin or pause does to a provider that stands still because of it. */
function whatTheRuleDoes(pool: ProviderPool, now: number): string {
  const idle = pool.cells.filter((cell) => cell.parked && cell.account.state === "ready");
  const pinned = pool.cells.find((cell) => cell.pinned);
  const hold = pinned && holdOf(pinned, now);
  if (!pinned || !hold) return `${named(idle)} ${have(idle)} allowance left, but ${are(idle)} paused.`;
  const until = hold.until ? ` until ${formatWhen(hold.until, now)}` : "";
  const state = hold.kind === "signed-out" ? "signed out" : hold.kind === "held" ? "held back"
    : hold.kind === "window" || hold.kind === "empty" || hold.kind === "credits" ? `used up${until}` : hold.kind === "cooldown" ? `cooling down${until}` : "waiting for a usage check";
  return `${short(pinned)} is pinned and ${state}. ${named(idle)} ${have(idle)} allowance left, but ${are(idle)} set aside.`;
}

/** One provider that has nothing left for now: until when, why, and what would bring it back sooner. */
function whyOut(pool: ProviderPool, { cell, hold, at }: Stop, now: number): Headline {
  const alone = pool.cells.length === 1;
  const left = cell.weeklyLeft ? ` After that ${Math.round(cell.weeklyLeft)}% is still left${cell.weeklyResetAt ? ` until ${formatWhen(cell.weeklyResetAt, now)}` : ""}.` : "";
  const window = cell.nearlyFull ? "5-hour window" : "limit for now";
  const why = !at ? `No ${pool.label} account has allowance left.`
    : hold.kind === "window" ? `${alone ? "Its" : `${short(cell)} comes back first, when its`} ${window} ${alone ? "is used up" : "resets"}.${left}`
    : hold.kind === "cooldown" ? `${pool.label} asked for a break after too many requests.${alone ? "" : ` ${short(cell)} comes back first.`}`
    : alone ? "Its allowance is used up until then." : `${short(cell)} resets first.`;
  const signedOut = pool.cells.filter((item) => isBlocked(item.account));
  const kept = pool.cells.filter((item) => item.account.state === "credits" && !item.spends);
  const heldBack = pool.cells.filter((item) => holdOf(item, now)?.kind === "held");
  const balance = kept.reduce((sum, item) => sum + (item.account.usage?.credits?.balance ?? 0), 0);
  // Whatever could run sooner than that is worth more than the wait.
  const [more, action]: [string, HeadlineAction] = kept.length
    ? [`${balance ? `${formatCount(Math.round(balance))} credits are` : "Paid credits are"} on hand, but no model may spend them.`, { do: "settings", label: "Choose models", section: "routing" }]
    : signedOut.length ? [`${named(signedOut)} ${signedOut.length === 1 ? "needs" : "need"} you to sign in again.`, { do: "sign-in", label: "Sign in again", provider: pool.provider, account: signedOut[0]!.account.id }]
    : heldBack.length ? [`${named(heldBack)} ${are(heldBack)} held back by your spending rules.`, { do: "settings", label: "Review spending", section: "routing" }]
    : ["", { do: "sign-in", label: `Add ${withArticle(pool.label)} account`, provider: pool.provider }];
  return { tone: "danger", title: at ? `${pool.label} is out until ${formatWhen(at, now)}` : `${pool.label} is out of allowance`, detail: [why, more].filter(Boolean).join(" "), action };
}

/** With nothing wrong, the useful sentence is how long this lasts. */
function whetherItLasts(data: DashboardPayload, pools: readonly ProviderPool[], ahead: AheadByProvider, now: number, historyFailed: boolean): Headline {
  const runs = pools.flatMap((pool) => ahead.get(pool.provider) ?? []);
  const week = now + WEEK_MS;
  const [dry] = runs.flatMap((run) => {
    const gap = run.gaps.find((item) => item.from > now);
    return gap && gap.from < week ? [{ run, gap }] : [];
  }).sort((a, b) => a.gap.from - b.gap.from);
  if (dry && dry.gap.from - now < NEWS_MS) {
    const { run: { pool, turns }, gap } = dry;
    const last = turns.find((turn) => turn.to === gap.from);
    const parked = pool.cells.filter((cell) => cell.parked && cell.weeklyLeft && !(Date.parse(cell.account.manual?.until ?? "") <= gap.from));
    const heldBack = pool.cells.filter((cell) => cell.weeklyLeft && holdOf(cell, now)?.kind === "held");
    const counted = pool.cells.filter((cell) => !cell.parked && cell.weeklyLeft !== null).length;
    return {
      tone: "warn", title: `${pool.label} runs out around ${formatAbout(gap.from, now)}`,
      detail: [
        last?.ends === "five" ? `${short(last.cell)}'s 5-hour window is full by then.` : "",
        parked.length ? `${named(parked)} ${are(parked)} ${parked.some((cell) => cell.account.manual?.kind === "paused") ? "paused" : "set aside by your pin"}.`
          : heldBack.length ? `${named(heldBack)} ${are(heldBack)} held back by your spending rules.`
          : last?.ends === "five" || counted < 2 ? "No other account can take over." : `${counted === 2 ? "Both" : `All ${counted}`} accounts are used up by then.`,
        comesBack(gap, now),
        goesOn(pool, data.pool.settings.codexCreditModels, gap),
      ].filter(Boolean).join(" "),
      action: parked.length ? { do: "automatic", label: "Back to automatic", providers: [pool.provider] }
        : heldBack.length ? { do: "settings", label: "Review spending", section: "routing" }
        : { do: "sign-in", label: `Add ${withArticle(pool.label)} account`, provider: pool.provider },
    };
  }
  const low = pools.find((pool) => pool.weeklyLeft !== null && pool.weeklyLeft <= LOW_PERCENT);
  if (low) {
    const room = nextRoom(low, now, ahead);
    return { tone: "warn", title: `${low.label} is running low`, detail: `${formatPercent(low.weeklyLeft)} is left${low.cells.length > 1 ? " across its accounts" : ""}.${!room ? "" : room.banked ? ` ${refilled(room, now)}` : ` ${short(room.cell)} resets ${formatUntil(room.at, now)}.`}` };
  }
  const next = nextMove(runs, now);
  const known = runs.filter((run) => run.perHour !== null);
  if (dry) {
    const at = dry.gap.from;
    const { back, to } = dry.gap;
    return {
      tone: "ok", title: `Nothing runs out before ${formatDay(at, now)}`,
      detail: `${dry.run.pool.label} runs out first, around ${formatAbout(at, now)}${back ? `, until ${short(back)} resets ${formatDuration(now + to - at, now)} later` : ""}.`,
    };
  }
  const only = pools.length === 1 ? pools[0]!.label : null;
  if (known.length) {
    return known.length === pools.length
      ? { tone: "ok", title: only ? `${only} lasts the week` : "Everything lasts the week", detail: next || "At the pace of the last few hours." }
      : { tone: "ok", title: "Everything can take requests", detail: next || "At the pace of the last few hours nothing runs out this week." };
  }
  return { tone: "ok", title: only ? `${only} can take requests` : "Everything can take requests", detail: next || whyNoPace(pools, historyFailed) };
}

/** The next thing Conduit does by itself, so the reader sees it coming. */
function nextMove(runs: readonly Ahead[], now: number): string {
  const [move] = runs.flatMap(({ turns: [turn, then], perHour }) =>
    turn && then && then.cell !== turn.cell && then.from <= turn.to && turn.to < now + WEEK_MS && (perHour !== null || turn.ends === "order" || turn.ends === "five") ? [{ turn, then }] : [])
    .sort((a, b) => a.turn.to - b.turn.to);
  if (!move) return "";
  const from = short(move.turn.cell), to = short(move.then.cell), at = move.turn.to;
  switch (move.turn.ends) {
    case "reset": return `${to} takes over from ${from} when it resets, ${formatWhen(at, now)}.`;
    case "banked": return `${to} takes over from ${from} when a banked reset refills it, ${formatWhen(at, now)}.`;
    case "empty": return `${from} is used up around ${formatAbout(at, now)}, and ${to} takes over.`;
    case "five": return `${from}'s 5-hour window is nearly full around ${formatAbout(at, now)}, and ${to} takes over.`;
    default: return `${to} goes first from ${formatWhen(at, now)}.`;
  }
}

/** A provider that reports a quota for each model and nothing for the whole account. */
export const onlyPerModel = (pool: ProviderPool) =>
  pool.cells.some((cell) => cell.plan) && pool.cells.every((cell) => !cell.plan || cell.plan.kind === "model");

/** Why nobody can say how long it lasts. */
function whyNoPace(pools: readonly ProviderPool[], historyFailed = false): string {
  if (historyFailed) return "The recent readings could not be read, so there is no pace to go by.";
  const read = pools.filter((pool) => pool.burning);
  if (!read.length) return "";
  if (read.every(onlyPerModel)) return `${words(read.map(label))} only ${read.length === 1 ? "reports" : "report"} a limit for each model, so there is no pace for the whole.`;
  return "Conduit needs about 20 minutes of readings to say how long it lasts.";
}

/** Which models go on by spending while the allowance is used up. */
function goesOn(pool: ProviderPool, models: readonly string[], gap: Gap): string {
  if (!paysOn(pool, models)) return "";
  const every = models.includes("*") || pool.cells.some((cell) => !cell.parked && cell.account.manual?.allowCredits);
  return `${gap.back ? "In between" : "After that"}, ${every ? "every model goes" : `${words(models)} ${models.length === 1 ? "goes" : "go"}`} on with paid credits.`;
}

/** "Grok resets 18 hours later." */
function comesBack({ back, by, from, to }: Gap, now: number): string {
  return back ? `${by === "banked" ? `A banked reset refills ${short(back)}` : `${short(back)} ${by === "reset" ? "resets" : "is back"}`} ${formatDuration(now + to - from, now)} later.` : "";
}

/**
 * A banked reset that is lost within two days while nobody has let Conduit use it, if using it
 * would pay off. The one that is lost first speaks for the others.
 */
export function lostSoon({ pool }: DashboardPayload, pools: readonly ProviderPool[], now: number): { cell: PoolCell; says: string } | null {
  if (pool.settings.useBankedResets && !pool.settings.dryRun) return null;
  const lost = pools.flatMap(({ cells }) => cells).flatMap((cell) => {
    const refill = bankedResetAdvice(pool.health.stale ? { ...cell.account, stale: true } : cell.account, now)?.refill;
    if (!refill || !paysOff(refill, now)) return [];
    return (cell.account.resetCredits?.resets ?? []).map(({ expiresAt }) => ({ cell, at: Date.parse(expiresAt ?? "") })).filter(({ at }) => at - now <= LAST_DAYS);
  }).sort((a, b) => a.at - b.at);
  const [first] = lost;
  if (!first) return null;
  return { cell: first.cell, says: `A banked reset on ${short(first.cell)} expires ${formatUntil(first.at, now)}${lost.length > 1 ? `, and ${lost.length - 1} more within two days` : ""}.` };
}

/** One of the figures beside the headline. Each opens the page that explains it. */
export interface Fact {
  id: "reset" | "unused" | "running" | "today";
  value: string;
  label: string;
  caption: string;
  /** Something about this figure that needs a look. */
  alert?: string;
  tab: string;
  /** Which of the page's lists explains it. */
  show?: string;
}

export function buildFacts(data: DashboardPayload, pools: readonly ProviderPool[], ahead: AheadByProvider, now: number): Fact[] {
  const facts: Fact[] = [];
  const rooms = pools.map((pool) => nextRoom(pool, now, ahead)).filter((room) => room !== null).sort((a, b) => a.at - b.at);
  if (rooms[0]) {
    const { at, banked } = rooms[0];
    // Accounts bought together reset together: name them all while there are only a few.
    const together = pools.flatMap((pool) => pool.cells).filter((cell) => {
      const next = cell.parked ? null : fullAgain(cell, ahead.get(cell.account.provider), now);
      return next && Boolean(next.banked) === banked && Math.abs(next.at - at) < 60_000;
    });
    const weekly = together.every((cell) => cell.plan?.kind === "weekly");
    facts.push({
      id: "reset", value: formatShort(at, now), label: banked ? "next banked reset" : weekly ? "next weekly reset" : "next reset", tab: "resets",
      caption: together.length > 2 ? plural(together.length, "account") : words([...new Set(together.map(short))]),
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
    if (use.active) busy.push(clientName(name, true));
  }
  facts.push(
    { id: "running", value: formatCount(running), label: "running now", caption: words(busy.length > 2 ? [busy[0]!, `${busy.length - 1} more`] : busy) || "Nothing at the moment", tab: "traffic" },
    {
      id: "today", value: formatCount(requests), label: requests === 1 ? "request today" : "requests today", caption: `${formatTokens(tokens)} tokens`, tab: "traffic",
      ...(data.unanswered ? { alert: `${formatCount(data.unanswered)} not answered`, show: "problems" } : {}),
    },
  );
  return facts;
}

/** Allowance that will probably be lost at a reset within two days, most first. A banked reset throws away what is left just the same. */
export function likelyUnused(ahead: AheadByProvider, now: number, within = NEWS_MS, least = 20) {
  const out: { cell: PoolCell; percent: number; at: number; banked: boolean }[] = [];
  for (const run of ahead.values()) {
    for (const { cell, ends, to, lost, fresh } of run.stretches) {
      // The allowance after a reset has not been touched, so it says nothing about today's. What a paused account has is lost at any pace.
      if (!fresh && (run.perHour !== null || cell.parked) && (ends === "reset" || ends === "banked") && to - now <= within && lost >= least) out.push({ cell, percent: lost, at: to, banked: ends === "banked" });
    }
    for (const cell of run.pool.cells) {
      const next = cell.parked ? fullAgain(cell, run, now) : null;
      if (!next || next.at - now > within || (cell.weeklyLeft ?? 0) < least) continue;
      // Unless its rule ends before that, and it takes part in the run again.
      if (!run.stretches.some((item) => item.cell === cell && item.from < next.at)) out.push({ cell, percent: cell.weeklyLeft!, at: next.at, banked: Boolean(next.banked) });
    }
  }
  return out.sort((a, b) => b.percent - a.percent);
}
