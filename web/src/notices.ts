// What the page says by itself, in a message at its edge: how a usage check went, and that a
// watched model can run again.
import type { ToastOptions } from "./iris/react";
import { accountTitle, formatWhen, plural, providerLabel } from "./format.ts";
import { words } from "./headline.ts";
import { nextCheckOf, whyFailed } from "./hold.ts";
import { isBlocked } from "./model.ts";
import type { AccountStatus, CooldownInfo, DashboardPayload } from "./types";

/** What a finished check found, by name. "Checked" alone would hide the account that failed. */
export function checkResult(data: DashboardPayload, before: string | undefined, now = Date.now()): ToastOptions {
  const { accounts, health, providerNames } = data.pool;
  if (!data.demo && health.lastCompletedAt === before) {
    return { message: "The check is still running", description: "The page updates by itself when it is done." };
  }
  const out = accounts.filter(isBlocked), failed = accounts.filter((account) => account.error && !isBlocked(account));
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
  } else if (health.error) {
    const next = nextCheckOf(health);
    said.push(`The check did not finish.${next && next > now ? ` The next one is at ${formatWhen(next, now)}.` : ""}`);
  }
  return { message: read ? `${read} of ${plural(accounts.length, "account")} read` : "No account could be read", description: said.join(" "), tone: "warn", duration: 9000 };
}

/** "Claude · Studio and Codex · Pro", or a count where the names would fill the message. */
const named = (accounts: readonly AccountStatus[]) => accounts.length > 3 ? plural(accounts.length, "account") : words(accounts.map(accountTitle));

/** Models that were being watched before this reading and can run now. */
export function runsAgain(before: readonly string[], data: DashboardPayload, cooldowns: ReadonlyMap<string, CooldownInfo>): string[] {
  const still = new Set((data.watches ?? []).map((watch) => watch.model));
  return before.filter((id) => !still.has(id) && !cooldowns.has(id) &&
    data.availability.some((model) => model.id === id && (model.state === "available" || model.state === "restricted")));
}
