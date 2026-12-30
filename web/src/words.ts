// What a model can do and what became of a request, in the same plain words wherever they
// appear. The server's own notes are written for logs, so known codes are translated here.
import { accountShortName, formatUntil, formatWhen, plural, retryTime, sentence, sentenceCase, type Tone } from "./format.ts";
import { words } from "./headline.ts";
import { isResting, placeOf, type Scene } from "./line.ts";
import type { ModelRow, PoolCell, ProviderPool } from "./model.ts";
import type { CooldownInfo, ModelAccountDecision, RequestRecord, RouteAttempt } from "./types";

export interface ModelPlace {
  tone?: Tone;
  /** One or two words for a list. */
  word: string;
  /** A short sentence for a title. */
  text: string;
  why: string;
}

/** The gateway notes a hold as a status code. Say what the code means. */
function holdReason(reason: string): string {
  const status = /HTTP (\d{3})/.exec(reason)?.[1];
  if (status === "429") return "The provider asked for a break after too many requests.";
  return status ? `The provider could not take a request (HTTP ${status}).` : sentence(reason);
}

export function modelPlace(model: ModelRow, hold: CooldownInfo | undefined, pool: ProviderPool | undefined, now: number): ModelPlace {
  if (hold) {
    return {
      tone: "warn", word: "Cooling down", text: `Cooling down until ${retryTime(hold.until)}`,
      why: `${holdReason(hold.reason)} Conduit holds the model for every account until then.`.trim(),
    };
  }
  const name = (id: string | undefined) => {
    const cell = pool?.cells.find((item) => item.account.name === id || item.account.id === id);
    return cell ? accountShortName(cell.account) : id?.replace(/\.json$/, "") ?? "";
  };
  const others = model.accounts.filter((item) => item.eligible && item.account !== model.primaryAccount && Boolean(item.creditOnly) === (model.state === "restricted"))
    .sort((a, b) => b.priority - a.priority).map((item) => name(item.account));
  const backup = !others.length ? "No other account can take over." : others.length > 3 ? `${plural(others.length, "other account")} can take over.` : `${words(others)} can take over.`;
  switch (model.state) {
    case "available": return { tone: "ok", word: "Can run", text: `Runs on ${name(model.primaryAccount) || "the pool"}`, why: backup };
    case "restricted": return { tone: "warn", word: "On credits", text: `Runs on ${name(model.primaryAccount) || "the pool"}, on credits`, why: `The included allowance is used up. ${backup}` };
    case "unavailable": {
      const back = model.nextResetAt && model.nextResetAt > now ? model.nextResetAt : null;
      return { tone: "danger", word: "Cannot run", text: back ? `Out until ${formatWhen(back, now)}` : "Cannot run", why: "No account has allowance and permission for it." };
    }
    default: return model.reasonCode === "provider-ambiguous"
      ? { word: "Unclear", text: "Listed by more than one provider", why: "Conduit cannot tell which accounts it belongs to." }
      : { word: "Not known", text: "Waiting for a reading", why: "Conduit has no fresh usage reading for its accounts." };
  }
}

/** Why one account can or cannot run one model: the single reason that decided it. */
export function decisionWhy(decision: ModelAccountDecision, cell: PoolCell | undefined, pool: ProviderPool | undefined, scene: Scene): string {
  const { now } = scene;
  const back = decision.resetsAt && decision.resetsAt > now ? `, back ${formatUntil(decision.resetsAt, now)}` : "";
  const manual = cell?.account.manual?.kind;
  if (decision.eligible) {
    if (decision.creditOnly) return "By spending credits";
    if (cell && isResting(cell)) return "Resting, so the others go first";
    return cell?.weeklyResetAt ? `Week resets ${formatUntil(cell.weeklyResetAt, now)}` : "Ready";
  }
  if (manual === "paused") return "Paused by you";
  if (manual === "sidelined") return "Set aside while another account is pinned";
  switch (decision.reasonCode) {
    case "login-required": return "Signed out";
    case "proxy-cooldown": return `Cooling down${back}`;
    case "model-unsupported": return "Its plan does not offer this model";
    case "session-limit": return `5-hour window used up${back}`;
    case "allowance-exhausted": return `Used up${back}`;
    case "usage-reading-stale": case "usage-read-failed": return "Waiting for a fresh usage reading";
    case "route-unknown": return "Its model list is not known yet";
  }
  if (cell && pool && placeOf(cell, pool, scene).standing === "held") return "Held back by your spending rules";
  if (decision.state === "credits") return "Used up, and this model may not spend credits";
  // The decision carries the reset of the limit that stopped it, which names the limit.
  const limit = cell?.account.usage?.scoped?.find((item) => item.usedPercent >= 100 && item.resetsAt === decision.resetsAt);
  if (limit) return `${limit.model} limit used up${back}`;
  return sentenceCase(decision.explanation).replace(/\.$/, "");
}

