import { useMemo, useState } from "react";
import { ScopeChip } from "../components/ScopeChip";
import { asTyped } from "../connection";
import { formatAgo, plural, providerLabel } from "../format";
import { Button, Icon, SegmentedControl, type IconName } from "../iris/react";
import { inferProviderFromModel, modelProviders } from "../model";
import { useConduit } from "../store";
import type { ActivityEvent } from "../types";

const ICONS: Record<string, IconName> = {
  routing: "arrow-down-up", cooldown: "clock", watch: "bell", account: "user-round", policy: "pin", client: "users", system: "zap", alert: "bell", settings: "settings",
};
const clock = new Intl.DateTimeFormat(undefined, { hour: "numeric", minute: "2-digit" });
const dayName = new Intl.DateTimeFormat(undefined, { weekday: "long", month: "long", day: "numeric" });

/** What changed, newest first and by day: handovers, sign-ins, rules, holds and restarts. */
export default function ActivityTab() {
  const { data, scope, now, openModel, openSettings } = useConduit();
  const [show, setShow] = useState<"all" | "problems">("all");
  const providers = useMemo(() => modelProviders(data.availability), [data.availability]);
  // An event about no particular model belongs to every provider.
  const events = data.activity.filter((event) => !scope || !event.model || inferProviderFromModel(event.model, providers) === scope);
  const problems = events.filter((event) => event.severity !== "info");
  const listed = show === "all" ? events : problems;
  const days: { name: string; events: ActivityEvent[] }[] = [];
  const today = new Date(now).toDateString(), yesterday = new Date(now - 86_400_000).toDateString();
  for (const event of listed) {
    const at = new Date(event.at), key = at.toDateString();
    const name = key === today ? "Today" : key === yesterday ? "Yesterday" : dayName.format(at);
    if (days.at(-1)?.name !== name) days.push({ name, events: [] });
    days.at(-1)!.events.push(event);
  }
  const latest = problems[0];
  return (
    <>
      <header className="cd-pagehead">
        <div>
          <div className="cd-title"><h1>Activity</h1><ScopeChip /></div>
          <p>{!events.length ? "Handovers, sign-ins, rules and holds are listed here as they happen."
            : latest ? `${plural(problems.length, "problem")} since ${dayName.format(new Date(events.at(-1)!.at))}. The latest was ${formatAgo(latest.at, now)}.`
            : `No problems${scope ? ` at ${providerLabel(scope, data.pool.providerNames)}` : ""} since ${dayName.format(new Date(events.at(-1)!.at))}.`}</p>
        </div>
        {events.length ? (
          <div className="cd-controls">
            <SegmentedControl label="Events shown" fit="content" value={show} onChange={setShow} options={[{ value: "all", label: "Everything" }, { value: "problems", label: `Problems (${problems.length})` }]} />
            {data.readOnly ? null : <Button variant="outline" onClick={() => openSettings("alerts")}><Icon name="bell" size={15} />Alerts</Button>}
          </div>
        ) : null}
      </header>
      {days.map((day) => (
        <section key={day.name} className="cd-day" aria-label={day.name}>
          <h2>{day.name}</h2>
          <ol>
            {day.events.map((event) => {
              // A title that opens with its model is the way to that model, instead of naming it twice.
              const named = event.model && event.title.startsWith(event.model) ? event.model : "";
              return (
              <li key={event.id} data-severity={event.severity}>
                <time dateTime={event.at} className="cd-num">{clock.format(new Date(event.at))}</time>
                <span className="cd-event-icon" aria-hidden="true"><Icon name={event.severity === "info" ? ICONS[event.category] ?? "circle-dot" : "triangle-alert"} size={15} /></span>
                <div>
                  <p>{named ? <button type="button" className="cd-link" onClick={() => openModel(named)}>{named}</button> : null}<strong>{event.title.slice(named.length)}</strong>{event.severity !== "info" ? <span className="cd-sr"> ({event.severity === "error" ? "error" : "warning"})</span> : null}</p>
                  {event.detail ? <p className="cd-subtle">{asTyped(event.detail, data.command)}</p> : null}
                </div>
                {named ? null : event.model ? <button type="button" className="cd-link cd-code" data-quiet="" onClick={() => openModel(event.model!)}>{event.model}</button> : event.client ? <span className="cd-subtle">{event.client}</span> : null}
              </li>
              );
            })}
          </ol>
        </section>
      ))}
      {events.length && !listed.length ? <div className="cd-empty"><h2>No problems</h2><p>Nothing went wrong in the kept history.</p><Button variant="outline" onClick={() => setShow("all")}>Show everything</Button></div> : null}
    </>
  );
}
