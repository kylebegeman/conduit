export type Provider = "claude" | "codex" | "antigravity" | "xai";
export type ProviderNames = Partial<Record<Provider, string>>;
export type ProviderScope = "all" | Provider;

export type AccountState =
  | "ready"
  | "unknown"
  | "session-limited"
  | "credits"
  | "exhausted"
  | "signed-out";

export interface UsageWindow {
  usedPercent: number;
  resetsAt: number | null;
  /** How long it lasts, where the provider says so. Codex has plans by the month. */
  periodSeconds?: number;
  /** When Conduit first saw that nothing was left of it. */
  fullSince?: number;
}

export interface SubscriptionWindow extends UsageWindow {
  id: string;
  label: string;
  kind: "session" | "weekly" | "monthly" | "model";
  startsAt?: number;
}

export interface ScopedLimit {
  model: string;
  usedPercent: number;
  resetsAt: number | null;
}

export interface CreditInfo {
  hasCredits: boolean;
  unlimited: boolean;
  balance: number | null;
  overageLimitReached: boolean;
}

/** One reset that an account can still use. */
export interface BankedReset {
  id: string;
  /** Absent for one that does not expire. */
  expiresAt?: string;
}

export interface ResetCreditsInfo {
  checkedAt: string;
  availableCount: number;
  nextCreditId?: string;
  nextExpiresAt?: string;
  error?: string;
  /** One by one, the first to expire in front. */
  resets?: BankedReset[];
}

/** What Conduit does by itself with the reset that expires first. Only there while it may. */
export interface ResetPlan {
  id: string;
  expiresAt: string;
  /** When it uses it at the latest. Now or earlier for one that is due. */
  at: string;
  /** "expiring" for the last moment, "used-up" when waiting would give back less. */
  why: "expiring" | "used-up";
  /** Why it would be left alone if nothing changed until then, or that another one may not show yet. */
  doubt?: "nothing-used" | "lasts" | "settling";
}

/** The last banked reset that Conduit used on an account. */
export interface ResetUse {
  id: string;
  at: string;
  automatic?: boolean;
  /** The allowance it was judged by, and how much of it came back, in percent. */
  window?: "weekly" | "monthly" | "session";
  refilled?: number;
  /** Why Conduit used it by itself, as in ResetPlan, and when it would have expired. */
  why?: "expiring" | "used-up";
  expiresAt?: string;
}

export interface Usage {
  provider: Provider;
  plan?: string;
  extraUsageEnabled?: boolean | null;
  session?: UsageWindow | null;
  weekly?: UsageWindow | null;
  limitReached?: boolean;
  credits?: CreditInfo | null;
  bankedResets?: number;
  resetCountUnknown?: boolean;
  windows?: SubscriptionWindow[];
  scoped?: ScopedLimit[];
  supportedModels?: string[];
}

export interface AccountStatus {
  id: string;
  name: string;
  runtimeOnly?: boolean;
  displayName?: string;
  /** What the page calls an account nobody has named. Worked out here, never sent. See nameUnnamed. */
  label?: string;
  provider: Provider;
  email?: string;
  state: AccountState;
  priority: number;
  excludedModels: string[];
  reason: string;
  models: string[];
  usage: Usage | null;
  usageAt: string | null;
  stale: boolean;
  reused: boolean;
  /** A usage check that failed and keeps the account out. */
  error?: string;
  /** One that failed while the last reading still counts, so requests go on. */
  checkError?: string;
  loginRejected?: boolean;
  websockets?: boolean;
  resetCredits?: ResetCreditsInfo | null;
  resetPlan?: ResetPlan | null;
  lastReset?: ResetUse | null;
  /** Set when a manual routing rule bears on this account. */
  manual?: ManualRule | null;
  /** The engine's hashed index for this login. Traffic names accounts by it. */
  authIndex?: string;
  /** After a usage check that failed, whatever the reason: Conduit tries again then. */
  pausedUntil?: string;
  /** The usage check was answered with a request to wait. */
  rateLimited?: boolean;
}

export type ArchivedAccount = Pick<AccountStatus, "id" | "name" | "displayName" | "label" | "provider" | "email"> & {
  archivedAt: string;
};

