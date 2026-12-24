import { useDeferredValue, type ComponentType, type ReactNode } from "react";
import { Facts, Headline } from "../components/Headline";
import { ResetStrip } from "../components/ResetStrip";
import { RiverKey } from "../components/River";
import { Button, Icon, SegmentedControl, useMediaQuery } from "../iris/react";
import { gatewayOnly, hasFiveHours } from "../model";
import { VIEWS } from "../prefs";
import { useConduit } from "../store";
import type { AllowanceView } from "../types";
import { BarsView } from "../views/BarsView";
import { CellsView } from "../views/CellsView";
import { DialsView } from "../views/DialsView";
import { TableView } from "../views/TableView";
import { TimelineView } from "../views/TimelineView";
import { FirstSteps, ToolAndRequest } from "../connect/FirstSteps";
import { StartPage } from "../connect/StartPage";

// One component per view. To add one: write it in src/views/, name it in AllowanceView
// (types.ts), list it in VIEWS (prefs.ts), and add its component and icon here.
const COMPONENTS: Record<AllowanceView, ComponentType> = { dials: DialsView, bars: BarsView, cells: CellsView, timeline: TimelineView, table: TableView };

// Small marks for the view switch, drawn to sit beside the Lucide icons Iris uses.
const mark = (children: ReactNode) => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">{children}</svg>
);
const ICONS: Record<AllowanceView, ReactNode> = {
  dials: mark(<><path d="M5.6 18.4a9 9 0 1 1 12.8 0" /><path d="M12 13l3.5-4.5" /></>),
  bars: mark(<><path d="M6 20V11" /><path d="M12 20V4" /><path d="M18 20v-6" /></>),
  cells: mark(<><rect x="3" y="5" width="7" height="5" rx="1.5" /><rect x="14" y="5" width="7" height="5" rx="1.5" /><rect x="3" y="14" width="18" height="5" rx="1.5" /></>),
  timeline: mark(<><path d="M3 6l9 12" /><path d="M12 6l9 9" /><path d="M3 20h18" /></>),
  table: mark(<><path d="M4 6h16" /><path d="M4 12h16" /><path d="M4 18h16" /></>),
};

/** The pool: how it is doing, what each provider has left, who is in line, and what comes next. */
export function PoolTab() {
  const { data, pools, layout, showHere, scope, setScope, openConnect, ahead } = useConduit();
  const narrow = useMediaQuery("(width < 720px)");
  const view = useDeferredValue(layout.view);
  if (!data.pool.accounts.length && !data.pool.archivedAccounts?.length && !gatewayOnly(data)) return <StartPage />;
  const View = COMPONENTS[view] ?? DialsView;
  const listed = pools.length > 0 || Boolean(data.pool.archivedAccounts?.length);
  const shown = scope ? pools.filter((pool) => pool.provider === scope) : pools;
  const timed = view === "bars" || view === "table";
  // The large figure is a plain average, whatever the plans are worth, and the page says so.
  const averaged = view !== "table" && shown.some((pool) => pool.cells.filter((cell) => !cell.parked).length > 1);
  return (
    <>
      <div className="cd-answer"><Headline />{pools.length ? <Facts /> : null}</div>
      {pools.length && !data.readOnly ? <FirstSteps /> : null}
      {/* Without a pool there is nothing to draw. What such a setup needs is a tool to point at it. */}
      {gatewayOnly(data) && !listed ? <ToolAndRequest /> : null}
      {listed ? (
        <section className={`cd-allowance ${layout.masthead === "dark" ? "iris-theme" : ""}`} aria-label={`Allowance ${layout.showRemaining ? "left" : "used"}`} data-band={layout.masthead}
          {...(layout.masthead === "dark" ? { "data-theme": "dark", "data-palette": layout.accent === "cobalt" ? "cobalt" : "plum" } : {})}>
          <div className="cd-allowance-head">
            {!pools.length ? <span /> : view === "timeline" ? (
              <RiverKey runs={shown.flatMap((pool) => ahead.get(pool.provider) ?? [])} brief={narrow} />
            ) : (
              <ul className="cd-key" aria-label="What the colors mean">
                <li><i data-series="week" />Week {layout.showRemaining ? "left" : "used"}{averaged ? `, the average of ${narrow ? "its" : "a provider's"} accounts` : ""}</li>
                {shown.some((pool) => pool.cells.some(hasFiveHours)) ? <li><i data-series="five" />{view === "dials" && !narrow ? "5-hour window of the first account" : "5-hour window"}</li> : null}
                {timed ? <li><i data-series={view === "bars" ? "time-across" : "time"} />{narrow ? "Time left" : "Time left in the week"}</li> : null}
              </ul>
            )}
            <div className="cd-controls">
              {scope ? (
                <span className="cd-scope"><span>Only {pools.find((pool) => pool.provider === scope)?.label}</span>
                  <button type="button" aria-label="Show every provider" onClick={() => setScope(null)}><Icon name="x" size={14} /></button></span>
              ) : null}
              <SegmentedControl
                label="Allowance view" value={layout.view} fit="content" iconOnly={narrow} className="cd-viewswitch"
                options={VIEWS.map((item) => ({ value: item.id, label: item.label, icon: ICONS[item.id] }))}
                onChange={(next) => showHere({ view: next })}
              />
              {data.readOnly ? null : <Button variant="outline" className="cd-add" aria-label="Add account" onClick={() => openConnect()}><Icon name="plus" size={15} /><span>{narrow ? "Add" : "Add account"}</span></Button>}
            </div>
          </div>
          {pools.length ? <View /> : <TableView />}
        </section>
      ) : null}
      {pools.length && view !== "timeline" ? <ResetStrip /> : null}
    </>
  );
}
