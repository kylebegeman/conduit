import { plural } from "../format";
import { Button, Icon, StatusDot } from "../iris/react";
import { useConduitData } from "../store";

const DOT = { ok: "ok", warn: "warn", danger: "danger", unknown: undefined } as const;

/** The page's answer in one sentence. The wording comes from buildVerdict in model.ts. */
export function Verdict() {
  const { data, verdict, openSettings } = useConduitData();
  return (
    <section className="cd-verdict" aria-labelledby="cd-verdict-title">
      <h1 id="cd-verdict-title">
        <StatusDot tone={DOT[verdict.tone]} className="cd-verdict-dot" />
        {verdict.headline}
      </h1>
      <p>
        {verdict.detail}
        {!data.pool.accounts.length && !!data.pool.archivedAccounts?.length && (
          <Button size="sm" variant="outline" onClick={() => openSettings("providers")}>
            View archived accounts
          </Button>
        )}
        {data.alertCount > 0 && (
          <Button className="cd-active-alerts" size="sm" variant="outline" onClick={() => openSettings("alerts")}>
            <Icon name="bell" size={15} />
            {plural(data.alertCount, "active alert")}
          </Button>
        )}
      </p>
    </section>
  );
}
