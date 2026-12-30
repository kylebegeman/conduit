// What the page says in a message at its edge: how a usage check went, what a routing change
// costs, and that a watched model can run again.
import type { ToastOptions } from "./iris/react";
import { accountTitle, formatWhen, plural, providerLabel } from "./format.ts";
import { words } from "./headline.ts";
import { nextCheckOf, whyFailed } from "./hold.ts";
import { buildPools, findAccount, isBlocked } from "./model.ts";
import type { AccountStatus, CooldownInfo, DashboardPayload, OverrideRequest, Provider } from "./types";

const STILL_RUNNING: ToastOptions = { message: "The check is still running", description: "The page updates by itself when it is done." };

/** What a finished check found, by name. "Checked" alone would hide the account that failed. */
export function checkResult(data: DashboardPayload, before: string | undefined, now = Date.now()): ToastOptions {
  const { accounts, health, providerNames } = data.pool;
  if (!data.demo && health.lastCompletedAt === before) {
    return STILL_RUNNING;
  }
  const out = accounts.filter(isBlocked), failed = accounts.filter((account) => (account.error || account.checkError) && !isBlocked(account));
  if (!health.error && !failed.length && !out.length) {
    return { message: accounts.length === 1 ? "Your account was read" : accounts.length === 2 ? "Both accounts were read" : `All ${accounts.length} accounts were read`, tone: "ok", duration: 3000 };
  }
  const read = health.error && !failed.length ? 0 : accounts.length - failed.length - out.length;
  const said: string[] = [];
  if (out.length) said.push(`${named(out)} ${out.length === 1 ? "needs" : "need"} you to sign in again.`);
  if (failed.length) {
    if (read || out.length || failed.length > 1) said.push(`Not read: ${named(failed)}.`);
    said.push(...new Set(failed.map((account) => whyFailed(account, providerLabel(account.provider, providerNames)))));
    const again = Math.min(...failed.map((account) => Date.parse(account.pausedUntil ?? "") || Infinity));
    if (again > now && again < Infinity) said.push(`The next try is at ${formatWhen(again, now)}.`);
    if (failed.every((account) => account.checkError)) said.push("Requests go on with the last reading until it is 30 minutes old.");
  } else if (health.error) {
    const next = nextCheckOf(health);
    said.push(`The check did not finish.${next && next > now ? ` The next one is at ${formatWhen(next, now)}.` : ""}`);
  }
  return { message: read ? `${read} of ${plural(accounts.length, "account")} read` : "No account could be read", description: said.join(" "), tone: "warn", duration: 9000 };
}

/** What came of trying the sign-in of one account again. */
export function signInResult(data: DashboardPayload, id: string, before: string | undefined): ToastOptions {
  const account = findAccount(data, id);
  if (!data.demo && data.pool.health.lastCompletedAt === before) return STILL_RUNNING;
  if (!account) return { message: "The account is no longer in the pool", tone: "warn", duration: 6000 };
  const name = accountTitle(account), provider = providerLabel(account.provider, data.pool.providerNames);
  if (isBlocked(account)) return { message: `${name} is still signed out`, description: `${provider} turned the sign-in down again. Sign in again to use the account.`, tone: "warn", duration: 9000 };
  if (account.error || account.checkError) return { message: `${name} could not be read`, description: whyFailed(account, provider), tone: "warn", duration: 9000 };
  return { message: `${name} works again`, tone: "ok", duration: 5000 };
}

/** What a pin or a pause came to: when it ends by itself, and what cannot run while it lasts. */
export function routeResult(request: OverrideRequest, summary: string | undefined, before: DashboardPayload, after: DashboardPayload, now: number): ToastOptions {
  const message = summary ?? "Routing updated";
  const account = findAccount(after, request.account);
  if (!account || !["pin", "pause", "credits"].includes(request.op)) return { message, tone: "ok", duration: 8000 };
  const rule = after.overrides?.find((item) => item.account === account.name || item.account === account.id);
  const ends = rule?.until ? `Ends ${formatWhen(rule.until, now)}.` : "It stays until you change it.";
  const { accounts, health, providerNames } = after.pool;
  const pool = buildPools(accounts, now, health.stale, providerNames, after.availability).find((item) => item.provider === account.provider);
  const able = runnable(after, account.provider), lost = runnable(before, account.provider).filter((id) => !able.includes(id));
  const cost = pool && !pool.burning && !pool.onCredits ? `${pool.label} can take no requests while this lasts.`
    : lost.length ? `${lost.length > 3 ? plural(lost.length, "model") : words(lost)} cannot run while this lasts.` : "";
  return { message, description: [cost, ends].filter(Boolean).join(" "), tone: cost ? "warn" : "ok", duration: cost ? null : 8000 };
}

/** The models of a provider that some account can run now, on its allowance or on credits. */
const runnable = (data: DashboardPayload, provider: Provider) =>
  data.availability.filter((model) => model.provider === provider && (model.state === "available" || model.state === "restricted")).map((model) => model.id);

/** "Claude · Studio and Codex · Pro", or a count where the names would fill the message. */
const named = (accounts: readonly AccountStatus[]) => accounts.length > 3 ? plural(accounts.length, "account") : words(accounts.map(accountTitle));

/** Models that were being watched before this reading and can run now. */
export function runsAgain(before: readonly string[], data: DashboardPayload, cooldowns: ReadonlyMap<string, CooldownInfo>): string[] {
  const still = new Set((data.watches ?? []).map((watch) => watch.model));
  return before.filter((id) => !still.has(id) && !cooldowns.has(id) &&
    data.availability.some((model) => model.id === id && (model.state === "available" || model.state === "restricted")));
}
