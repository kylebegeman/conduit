import { formatAgo } from "../format";
import { Badge, Button, Icon, IconButton, KeyboardShortcut, Tooltip, useMediaQuery } from "../iris/react";
import { useConduitData } from "../store";
import { bandProps } from "./Hero";
import { Mark } from "./Mark";

/**
 * The bar across the top. Left: the name. Beside it: search, which is also Command-K.
 * Right: three things only. How fresh the readings are, which is also the button that
 * checks them again; the theme; and Settings.
 */
export function TopBar() {
  const { data, layout, now, offline, checking, checkUsage, openSettings, setPaletteOpen, saveLayout } = useConduitData();
  const mac = /Mac|iPhone|iPad/.test(navigator.platform);
  // The theme follows the system until this button is pressed; after that it is a plain swap.
  const systemDark = useMediaQuery("(prefers-color-scheme: dark)");
  const dark = layout.appearance === "dark" || (layout.appearance === "system" && systemDark);
  const swap = dark ? "Switch to light theme" : "Switch to dark theme";
  const health = data.pool.health;
  // One short phrase for the control, one full sentence for its tooltip and for assistive technology.
  const fresh = offline ? "Not answering" : health.enabled ? `Checked ${formatAgo(health.lastSuccessAt, now)}` : "Checks are off";
  const freshness = offline
    ? "Conduit is not answering. Showing the last reading."
    : health.enabled
      ? `Usage checked ${formatAgo(health.lastSuccessAt, now)}`
      : "Usage checks are off";
  const canCheck = data.readOnly || health.enabled || data.demo || offline;
  const checkLabel = data.readOnly ? "Reload cached usage" : "Check usage";
  const checkHelp = data.readOnly ? "Reload cached usage without contacting providers." : "Press to ask your providers again.";
  return (
    <header {...bandProps(layout, "cd-bar")}>
      <div className="cd-bar-inner">
        <div className="cd-brand">
          <Mark accent={layout.accent} />
          <span>{layout.title}</span>
          {data.readOnly ? <Badge>Read only</Badge> : data.demo ? (
            <Tooltip content="Synthetic accounts for trying Conduit. Nothing here is real." placement="bottom">
              <span className="cd-demo" tabIndex={0}>
                <Badge tone="accent">
                  Demo<span className="cd-demo-more"> data</span>
                </Badge>
              </span>
            </Tooltip>
          ) : null}
        </div>
        <button type="button" className="cd-bar-search" aria-label="Search and commands" onClick={() => setPaletteOpen(true)}>
          <Icon name="search" size={16} />
          <span>Search</span>
          <KeyboardShortcut keys={[mac ? "⌘K" : "Ctrl K"]} />
        </button>
        <div className="cd-bar-actions">
          <Tooltip content={canCheck ? `${freshness}. ${checkHelp}` : `${freshness}.`} placement="bottom">
            <button
              type="button"
              className="cd-bar-check"
              aria-label={canCheck ? `${checkLabel}. ${freshness}` : freshness}
              aria-busy={checking || undefined}
              data-tone={offline || health.stale ? "warn" : undefined}
              disabled={checking || !canCheck}
              onClick={() => void checkUsage()}
            >
              <Icon name="refresh-cw" size={15} />
              <span role="status">{checking ? "Checking" : fresh}</span>
            </button>
          </Tooltip>
          <Tooltip content={swap} placement="bottom">
            <IconButton
              label={swap}
              className="cd-bar-theme"
              onClick={() => void saveLayout({ ...layout, appearance: dark ? "light" : "dark" })}
            >
              <Icon name={dark ? "sun" : "moon"} size={18} />
            </IconButton>
          </Tooltip>
          <Button variant="primary" className="cd-bar-settings" aria-label="Settings" onClick={() => openSettings()}>
            <Icon name="settings" size={16} />
            <span>Settings</span>
          </Button>
        </div>
      </div>
    </header>
  );
}
