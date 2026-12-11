import type {
  DashboardPayload,
  HistoryPoint,
  LayoutConfig,
  MutablePoliciesFile,
  Override,
  OverrideRequest,
  PolicyPreview,
  PolicySettings,
  TrafficPayload,
  UIOverrideBundle,
} from "./types";

function scenarioQuery(scenario?: string): string {
  return scenario ? `?scenario=${encodeURIComponent(scenario)}` : "";
}

async function parseJSON<T>(res: Response): Promise<T> {
  const data = await res.json().catch(() => null);
  if (!res.ok) {
    const msg =
      data && typeof data === "object" && "error" in data && typeof data.error === "string"
        ? data.error
        : `HTTP ${res.status}`;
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

export async function fetchLimitsHistory(
  account: string,
  hours = 24,
  scenario?: string,
): Promise<HistoryPoint[]> {
  const q = new URLSearchParams({ account, hours: String(hours) });
  if (scenario) q.set("scenario", scenario);
  const res = await fetch(`/api/limits/history?${q}`, { cache: "no-store" });
  const out = await parseJSON<{ points: HistoryPoint[] }>(res);
  return out.points ?? [];
}

async function postMutation<T>(path: string, csrf: string, body: unknown, scenario?: string): Promise<T> {
  const res = await fetch(`${path}${scenarioQuery(scenario)}`, {
    method: "POST",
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
