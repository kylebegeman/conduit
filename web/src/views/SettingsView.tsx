import { useEffect, useState } from "react";
import type { ViewProps } from "./OverviewView";
import type { LayoutConfig, PolicyPreview, PolicySettings } from "../types";
import { previewPolicy, reloadOverrideStylesheets, savePolicy, saveUIConfig } from "../api";
import { VIEW_REGISTRY, WIDGET_REGISTRY } from "../registry";

const ACCENT_PRESETS = [
  { name: "Mono", light: "#18181b", dark: "#fafafa" },
  { name: "Indigo", light: "#4f46e5", dark: "#818cf8" },
  { name: "Emerald", light: "#059669", dark: "#34d399" },
  { name: "Amber", light: "#d97706", dark: "#fbbf24" },
  { name: "Rose", light: "#e11d48", dark: "#fb7185" },
  { name: "Sky", light: "#0284c7", dark: "#38bdf8" },
];

export function SettingsView({ data, layout, scenario, onReload, onLayoutApplied, onNotify }: ViewProps) {
  const [tab, setTab] = useState<"routing" | "customize">("routing");

  // Routing / Burn-order state
  const [settings, setSettings] = useState<PolicySettings>(data.pool.settings);
  const [creditText, setCreditText] = useState(data.pool.settings.codexCreditModels.join(", "));
  const [preview, setPreview] = useState<PolicyPreview | null>(null);
  const [busy, setBusy] = useState(false);

  // Dashboard customization state
  const [uiDraft, setUiDraft] = useState<LayoutConfig>(layout);
  const [themeCss, setThemeCss] = useState(data.ui.themeCss || "");
  const [customCss, setCustomCss] = useState(data.ui.customCss || "");

  useEffect(() => {
    setSettings(data.pool.settings);
    setCreditText(data.pool.settings.codexCreditModels.join(", "));
    setPreview(null);
  }, [data.pool.settingsRevision, data.pool.settings]);

  useEffect(() => {
    setUiDraft(layout);
    setThemeCss(data.ui.themeCss || "");
    setCustomCss(data.ui.customCss || "");
  }, [layout, data.ui.themeCss, data.ui.customCss]);

  function parsedSettings(): PolicySettings {
    const models = creditText
      .split(/[\s,]+/)
      .map((s) => s.trim())
      .filter(Boolean);
    return { ...settings, codexCreditModels: models };
  }

  async function handlePreview() {
    setBusy(true);
    try {
      const res = await previewPolicy(data.csrfToken, parsedSettings(), scenario);
      setPreview(res);
    } catch (err) {
      onNotify(err instanceof Error ? err.message : "Preview failed");
    } finally {
      setBusy(false);
    }
  }

  async function handleSavePolicy() {
    setBusy(true);
    try {
      await savePolicy(data.csrfToken, parsedSettings(), data.pool.settingsRevision, scenario);
      setPreview(null);
      onNotify("Burn-order settings saved");
      onReload();
    } catch (err) {
      onNotify(err instanceof Error ? err.message : "Save failed");
    } finally {
      setBusy(false);
    }
  }

  function applyAccentPreset(lightHex: string, darkHex: string) {
    const css = `:root {\n  --accent: ${lightHex};\n}\n:root[data-theme="dark"] {\n  --accent: ${darkHex};\n}\n@media (prefers-color-scheme: dark) {\n  :root[data-theme="system"] { --accent: ${darkHex}; }\n}\n`;
    setThemeCss(css);
  }

  function moveWidget(idx: number, dir: -1 | 1) {
    const next = uiDraft.overviewGrid.slice();
    const target = idx + dir;
    if (target < 0 || target >= next.length) return;
    [next[idx], next[target]] = [next[target], next[idx]];
    setUiDraft({ ...uiDraft, overviewGrid: next });
  }

  function toggleHiddenView(id: string) {
    if (id === "settings") return; // always keep settings reachable
    const exists = uiDraft.hiddenViews.includes(id);
    setUiDraft({
      ...uiDraft,
      hiddenViews: exists ? uiDraft.hiddenViews.filter((v) => v !== id) : [...uiDraft.hiddenViews, id],
    });
  }

  async function handleSaveUI() {
    setBusy(true);
    try {
      const bundle = await saveUIConfig(data.csrfToken, {
        layout: uiDraft,
        themeCss,
        customCss,
      });
      onLayoutApplied(bundle.layout);
      reloadOverrideStylesheets();
      onNotify("Dashboard customization saved & applied");
    } catch (err) {
      // Even in ephemeral mode without overridesDir, apply layout locally in session!
      onLayoutApplied(uiDraft);
      onNotify(err instanceof Error ? `${err.message} (applied in session)` : "Applied in session");
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className="cd-stack" style={{ gap: "var(--space)" }}>
      <div className="cd-row">
        <div className="cd-seg">
          <button type="button" className="cd-seg-btn" data-active={tab === "routing"} onClick={() => setTab("routing")}>
            Burn-Order &amp; Pool Rules
          </button>
          <button type="button" className="cd-seg-btn" data-active={tab === "customize"} onClick={() => setTab("customize")}>
            Customize Dashboard
          </button>
        </div>
        <a className="cd-btn" href={`/api/snapshot${scenario ? `?scenario=${encodeURIComponent(scenario)}` : ""}`} download="conduit-snapshot.json">
          Export anonymized snapshot
        </a>
      </div>

      {tab === "routing" ? (
        <section className="cd-card">
          <div className="cd-card-head">
            <h2 className="cd-card-title">Automatic Provider Switching &amp; Credit Rules</h2>
            <span className="cd-card-meta cd-mono">rev {data.pool.settingsRevision || "—"}</span>
          </div>

          <div className="cd-stack" style={{ gap: 12 }}>
            <div className="cd-row">
              <div>
                <strong>Codex credit model allowlist</strong>
                <div className="cd-muted" style={{ fontSize: 11.5 }}>
                  When weekly allowance is exhausted, only these models may draw on credits (blank = preserve all, * = allow all)
                </div>
              </div>
              <div style={{ display: "flex", gap: 6 }}>
                <button type="button" className="cd-btn" onClick={() => setCreditText("")}>Preserve</button>
                <button type="button" className="cd-btn" onClick={() => setCreditText("gpt-6-luna, gpt-5.6-luna")}>Light only</button>
                <button type="button" className="cd-btn" onClick={() => setCreditText("*")}>All</button>
              </div>
            </div>
            <input
              className="cd-input cd-mono"
              value={creditText}
              onChange={(e) => setCreditText(e.target.value)}
              placeholder="gpt-6-luna, gpt-5.6-luna"
            />

            <div className="cd-row">
              <div>
                <strong>Polling cadence (seconds)</strong>
                <div className="cd-muted" style={{ fontSize: 11.5 }}>How often Conduit checks subscription allowance windows (30–86400s)</div>
              </div>
              <input
                type="number"
                min={30}
                max={86400}
                className="cd-input cd-mono"
                style={{ width: 110 }}
                value={settings.intervalSeconds}
                onChange={(e) => setSettings({ ...settings, intervalSeconds: Number(e.target.value) || 180 })}
              />
            </div>

            <div className="cd-row">
              <div>
                <strong>Fail-closed Claude paid extra usage guard</strong>
                <div className="cd-muted" style={{ fontSize: 11.5 }}>Block Claude accounts unless a fresh reading confirms paid overage is disabled</div>
              </div>
              <input
                type="checkbox"
                checked={settings.claudeRequireExtraUsageDisabled}
                onChange={(e) => setSettings({ ...settings, claudeRequireExtraUsageDisabled: e.target.checked })}
              />
            </div>

            <div className="cd-row">
              <div>
                <strong>Expiring headroom ("Use it or lose it") window</strong>
                <div className="cd-muted" style={{ fontSize: 11.5 }}>Surface unused allowance resetting soon</div>
              </div>
              <div style={{ display: "flex", gap: 8, alignItems: "center" }}>
                <input
                  type="number"
                  min={1}
                  max={1440}
                  className="cd-input cd-mono"
                  style={{ width: 80 }}
                  value={settings.resetWindowMinutes}
                  onChange={(e) => setSettings({ ...settings, resetWindowMinutes: Number(e.target.value) || 120 })}
                />
                <span className="cd-muted">min · ≥</span>
                <input
                  type="number"
                  min={1}
                  max={100}
                  className="cd-input cd-mono"
                  style={{ width: 70 }}
                  value={settings.resetMinRemainingPercent}
                  onChange={(e) => setSettings({ ...settings, resetMinRemainingPercent: Number(e.target.value) || 20 })}
                />
                <span className="cd-muted">%</span>
              </div>
            </div>

            <div className="cd-row" style={{ borderTop: "1px solid var(--border)", paddingTop: 12 }}>
              <span className="cd-muted" style={{ fontSize: 12 }}>
                Preview evaluates cached readings offline—zero upstream polls.
              </span>
              <div style={{ display: "flex", gap: 8 }}>
                <button type="button" className="cd-btn" disabled={busy} onClick={handlePreview}>
                  Preview changes
                </button>
                <button type="button" className="cd-btn cd-btn-primary" disabled={busy} onClick={handleSavePolicy}>
                  Save settings
                </button>
              </div>
            </div>

            {preview && (
              <div className="cd-stack" style={{ gap: 6, borderTop: "1px solid var(--border)", paddingTop: 10 }}>
                <strong style={{ fontSize: 12.5 }}>
                  Preview: {preview.changes.length} account change(s)
                </strong>
                {preview.changes.length === 0 ? (
                  <div className="cd-muted">No burn-order or exclusion changes against current readings.</div>
                ) : (
                  preview.changes.map((ch) => (
                    <div key={ch.account} className="cd-banner" data-tone="info">
                      <span className="cd-mono">{ch.account}</span>
                      <span className="cd-mono" style={{ fontSize: 11.5 }}>
                        P{ch.before.priority} → P{ch.after.priority} · excl [{ch.before.excludedModels.join(",")}] → [{ch.after.excludedModels.join(",")}]
                      </span>
                    </div>
                  ))
                )}
              </div>
            )}
          </div>
        </section>
      ) : (
        <div className="cd-stack" style={{ gap: "var(--space)" }}>
          <section className="cd-card">
            <div className="cd-row">
              <div>
                <h2 className="cd-card-title">Live Dashboard Customization</h2>
                <div className="cd-muted" style={{ fontSize: 12, marginTop: 2 }}>
                  Saved as plain JSON &amp; CSS in{" "}
                  <span className="cd-mono">{data.ui.overridesDir || "~/.config/conduit/ui"}</span> — edit here or ask any agent to customize with zero rebuild.
                </div>
              </div>
              <button type="button" className="cd-btn cd-btn-primary" disabled={busy} onClick={handleSaveUI}>
                Apply &amp; Save
              </button>
            </div>

            <div className="cd-grid-12">
              <div className="cd-span-6 cd-stack">
                <label className="cd-stack" style={{ gap: 4 }}>
                  <span className="cd-muted" style={{ fontSize: 11.5 }}>Title</span>
                  <input className="cd-input" value={uiDraft.title} onChange={(e) => setUiDraft({ ...uiDraft, title: e.target.value })} />
                </label>
                <label className="cd-stack" style={{ gap: 4 }}>
                  <span className="cd-muted" style={{ fontSize: 11.5 }}>Subtitle</span>
                  <input className="cd-input" value={uiDraft.subtitle ?? ""} onChange={(e) => setUiDraft({ ...uiDraft, subtitle: e.target.value })} />
                </label>
                <div className="cd-row">
                  <span className="cd-muted" style={{ fontSize: 12 }}>Appearance</span>
                  <div className="cd-seg">
                    {(["system", "light", "dark"] as const).map((mode) => (
                      <button
                        key={mode}
                        type="button"
                        className="cd-seg-btn"
                        data-active={uiDraft.appearance === mode}
                        onClick={() => setUiDraft({ ...uiDraft, appearance: mode })}
                      >
                        {mode}
                      </button>
                    ))}
                  </div>
                </div>
                <div className="cd-row">
                  <span className="cd-muted" style={{ fontSize: 12 }}>Density</span>
                  <div className="cd-seg">
                    {(["comfortable", "compact"] as const).map((d) => (
                      <button
                        key={d}
                        type="button"
                        className="cd-seg-btn"
                        data-active={uiDraft.density === d}
                        onClick={() => setUiDraft({ ...uiDraft, density: d })}
                      >
                        {d}
                      </button>
                    ))}
                  </div>
                </div>
                <div className="cd-row">
                  <span className="cd-muted" style={{ fontSize: 12 }}>Allowance display</span>
                  <div className="cd-seg">
                    <button
                      type="button"
                      className="cd-seg-btn"
                      data-active={uiDraft.showRemaining}
                      onClick={() => setUiDraft({ ...uiDraft, showRemaining: true })}
                    >
                      Remaining %
                    </button>
                    <button
                      type="button"
                      className="cd-seg-btn"
                      data-active={!uiDraft.showRemaining}
                      onClick={() => setUiDraft({ ...uiDraft, showRemaining: false })}
                    >
                      Used %
                    </button>
                  </div>
                </div>
                <div className="cd-row">
                  <span className="cd-muted" style={{ fontSize: 12 }}>Accent preset</span>
                  <div style={{ display: "flex", gap: 6 }}>
                    {ACCENT_PRESETS.map((p) => (
                      <button
                        key={p.name}
                        type="button"
                        title={p.name}
                        className="cd-swatch"
                        style={{ background: p.light }}
                        onClick={() => applyAccentPreset(p.light, p.dark)}
                      />
                    ))}
                  </div>
                </div>
              </div>

              <div className="cd-span-6 cd-stack">
                <div className="cd-card-title">Overview Widgets (order &amp; 12-col width)</div>
                {uiDraft.overviewGrid.map((w, idx) => (
                  <div key={w.id} className="cd-row" style={{ border: "1px solid var(--border)", borderRadius: 5, padding: "5px 8px" }}>
                    <label style={{ display: "flex", alignItems: "center", gap: 7, fontSize: 12.5 }}>
                      <input
                        type="checkbox"
                        checked={w.enabled}
                        onChange={(e) => {
                          const next = uiDraft.overviewGrid.slice();
                          next[idx] = { ...w, enabled: e.target.checked };
                          setUiDraft({ ...uiDraft, overviewGrid: next });
                        }}
                      />
                      <span>{WIDGET_REGISTRY[w.id]?.label ?? w.id}</span>
                    </label>
                    <div style={{ display: "flex", gap: 4, alignItems: "center" }}>
                      <select
                        className="cd-select cd-mono"
                        value={w.span}
                        onChange={(e) => {
                          const next = uiDraft.overviewGrid.slice();
                          next[idx] = { ...w, span: Number(e.target.value) };
                          setUiDraft({ ...uiDraft, overviewGrid: next });
                        }}
                      >
                        <option value={4}>4/12</option>
                        <option value={5}>5/12</option>
                        <option value={6}>6/12</option>
                        <option value={7}>7/12</option>
                        <option value={8}>8/12</option>
                        <option value={12}>12/12</option>
                      </select>
                      <button type="button" className="cd-btn" onClick={() => moveWidget(idx, -1)}>↑</button>
                      <button type="button" className="cd-btn" onClick={() => moveWidget(idx, 1)}>↓</button>
                    </div>
                  </div>
                ))}

                <div className="cd-card-title" style={{ marginTop: 8 }}>Visible Navigation Views</div>
                <div style={{ display: "flex", flexWrap: "wrap", gap: 6 }}>
                  {Object.keys(VIEW_REGISTRY).map((id) => {
                    const visible = !uiDraft.hiddenViews.includes(id);
                    return (
                      <button
                        key={id}
                        type="button"
                        className="cd-btn"
                        disabled={id === "settings"}
                        style={{ opacity: visible ? 1 : 0.45 }}
                        onClick={() => toggleHiddenView(id)}
                      >
                        {visible ? "✓ " : ""}{VIEW_REGISTRY[id].label}
                      </button>
                    );
                  })}
                </div>
              </div>
            </div>
          </section>

          <div className="cd-grid-12">
            <section className="cd-card cd-span-6">
              <div className="cd-card-head">
                <h3 className="cd-card-title">theme.css (Design Tokens)</h3>
                <span className="cd-card-meta cd-mono">~/.config/conduit/ui/theme.css</span>
              </div>
              <textarea
                rows={7}
                className="cd-textarea"
                value={themeCss}
                onChange={(e) => setThemeCss(e.target.value)}
                placeholder={":root {\n  --accent: #4f46e5;\n  --radius: 6px;\n}"}
              />
            </section>
            <section className="cd-card cd-span-6">
              <div className="cd-card-head">
                <h3 className="cd-card-title">custom.css (Arbitrary Rules)</h3>
                <span className="cd-card-meta cd-mono">~/.config/conduit/ui/custom.css</span>
              </div>
              <textarea
                rows={7}
                className="cd-textarea"
                value={customCss}
                onChange={(e) => setCustomCss(e.target.value)}
                placeholder={"/* Any .cd-* override applied live with zero rebuild */"}
              />
            </section>
          </div>
        </div>
      )}
    </div>
  );
}