/**
 * How a manual routing rule bears on one account: it is the pinned account, it is paused,
 * or it is set aside ("sidelined") because another account of its provider is pinned.
 */
export interface ManualRule {
  kind: "pinned" | "paused" | "sidelined";
  /** For a sidelined account: the id of the pinned one. */
  by?: string;
  allowCredits?: boolean;
  /** When the rule ends by itself, as an ISO time. Absent means until turned off. */
  until?: string;
}

/** One manual routing rule, as set from the dashboard, the control API or the CLI. */
export interface Override {
  kind: "pin" | "pause";
  account: string;
  provider: Provider;
  allowCredits?: boolean;
  since?: string;
  until?: string;
}

/** The body of POST /api/v1/overrides. */
export interface OverrideRequest {
  op: "pin" | "credits" | "pause" | "resume" | "unpin" | "clear";
  account?: string;
  provider?: Provider;
  allowCredits?: boolean;
  expectedUntil?: string;
  /** End the rule after this many minutes. */
  minutes?: number;
  /** End the rule at the account's weekly reset. */
  untilReset?: boolean;
  /** The accounts whose banked reset this uses at once, once somebody has said yes to that. */
  named?: readonly string[];
}

export interface PolicySettings {
  intervalSeconds: number;
  codexCreditModels: string[];
  claudeRequireExtraUsageDisabled: boolean;
  dryRun: boolean;
  resetWindowAlerts: boolean;
  resetWindowMinutes: number;
  resetMinRemainingPercent: number;
  /** Lets Conduit use a banked reset by itself, this long before it expires: 5 minutes to 48 hours. */
  useBankedResets: boolean;
  bankedResetLeadMinutes: number;
}

export interface PoolHealth {
  enabled: boolean;
  inFlight: boolean;
  lastAttemptAt?: string;
  lastCompletedAt?: string;
  lastSuccessAt?: string;
  consecutiveFailures: number;
  stale: boolean;
  error?: string;
  nextScheduledAt?: string;
}

export interface PoolSnapshot {
  version: number;
  service: string;
  updatedAt: string;
  settingsRevision: string;
  settings: PolicySettings;
  health: PoolHealth;
  accounts: AccountStatus[];
  archivedAccounts?: ArchivedAccount[];
  providerNames?: ProviderNames;
}

export interface ModelAccountDecision {
  account: string;
  displayName?: string;
  provider: Provider;
  state: AccountState;
  priority: number;
  eligible: boolean;
  creditOnly?: boolean;
  reasonCode: string;
  explanation: string;
  resetsAt: number | null;
  readingAgeMs?: number;
}

export interface ModelAvailability {
  id: string;
  provider: Provider;
  state: "available" | "restricted" | "unavailable" | "unknown";
  reasonCode: string;
  reason: string;
  eligibleCount: number;
  creditCount: number;
  nextResetAt: number | null;
  primaryAccount?: string;
  alternatives?: string[];
  accounts: ModelAccountDecision[];
}

export interface ResetWindowNotice {
  account: string;
  displayName?: string;
  provider: Provider;
  window: string;
  label: string;
  remainingPercent: number;
  usedPercent: number;
  resetsAt: number;
  minutesUntil: number;
}

export interface CooldownInfo {
  model: string;
  until: string;
  retryAfterSec: number;
  reason: string;
}

export interface ClientSummary {
  name: string;
  interactive: boolean;
  allowWebSockets: boolean;
  routes: string[];
  allowedModels: string[] | null;
  credits: string;
  maxConcurrent: number;
  requestsPerDay: number;
  tokensPerDay: number;
  maxOutputTokens: number;
  hasKey: boolean;
  deviceKeysOnly?: boolean;
}

export interface MutableClientPolicy {
  allowedModels: string[] | null;
  credits: string;
  maxConcurrent: number;
  requestsPerDay: number;
  tokensPerDay: number;
  maxOutputTokens: number;
}

export interface MutablePoliciesFile {
  version: number;
  maxConcurrent: number;
  interactiveReserved: number;
  clients: Record<string, MutableClientPolicy>;
}

