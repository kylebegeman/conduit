import { sentence } from "./format.ts";
import type {
  AlertsPayload,
  AlertsUpdate,
  DashboardPayload,
  HistoryPoint,
  LayoutConfig,
  ModelWatch,
  MutablePoliciesFile,
  Override,
  OverrideRequest,
  PolicyPreview,
  PolicySettings,
  Provider,
  ResetUse,
  TrafficPayload,
  UIOverrideBundle,
} from "./types";

/** A read that takes longer than this has stalled. The page says so instead of waiting. */
const READ_MS = 10_000;

function scenarioQuery(scenario?: string): string {
  return scenario ? `?scenario=${encodeURIComponent(scenario)}` : "";
}

export class RevisionConflict extends Error {}
/** Conduit understood the question and will not answer it, however often it is asked. */
export class Refused extends Error {}
/** Conduit gave no answer, or got none itself. What was asked for may have been done all the same. */
export class Unanswered extends Error {}
/** Saving this would use banked resets in the same second, on accounts that nobody has been told about. */
export class NeedsYes extends Error {
  readonly accounts: string[];
  constructor(message: string, accounts: string[]) {
    super(message);
    this.accounts = accounts;
  }
}

/** Every request to Conduit. The browsers' own words for getting no answer differ, and help nobody. */
async function ask(path: string, init: RequestInit): Promise<Response> {
  try {
    return await fetch(path, init);
  } catch (cause) {
    throw new Unanswered("Conduit did not answer.", { cause });
  }
}

async function parseJSON<T>(res: Response): Promise<T> {
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    const msg =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? sentence(data.error)
        : `Conduit answered with HTTP ${res.status}.`;
    if (res.status === 409) throw new RevisionConflict(msg);
    if (res.status === 428 && Array.isArray(data?.atOnce)) throw new NeedsYes(msg, data.atOnce.map(({ account }: { account: string }) => account));
    if (res.status === 400) throw new Refused(msg);
    if (res.status === 502) throw new Unanswered(msg);
    throw new Error(msg);
  }
  if (!data || typeof data !== "object" || Array.isArray(data)) {
    throw new Error("Conduit returned an invalid response.");
  }
  return data as T;
}

export async function fetchDashboard(scenario?: string): Promise<DashboardPayload> {
  const res = await ask(`/api/dashboard${scenarioQuery(scenario)}`, { cache: "no-store", signal: AbortSignal.timeout(READ_MS) });
  const data = await parseJSON<DashboardPayload>(res);
  if (typeof data.csrfToken !== "string" || !data.csrfToken ||
      typeof data.gatewayAddr !== "string" || typeof data.controlAddr !== "string" ||
      !data.pool?.settings || !data.pool.health || !data.ui?.layout ||
      !Array.isArray(data.cooldowns) || data.cooldowns.some((hold) =>
        typeof hold?.model !== "string" || typeof hold.until !== "string" || !Number.isFinite(Date.parse(hold.until))) ||
      ![data.clients, data.pool.accounts, data.availability, data.upstreams, data.activity].every(Array.isArray)) {
    throw new Error("Conduit returned incomplete dashboard data.");
  }
  return data;
}

export async function fetchTraffic(scenario?: string): Promise<TrafficPayload> {
  const res = await ask(`/api/traffic${scenarioQuery(scenario)}`, { cache: "no-store", signal: AbortSignal.timeout(READ_MS) });
  const data = await parseJSON<TrafficPayload>(res);
  if (!Array.isArray(data.records) || !data.insights || !data.retention) {
    throw new Error("Conduit returned incomplete traffic data.");
  }
  return data;
}

// A malformed poll must not unmount an editor or replace its base with empty lists.
function alertSnapshot(payload: AlertsPayload) {
  if (!payload || !payload.revision || typeof payload.revision !== "string" ||
      ![payload.rules, payload.webhooks, payload.active, payload.history].every(Array.isArray) ||
      payload.rules.some((rule) => !rule?.id || !Array.isArray(rule.webhooks)) ||
      payload.webhooks.some((hook) => !hook?.id) ||
      [...payload.active, ...payload.history].some((event) => !event?.id || !Array.isArray(event.deliveries))) {
    throw new Error("Conduit returned incomplete alert settings.");
  }
  return payload;
}

export async function fetchAlerts(scenario?: string): Promise<AlertsPayload> {
  const res = await ask(`/api/alerts${scenarioQuery(scenario)}`, {
    cache: "no-store", signal: AbortSignal.timeout(10_000),
  });
  if (res.status === 503) {
    throw new Error("Alerts need a configuration file and a writable state directory. Check the gateway setup and restart Conduit.");
  }
  return alertSnapshot(await parseJSON<AlertsPayload>(res));
}

export function saveAlerts(csrf: string, update: AlertsUpdate, scenario?: string) {
  return postMutation<AlertsPayload>("/api/alerts", csrf, update, scenario).then(alertSnapshot);
}

export function testWebhook(csrf: string, webhookId: string, revision: string, scenario?: string) {
  return postMutation<AlertsPayload>("/api/alerts/test", csrf, { revision, webhookId }, scenario).then(alertSnapshot);
}

