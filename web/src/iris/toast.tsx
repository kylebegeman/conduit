import { isCompositionKey } from "./internal/composition.js";
import {
  useCallback,
  useLayoutEffect,
  type ReactNode,
  useEffect,
  useRef,
  useState,
  type RefObject,
} from "react";
import { createPortal } from "react-dom";
import { Icon } from "./icons.js";

export const DEFAULT_VISIBLE_TOASTS = 3;

export type ToastOptions = {
  readonly message: string;
  readonly description?: string;
  /** Controlled rich feedback; the host owns any embedded interactions. */
  readonly content?: ReactNode;
  readonly actions?: ReactNode;
  readonly icon?: ReactNode;
  readonly contentRole?: "status" | "alert";
  readonly tone?: "neutral" | "ok" | "warn" | "danger";
  readonly action?: {
    readonly label: string;
    readonly onAction: () => void | Promise<void>;
  };
  readonly duration?: number | null;
};
export type ToastItem = ToastOptions & { readonly id: string };

/** Host-owned queue. Actions and explicit null durations remain until dismissed. */
export function useToast() {
  const [items, setItems] = useState<readonly ToastItem[]>([]);
  const sequence = useRef(0);
  const show = useCallback((options: ToastOptions) => {
    const id = `toast-${++sequence.current}`;
    setItems((old) => [...old, { ...options, id }]);
    return id;
  }, []);
  const dismiss = useCallback(
    (id: string) => setItems((old) => old.filter((item) => item.id !== id)),
    [],
  );
  const clear = useCallback(() => setItems([]), []);
  return { items, show, dismiss, clear };
}

export type ToastRegionProps = {
  readonly items: readonly ToastItem[];
  readonly onDismiss: (id: string) => void;
  readonly placement?: "bottom-end" | "bottom-center" | "inline";
  /** Working-surface slot used when no modal owns an inline failure panel. */
  readonly container?: RefObject<HTMLElement | null>;
  readonly label?: string;
  readonly focusReturn?: RefObject<HTMLElement | null>;
  readonly onOverflow?: () => void;
  readonly onActionError?: (error: unknown) => void;
  readonly className?: string;
  readonly paused?: boolean;
  readonly maxVisible?: number;
  readonly pausedIds?: ReadonlySet<string>;
};

