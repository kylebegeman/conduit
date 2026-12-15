import { useEffect, useMemo, useState } from "react";
import { fetchLimitsHistory, requestRecheck } from "../api";
import { endpoint, loginCommand } from "../connection";
import { bankedResetAdvice } from "../capacity";
import { RestoreButton } from "../components/ArchivedAccounts";
import { AccountDisc } from "../components/Identity";
import { accountState, accountTitle, formatAgo, formatUntil, formatWhen, plural, providerLabel, sentenceCase, shownPercent } from "../format";
import { CapacityMeter } from "../iris/dashboard";
import { DescriptionList, StatusLabel } from "../iris/patterns";
import {
  Badge,
  Button,
  Dialog,
  Icon,
  Notice,
  SegmentedControl,
  Select,
  TimeSeriesChart,
  useRetained,
  type TimeSeriesPoint,
} from "../iris/react";
import { currentLimit, hasFreshUsage, historyValue, limitsFor, planLimit, sharedLimit, type Limit } from "../limits";
import { LOW_PERCENT, accountDetails, archiveRestriction, burnPosition, isBlocked } from "../model";
import { useConduit } from "../store";
import type { AccountStatus, ArchivedAccount, HistoryPoint } from "../types";
import { AccountRouting } from "./AccountRouting";
import { RenameDialog } from "./RenameDialog";

/** One account in full: its windows, its recent history, and why Conduit ranks it where it does. */
export function AccountDialog() {
  const { data, accountId, openAccount } = useConduit();
  const account = accountDetails(data, accountId ?? undefined);
  const shown = useRetained(account);
  const archived = shown && "archivedAt" in shown;
  return (
    <Dialog
      open={Boolean(account)}
      size={archived ? "md" : "lg"}
      marker={shown ? <AccountDisc account={shown} /> : undefined}
      title={shown ? accountTitle(shown) : "Account"}
      description={archived
        ? "Archived accounts keep their sign-in and history. Conduit skips them for routing and usage checks."
        : sentenceCase(shown?.reason) || undefined}
      closeLabel="Close account"
      onClose={() => openAccount(null)}
      footer={shown && !data.readOnly ? <AccountActions key={shown.id} account={shown} /> : undefined}
    >
      {archived ? (
        <DescriptionList>
          <dt>Archived</dt>
          <dd>{formatWhen(shown.archivedAt)}</dd>
          <dt>Provider</dt>
          <dd>{providerLabel(shown.provider, data.pool.providerNames)}</dd>
          <dt>Account ID</dt>
          <dd>{shown.id}</dd>
          {shown.email ? <><dt>Signed in as</dt><dd>{shown.email}</dd></> : null}
        </DescriptionList>
      ) : shown ? <AccountDetail key={shown.id} account={shown} /> : null}
    </Dialog>
  );
}

function AccountActions({ account }: { account: AccountStatus | ArchivedAccount }) {
  const { data, changeArchive } = useConduit();
  const [renaming, setRenaming] = useState(false);
  const [confirm, setConfirm] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const archived = "archivedAt" in account;
  const restriction = archiveRestriction(data, archived ? undefined : account);
  const last = !data.pool.accounts.some((other) => other.id !== account.id && other.provider === account.provider);
  const provider = providerLabel(account.provider, data.pool.providerNames);

  async function archive() {
    setBusy(true);
    setError("");
    try {
      await changeArchive(account.id, "archive");
      setConfirm(false);
    } catch (cause) {
      setError(cause instanceof Error ? cause.message : "Could not archive this account. Try again.");
    } finally {
      setBusy(false);
    }
  }

  return (
    <>
      <Button variant="outline" aria-label="Rename account" onClick={() => setRenaming(true)}>
        <Icon name="pencil-line" size={15} /> Rename
      </Button>
      {restriction ? <p className="cd-subtle">{restriction}</p> : archived ? <RestoreButton account={account} /> : (
        <Button variant="outline" aria-label="Archive account" onClick={() => { setError(""); setConfirm(true); }}>
          <Icon name="archive" size={15} /> Archive
        </Button>
      )}
      {renaming ? (
        <RenameDialog target={{ account: account.id }} displayName={account.displayName} close={() => setRenaming(false)} />
      ) : null}
      <Dialog
        open={confirm && !archived}
        size="sm"
        title={`Archive ${accountTitle(account)}?`}
        description="This stops routing and usage checks. Your sign-in and history stay saved."
        onClose={() => { if (!busy) setConfirm(false); }}
        onAfterClose={() => setConfirm(false)}
        footer={
          <>
            {error ? <p className="cd-alert-error" role="alert">{error}</p> : null}
            <Button disabled={busy} onClick={() => setConfirm(false)}>Cancel</Button>
            <Button variant="primary" pending={busy} pendingLabel="Archiving" onClick={() => void archive()}>Archive account</Button>
          </>
        }
      >
        <p className="cd-routing-say">
          {last ? `This is the last ${provider} account in the pool. ` : ""}
          {!archived && account.manual?.kind === "pinned" ? "Archiving ends the pin and any credit exception. " : ""}
          {!archived && account.manual?.kind === "paused" ? "Archiving clears the pause. " : ""}
          You can restore this account from Accounts or Settings under Providers.
        </p>
      </Dialog>
    </>
  );
}

