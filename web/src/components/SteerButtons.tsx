import { useState } from "react";
import { accountTitle } from "../format";
import { Button, Icon } from "../iris/react";
import type { PoolCell, ProviderPool } from "../model";
import { steerActions, type SteerAction } from "../steer";
import { useConduitData } from "../store";
import type { OverrideRequest } from "../types";

/** What can be done with an account from its row. An hour is the quick choice; the panel offers the others. */
export function SteerButtons({ cell, pool }: { cell: PoolCell; pool: ProviderPool }) {
  const { route } = useConduitData();
  const [busy, setBusy] = useState<SteerAction | null>(null);
  const id = cell.account.id, name = accountTitle(cell.account);
  const run = async (action: SteerAction) => {
    const request: Record<SteerAction, OverrideRequest> = {
      pin: { op: "pin", account: id, minutes: 60 },
      pause: { op: "pause", account: id, minutes: 60 },
      resume: { op: "resume", account: id },
      automatic: { op: "unpin", provider: pool.provider },
    };
    setBusy(action);
    await route(request[action]);
    setBusy(null);
  };
  const words: Record<SteerAction, [string, string]> = {
    pin: ["Use only", `Use only ${name} for 1 hour`], pause: ["Pause", `Pause ${name} for 1 hour`],
    resume: ["Resume", `Resume ${name}`], automatic: ["Back to automatic", `Back to automatic for ${pool.label}`],
  };
  return (
    <span className="cd-steer-buttons">
      {steerActions(cell, pool).map((action) => (
        <Button key={action} size="sm" pending={busy === action} aria-label={words[action][1]} title={words[action][1]} onClick={() => void run(action)}>
          {action === "pin" ? <Icon name="pin" size={13} /> : null}
          {words[action][0]}
        </Button>
      ))}
    </span>
  );
}