/** Three visible cards, oldest first so the newest is nearest the window edge. */
export function ToastRegion({
  items,
  onDismiss,
  placement = "bottom-end",
  container,
  label = "Notifications",
  focusReturn,
  onOverflow,
  onActionError,
  className = "",
  paused = false,
  maxVisible = DEFAULT_VISIBLE_TOASTS,
  pausedIds,
}: ToastRegionProps) {
  const region = useRef<HTMLElement>(null);
  const host = useRef<HTMLDivElement | null>(null);
  const themeRoot = useRef<HTMLElement | null>(null);
  const [portal, setPortal] = useState<HTMLElement | null>(null);
  useLayoutEffect(() => {
    const inline = region.current;
    const document = inline?.ownerDocument;
    if (!inline || !document) return;
    // One host for the region's lifetime. Effect re-runs (a StrictMode development remount,
    // an Activity reveal, a new placement) re-attach it, so the portal never targets a removed host.
    const mount = host.current?.ownerDocument === document ? host.current : document.createElement("div");
    if (mount !== host.current) {
      mount.className = "iris-theme";
      mount.style.display = "contents";
      mount.dataset.irisToastHost = "";
      host.current = mount;
    }
    // Read the appearance from the region's own place while it still renders there.
    if (!mount.contains(inline)) themeRoot.current = inline.closest<HTMLElement>(".iris-theme") ?? document.documentElement;
    const theme = themeRoot.current ?? document.documentElement;
    let order: HTMLDialogElement[] = [];
    let boundaries: Element[] = [];
    let layout: ResizeObserver | null = null;
    const place = (changes: MutationRecord[] = []) => {
      for (const change of changes) {
        if (change.attributeName !== "open" || !(change.target instanceof document.defaultView!.HTMLDialogElement)) continue;
        const dialog = change.target;
        order = order.filter(value => value !== dialog);
        if (dialog.open && !mount.contains(dialog)) order.push(dialog);
      }
      for (const attribute of ["data-theme", "data-palette", "data-font"]) {
        const value = theme.closest(`[${attribute}]`)?.getAttribute(attribute);
        if (value === null || value === undefined) { if (mount.hasAttribute(attribute)) mount.removeAttribute(attribute); }
        else if (mount.getAttribute(attribute) !== value) mount.setAttribute(attribute, value);
      }
      const dialogs = Array.from(document.querySelectorAll<HTMLDialogElement>("dialog[open]")).filter(dialog => !mount.contains(dialog));
      order = order.filter(dialog => dialogs.includes(dialog));
      for (const dialog of dialogs) if (!order.includes(dialog)) order.push(dialog);
      const focused = document.activeElement && !mount.contains(document.activeElement)
        ? document.activeElement.closest<HTMLDialogElement>("dialog[open]") : null;
      const host = focused ?? order.at(-1) ?? document.querySelector<HTMLElement>('[data-notification-center][aria-hidden="false"]') ?? container?.current ?? document.body;
      const body = placement === "inline" && host.matches("dialog") ? host.querySelector<HTMLElement>(":scope > .iris-dialog-body") : null;
      if (mount.parentElement !== host || body && mount.nextSibling !== body) host.insertBefore(mount, body);
      const footer = host.matches("dialog") ? host.querySelector<HTMLElement>(":scope > .iris-dialog-foot, :scope > footer") : null;
      const header = host.matches("dialog") ? host.querySelector<HTMLElement>(":scope > .iris-dialog-head, :scope > header") : null;
      const element = region.current;
      if (element) {
        if (footer && placement !== "inline") {
          // Keep the floating stack inside the modal body, above its submit/cancel
          // controls. Absolute placement follows sheets and dialog animations too.
          element.style.position = "absolute";
          element.style.bottom = `${footer.offsetHeight + 12}px`;
          element.style.maxHeight = `${Math.max(44, Math.min(420, (document.defaultView?.innerHeight ?? host.clientHeight) / 2 - 16, host.clientHeight - footer.offsetHeight - (header?.offsetHeight ?? 0) - 24))}px`;
          element.style.width = "min(370px, calc(100% - 32px))";
          element.style.left = element.dataset.placement === "bottom-center" ? "50%" : "auto";
          element.style.right = element.dataset.placement === "bottom-center" ? "auto" : "16px";
        } else {
          for (const property of ["position", "bottom", "max-height", "width", "left", "right"]) element.style.removeProperty(property);
        }
      }
      const next = [document.documentElement, host, ...(footer ? [footer] : []), ...(header ? [header] : [])];
      if (layout && (next.length !== boundaries.length || next.some((node, index) => node !== boundaries[index]))) {
        layout.disconnect(); boundaries = next;
        for (const node of boundaries) layout.observe(node);
      }
    };
    const Resize = document.defaultView?.ResizeObserver;
    layout = Resize ? new Resize(() => place()) : null;
    place(); setPortal(mount);
    const focused = () => place();
    document.addEventListener("focusin", focused);
    const Observer = document.defaultView?.MutationObserver;
    const observer = Observer ? new Observer(place) : null;
    observer?.observe(document.body, { subtree: true, childList: true, attributes: true, attributeFilter: ["open", "aria-hidden", "data-theme", "data-palette", "data-font"] });
    observer?.observe(document.documentElement, { attributes: true, attributeFilter: ["data-theme", "data-palette", "data-font"] });
    return () => { document.removeEventListener("focusin", focused); observer?.disconnect(); layout?.disconnect(); mount.remove(); };
  }, [placement, container]);
  useEffect(() => {
    const document = region.current?.ownerDocument;
    if (!document) return;
    const scroll = (x: number, y: number, delta: number) => {
      const element = region.current, rect = element?.getBoundingClientRect();
      if (!element || !rect || x < rect.left || x >= rect.right || y < rect.top || y >= rect.bottom) return false;
      const before = element.scrollTop;
      element.scrollTop += delta;
      return element.scrollTop !== before;
    };
    const wheel = (event: WheelEvent) => {
      if (event.ctrlKey) return; // Preserve trackpad pinch and browser zoom.
      const delta = event.deltaY * (event.deltaMode === 1 ? 16 : event.deltaMode === 2 ? region.current?.clientHeight ?? 1 : 1);
      if (scroll(event.clientX, event.clientY, delta)) event.preventDefault();
    };
    let touch: { id: number; x: number; y: number } | undefined;
    const start = (event: TouchEvent) => {
      const first = event.touches.length === 1 ? event.touches[0] : undefined;
      const rect = region.current?.getBoundingClientRect();
      touch = first && rect && first.clientX >= rect.left && first.clientX < rect.right && first.clientY >= rect.top && first.clientY < rect.bottom
        ? { id: first.identifier, x: first.clientX, y: first.clientY } : undefined;
    };
    const move = (event: TouchEvent) => {
      const next = Array.from(event.touches).find(value => value.identifier === touch?.id);
      if (!next || !touch) return;
      if (scroll(touch.x, touch.y, touch.y - next.clientY)) event.preventDefault();
      touch.y = next.clientY;
    };
    const end = () => { touch = undefined; };
    document.addEventListener("wheel", wheel, {capture: true, passive: false});
    document.addEventListener("touchstart", start, {capture: true, passive: true});
    document.addEventListener("touchmove", move, {capture: true, passive: false});
    document.addEventListener("touchend", end, true);
    document.addEventListener("touchcancel", end, true);
    return () => {
      document.removeEventListener("wheel", wheel, true);
      document.removeEventListener("touchstart", start, true);
      document.removeEventListener("touchmove", move, true);
      document.removeEventListener("touchend", end, true);
      document.removeEventListener("touchcancel", end, true);
    };
  }, []);
  const seen = useRef(new Set<string>());
  const [focusedId, setFocusedId] = useState<string | null>(null);
  const [announcement, setAnnouncement] = useState({
    polite: "",
    assertive: "",
    key: 0,
  });
  useEffect(() => {
    const added = items.filter((item) => !seen.current.has(item.id) && item.content === undefined);
    seen.current = new Set(items.map((item) => item.id));
    if (!added.length) return;
    const words = (danger: boolean) =>
      added
        .filter((item) => (item.tone === "danger") === danger)
        .map((item) =>
          [item.message, item.description].filter(Boolean).join(" "),
        )
        .join(" ");
    setAnnouncement((old) => ({
      polite: words(false),
      assertive: words(true),
      key: old.key + 1,
    }));
  }, [items]);
  const dismiss = (id: string) => {
    const card = Array.from(
      region.current?.querySelectorAll<HTMLElement>("[data-toast-id]") ?? [],
    ).find((node) => node.dataset.toastId === id);
    if (card?.contains(document.activeElement)) {
      const next = Array.from(
        region.current?.querySelectorAll<HTMLButtonElement>(
          ".iris-toast button",
        ) ?? [],
      ).find((button) => !card.contains(button));
      const dialog = region.current?.closest<HTMLElement>("dialog[open], [data-notification-center]");
      const target = !dialog || dialog.contains(focusReturn?.current ?? null) ? focusReturn?.current :
        Array.from(dialog.querySelectorAll<HTMLElement>('button:not([disabled]), [tabindex="0"]')).find(node => !region.current?.contains(node)) ?? dialog;
      (next ?? target ?? region.current)?.focus();
    }
    onDismiss(id);
  };
  const limit = Number.isFinite(maxVisible) ? Math.max(1, Math.floor(maxVisible)) : DEFAULT_VISIBLE_TOASTS;
  const available = items.filter(item => !pausedIds?.has(item.id));
  const visibleIds = available.slice(-limit).map((item) => item.id);
  if (
    focusedId &&
    available.some((item) => item.id === focusedId) &&
    !visibleIds.includes(focusedId)
  ) {
    visibleIds.splice(0, 1, focusedId);
  }
  const element = (
    <section
      onFocusCapture={(event) =>
        setFocusedId(
          (event.target as HTMLElement).closest<HTMLElement>("[data-toast-id]")
            ?.dataset.toastId ?? null,
        )
      }
      onBlurCapture={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget))
          setFocusedId(null);
      }}
      ref={region}
      tabIndex={-1}
      className={`iris-toast-region ${className}`}
      data-placement={placement}
      hidden={placement === "inline" && available.length === 0}
      aria-label={label}
    >
      <div aria-live="polite" aria-atomic="true" className="iris-sr-only">
        {announcement.polite ? (
          <span key={announcement.key}>{announcement.polite}</span>
        ) : null}
      </div>
      <div aria-live="assertive" aria-atomic="true" className="iris-sr-only">
        {announcement.assertive ? (
          <span key={announcement.key}>{announcement.assertive}</span>
        ) : null}
      </div>
      {!paused && available.length > limit && onOverflow ? (
        <button
          type="button"
          className="iris-btn iris-sm iris-toast-overflow"
          onClick={onOverflow}
        >
          View {available.length - limit} more
        </button>
      ) : null}
      {items.map((item) => (
        <ToastCard
          key={item.id}
          item={item}
          visible={!paused && visibleIds.includes(item.id)}
          dismiss={dismiss}
          onActionError={onActionError}
        />
      ))}
    </section>
  );
  return portal ? createPortal(element, portal) : element;
}