export interface ClientCounter {
  requests: number;
  tokens: number;
  active: number;
  reservedTokens: number;
}

export interface LedgerSnapshot {
  version: number;
  day: string;
  updatedAt: string;
  recoveredReservations: number;
  clients: Record<string, ClientCounter>;
}

export interface ActivityEvent {
  id: string;
  at: string;
  severity: "info" | "warn" | "error";
  category: string;
  title: string;
  detail?: string;
  model?: string;
  client?: string;
}

export type AlertKind =
  | "low_credits" | "depletion" | "weekly_usage" | "session_usage"
  | "reset_available" | "reset_expiring" | "reset_confirmed" | "credit_spend"
  | "account_unavailable" | "pool_exhausted" | "stale_pool" | "error_rate";

export interface AlertRule {
  id: string;
  name: string;
  enabled: boolean;
  kind: AlertKind;
  provider: Provider | "";
  /** AccountStatus.name, or empty for all matching accounts. */
  account: string;
  pinned: boolean;
  threshold: number;
  cooldownMinutes: number;
  quietStart?: string;
  quietEnd?: string;
  recovery: boolean;
  desktop: boolean;
  webhooks: string[];
}

export interface AlertWebhook {
  id: string;
  name: string;
  host: string;
}

/** URL and signing secret are write-only. Omit to retain the stored values. */
export interface WebhookInput {
  id: string;
  name: string;
  url?: string;
  secret?: string;
}

export interface AlertDelivery {
  destination: string;
  webhookId?: string;
  status: "pending" | "retrying" | "delivered" | "failed" | "canceled" | "muted" | "simulated";
  attempts: number;
  httpStatus?: number;
  nextAttemptAt?: string;
}

export interface AlertEvent {
  id: string;
  incidentId?: string;
  at: string;
  ruleId: string;
  name: string;
  kind: string;
  phase: "firing" | "recovered" | "test";
  provider: string;
  account: string;
  value?: number;
  threshold: number;
  deliveries: AlertDelivery[];
}

export interface AlertsPayload {
  timeZone?: string;
  revision: string;
  rules: AlertRule[];
  webhooks: AlertWebhook[];
  active: AlertEvent[];
  history: AlertEvent[];
  desktopAvailable: boolean;
  canEdit: boolean;
  simulated: boolean;
}

export interface AlertsUpdate {
  revision: string;
  rules: AlertRule[];
  webhooks: WebhookInput[];
}

export type Appearance = "system" | "light" | "dark";
export type Density = "comfortable" | "compact";
/** How the allowance is drawn at the top of the page. */
export type AllowanceView = "dials" | "bars" | "cells" | "timeline" | "table";

/** Mirrors internal/ui LayoutConfig, saved as ~/.config/conduit/ui/layout.json. */
export interface LayoutConfig {
  version: number;
  title: string;
  appearance: Appearance;
  /** "plum" or "cobalt" (Iris's own palettes), or any color as #rrggbb. */
  accent: string;
  density: Density;
  /** Which drawing of the allowance leads the page. */
  view: AllowanceView;
  /** The top of the page as a dark band in either theme ("dark"), or following the theme ("match"). */
  masthead: "dark" | "match";
  /** Show allowance as what is left (true) or what is used (false). */
  showRemaining: boolean;
  /** Tab ids in display order. Unknown ids are ignored; missing ones are appended. */
  tabs: string[];
  hiddenTabs: string[];
  defaultTab: string;
}

export interface UIOverrideBundle {
  overridesDir: string;
  layout: LayoutConfig;
  themeCss: string;
  customCss: string;
  hasThemeCss: boolean;
  hasCustomCss: boolean;
  /** Why layout.json was left out, when it could not be read. */
  layoutError?: string;
}

export interface UpstreamSummary {
  name: string;
  kind: string;
  origin: string;
}

