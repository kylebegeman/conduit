import { useMemo, useState } from "react";
import { formatAgo, plural, providerLabel } from "../format";
import { EventList, type EventListItem } from "../iris/dashboard";
import { StatusDot } from "../iris/patterns";
import { EmptyState, Icon, SegmentedControl } from "../iris/react";
import { inferProviderFromModel, modelProviders } from "../model";
import { useConduit } from "../store";

const DOT = { info: "note", warn: "warn", error: "danger" } as const;

/** What Conduit decided and what went wrong, newest first. */
export function ActivityTab() {
  const { data, scope, now } = useConduit();
  const [show, setShow] = useState<"all" | "problems">("all");

  const items = useMemo<EventListItem[]>(() => {
    const providers = modelProviders(data.availability);
    return data.activity
      .filter((event) => show === "all" || event.severity !== "info")
      // An event about no particular model belongs to every provider.
      .filter((event) => !scope || !event.model || inferProviderFromModel(event.model, providers) === scope)
      .map((event) => ({
        id: event.id,
        marker: <StatusDot tone={DOT[event.severity]} />,
        title: event.title,
        description: event.detail,
        meta: [formatAgo(event.at, now), event.model, event.client].filter(Boolean).join(" · "),
      }));
  }, [data.activity, data.availability, scope, show, now]);

  return (
    <div className="cd-panel">
      <div className="cd-panel-head">
        <p>
          {plural(items.length, "event")}
          {scope ? ` for ${providerLabel(scope, data.pool.providerNames)} and Conduit itself` : ""}, newest first.
        </p>
        <div className="cd-panel-tools">
          <SegmentedControl
            label="Events shown"
            value={show}
            fit="content"
            options={[
              { value: "all", label: "Everything" },
              { value: "problems", label: "Problems" },
            ]}
            onChange={setShow}
          />
        </div>
      </div>
      <EventList
        label="Recent activity"
        items={items}
        empty={
          <EmptyState icon={<Icon name="list-checks" size={22} />} title="Nothing to report" heading="h3">
            {show === "problems" ? "No warnings or errors in the recent history." : "Routing decisions and failures will be listed here."}
          </EmptyState>
        }
      />
    </div>
  );
}
