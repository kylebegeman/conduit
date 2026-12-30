import { useState } from "react";
import { bankedFirst } from "../banked";
import { accountShortName, formatPercent, formatUntil } from "../format";
import { Icon, SegmentedControl, Switch } from "../iris/react";
import { isBlocked, type PoolCell, type ProviderPool } from "../model";
import { hasCredits, hasNothing, lastsFor, lastsOptions, type Lasts } from "../steer";
import { useConduitData } from "../store";
import { MiniDial } from "./Gauge";
import { Popup } from "./Popup";

/**
 * Which accounts a provider uses: all of them in burn order, or only one for a while. The
 * button always says which is in force, so the way back is where the change was made.
 */
export function SteerMenu({ pool }: { pool: ProviderPool }) {
  const { data, scene } = useConduitData();
  const pinned = pool.cells.find((cell) => cell.pinned);
  const until = pinned?.account.manual?.until;
  const words = pinned ? `Only ${accountShortName(pinned.account)}` : "Automatic";
  const ends = until ? formatUntil(Date.parse(until), scene.now) : "";
  if (pool.cells.length < 2 && !pinned) return null;
  if (data.readOnly) return <span className="cd-mode" data-on={pinned ? "" : undefined}>{words}{ends ? `, ends ${ends}` : ""}</span>;
  return (
    <Popup
      label={`Which ${pool.label} accounts to use`}
      className="cd-steer"
      trigger={(props) => (
        <button type="button" className="cd-mode" data-on={pinned ? "" : undefined} {...props} aria-label={`${pool.label}: ${words}${ends ? `, ends ${ends}` : ""}. Change`}>
          {pinned ? <Icon name="pin" size={13} /> : null}
          <span>{words}</span>
          {ends ? <small>{ends}</small> : null}
          <Icon name="chevron-down" size={14} />
        </button>
      )}
    >
      {(close) => <Choices pool={pool} pinned={pinned ?? null} close={close} />}
    </Popup>
  );
}

function Choices({ pool, pinned, close }: { pool: ProviderPool; pinned: PoolCell | null; close: () => void }) {
  const { route, now } = useConduitData();
  const [lasts, setLasts] = useState<Lasts>("hour");
  const [credits, setCredits] = useState(Boolean(pinned?.account.manual?.allowCredits));
  const [busy, setBusy] = useState(false);
  const choices = pool.cells.filter((cell) => !isBlocked(cell.account));
  const options = lastsOptions(pinned ? [pinned] : choices.filter((cell) => !hasNothing(cell)), now);
  const pin = async (cell: PoolCell, next: { lasts?: Lasts; credits?: boolean } = {}) => {
    setBusy(true);
    await route({ op: "pin", account: cell.account.id, allowCredits: hasCredits(cell) && (next.credits ?? credits), ...lastsFor(next.lasts ?? lasts, cell, now) });
    setBusy(false);
  };
  return (
    <>
      <div className="cd-steer-list" aria-busy={busy || undefined}>
        <button
          type="button" aria-pressed={!pinned} disabled={busy}
          onClick={async () => { if (pinned) await route({ op: "unpin", provider: pool.provider }); close(); }}
        >
          <Icon name="arrow-down-up" size={18} />
          <span><strong>Automatic</strong><small>The account that resets soonest goes first{pool.cells.some((cell) => bankedFirst(cell.account, cell.weeklyResetAt)) ? ", by itself or with a banked reset" : ""}</small></span>
          {!pinned ? <Icon name="check" size={16} /> : null}
        </button>
        {choices.map((cell) => (
          <button
            key={cell.account.id} type="button" aria-pressed={cell === pinned} disabled={busy || (cell !== pinned && hasNothing(cell))}
            // Pressing the one that is pinned already keeps the pin and its end as they are.
            onClick={async () => { if (cell !== pinned) await pin(cell); close(); }}
          >
            <MiniDial cell={cell} />
            <span><strong>Only {accountShortName(cell.account)}</strong><small>{cell.weeklyLeft === null ? "No reading yet" : hasNothing(cell) ? `Used up${cell.weeklyResetAt ? `, resets ${formatUntil(cell.weeklyResetAt, now)}` : ""}` : `${formatPercent(cell.weeklyLeft)} left`}</small></span>
            {cell === pinned ? <Icon name="check" size={16} /> : null}
          </button>
        ))}
      </div>
      <div className="cd-steer-foot">
        <span className="cd-steer-label" aria-hidden="true">{pinned ? "Change when it ends" : "Use only one for"}</span>
        <SegmentedControl
          label={pinned ? "Change when it ends" : "How long"} fit="content" value={pinned ? ("" as Lasts) : options.some((option) => option.value === lasts) ? lasts : "hour"} options={options}
          onChange={(next) => { setLasts(next); if (pinned) void pin(pinned, { lasts: next }); }}
        />
        {pool.provider === "codex" ? (
          <label className="cd-steer-credits">
            <Switch
              label="May spend credits on every model" checked={credits} disabled={busy}
              onCheckedChange={(next) => {
                setCredits(next);
                if (pinned) void route({ op: "credits", account: pinned.account.id, allowCredits: next, expectedUntil: pinned.account.manual?.until });
              }}
            />
            <span aria-hidden="true">May spend credits on every model</span>
          </label>
        ) : null}
      </div>
    </>
  );
}