export async function fetchLimitsHistory(
  account: string,
  hours = 24,
  scenario?: string,
): Promise<HistoryPoint[]> {
  const q = new URLSearchParams({ hours: String(hours) });
  if (account) q.set("account", account);
  if (scenario) q.set("scenario", scenario);
  const res = await ask(`/api/limits/history?${q}`, { cache: "no-store", signal: AbortSignal.timeout(READ_MS) });
  const out = await parseJSON<{ points: HistoryPoint[] }>(res);
  return out.points ?? [];
}

const send = (path: string, csrf: string, body: unknown, scenario?: string) => ask(`${path}${scenarioQuery(scenario)}`, {
  method: "POST",
  redirect: "error",
  headers: { "Content-Type": "application/json", "X-Conduit-CSRF": csrf },
  body: JSON.stringify(body),
});

const postMutation = async <T>(path: string, csrf: string, body: unknown, scenario?: string): Promise<T> =>
  parseJSON<T>(await send(path, csrf, body, scenario));

interface CheckReply { accepted: boolean; nextAllowedAt?: string }

/** Asks for a check. 429 is an answer, not a failure: Conduit spaces its checks out and says when the next is allowed. */
async function requestCheck(path: string, csrf: string, body: unknown, scenario?: string): Promise<CheckReply> {
  const res = await send(path, csrf, body, scenario);
  if (res.status === 429) {
    const reply = (await res.json().catch(() => null)) as { nextAllowedAt?: string } | null;
    return { accepted: false, nextAllowedAt: reply?.nextAllowedAt };
  }
  return parseJSON(res);
}

export const requestRefresh = (csrf: string, scenario?: string) => requestCheck("/api/v1/refresh", csrf, {}, scenario);

/** Tries the sign-in of one signed-out account again. */
export const requestRecheck = (csrf: string, account: string, scenario?: string) => requestCheck("/api/v1/recheck", csrf, { account }, scenario);

export type NameTarget = { provider: Provider } | { account: string };

export function rename(csrf: string, target: NameTarget, displayName: string, scenario?: string) {
  const path = "provider" in target ? "/api/providers/name" : "/api/accounts/name";
  return postMutation<{ accepted: boolean }>(path, csrf, { ...target, displayName }, scenario);
}

export function changeArchive(csrf: string, account: string, action: "archive" | "restore", scenario?: string) {
  return postMutation<{ accepted: boolean }>("/api/accounts/connect", csrf, { action, account }, scenario);
}

export type SignInStart = {
  provider: Provider;
  state: string;
  /** The provider's own sign-in page. Empty in the demo. */
  authUrl?: string;
  /** For a provider that asks for a code instead of sending the browser back. */
  userCode?: string;
  /** A local receiver can finish in the same tab or while this tab stays open behind a proxy. */
  callback: "automatic" | "new-tab" | "paste" | "device" | "demo";
  /** How many seconds the provider waits for the person. */
  lasts?: number;
};

export interface SignInStatus {
  /** "wait" while it is pending; anything else is final. */
  status: string;
  account: string;
  confirmed: boolean;
  /** The provider gave back an account that was already here. */
  known?: boolean;
  /** That account was archived when the sign-in began. Signing in brings it back. */
  restored?: boolean;
  reason?: "" | "timed-out" | "other-account" | "not-eligible" | "exchange" | "not-saved" | "denied";
}

export function startSignIn(csrf: string, provider: Provider, scenario?: string) {
  return postMutation<SignInStart>("/api/accounts/connect", csrf, { action: "start", provider, receive: true }, scenario);
}

export function signInStatus(csrf: string, state: string, scenario?: string) {
  return postMutation<SignInStatus>("/api/accounts/connect", csrf, { action: "status", state }, scenario);
}

/** Hands over the address the browser ended on. In the demo it approves the pretend sign-in. */
export function finishSignIn(csrf: string, provider: Provider, state: string, callbackUrl: string, scenario?: string) {
  return postMutation<{ accepted: boolean }>("/api/accounts/connect", csrf, { action: "callback", provider, state, callbackUrl }, scenario);
}

export function cancelSignIn(csrf: string, state: string, scenario?: string) {
  return postMutation<{ accepted: boolean }>("/api/accounts/connect", csrf, { action: "cancel", state }, scenario);
}

/** Deletes the saved sign-in. The account can only come back by signing in again. */
export function removeAccount(csrf: string, account: string, scenario?: string) {
  return postMutation<{ accepted: boolean }>("/api/accounts/connect", csrf, { action: "remove", account }, scenario);
}

/** Asks to be told once a model can run again. */
export function watchModel(csrf: string, model: string, on: boolean, scenario?: string) {
  if (on) return postMutation<{ watches: ModelWatch[] }>("/api/v1/watches", csrf, { model }, scenario);
  return ask(`/api/v1/watches?${new URLSearchParams({ model, ...(scenario ? { scenario } : {}) })}`, {
    method: "DELETE", redirect: "error", headers: { "X-Conduit-CSRF": csrf },
  }).then(parseJSON<{ watches: ModelWatch[] }>);
}

