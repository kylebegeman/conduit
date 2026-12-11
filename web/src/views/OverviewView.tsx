import type { DashboardPayload, LayoutConfig, ProviderScope, TrafficPayload } from "../types";
import { WIDGET_REGISTRY } from "../registry";

export interface ViewProps {
  data: DashboardPayload;
  traffic: TrafficPayload | null;
  scope: ProviderScope;
  layout: LayoutConfig;
  scenario?: string;
  onNavigate: (view: string) => void;
  onReload: () => void;
  onLayoutApplied: (next: LayoutConfig) => void;
  onNotify: (msg: string) => void;
}

function spanClass(span: number): string {
  if (span <= 4) return "cd-span-4";
  if (span === 5) return "cd-span-5";
  if (span === 6) return "cd-span-6";
  if (span === 7) return "cd-span-7";
  if (span <= 9) return "cd-span-8";
  return "cd-span-12";
}

export function OverviewView({ data, traffic, scope, layout, onNavigate }: ViewProps) {
  const activeWidgets = layout.overviewGrid.filter((w) => w.enabled && WIDGET_REGISTRY[w.id]);

  return (
    <div className="cd-grid-12">
      {activeWidgets.map((w) => {
        const entry = WIDGET_REGISTRY[w.id];
        const Comp = entry.component;
        return (
          <div key={w.id} className={spanClass(w.span || entry.defaultSpan)}>
            <Comp
              data={data}
              traffic={traffic}
              scope={scope}
              showRemaining={layout.showRemaining}
              onNavigate={onNavigate}
            />
          </div>
        );
      })}
    </div>
  );
}
