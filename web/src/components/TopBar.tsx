import { formatAgo } from "../format";
import { Badge, Button, Icon, IconButton, Tooltip, useMediaQuery } from "../iris/react";
import { useConduit } from "../store";
import { bandProps } from "./Hero";
import { Mark } from "./Mark";

/** The bar across the top: the name, how fresh the readings are, and the actions. */
export function TopBar() {
  const { data, layout, now, offline, checking, checkUsage, openSettings, setPaletteOpen, saveLayout } = useConduit();
  const mac = /Mac|iPhone|iPad/.test(navigator.platform);
  // The theme follows the system until this button is pressed; after that it is a plain swap.
  const systemDark = useMediaQuery("(prefers-color-scheme: dark)");
  const dark = layout.appearance === "dark" || (layout.appearance === "system" && systemDark);
  const swap = dark ? "Switch to light theme" : "Switch to dark theme";
  const health = data.pool.health;
  const freshness = offline
    ? "Conduit is not answering. Showing the last reading."
    : health.enabled
      ? `Usage checked ${formatAgo(health.lastSuccessAt, now)}`
      : "Usage checks are off";
  return (
    <header {...bandProps(layout, "cd-bar")}>
      <div className="cd-bar-inner">
        <div className="cd-brand">
          <Mark />
          <span>{layout.title}</span>
          {data.demo ? (
            <Tooltip content="Synthetic accounts for trying Conduit. Nothing here is real." placement="bottom">
              <span className="cd-demo" tabIndex={0}>
                <Badge tone="accent">
                  Demo<span className="cd-demo-more"> data</span>
                </Badge>
              </span>
            </Tooltip>
          ) : null}
        </div>
        <p className="cd-bar-fresh" role="status" data-tone={offline || health.stale ? "warn" : undefined}>
          {freshness}
        </p>
        <div className="cd-bar-actions">
          <Tooltip content="Search and commands" shortcut={mac ? "⌘K" : "Ctrl K"} placement="bottom">
            <IconButton label="Search and commands" className="cd-bar-search" onClick={() => setPaletteOpen(true)}>
              <Icon name="search" size={18} />
            </IconButton>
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
          <Tooltip content="Ask your providers for fresh usage" placement="bottom">
            <Button
              variant="outline"
              className="cd-bar-check"
              aria-label="Check usage"
              pending={checking}
              pendingLabel="Checking"
              onClick={() => void checkUsage()}
            >
              <Icon name="refresh-cw" size={15} />
              <span>Check usage</span>
            </Button>
          </Tooltip>
          <Button variant="primary" className="cd-bar-settings" onClick={() => openSettings()}>
            <Icon name="settings" size={16} />
            <span>Settings</span>
          </Button>
        </div>
      </div>
    </header>
  );
}
