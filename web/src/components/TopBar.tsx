import { formatAgo } from "../format";
import { Badge, Icon, KeyboardShortcut, Tooltip, useMediaQuery } from "../iris/react";
import { visibleTabs } from "../prefs";
import { useConduit } from "../store";
import { TAB_META } from "../tabs/meta";
import { Mark } from "./Mark";

/** Left: the name and the pages. Right: search, how fresh the readings are, the theme, Settings. */
export function TopBar({ active }: { active: string | null }) {
  const { data, pools, scope, layout, now, offline, checking, checkUsage, openSettings, setPaletteOpen, showHere, setTab, settings } = useConduit();
  const only = pools.find((pool) => pool.provider === scope)?.label;
  const mac = /Mac|iPhone|iPad/.test(navigator.platform);
  // The theme follows the system until this button is pressed; after that it is a plain swap.
  const systemDark = useMediaQuery("(prefers-color-scheme: dark)");
  const dark = layout.appearance === "dark" || (layout.appearance === "system" && systemDark);
  const swap = dark ? "Switch to light theme" : "Switch to dark theme";
  const { health } = data.pool;
  const age = offline ? "Not answering" : health.enabled ? (health.lastSuccessAt ? `Checked ${formatAgo(health.lastSuccessAt, now)}` : "Not checked yet") : "Checks are off";
  const canCheck = data.readOnly || health.enabled || data.demo || offline;
  const check = data.readOnly || offline ? "Reload" : "Check usage";
  const shown = visibleTabs(layout, TAB_META.map((tab) => tab.id));
  return (
    <header className="cd-bar">
      <div className="cd-bar-inner">
        <div className="cd-brand">
          <button type="button" onClick={() => setTab(shown[0]!)} aria-label={`${layout.title}, first page`}>
            <Mark accent={layout.accent} />
            <span>{layout.title}</span>
          </button>
          {data.readOnly ? <Badge>Read only</Badge> : data.demo ? <Badge tone="accent">Demo</Badge> : null}
        </div>
        <nav className="cd-nav" aria-label="Pages">
          {shown.map((id) => TAB_META.find((tab) => tab.id === id)!).map((tab) => (
            <button key={tab.id} type="button" aria-current={active === tab.id ? "page" : undefined} onClick={() => setTab(tab.id)}>
              <Icon name={tab.icon} size={20} />
              {tab.label}
            </button>
          ))}
        </nav>
        <div className="cd-tools">
          <button type="button" className="cd-tool" aria-label="Search" onClick={() => setPaletteOpen(true)}>
            <Icon name="search" size={17} />
            <KeyboardShortcut keys={[mac ? "⌘K" : "Ctrl K"]} />
          </button>
          <Tooltip content={canCheck ? `${check}. ${age}.` : `${age}.`} placement="bottom">
            <button
              type="button" className="cd-tool" data-tone={offline || health.stale ? "warn" : undefined}
              aria-label={canCheck ? `${check}. ${age}` : age} aria-busy={checking || undefined} aria-disabled={checking || !canCheck || undefined}
              onClick={() => { if (!checking && canCheck) void checkUsage(); }}
            >
              <Icon name="refresh-cw" size={16} />
              <span>{checking ? "Checking" : age}</span>
            </button>
          </Tooltip>
          <Tooltip content={swap} placement="bottom">
            <button type="button" className="cd-tool" aria-label={swap} onClick={() => showHere({ appearance: dark ? "light" : "dark" })}>
              <Icon name={dark ? "sun" : "moon"} size={17} />
            </button>
          </Tooltip>
          <Tooltip content="Settings" placement="bottom">
            <button type="button" className="cd-tool" aria-label="Settings" aria-current={settings ? "page" : undefined} onClick={() => openSettings()}>
              <Icon name="settings" size={17} />
            </button>
          </Tooltip>
        </div>
      </div>
      {/* Only a change of condition is announced, never the passing minutes. */}
      <p className="cd-sr" role="status">{checking ? "Checking usage" : offline ? "Conduit is not answering" : health.stale ? "Usage readings are out of date" : only ? `Only ${only} is shown` : ""}</p>
    </header>
  );
}
