import { StatusDot } from "../iris/react";
import { useConduit } from "../store";

const DOT = { ok: "ok", warn: "warn", danger: "danger", unknown: undefined } as const;

/** The page's answer in one sentence. The wording comes from buildVerdict in model.ts. */
export function Verdict() {
  const { verdict } = useConduit();
  return (
    <section className="cd-verdict" aria-labelledby="cd-verdict-title">
      <h1 id="cd-verdict-title">
        <StatusDot tone={DOT[verdict.tone]} className="cd-verdict-dot" />
        {verdict.headline}
      </h1>
      <p>{verdict.detail}</p>
    </section>
  );
}