function ToastCard({
  item,
  visible,
  dismiss,
  onActionError,
}: {
  readonly item: ToastItem;
  readonly visible: boolean;
  readonly dismiss: (id: string) => void;
  readonly onActionError?: (error: unknown) => void;
}) {
  const card = useRef<HTMLElement>(null);
  const [hovered, setHovered] = useState(false);
  const [focused, setFocused] = useState(false);
  const [pending, setPending] = useState(false);
  const [failure, setFailure] = useState("");
  const [hidden, setHidden] = useState(
    () =>
      typeof document !== "undefined" && document.visibilityState === "hidden",
  );
  useEffect(() => {
    const document = card.current?.ownerDocument;
    if (!visible || !document) { setHovered(false); return; }
    // Match the tooltip contract: text remains hoverable without absorbing clicks.
    const move = (event: PointerEvent) => {
      if (event.pointerType === "touch") return;
      const rect = card.current?.getBoundingClientRect(), clip = card.current?.closest(".iris-toast-region")?.getBoundingClientRect();
      setHovered(Boolean(rect && clip && event.clientX >= Math.max(rect.left, clip.left) && event.clientX < Math.min(rect.right, clip.right)
        && event.clientY >= Math.max(rect.top, clip.top) && event.clientY < Math.min(rect.bottom, clip.bottom)));
    };
    const leave = (event: PointerEvent) => { if (!event.relatedTarget) setHovered(false); };
    document.addEventListener("pointermove", move, true);
    document.addEventListener("pointerout", leave, true);
    return () => { document.removeEventListener("pointermove", move, true); document.removeEventListener("pointerout", leave, true); };
  }, [visible]);
  const remaining = useRef(item.duration ?? 5000);
  const locked = useRef(false);
  const latestDismiss = useRef(dismiss);
  latestDismiss.current = dismiss;
  useEffect(() => {
    const change = () => setHidden(document.visibilityState === "hidden");
    document.addEventListener("visibilitychange", change);
    return () => document.removeEventListener("visibilitychange", change);
  }, []);
  // Restart only for new content. Effect re-runs (an Activity reveal, a StrictMode development
  // remount) keep the remaining time and any failure text.
  const content = [item.id, item.message, item.description, item.tone, item.duration] as const;
  const shown = useRef<readonly unknown[]>(content);
  useEffect(() => {
    if (content.every((value, index) => Object.is(value, shown.current[index]))) return;
    shown.current = content;
    remaining.current = item.duration ?? 5000;
    setFailure("");
  }, [item.id, item.message, item.description, item.tone, item.duration]);
  useEffect(() => {
    if (
      !visible ||
      hovered ||
      focused ||
      hidden ||
      item.action || item.actions ||
      item.duration === null
    )
      return;
    const started = Date.now();
    const timer = window.setTimeout(
      () => latestDismiss.current(item.id),
      Math.max(0, remaining.current),
    );
    return () => {
      window.clearTimeout(timer);
      remaining.current = Math.max(
        0,
        remaining.current - (Date.now() - started),
      );
    };
  }, [visible, hovered, focused, hidden, item.id, item.message, item.description, item.tone, item.action, item.actions, item.duration]);
  // Keep queued cards mounted to retain their remaining time, but out of the tab order.
  if (!visible) return null;
  const tone = item.tone ?? "neutral";
  return (
    <article
      ref={card}
      className="iris-toast"
      data-tone={tone}
      data-toast-id={item.id}
      aria-label={item.message}
      onKeyDown={event => {
        if (event.key === "Escape" && !isCompositionKey(event.nativeEvent) && !pending) {
          event.preventDefault(); event.stopPropagation(); dismiss(item.id);
        }
      }}
      onFocus={() => setFocused(true)}
      onBlur={(event) => {
        if (!event.currentTarget.contains(event.relatedTarget))
          setFocused(false);
      }}
    >
      <span className="iris-toast-icon" aria-hidden="true">
        {item.icon ?? <Icon
          name={
            tone === "ok"
              ? "check"
              : tone === "danger" || tone === "warn"
                ? "triangle-alert"
                : "info"
          }
          size={16}
        />}
      </span>
      <div className="iris-toast-body">
        <div
          className="iris-toast-copy"
          title={[item.message, item.description].filter(Boolean).join(" ")}
        >
          {item.content !== undefined ? <div className="iris-toast-message" role={item.contentRole} aria-live={item.contentRole ? undefined : "polite"} aria-atomic="true">{item.content}</div> : <p className="iris-toast-message">{item.message}</p>}
          {item.description ? (
            <p className="iris-toast-description">{item.description}</p>
          ) : null}
        </div>
        {item.actions ? <div className="iris-toast-actions">{item.actions}</div> : null}
        {item.action ? (
          <button
            type="button"
            className="iris-btn iris-sm iris-toast-action"
            disabled={pending}
            onClick={async () => {
              if (locked.current) return;
              locked.current = true;
              setPending(true);
              setFailure("");
              try {
                await item.action!.onAction();
                latestDismiss.current(item.id);
              } catch (error) {
                setFailure("This action could not finish. Try again.");
                onActionError?.(error);
              } finally {
                locked.current = false;
                setPending(false);
              }
            }}
          >
            {pending ? "Working…" : item.action.label}
          </button>
        ) : null}
        {failure ? (
          <p className="iris-toast-description" role="alert">
            {failure}
          </p>
        ) : null}
      </div>
      <button
        type="button"
        className="iris-icon-btn iris-sm"
        aria-label={`Dismiss notification: ${item.message}`}
        disabled={pending}
        onClick={() => dismiss(item.id)}
      >
        <Icon name="x" size={15} />
      </button>
    </article>
  );
}