export function requestWord(record: Pick<RequestRecord, "status">): { word: string; tone?: Tone } {
  switch (record.status) {
    case "success": return { word: "Answered", tone: "ok" };
    case "failed": return { word: "Failed", tone: "danger" };
    case "refused": return { word: "Refused", tone: "warn" };
    default: return { word: "Stopped" };
  }
}

const BROKE_OFF = "The provider's connection broke off. The request may have run, so check for finished work before trying again.";
/** What was wrong with a request that Conduit could not use, whoever sent it. */
const UNUSABLE: Readonly<Record<number, string>> = {
  400: "Conduit could not make sense of the request.",
  408: "The request did not arrive in time.",
  409: "It came while another answer was running, or without the whole conversation it belongs to.",
  413: "The request was too large.",
};

/** Whether rules or limits stopped a request, and not the request itself. They change, so the same request may do better now. */
export const stoppedByRules = (record: RequestRecord) =>
  record.status === "refused" && record.attempts === 0 && record.reason !== "history" && !(record.reason === "policy" && record.httpStatus in UNUSABLE);

/** Why a request did not get its answer, or an empty string when it did. */
export function requestCause(record: RequestRecord): string {
  if (record.status === "success") return "";
  // What became of the provider's connection comes first. It says whether the request may have run.
  switch (record.errorCode) {
    case "upstream_websocket_not_sent": return "The provider's connection closed before the request was sent, so it never ran.";
    case "upstream_websocket_expired": return "The provider's connection reached its time limit. The request may have run, so check for finished work before trying again.";
    case "upstream_websocket_lost": case "upstream_interrupted": return BROKE_OFF;
  }
  if (record.status === "aborted") return record.reason === "timeout" ? "Nothing came through for too long, so Conduit closed the connection." : "The tool stopped it before the answer was complete.";
  if (record.errorCode === "model_not_found") return "No connected account offers this model.";
  switch (record.reason) {
    case "policy": return record.httpStatus === 401 ? "The key was not accepted."
      : record.httpStatus === 429 ? "Only credits could have run it, and the client may not spend them."
      : record.errorCode === "previous_response_not_found" ? "The conversation's account could not go on, and another account can take over."
      : record.errorCode === "permission_denied" ? "No account could take it, or the client's rules do not allow it."
      : UNUSABLE[record.httpStatus] ?? (record.httpStatus === 403 || record.httpStatus === 404 ? "The client's rules do not allow it." : "Conduit refused it, most likely because of the client's rules.");
    case "concurrency": return "The client already had as many requests running as it may.";
    case "requests": return "The client had used its requests for the day.";
    case "tokens": return "The client had used its tokens for the day.";
    case "cooldown": return "The model was cooling down.";
    case "maintenance": return record.errorCode === "pool_starting" ? "Conduit had just started, and had not read its accounts yet."
      : record.errorCode === "usage_check_pending" ? "Conduit was waiting for a usage check of the accounts that could take it." : "Conduit was finishing its last requests before a restart.";
    case "authentication": return record.status === "refused" ? "Conduit does not know the client key, or the request had none." : "The provider refused the sign-in.";
    case "history": return "Conduit no longer had the start of this conversation.";
    case "rate-limit": return record.recovery === "requested" ? "The provider limited the rate before it answered, and another account can take over."
      : "The provider limited the rate, and no other account could take over.";
    case "upstream": return record.httpStatus === 502 ? BROKE_OFF : "The provider returned an error.";
    default: return sentence(record.reason);
  }
}

/** Why another account answered: "after Pro Max was rate limited", or how many were tried first. */
export function movedWord(record: Pick<RequestRecord, "failovers" | "routeAttempts">, nameOf: (account: string | undefined) => string): string {
  const [first, ...more] = (record.routeAttempts ?? []).filter((attempt) => attempt.status !== "success");
  const name = first && nameOf(first.account);
  return name && !more.length ? `after ${name} ${attemptWord(first!)}` : `after ${plural(record.failovers, "other account")}`;
}

/** "was rate limited", "answered". */
export function attemptWord(attempt: RouteAttempt): string {
  if (attempt.status === "success") return "answered";
  switch (attempt.reason) {
    case "rate-limit": return "was rate limited";
    // An account is what gets refused. A server without accounts does the refusing.
    case "authentication": return attempt.account ? "had its sign-in refused" : "refused the sign-in";
    case "aborted": return "was stopped";
    default: return "failed";
  }
}
