import type {
  AlertsPayload,
  AlertsUpdate,
  DashboardPayload,
  HistoryPoint,
  LayoutConfig,
  MutablePoliciesFile,
  Override,
  OverrideRequest,
  PolicyPreview,
  PolicySettings,
  Provider,
  TrafficPayload,
  UIOverrideBundle,
} from "./types";

function scenarioQuery(scenario?: string): string {
  return scenario ? `?scenario=${encodeURIComponent(scenario)}` : "";
}

export class RevisionConflict extends Error {}

async function parseJSON<T>(res: Response): Promise<T> {
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    const msg =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? data.error
        : `HTTP ${res.status}`;
    if (res.status === 409) throw new RevisionConflict(msg);
    throw new Error(msg);
  }
  return data as T;
}

export async function fetchDashboard(scenario?: string): Promise<DashboardPayload> {
  const res = await fetch(`/api/dashboard${scenarioQuery(scenario)}`, { cache: "no-store" });
  return parseJSON<DashboardPayload>(res);
}

export async function fetchTraffic(scenario?: string): Promise<TrafficPayload> {
  const res = await fetch(`/api/traffic${scenarioQuery(scenario)}`, { cache: "no-store" });
  return parseJSON<TrafficPayload>(res);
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
  const res = await fetch(`/api/alerts${scenarioQuery(scenario)}`, {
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
  const res = await fetch(`/api/limits/history?${q}`, { cache: "no-store" });
  const out = await parseJSON<{ points: HistoryPoint[] }>(res);
  return out.points ?? [];
}

async function postMutation<T>(path: string, csrf: string, body: unknown, scenario?: string): Promise<T> {
  const res = await fetch(`${path}${scenarioQuery(scenario)}`, {
    method: "POST",
    redirect: "error",
    headers: {
      "Content-Type": "application/json",
      "X-Conduit-CSRF": csrf,
    },
    body: JSON.stringify(body),
  });
  return parseJSON<T>(res);
}

export async function requestRefresh(
  csrf: string,
  scenario?: string,
): Promise<{ accepted: boolean; nextAllowedAt?: string }> {
  const res = await fetch(`/api/v1/refresh${scenarioQuery(scenario)}`, {
    method: "POST",
    redirect: "error",
    headers: { "Content-Type": "application/json", "X-Conduit-CSRF": csrf },
    body: "{}",
  });
  // 429 is an answer, not a failure: Conduit spaces out its checks and says when the next is allowed.
  if (res.status === 429) {
    const body = (await res.json().catch(() => null)) as { nextAllowedAt?: string } | null;
    return { accepted: false, nextAllowedAt: body?.nextAllowedAt };
  }
  return parseJSON(res);
}

export function requestRecheck(csrf: string, account: string, scenario?: string) {
  return postMutation<{ accepted: boolean }>("/api/v1/recheck", csrf, { account }, scenario);
}

export type NameTarget = { provider: Provider } | { account: string };

export function rename(csrf: string, target: NameTarget, displayName: string, scenario?: string) {
  const path = "provider" in target ? "/api/providers/name" : "/api/accounts/name";
  return postMutation<{ accepted: boolean }>(path, csrf, { ...target, displayName }, scenario);
}

export function changeArchive(csrf: string, account: string, action: "archive" | "restore", scenario?: string) {
  return postMutation<{ accepted: boolean }>("/api/accounts/connect", csrf, { action, account }, scenario);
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

export function previewPolicy(csrf: string, settings: PolicySettings, scenario?: string) {
  return postMutation<PolicyPreview>("/api/policy/preview", csrf, { settings }, scenario);
}

export function savePolicy(csrf: string, settings: PolicySettings, revision: string, scenario?: string) {
  return postMutation<{ settings: PolicySettings; revision: string }>(
    "/api/policy",
    csrf,
    { settings, revision },
    scenario,
  );
}

export function saveClients(csrf: string, policies: MutablePoliciesFile, revision: string, scenario?: string) {
  return postMutation<{ policies: MutablePoliciesFile; revision: string }>(
    "/api/clients",
    csrf,
    { policies, revision },
    scenario,
  );
}

export function saveUIConfig(
  csrf: string,
  payload: { layout?: LayoutConfig; themeCss?: string; customCss?: string },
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
    const res = await fetch(`/api/v1/${name}${scenarioQuery(scenario)}`, { cache: "no-store", signal });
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
