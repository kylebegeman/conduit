import { Suspense, lazy, useDeferredValue, type ComponentType, type ReactNode } from "react";
import { SegmentedControl, useMediaQuery } from "../iris/react";
import { VIEWS } from "../prefs";
import { useConduitData } from "../store";
import type { AllowanceView } from "../types";
import { DialsView } from "../views/DialsView";

const BarsView = lazy(() => import("../views/BarsView").then((m) => ({ default: m.BarsView })));
const CellsView = lazy(() => import("../views/CellsView").then((m) => ({ default: m.CellsView })));
const TimelineView = lazy(() => import("../views/TimelineView").then((m) => ({ default: m.TimelineView })));

// One drawing per view. To add a view: write it in src/views/, list it in VIEWS (prefs.ts),
// and add its component and icon here.
const COMPONENTS: Record<AllowanceView, ComponentType> = {
  dials: DialsView,
  bars: BarsView,
  cells: CellsView,
  timeline: TimelineView,
};

// Small marks for the view switch, drawn to sit beside the Lucide icons Iris uses.
const mark = (children: ReactNode) => (
  <svg width="16" height="16" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
    {children}
  </svg>
);
const ICONS: Record<AllowanceView, ReactNode> = {
  dials: mark(
    <>
      <path d="M5.6 18.4a9 9 0 1 1 12.8 0" />
      <path d="M12 13l3.5-4.5" />
    </>,
  ),
  bars: mark(
    <>
      <path d="M6 20V11" />
      <path d="M12 20V4" />
      <path d="M18 20v-6" />
    </>,
  ),
  cells: mark(
    <>
      <rect x="3" y="5" width="7" height="5" rx="1.5" />
      <rect x="14" y="5" width="7" height="5" rx="1.5" />
      <rect x="3" y="14" width="18" height="5" rx="1.5" />
    </>,
  ),
  timeline: mark(
    <>
      <path d="M4 6h8" />
      <path d="M4 12h15" />
      <path d="M4 18h5" />
    </>,
  ),
};

/** The allowance, drawn the way the reader chose: dials, bars, cells or a timeline. */
export function Allowance() {
  const { pools, layout, saveLayout } = useConduitData();
  const narrow = useMediaQuery("(width < 560px)");
  const shownView = useDeferredValue(layout.view);
  if (pools.length === 0) return null;
  const View = COMPONENTS[shownView] ?? DialsView;
  const mixed = pools.some((pool) => pool.cells.some((cell) => cell.plan && cell.plan.kind !== "weekly"));
  const primary = mixed ? "Plan allowance" : "Weekly";
  const showSession = pools.some((pool) => pool.cells.some((cell) => cell.session));
  const showWeek = pools.some((pool) => pool.cells.some((cell) => cell.weeklyTimeLeft !== null));
  const side = layout.showRemaining ? "left" : "used";
  return (
    <section className="cd-allowance" aria-labelledby="cd-allowance-title" data-view={shownView}>
      <header className="cd-allowance-head">
        <div>
          <h2 id="cd-allowance-title">Allowance {side}</h2>
          {/* Each view names only what it draws. */}
          <ul className="cd-legend" aria-label="What the colors mean">
            {shownView === "timeline" ? (
              <li data-series="span">{primary}, each bar ending at its reset</li>
            ) : (
              <>
                <li data-series="weekly">{primary}</li>
                {showSession ? <li data-series="session">5-hour window</li> : null}
              </>
            )}
            {shownView === "dials" && showWeek ? <li data-series="pace">Time {side} in the week</li> : null}
          </ul>
        </div>
        <SegmentedControl
          label="Allowance view"
          className="cd-viewswitch"
          value={layout.view}
          fit="content"
          iconOnly={narrow}
          options={VIEWS.map((view) => ({ value: view.id, label: view.label, icon: ICONS[view.id] }))}
          onChange={(view) => void saveLayout({ ...layout, view })}
        />
      </header>
      <Suspense fallback={null}>
        <View />
      </Suspense>
    </section>
  );
}
