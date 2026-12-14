import { useState } from "react";
import { formatWhen, plural, sentenceCase } from "../format";
import { Button, SettingsRow, SettingsSection } from "../iris/react";
import { StatusLabel } from "../iris/patterns";
import { useConduit } from "../store";
import type { AlertEvent } from "../types";
import { alertDescription } from "./alerts";

const tones = {
  firing: "warn", recovered: "ok", test: undefined,
  pending: undefined, retrying: "warn", delivered: "ok", failed: "danger", canceled: undefined, muted: undefined, simulated: undefined,
} as const;

export function AlertEvents({ events, active = false }: { events: AlertEvent[]; active?: boolean }) {
  const { data, now } = useConduit();
  const [limit, setLimit] = useState(active ? 2 : 20);
  if (active && !events.length) return <p className="cd-subtle">No active alerts</p>;
  return (
    <SettingsSection
      title={active ? "Active alerts" : "Event history"}
      description={active ? undefined : "Newest first, including recoveries and webhook tests."}
      action={active && events.length > 2 ? (
        <Button size="sm" variant="outline" aria-expanded={limit > 2} onClick={() => setLimit(limit > 2 ? 2 : Infinity)}>
          {limit > 2 ? "Show fewer" : `Show all ${events.length}`}
        </Button>
      ) : undefined}
    >
      {!events.length && <SettingsRow title="No events yet" description="Delivery results will appear here when a rule fires or you test a webhook." />}
      {events.slice(0, limit).map((event) => (
        <SettingsRow
          key={event.id}
          title={event.name}
          description={alertDescription(data, event)}
          control={
            <>
              <StatusLabel
                word={active ? "Active" : event.kind === "reset_confirmed" ? "Confirmed" : sentenceCase(event.phase)}
                tone={event.kind === "reset_confirmed" || event.kind === "reset_available" ? undefined : tones[event.phase]}
              />
              <time dateTime={event.at} className="cd-subtle cd-num">{formatWhen(event.at, now)}</time>
            </>
          }
          status={!active && (event.deliveries?.length ? (
            <ul className="cd-alert-deliveries" aria-label="Deliveries">
              {event.deliveries.map((delivery, index) => (
                <li key={index}>
                  <span>{delivery.destination}</span>
                  <StatusLabel word={sentenceCase(delivery.status)} tone={tones[delivery.status]} />
                  <span className="cd-subtle cd-num">
                    {plural(delivery.attempts, "attempt")}
                    {delivery.httpStatus ? ` · HTTP ${delivery.httpStatus}` : ""}
                    {delivery.nextAttemptAt ? ` · Next attempt ${formatWhen(delivery.nextAttemptAt, now)}` : ""}
                  </span>
                </li>
              ))}
            </ul>
          ) : <p>Dashboard only</p>)}
        />
      ))}
      {!active && events.length > limit && (
        <Button variant="link" onClick={() => setLimit(limit + 20)}>Show older events</Button>
      )}
    </SettingsSection>
  );
}
