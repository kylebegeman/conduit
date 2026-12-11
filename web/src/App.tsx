import { useCallback, useEffect, useMemo, useState } from "react";
import type { DashboardPayload, LayoutConfig, ProviderScope, TrafficPayload } from "./types";
import { fetchDashboard, fetchTraffic, requestRefresh } from "./api";
import { VIEW_REGISTRY } from "./registry";
import { CommandPalette } from "./components/CommandPalette";
import { formatRelativeISO } from "./format";

const SCOPES: Array<{ id: ProviderScope; label: string }> = [
  { id: "all", label: "All" },
  { id: "claude", label: "Claude" },
  { id: "codex", label: "Codex" },
  { id: "antigravity", label: "Google" },
  { id: "xai", label: "xAI" },
];

const DEMO_SCENARIOS = ["healthy", "credits", "attention", "stale", "empty"];

export function App() {
  const [data, setData] = useState<DashboardPayload | null>(null);
  const [traffic, setTraffic] = useState<TrafficPayload | null>(null);
  const [layout, setLayout] = useState<LayoutConfig | null>(null);
  const [view, setView] = useState<string>(() => new URLSearchParams(location.search).get("view") || "overview");
  const [scope, setScope] = useState<ProviderScope>("all");
  const [scenario, setScenario] = useState<string>("healthy");
  const [error, setError] = useState<string | null>(null);
  const [toast, setToast] = useState<string | null>(null);
  const [paletteOpen, setPaletteOpen] = useState(false);
  const [sidebarOpen, setSidebarOpen] = useState(false);

  const notify = useCallback((msg: string) => {
    setToast(msg);
  }, []);

  useEffect(() => {
    if (!toast) return;
    const t = setTimeout(() => setToast(null), 3200);
    return () => clearTimeout(t);
  }, [toast]);

  const load = useCallback(async (activeScenario?: string) => {
    try {
      const sc = activeScenario ?? scenario;
      const [dash, traf] = await Promise.all([fetchDashboard(sc), fetchTraffic(sc)]);
      setData(dash);
      setTraffic(traf);
      setLayout((prev) => prev ?? dash.ui.layout);
      setError(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not load Conduit control plane");
    }
  }, [scenario]);

  useEffect(() => {
    void load(scenario);
    const id = setInterval(() => {
      if (document.visibilityState === "visible") void load(scenario);
    }, 15_000);
    return () => clearInterval(id);
  }, [load, scenario]);

  // Apply theme & density tokens directly to <html>
  const effectiveLayout = layout ?? data?.ui.layout;
  useEffect(() => {
    if (!effectiveLayout) return;
    document.documentElement.dataset.theme = effectiveLayout.appearance;
    document.documentElement.dataset.density = effectiveLayout.density;
    document.title = effectiveLayout.title || "Conduit";
  }, [effectiveLayout]);

  // Cmd+K / Ctrl+K shortcut
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === "k") {
        e.preventDefault();
        setPaletteOpen((v) => !v);
      }
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, []);

  const visibleViews = useMemo(() => {
    const order = effectiveLayout?.navOrder ?? Object.keys(VIEW_REGISTRY);
    const hidden = new Set(effectiveLayout?.hiddenViews ?? []);
    const ordered = order.filter((id) => VIEW_REGISTRY[id] && !hidden.has(id));
    for (const id of Object.keys(VIEW_REGISTRY)) {
      if (!ordered.includes(id) && !hidden.has(id)) ordered.push(id);
    }
    return ordered.map((id) => VIEW_REGISTRY[id]);
  }, [effectiveLayout]);

  const activeSpec = VIEW_REGISTRY[view] ?? VIEW_REGISTRY.overview;
  const ActiveComponent = activeSpec.component;

  function navigate(nextView: string) {
    if (!VIEW_REGISTRY[nextView]) return;
    setView(nextView);
    setSidebarOpen(false);
    const url = new URL(location.href);
    url.searchParams.set("view", nextView);
    history.replaceState(null, "", url);
  }

  async function handleCheckNow() {
    if (!data) return;
    try {
      await requestRefresh(data.csrfToken, data.demo ? scenario : undefined);
      notify("Coordinated allowance check queued");
      void load(scenario);
    } catch (err) {
      notify(err instanceof Error ? err.message : "Refresh rate-limited");
    }
  }

  function cycleTheme() {
    if (!effectiveLayout) return;
    const order: Array<LayoutConfig["appearance"]> = ["system", "light", "dark"];
    const next = order[(order.indexOf(effectiveLayout.appearance) + 1) % order.length];
    setLayout({ ...effectiveLayout, appearance: next });
  }

  return (
    <div className="cd-shell">
      <aside className="cd-sidebar" data-open={sidebarOpen}>
        <div className="cd-brand">
          <span className="cd-brand-title">
            <span className="cd-brand-dot" />
            {effectiveLayout?.title ?? "Conduit"}
          </span>
          <span className="cd-kbd">⌘K</span>
        </div>
        {effectiveLayout?.subtitle && <div className="cd-brand-sub">{effectiveLayout.subtitle}</div>}

        <nav className="cd-nav" aria-label="Main navigation">
          {visibleViews.map((v) => {
            let badge: string | number | undefined;
            if (v.id === "limits" && data) badge = data.pool.accounts.length;
            if (v.id === "resets" && data && data.resetWindows.length > 0) badge = data.resetWindows.length;
            if (v.id === "models" && data) badge = data.availability.length;
            return (
              <button
                key={v.id}
                type="button"
                className="cd-nav-btn"
                data-active={activeSpec.id === v.id}
                onClick={() => navigate(v.id)}
              >
                <span>{v.label}</span>
                {badge !== undefined && <span className="cd-nav-count">{badge}</span>}
              </button>
            );
          })}
        </nav>

        <div className="cd-sidebar-foot">
          <div className="cd-row" style={{ fontSize: 11, padding: "0 4px" }}>
            <span className="cd-muted">v{data?.version ?? "—"}</span>
            <span className="cd-mono cd-muted">{formatRelativeISO(data?.evaluatedAt)}</span>
          </div>
          <button type="button" className="cd-btn" onClick={() => setPaletteOpen(true)}>
            Search / Jump <span className="cd-kbd">⌘K</span>
          </button>
        </div>
      </aside>

      <div className="cd-main">
        <header className="cd-topbar">
          <div className="cd-topbar-left">
            <button
              type="button"
              className="cd-btn cd-mobile-toggle"
              onClick={() => setSidebarOpen((v) => !v)}
            >
              Menu
            </button>
            <h1 className="cd-view-title">{activeSpec.label}</h1>
            <div className="cd-seg" role="group" aria-label="Provider filter">
              {SCOPES.map((s) => (
                <button
                  key={s.id}
                  type="button"
                  className="cd-seg-btn"
                  data-active={scope === s.id}
                  onClick={() => setScope(s.id)}
                >
                  {s.label}
                </button>
              ))}
            </div>
          </div>

          <div className="cd-topbar-right">
            {data?.demo && (
              <select
                className="cd-select"
                aria-label="Demo scenario"
                value={scenario}
                onChange={(e) => setScenario(e.target.value)}
              >
                {DEMO_SCENARIOS.map((sc) => (
                  <option key={sc} value={sc}>Demo: {sc}</option>
                ))}
              </select>
            )}
            <button type="button" className="cd-btn" onClick={() => void load(scenario)}>
              Refresh
            </button>
            <button type="button" className="cd-btn cd-btn-primary" onClick={handleCheckNow}>
              Check now
            </button>
          </div>
        </header>

        <main className="cd-content">
          <div className="cd-container">
            {data?.demo && (
              <div className="cd-banner" data-tone="info">
                <span>
                  <strong>Demo Mode</strong> — synthetic multi-provider subscription pool ({scenario}). Switch scenarios above or customize live in Settings.
                </span>
                <button type="button" className="cd-btn" onClick={() => navigate("settings")}>
                  Customize UI
                </button>
              </div>
            )}
            {data?.pool.health.stale && (
              <div className="cd-banner" data-tone="warn">
                <span>Allowance readings are stale. Automatic routing holds conservative protections until fresh readings arrive.</span>
                <button type="button" className="cd-btn" onClick={handleCheckNow}>Check now</button>
              </div>
            )}
            {error && <div className="cd-banner" data-tone="danger">{error}</div>}
            {toast && <div className="cd-banner" data-tone="info">{toast}</div>}

            {data && effectiveLayout ? (
              <ActiveComponent
                data={data}
                traffic={traffic}
                scope={scope}
                layout={effectiveLayout}
                scenario={data.demo ? scenario : undefined}
                onNavigate={navigate}
                onReload={() => void load(scenario)}
                onLayoutApplied={(next) => setLayout(next)}
                onNotify={notify}
              />
            ) : (
              <div className="cd-card">
                <div className="cd-muted">Loading Conduit control plane...</div>
              </div>
            )}
          </div>
        </main>
      </div>

      <CommandPalette
        open={paletteOpen}
        onClose={() => setPaletteOpen(false)}
        data={data}
        views={visibleViews}
        onNavigate={navigate}
        onRefresh={() => void load(scenario)}
        onCheckNow={handleCheckNow}
        onToggleTheme={cycleTheme}
      />
    </div>
  );
}
