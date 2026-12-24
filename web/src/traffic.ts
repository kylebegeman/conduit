// Recent requests, read once for the whole page. Everything that shows traffic shares it.
import { useCallback, useEffect, useMemo, useState } from "react";
import { fetchTraffic } from "./api";
import { accountDetails } from "./model";
import { useConduitData } from "./store";
import type { AccountStatus, TrafficPayload } from "./types";

let shared: { key: string; read: Promise<TrafficPayload> } | null = null;

/** Rides the page's own clock: it reads again whenever the dashboard does. */
export function useTraffic(): { traffic: TrafficPayload | null; failed: string | null } {
  const { data, scenario } = useConduitData();
  const [traffic, setTraffic] = useState<TrafficPayload | null>(null);
  const [failed, setFailed] = useState<string | null>(null);
  const key = `${scenario ?? ""}:${data.evaluatedAt}`;
  useEffect(() => {
    let cancelled = false;
    if (shared?.key !== key) shared = { key, read: fetchTraffic(scenario) };
    shared.read.then(
      (next) => { if (!cancelled) { setTraffic(next); setFailed(null); } },
      (cause) => { if (!cancelled) setFailed(cause instanceof Error ? cause.message : "Traffic could not be read."); },
    );
    return () => { cancelled = true; };
  }, [key, scenario]);
  return { traffic, failed };
}

/** Traffic names a login by its hashed index. This finds the account behind it. */
export function useAnsweredBy(): (index: string | undefined) => Pick<AccountStatus, "id" | "name" | "displayName" | "provider"> | undefined {
  const { data } = useConduitData();
  const byIndex = useMemo(() => new Map(data.pool.accounts.filter((account) => account.authIndex).map((account) => [account.authIndex!, account])), [data.pool.accounts]);
  return useCallback((index) => index ? byIndex.get(index) ?? accountDetails(data, index) : undefined, [byIndex, data]);
}