export interface DashboardPayload {
  service: string;
  version: string;
  demo: boolean;
  demoScenario?: string;
  readOnly?: boolean;
  csrfToken: string;
  evaluatedAt: string;
  gatewayAddr: string;
  controlAddr: string;
  /** How to run Conduit in a terminal on this computer. Only sent to a dashboard opened there. */
  command?: string;
  upstreams: UpstreamSummary[];
  pool: PoolSnapshot;
  /** The manual routing rules in force. Absent on servers older than the rules. */
  overrides?: Override[];
  availability: ModelAvailability[];
  resetWindows: ResetWindowNotice[];
  alertCount: number;
  cooldowns: CooldownInfo[];
  clients: ClientSummary[];
  clientPolicy: MutablePoliciesFile;
  clientRev: string;
  ledger: LedgerSnapshot;
  /** "unsaved" or "clock_behind" while Conduit cannot count requests and refuses them all. Absent on older servers. */
  accounting?: string;
  /** When each account last answered a request, by authIndex. Absent on older servers. */
  served?: Record<string, string>;
  /** Requests of the ledger's day that Conduit refused or a provider failed. */
  unanswered?: number;
  /** Whether Conduit starts by itself at login. Absent where the page may not know. */
  startsAtLogin?: boolean;
  /** Models someone asked to be told about once they can run again. */
  watches?: ModelWatch[];
  /** Whether Conduit also sends notifications to this computer's desktop. */
  desktopNotices?: boolean;
  activity: ActivityEvent[];
  ui: UIOverrideBundle;
}

export interface ModelWatch {
  model: string;
  createdAt: string;
  note?: string;
  allowCredits?: boolean;
}

export interface RouteAttempt {
  upstream: string;
  /** The login that was tried, as its authIndex. Absent on records from before 0.3.5. */
  account?: string;
  status: string;
  transport: string;
  reason: string;
  errorCode?: string;
  httpStatus?: number;
  latencyMs: number;
  inputTokens: number | null;
  outputTokens: number | null;
  cacheReadTokens: number | null;
  cacheWriteTokens: number | null;
}

export interface RequestRecord {
  id: string;
  startedAt: string;
  completedAt: string;
  latencyMs: number;
  client: string;
  device?: string;
  threadKey?: string;
  method: string;
  route: string;
  transport: string;
  upstream?: string;
  /** The last login tried, as its authIndex. */
  account?: string;
  model?: string;
  status: "success" | "failed" | "refused" | "aborted";
  httpStatus: number;
  reason: string;
  errorCode?: string;
  continuation?: boolean;
  recovery?: "requested" | "succeeded" | "failed";
  attempts: number;
  failovers: number;
  inputTokens: number | null;
  outputTokens: number | null;
  cacheReadTokens: number | null;
  cacheWriteTokens: number | null;
  routeAttempts?: RouteAttempt[];
}

export interface ThreadSummary {
  threadKey: string;
  client: string;
  requests: number;
  reportedCount: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  lastSeenAt: string;
}

export interface TrafficInsights {
  totalRequests: number;
  succeeded: number;
  failed: number;
  refused: number;
  aborted: number;
  failovers: number;
  latencyP50Ms: number | null;
  latencyP95Ms: number | null;
  measuredCount: number;
  usageReported: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  cacheWriteTokens: number;
  cacheHitRatio: number | null;
  threads: ThreadSummary[];
}

export interface TrafficPayload {
  records: RequestRecord[];
  insights: TrafficInsights;
  retention: { maxRecords: number };
}

export interface HistoryPoint {
  account: string;
  provider: Provider;
  at: number;
  sessionUsed?: number;
  sessionResetsAt?: number | null;
  weeklyUsed?: number;
  weeklyResetsAt?: number | null;
  windows?: SubscriptionWindow[];
  scoped?: ScopedLimit[];
  creditBalance?: number;
}

export interface PolicyPreview {
  settings: PolicySettings;
  decisions: Array<{
    name: string;
    provider: Provider;
    state: AccountState;
    priority: number;
    excludedModels: string[];
    reason: string;
    resetPlan?: ResetPlan;
  }>;
  changes: Array<{
    account: string;
    before: { priority: number; state: AccountState; excludedModels: string[] };
    after: { priority: number; state: AccountState; excludedModels: string[]; reason: string };
  }>;
}