function AccountDetail({ account }: { account: AccountStatus }) {
  const { data, pools, layout, now, offline, scenario, notify, reload } = useConduit();
  const [hours, setHours] = useState<"24" | "168">("24");
  const [history, setHistory] = useState<HistoryPoint[] | null>(null);
  const [cursor, setCursor] = useState<number | undefined>(undefined);
  const [historyLimit, setHistoryLimit] = useState("");
  const [historySession, setHistorySession] = useState("");
  const [rechecking, setRechecking] = useState(false);

  useEffect(() => {
    let cancelled = false;
    setHistory(null);
    setCursor(undefined);
    fetchLimitsHistory(account.name, Number(hours), scenario)
      .then((points) => !cancelled && setHistory(points))
      .catch(() => !cancelled && setHistory([]));
    return () => {
      cancelled = true;
    };
  }, [account.name, hours, scenario]);

  const limits = useMemo(() => limitsFor(account.usage), [account.usage]);
  const choices = limits.filter((limit) => limit.kind !== "session");
  const selected = choices.find((limit) => limit.key === historyLimit) ?? planLimit(account.usage, limits) ?? choices[0];
  const sessions = limits.filter((limit) => limit.kind === "session");
  const session = sessions.find((limit) => limit.key === historySession) ?? sharedLimit(limits, "session");
  const series = [selected, session].filter((limit): limit is Limit => !!limit);
  const points = useMemo<TimeSeriesPoint[]>(() => {
    const previous = new Map<string, number | null | undefined>();
    return (history ?? []).map((point) => {
      const values: Record<string, number | null> = {};
      const breaks: string[] = [];
      for (const limit of [selected, session]) {
        if (!limit) continue;
        const value = historyValue(point, limit);
        values[limit.key] = shownPercent(value?.usedPercent, layout.showRemaining);
        if (previous.has(limit.key) && previous.get(limit.key) !== value?.resetsAt) breaks.push(limit.key);
        previous.set(limit.key, value?.resetsAt);
      }
      return { at: point.at, values, breaks };
    });
  }, [history, selected, session, layout.showRemaining]);

  const state = accountState(account);
  const usage = account.usage;
  const fresh = !offline && !data.pool.health.stale && hasFreshUsage(account, now);
  const idle = account.provider === "claude" && fresh && !session;
  const banked = bankedResetAdvice(offline || data.pool.health.stale ? { ...account, stale: true } : account, now);
  const position = burnPosition(pools, account.id);
  const burning = pools.some((pool) => pool.burning?.account.id === account.id);
  const side = layout.showRemaining ? "left" : "used";

  const meter = (limit: Limit) => {
    const { key, label, usedPercent: used, resetsAt, kind } = limit;
    const remaining = 100 - used;
    const unavailable = account.provider === "claude" ? !fresh || !currentLimit(limit, now) : account.stale || isBlocked(account);
    return (
      <CapacityMeter
        key={key}
        className={kind === "session" ? "cd-capacity-session" : undefined}
        label={`${label} ${kind === "model" ? "limit" : kind === "session" ? "window" : "allowance"} ${side}`}
        value={unavailable ? null : shownPercent(used, layout.showRemaining)}
        tone={remaining <= 0 ? "danger" : remaining <= LOW_PERCENT ? "warn" : "accent"}
        description={unavailable ? "Waiting for a fresh reading." : resetsAt ? `Resets ${formatUntil(resetsAt, now)}, ${formatWhen(resetsAt, now)}` : "No reset time known"}
      />
    );
  };

  async function recheck() {
    setRechecking(true);
    try {
      await requestRecheck(data.csrfToken, account.id, scenario);
      // Give the triggered pass a moment to complete before reading back.
      await new Promise((resolve) => window.setTimeout(resolve, 1200));
      await reload();
      notify({ message: `Rechecked ${accountTitle(account)}`, tone: "ok" });
    } catch (cause) {
      notify({
        message: "Could not recheck this account",
        description: cause instanceof Error ? cause.message : undefined,
        tone: "danger",
      });
    } finally {
      setRechecking(false);
    }
  }

  return (
    <>
      {isBlocked(account) ? (
        <Notice
          tone="danger"
          role="status"
          icon={<Icon name="triangle-alert" size={16} />}
          action={data.readOnly ? undefined :
            <Button size="sm" variant="outline" pending={rechecking} pendingLabel="Rechecking" onClick={() => void recheck()}>
              Recheck sign-in
            </Button>
          }
        >
          {data.readOnly ? "Sign in again from a writable control listener on the Conduit host." : (
            <>Sign in again with <code className="cd-code">{loginCommand(account.provider, endpoint(data.controlAddr, location.protocol))}</code> on the Conduit host, then recheck.</>
          )}
          {data.demo ? " Sign-in is disabled in the demo." : data.upstreams.some((up) => up.kind === "cliproxyapi" && up.origin !== "embedded")
            ? " You can also sign in through your external CLIProxyAPI service." : ""}
        </Notice>
      ) : null}

      <div className="cd-dialog-status">
        {burning ? (
          <Badge tone="accent">{account.manual?.kind === "pinned" ? "Pinned, burning" : "Burning now"}</Badge>
        ) : (
          <StatusLabel word={state.word} tone={state.tone} reason={account.stale ? "stale reading" : undefined} />
        )}
        <span className="cd-subtle">
          {account.usageAt ? `Read ${formatAgo(account.usageAt, now)}` : "Not read yet"}
        </span>
      </div>

      <div className="cd-meters">
        {idle ? (
          <div className="cd-cellstack">
            <strong>5-hour window idle</strong>
            <span className="cd-subtle">The window starts with the next Claude request.</span>
          </div>
        ) : null}
        {limits.map(meter)}
        {!limits.length && !idle ? <CapacityMeter label="Allowance" value={null} description="No usage reading yet." /> : null}
      </div>

      {isBlocked(account) ? null : <AccountRouting account={account} />}

      <section aria-labelledby="cd-history-title" className="cd-dialog-section">
        <div className="cd-dialog-sectionhead">
          <h3 id="cd-history-title" className="cd-dialog-heading">
            Recorded readings
          </h3>
          <SegmentedControl
            label="History range"
            value={hours}
            fit="content"
            options={[
              { value: "24", label: "24 hours" },
              { value: "168", label: "7 days" },
            ]}
            onChange={setHours}
          />
        </div>
        {choices.length > 1 ? (
          <Select label="Allowance history" value={selected.key} onChange={setHistoryLimit}
            options={choices.map((limit) => ({ value: limit.key, label: limit.label }))} />
        ) : null}
        {sessions.length > 1 ? (
          <Select label="Session history" value={session?.key ?? ""} onChange={setHistorySession}
            options={sessions.map((limit) => ({ value: limit.key, label: limit.label }))} />
        ) : null}
        <TimeSeriesChart
          label={`Percent ${side} over time for ${accountTitle(account)}`}
          points={points}
          series={series.map((limit) => ({
            id: limit.key,
            label: `${limit.label} ${limit.kind === "session" ? "window" : "allowance"} ${side}`,
            tone: limit.kind === "session" ? "secondary" : "primary",
          }))}
          formatTime={(at) => formatWhen(at, now)}
          formatValue={(value) => `${Math.round(value)}%`}
          activeIndex={cursor}
          onActiveIndexChange={setCursor}
          empty={history === null ? "Reading history…" : "No readings recorded in this range yet."}
        />
      </section>

      <DescriptionList>
        <dt>Provider</dt>
        <dd>
          {providerLabel(account.provider, data.pool.providerNames)}
          {usage?.plan ? `, ${usage.plan} plan` : ""}
        </dd>
        <dt>Account ID</dt>
        <dd>{account.id}</dd>
        {account.email ? (
          <>
            <dt>Signed in as</dt>
            <dd>{account.email}</dd>
          </>
        ) : null}
        {position ? (
          <>
            <dt>Burn order</dt>
            <dd>
              {position.position} of {position.of}
            </dd>
          </>
        ) : null}
        <dt>Models</dt>
        <dd>
          {plural(account.models?.length ?? 0, "model")}
          {account.excludedModels?.length ? `, not serving ${account.excludedModels.join(", ")}` : ""}
        </dd>
        {usage?.credits ? (
          <>
            <dt>Credits</dt>
            <dd>
              {usage.credits.unlimited
                ? "Unlimited"
                : usage.credits.balance !== null
                  ? `${usage.credits.balance} left`
                  : usage.credits.hasCredits
                    ? "Available"
                    : "None"}
              {usage.credits.overageLimitReached ? ", overage limit reached" : ""}
            </dd>
          </>
        ) : null}
        {banked ? (
          <>
            <dt>Banked resets</dt>
            <dd>
              {banked.count ?? "Balance unconfirmed"}
              {banked.expiresAt ? `, next expires ${formatWhen(banked.expiresAt, now)}` : banked.count ? ", expiry unknown" : ""}
            </dd>
          </>
        ) : null}
        {usage?.extraUsageEnabled !== undefined && usage.extraUsageEnabled !== null ? (
          <>
            <dt>Paid extra usage</dt>
            <dd>{usage.extraUsageEnabled ? "On" : "Off"}</dd>
          </>
        ) : null}
      </DescriptionList>
    </>
  );
}
