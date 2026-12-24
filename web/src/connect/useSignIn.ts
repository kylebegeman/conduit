// One sign-in, from the press to the connected account. The attempt outlives the page: the
// browser leaves for the provider and comes back to a freshly loaded dashboard.
import { useCallback, useEffect, useState } from "react";
import { cancelSignIn, finishSignIn, Refused, signInStatus, startSignIn, type SignInStart, type SignInStatus } from "../api";
import { useConduitData } from "../store";
import type { Provider } from "../types";

export type Attempt = SignInStart & { at: number };
export type Phase =
  | { name: "choose" }
  | { name: "starting"; provider: Provider }
  | { name: "waiting"; attempt: Attempt }
  | { name: "done"; provider: Provider; account: string; known: boolean; restored: boolean }
  | { name: "failed"; provider: Provider; reason: NonNullable<SignInStatus["reason"]> | "start" | "lost"; detail?: string };

const KEY = "conduit:sign-in";
/** The provider and the server both give up by then: after five minutes, or once a code runs out. */
const endOf = (attempt: Attempt) => attempt.at + ((attempt.lasts ?? 300) + 60) * 1000;
const GOOD = new Set(["ok", "completed", "complete", "succeeded", "unconfirmed"]);

function kept(): Attempt | null {
  try {
    const attempt = JSON.parse(sessionStorage.getItem(KEY) ?? "null") as Attempt | null;
    return attempt?.state && Date.now() < endOf(attempt) ? attempt : null;
  } catch {
    return null;
  }
}
function keep(attempt: Attempt | null) {
  try {
    if (attempt) sessionStorage.setItem(KEY, JSON.stringify(attempt));
    else sessionStorage.removeItem(KEY);
  } catch {
    // Without storage the attempt still works for as long as this page stays open.
  }
}

/** Only a real web address may be opened, whatever the reply says. */
export function safeLink(address: string | undefined): string | undefined {
  try {
    return address && new URL(address).protocol === "https:" ? address : undefined;
  } catch {
    return undefined;
  }
}

export function useSignIn(wanted: Provider | null) {
  const { data, scenario, reload } = useConduitData();
  const csrf = data.csrfToken;
  const [phase, setPhase] = useState<Phase>(() => {
    const attempt = kept();
    return attempt && (!wanted || attempt.provider === wanted) ? { name: "waiting", attempt } : { name: "choose" };
  });
  const [handing, setHanding] = useState(false);
  const [trouble, setTrouble] = useState("");
  // Asked for another provider while the panel still shows how the last one went: begin anew.
  // One that is waiting stays, because it can still arrive.
  const [asked, setAsked] = useState(wanted);
  if (asked !== wanted) {
    setAsked(wanted);
    if ((phase.name === "done" || phase.name === "failed") && wanted && phase.provider !== wanted) setPhase({ name: "choose" });
  }

  const waiting = phase.name === "waiting" ? phase.attempt : null;
  useEffect(() => {
    if (!waiting) return;
    let stopped = false, timer = 0;
    const ask = async () => {
      let next = 1000;
      try {
        const result = await signInStatus(csrf, waiting.state, scenario);
        if (stopped) return;
        if (result.status !== "wait") {
          keep(null);
          await reload();
          if (stopped) return;
          setPhase(GOOD.has(result.status)
            ? { name: "done", provider: waiting.provider, account: result.account, known: Boolean(result.known), restored: Boolean(result.restored) }
            : { name: "failed", provider: waiting.provider, reason: result.reason || "exchange" });
          return;
        }
      } catch (cause) {
        if (stopped) return;
        if (cause instanceof Refused) {
          // Conduit has started again since, and no longer knows how this went. The accounts do.
          keep(null);
          await reload();
          if (!stopped) setPhase({ name: "failed", provider: waiting.provider, reason: "lost" });
          return;
        }
        // A missed answer is not a failed sign-in. Ask again until its time is up.
        next = 2500;
      }
      if (stopped) return;
      if (Date.now() > endOf(waiting)) {
        keep(null);
        setPhase({ name: "failed", provider: waiting.provider, reason: "timed-out" });
        return;
      }
      timer = window.setTimeout(() => void ask(), next);
    };
    void ask();
    return () => { stopped = true; window.clearTimeout(timer); };
  }, [waiting, csrf, scenario, reload]);

  const start = useCallback(async (provider: Provider) => {
    setTrouble("");
    setPhase({ name: "starting", provider });
    try {
      const attempt: Attempt = { ...await startSignIn(csrf, provider, scenario), at: Date.now() };
      keep(attempt);
      setPhase({ name: "waiting", attempt });
      const page = safeLink(attempt.authUrl);
      // The provider sends the browser back here, so it can leave in this same tab.
      if (attempt.callback === "automatic" && page) window.location.assign(page);
    } catch (cause) {
      setPhase({ name: "failed", provider, reason: "start", detail: cause instanceof Error ? cause.message : undefined });
    }
  }, [csrf, scenario]);

  /** Hands over the address the browser ended on, or approves the demo's pretend sign-in. */
  const finish = useCallback(async (address: string) => {
    if (!waiting) return;
    setHanding(true);
    setTrouble("");
    try {
      await finishSignIn(csrf, waiting.provider, waiting.state, address.trim(), scenario);
    } catch (cause) {
      setTrouble(cause instanceof Error ? cause.message : "That address was not accepted.");
    } finally {
      setHanding(false);
    }
  }, [waiting, csrf, scenario]);

  const cancel = useCallback(() => {
    if (waiting) void cancelSignIn(csrf, waiting.state, scenario).catch(() => undefined);
    keep(null);
    setTrouble("");
    setPhase({ name: "choose" });
  }, [waiting, csrf, scenario]);

  return { phase, start, finish, cancel, handing, trouble };
}
