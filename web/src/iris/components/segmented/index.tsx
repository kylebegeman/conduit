import { type ReactNode, useRef, useState, useLayoutEffect, type CSSProperties, Fragment, useId, type KeyboardEvent as ReactKeyboardEvent } from "react";
import { classes } from "../../internal/shared.js";
import { Tooltip } from "../../tooltip.js";

export type SegmentedOption<T extends string> = {
  value: T;
  label: string;
  icon?: ReactNode;
  /** Starts a new group: a divider sits between this option and the one before it. */
  dividerBefore?: boolean;
};

export function SegmentedControl<T extends string>({
  label,
  value,
  options,
  onChange,
  fit = "equal",
  iconOnly = false,
  size = "md",
  className,
}: {
  label: string;
  value: T;
  options: readonly SegmentedOption<T>[];
  onChange: (value: T) => void;
  /** `equal` gives every option the widest one's width; `content` sizes each to its own. */
  fit?: "equal" | "content";
  /** Shows only the icons. Each label stays its button's accessible name and becomes its tooltip. */
  iconOnly?: boolean;
  /** `lg` gives each option a comfortable 44px activation target. */
  size?: "md" | "lg";
  className?: string;
}) {
  // The selected surface slides to the measured option, so options can differ in width
  // and sit in divided groups. Without layout, the selected option fills itself.
  const group = useRef<HTMLDivElement>(null);
  const [thumb, setThumb] = useState<{ x: number; width: number } | null>(null);
  const signature = options
    .map((option) => `${option.value}\u0000${option.label}\u0000${option.dividerBefore ? 1 : 0}`)
    .join("\u0001");
  useLayoutEffect(() => {
    const element = group.current;
    if (!element) return;
    const measure = () => {
      const active = element.querySelector<HTMLElement>('button[aria-pressed="true"]');
      const next = active && active.offsetWidth > 0 ? { x: active.offsetLeft, width: active.offsetWidth } : null;
      setThumb((current) =>
        current?.x === next?.x && current?.width === next?.width ? current : next,
      );
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    element.querySelectorAll("button").forEach((button) => observer.observe(button));
    return () => observer.disconnect();
  }, [value, signature, fit, iconOnly]);
  const divided = options.some((option, index) => index > 0 && option.dividerBefore);
  const track = fit === "content" ? "auto" : "1fr";
  const style: Record<string, string> = {};
  // Dividers take their own narrow columns beside the options' equal or content tracks.
  if (divided)
    style.gridTemplateColumns = options
      .flatMap((option, index) => (index > 0 && option.dividerBefore ? ["auto", track] : [track]))
      .join(" ");
  if (thumb) {
    style["--iris-seg-x"] = `${thumb.x}px`;
    style["--iris-seg-width"] = `${thumb.width}px`;
  }
  return (
    <div
      ref={group}
      className={classes("iris-seg", className)}
      role="group"
      aria-label={label}
      data-size={size === "lg" ? "lg" : undefined}
      data-fit={fit === "content" ? "content" : undefined}
      data-icon-only={iconOnly || undefined}
      data-measured={thumb ? true : undefined}
      style={style as CSSProperties}
    >
      {thumb ? <span className="iris-seg-thumb" aria-hidden="true" /> : null}
      {options.map((option, index) => {
        const hidden = iconOnly && option.icon !== undefined && option.icon !== null;
        const trigger = (
            <button
              type="button"
              aria-pressed={option.value === value}
              onClick={() => onChange(option.value)}
            >
              {option.icon}
              <span className={classes("iris-seg-label", hidden && "iris-sr-only")}>{option.label}</span>
            </button>
        );
        return (
          <Fragment key={option.value}>
            {index > 0 && option.dividerBefore ? <span className="iris-seg-divider" aria-hidden="true" /> : null}
            {hidden ? <Tooltip content={option.label}>{trigger}</Tooltip> : trigger}
          </Fragment>
        );
      })}
    </div>
  );
}

export function PanelTabs({
  label,
  tabs,
  activeId,
  onSelect,
  className,
}: {
  label: string;
  tabs: readonly { id: string; label: string }[];
  activeId: string;
  onSelect: (id: string) => void;
  className?: string;
}) {
  // These are navigation buttons; each host owns panel mounting and focus restoration.
  // Tabs differ in width, so the sliding thumb follows the measured active tab.
  const nav = useRef<HTMLElement>(null);
  const [thumb, setThumb] = useState<{ x: number; width: number } | null>(null);
  const signature = tabs.map((tab) => `${tab.id}\u0000${tab.label}`).join("\u0001");
  useLayoutEffect(() => {
    const element = nav.current;
    if (!element) return;
    const measure = () => {
      const active = element.querySelector<HTMLElement>(':scope > button[aria-current="page"]');
      const next = active && active.offsetWidth > 0 ? { x: active.offsetLeft, width: active.offsetWidth } : null;
      setThumb((current) =>
        current?.x === next?.x && current?.width === next?.width ? current : next,
      );
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    element.querySelectorAll(":scope > button").forEach((button) => observer.observe(button));
    return () => observer.disconnect();
  }, [activeId, signature]);
  return (
    <nav
      ref={nav}
      className={classes("iris-panel-tabs", className)}
      aria-label={label}
      style={thumb ? ({ "--iris-tab-x": `${thumb.x}px`, "--iris-tab-width": `${thumb.width}px` } as CSSProperties) : undefined}
    >
      {thumb ? <span className="iris-panel-tabs-thumb" aria-hidden="true" /> : null}
      {tabs.map((tab) => (
        <button
          type="button"
          key={tab.id}
          aria-current={tab.id === activeId ? "page" : undefined}
          onClick={() => onSelect(tab.id)}
        >
          {tab.label}
        </button>
      ))}
    </nav>
  );
}

export type TabOption<T extends string = string> = {
  value: T;
  label: string;
  /** Decorative; the label names the tab. */
  icon?: ReactNode;
  /** Shown beside the label when above zero, and spoken with it. */
  count?: number;
  /** How the count reads aloud, such as "3 new". Defaults to the number. */
  countLabel?: string;
  disabled?: boolean;
};

export const FOCUSABLE =
  'a[href], button:not(:disabled), input:not(:disabled):not([type="hidden"]), select:not(:disabled), textarea:not(:disabled), summary, iframe, [contenteditable]:not([contenteditable="false"]), [tabindex]:not([tabindex="-1"])';

/**
 * Content that switches in place, as WAI-ARIA tabs. PanelTabs is navigation between panels the
 * host mounts; Tabs owns its tab panels. Arrow keys follow the orientation, Home and End jump
 * to the ends, and activation is automatic unless `activation="manual"`, where Enter or Space
 * selects the focused tab.
 */
export function Tabs<T extends string>({
  label,
  tabs,
  value,
  onChange,
  activation = "automatic",
  orientation = "horizontal",
  keepMounted = false,
  children,
  className,
}: {
  label: string;
  tabs: readonly TabOption<T>[];
  value: T;
  onChange: (value: T) => void;
  activation?: "automatic" | "manual";
  orientation?: "horizontal" | "vertical";
  /** With a render function, keeps every panel mounted and hides the inactive ones. */
  keepMounted?: boolean;
  /** The active panel's content, or a function that renders each tab's panel. Omit it for a tab list alone. */
  children?: ReactNode | ((value: T) => ReactNode);
  className?: string;
}) {
  const id = useId();
  const root = useRef<HTMLDivElement>(null);
  const list = useRef<HTMLDivElement>(null);
  const [thumb, setThumb] = useState<{ x: number; y: number; width: number; height: number } | null>(null);
  const vertical = orientation === "vertical";
  const selected = tabs.findIndex((tab) => tab.value === value && !tab.disabled);
  // Some tab must take Tab focus, even when the value names none of them.
  const stop = selected >= 0 ? selected : tabs.findIndex((tab) => !tab.disabled);
  const signature = tabs.map((tab) => `${tab.value}\u0000${tab.label}\u0000${tab.count ?? ""}`).join("\u0001");
  useLayoutEffect(() => {
    const element = list.current;
    if (!element) return;
    const measure = () => {
      const active = element.querySelector<HTMLElement>(':scope > [role="tab"][aria-selected="true"]');
      const next =
        active && active.offsetWidth > 0
          ? { x: active.offsetLeft, y: active.offsetTop, width: active.offsetWidth, height: active.offsetHeight }
          : null;
      setThumb((current) => (JSON.stringify(current) === JSON.stringify(next) ? current : next));
    };
    measure();
    // A strip too narrow for its tabs scrolls itself, never the page, to keep the selection in view.
    const active = element.querySelector<HTMLElement>(':scope > [role="tab"][aria-selected="true"]');
    if (active && !vertical && element.scrollWidth > element.clientWidth) {
      const pad = 12;
      const end = active.offsetLeft + active.offsetWidth + pad - element.clientWidth;
      if (active.offsetLeft - pad < element.scrollLeft) element.scrollLeft = active.offsetLeft - pad;
      else if (end > element.scrollLeft) element.scrollLeft = end;
    }
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    element.querySelectorAll(':scope > [role="tab"]').forEach((tab) => observer.observe(tab));
    return () => observer.disconnect();
  }, [value, signature, vertical]);
  // A panel takes focus itself only when nothing inside it can.
  useLayoutEffect(() => {
    root.current?.querySelectorAll<HTMLElement>(':scope > [role="tabpanel"]').forEach((panel) => {
      if (panel.querySelector(FOCUSABLE)) panel.removeAttribute("tabindex");
      else panel.tabIndex = 0;
    });
  });
  const onKeyDown = (event: ReactKeyboardEvent<HTMLDivElement>) => {
    const element = list.current;
    const [back, forward] = vertical ? ["ArrowUp", "ArrowDown"] : ["ArrowLeft", "ArrowRight"];
    if (!element || event.altKey || event.ctrlKey || event.metaKey) return;
    if (![back, forward, "Home", "End"].includes(event.key)) return;
    const enabled = [...element.querySelectorAll<HTMLButtonElement>(':scope > [role="tab"]:not(:disabled)')];
    if (!enabled.length) return;
    event.preventDefault();
    const current = Math.max(0, enabled.indexOf(event.target as HTMLButtonElement));
    const rtl = !vertical && (element.ownerDocument.defaultView ?? window).getComputedStyle(element).direction === "rtl";
    const step = event.key === (rtl ? forward : back) ? -1 : 1;
    const next =
      event.key === "Home" ? 0 : event.key === "End" ? enabled.length - 1 : (current + step + enabled.length) % enabled.length;
    const tab = enabled[next];
    tab?.focus();
    const option = tabs.find((item) => item.value === tab?.dataset.value);
    if (activation === "automatic" && option) onChange(option.value);
  };
  const render = typeof children === "function" ? (children as (value: T) => ReactNode) : null;
  const panels = children !== undefined && children !== null && children !== false;
  const each = Boolean(render && keepMounted);
  const tabId = (index: number) => `${id}-tab-${index}`;
  const panelId = (index?: number) => (index === undefined ? `${id}-panel` : `${id}-panel-${index}`);
  return (
    <div ref={root} className={classes("iris-tabs", className)} data-orientation={orientation}>
      <div
        ref={list}
        role="tablist"
        aria-label={label}
        aria-orientation={vertical ? "vertical" : undefined}
        className="iris-tab-list"
        onKeyDown={onKeyDown}
        style={
          thumb
            ? ({
                "--iris-tab-x": `${thumb.x}px`,
                "--iris-tab-y": `${thumb.y}px`,
                "--iris-tab-width": `${thumb.width}px`,
                "--iris-tab-height": `${thumb.height}px`,
              } as CSSProperties)
            : undefined
        }
      >
        {thumb ? <span className="iris-tab-thumb" aria-hidden="true" /> : null}
        {tabs.map((tab, index) => (
          <button
            key={tab.value}
            type="button"
            role="tab"
            id={tabId(index)}
            aria-selected={index === selected}
            aria-controls={panels ? panelId(each ? index : undefined) : undefined}
            tabIndex={index === stop ? 0 : -1}
            disabled={tab.disabled}
            data-value={tab.value}
            onClick={() => onChange(tab.value)}
          >
            {tab.icon ? (
              <span className="iris-tab-icon" aria-hidden="true">
                {tab.icon}
              </span>
            ) : null}
            <span>{tab.label}</span>
            {tab.count && tab.count > 0 ? (
              <>
                <span className="iris-tab-count" aria-hidden="true">
                  {tab.count}
                </span>
                <span className="iris-sr-only">, {tab.countLabel ?? tab.count}</span>
              </>
            ) : null}
          </button>
        ))}
      </div>
      {each
        ? tabs.map((tab, index) => (
            <div
              key={tab.value}
              role="tabpanel"
              id={panelId(index)}
              aria-labelledby={tabId(index)}
              className="iris-tab-panel"
              hidden={index !== selected}
            >
              {render?.(tab.value)}
            </div>
          ))
        : panels ? (
            <div
              key={value}
              role="tabpanel"
              id={panelId()}
              aria-labelledby={selected >= 0 ? tabId(selected) : undefined}
              className="iris-tab-panel"
            >
              {render ? render(value) : (children as ReactNode)}
            </div>
          ) : null}
    </div>
  );
}