/** Whether one client could use one model right now, and the reason if not. */
export async function readiness(model: string, client: string, scenario?: string) {
  const q = new URLSearchParams({ model, client, ...(scenario ? { scenario } : {}) });
  const res = await ask(`/api/v1/readiness?${q}`, { cache: "no-store", signal: AbortSignal.timeout(READ_MS) });
  return parseJSON<{ ready: boolean; reasonCode: string; explanation: string }>(res);
}

/** Sets or removes a manual routing rule. The server answers with the rules now in force. */
export function sendOverride(csrf: string, request: OverrideRequest, scenario?: string) {
  return postMutation<{ accepted: boolean; changed: boolean; summary?: string; overrides: Override[] }>(
    "/api/v1/overrides",
    csrf,
    request,
    scenario,
  );
}

/** Uses one banked reset of an account, always by its ID. That cannot be undone. */
export function redeemReset(csrf: string, account: string, reset: string, scenario?: string) {
  return postMutation<{ accepted: boolean; account: string; use: ResetUse; summary: string; detail: string }>("/api/v1/resets", csrf, { op: "use", account, reset }, scenario);
}

/** Lets Conduit use banked resets by itself before they expire, or stops it. The saved time before that stays as it is. */
export function automateResets(csrf: string, on: boolean, named: readonly string[], scenario?: string) {
  return postMutation<{ accepted: boolean; summary: string; automatic: boolean; leadMinutes: number }>("/api/v1/resets", csrf, { op: "automatic", on, named }, scenario);
}

export function previewPolicy(csrf: string, settings: PolicySettings, scenario?: string) {
  return postMutation<PolicyPreview>("/api/policy/preview", csrf, { settings }, scenario);
}

/** `named` are the accounts the page has said would be refilled at once. */
export async function savePolicy(csrf: string, settings: PolicySettings, revision: string, named: readonly string[], scenario?: string) {
  const saved = await postMutation<{ settings: PolicySettings; revision: string }>(
    "/api/policy",
    csrf,
    { settings, revision, named },
    scenario,
  );
  if (typeof saved.revision !== "string" || !saved.revision.trim() || !saved.settings || typeof saved.settings !== "object" || Array.isArray(saved.settings)) {
    throw new Error("Conduit did not confirm the saved settings. Reload to check the current rules.");
  }
  return saved;
}

export async function saveClients(csrf: string, policies: MutablePoliciesFile, revision: string, scenario?: string) {
  const saved = await postMutation<{ policies: MutablePoliciesFile; revision: string }>(
    "/api/clients",
    csrf,
    { policies, revision },
    scenario,
  );
  if (typeof saved.revision !== "string" || !saved.revision.trim() || !saved.policies || typeof saved.policies !== "object" || Array.isArray(saved.policies)) {
    throw new Error("Conduit did not confirm the saved policies. Reload to check the current rules.");
  }
  return saved;
}

export function saveUIConfig(
  csrf: string,
  payload: { layout?: Partial<LayoutConfig>; themeCss?: string; customCss?: string },
) {
  return postMutation<UIOverrideBundle>("/api/ui/config", csrf, payload);
}

export function reloadOverrideStylesheets() {
  const stamp = `?t=${Date.now()}`;
  const theme = document.getElementById("conduit-theme-override") as HTMLLinkElement | null;
  if (theme) theme.href = `/ui/overrides/theme.css${stamp}`;
  const custom = document.getElementById("conduit-custom-override") as HTMLLinkElement | null;
  if (custom) custom.href = `/ui/overrides/custom.css${stamp}`;
}

/** Exercise the cached control endpoints T3 reads without triggering quota checks,
 * sending an inference request, or depending on gateway CORS from this dashboard. */
export async function checkConnection(scenario?: string) {
  const signal = AbortSignal.timeout(8_000);
  async function read<T>(name: string) {
    const res = await ask(`/api/v1/${name}${scenarioQuery(scenario)}`, { cache: "no-store", signal });
    if (!res.ok) throw new Error(`${name} returned HTTP ${res.status}.`);
    const body = await parseJSON<T & { version: number }>(res);
    if (body?.version !== 1) throw new Error(`Unexpected ${name} response.`);
    return body;
  }
  const [health, usage, availability] = await Promise.all([
    read<{ gateway: { draining: boolean }; pool: { enabled: boolean; stale: boolean } }>("health"),
    read<{ accounts: unknown[] }>("usage"),
    read<{ models: unknown[] }>("availability"),
  ]);
  if (typeof health.gateway?.draining !== "boolean" || typeof health.pool?.enabled !== "boolean" ||
      !Array.isArray(usage.accounts) || !Array.isArray(availability.models)) {
    throw new Error("The control API returned incomplete data.");
  }
  return {
    draining: health.gateway.draining, enabled: health.pool.enabled, stale: health.pool.stale,
    accounts: usage.accounts.length, models: availability.models.length,
  };
}
