import { isCompositionKey } from "./internal/composition.js";
import {
  cloneElement, useEffect, useId, useRef, useState,
  type HTMLAttributes, type ReactElement,
} from "react";
import { useAnchoredPopup } from "./anchored-popup.js";

/** The child must render one focusable element and forward ordinary ARIA attributes. */
export interface TooltipProps {
  content: string;
  children: ReactElement<HTMLAttributes<HTMLElement> & { label?: string }>;
  /** A visual shortcut hint. Bind the shortcut in the host. */
  shortcut?: string;
  hoverDelay?: number;
  disabled?: boolean;
  /**
   * The side the tooltip prefers. It takes the other side only when this one has no room.
   * Use `"bottom"` for tools under a heading, so their help never covers the heading.
   */
  placement?: "top" | "bottom";
}

/** True when an element shows keyboard focus. Engines without `:focus-visible` count all focus. */
function showsKeyboardFocus(element: Element) {
  try { return element.matches(":focus-visible"); } catch { return true; }
}

/**
 * Supplementary text only. Interactive or required content belongs in a Popover. It opens on
 * delayed hover and on keyboard focus, never on a press or a touch, and stays hidden while its
 * trigger's own popup is open (`aria-expanded`).
 */
export function Tooltip({ content, children, shortcut, hoverDelay = 350, disabled = false, placement = "top" }: TooltipProps) {
  const id = useId(), anchor = useRef<HTMLSpanElement>(null), popup = useRef<HTMLSpanElement>(null);
  const [open, setOpen] = useState(false);
  const hovered = useRef(false), popupHovered = useRef(false), focused = useRef(false);
  const [suppressed, setSuppressed] = useState(false);
  const popupBounds = useRef<DOMRect | undefined>(undefined);
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
  // A trigger whose menu or dialog is open has that popup to read; help would cover it.
  const triggerExpanded = children.props["aria-expanded"] === true || children.props["aria-expanded"] === "true";
  const off = disabled || children.props.hidden === true || triggerExpanded || !content;
  const cancel = () => { clearTimeout(timer.current); timer.current = undefined; };
  const show = () => { cancel(); if (!off && !suppressed) setOpen(true); };
  const dismiss = () => { cancel(); setOpen(false); };
  const reset = () => { if (!hovered.current && !popupHovered.current && !focused.current) setSuppressed(false); };
  const leave = () => {
    cancel();
    // Leave a short bridge across the positioning gap so text remains pointer-reachable.
    timer.current = setTimeout(() => {
      if (!hovered.current && !popupHovered.current && !focused.current) { setOpen(false); reset(); }
    }, 120);
  };
  const expanded = open && !off;
  useAnchoredPopup(anchor, popup, expanded, { side: placement, align: "center", anchorChild: true, edge: 12, gap: 7 });
  useEffect(() => () => cancel(), []);
  useEffect(() => {
    if (off) { popupHovered.current = false; dismiss(); reset(); }
  }, [off]);
  useEffect(() => {
    if (!expanded && !suppressed) return;
    const document = anchor.current?.ownerDocument;
    const escape = (event: KeyboardEvent) => {
      if (!expanded || event.key !== "Escape" || isCompositionKey(event)) return;
      setSuppressed(true); dismiss();
      // Escape belongs to whatever holds focus. The tooltip keeps it only from its own trigger
      // or a page with nothing focused; an editor or caution its trigger just opened gets it.
      const NodeType = document?.defaultView?.Node;
      const target = NodeType && event.target instanceof NodeType ? event.target : null;
      if (!target || target === document || target === document?.body || target === document?.documentElement
        || anchor.current?.contains(target)) { event.preventDefault(); event.stopPropagation(); }
    };
    // Supplementary text must stay hoverable without intercepting controls beneath it.
    const pointerMove = (event: PointerEvent) => {
      if (event.pointerType === "touch" || (!expanded && !popupHovered.current)) return;
      if (expanded) popupBounds.current = popup.current?.getBoundingClientRect();
      const rect = popupBounds.current;
      const inside = Boolean(rect && event.clientX >= rect.left && event.clientX < rect.right
        && event.clientY >= rect.top && event.clientY < rect.bottom);
      if (inside === popupHovered.current) return;
      popupHovered.current = inside;
      if (inside) cancel(); else leave();
    };
    const outsidePointer = (event: PointerEvent) => {
      if (!expanded || anchor.current?.contains(event.target as Node)) return;
      popupHovered.current = false; setSuppressed(true); dismiss(); reset();
    };
    // Capture also handles a pointer-open tooltip when focus is somewhere else.
    document?.addEventListener("keydown", escape, true);
    document?.addEventListener("pointermove", pointerMove, true);
    document?.addEventListener("pointerdown", outsidePointer, true);
    return () => {
      document?.removeEventListener("keydown", escape, true);
      document?.removeEventListener("pointermove", pointerMove, true);
      document?.removeEventListener("pointerdown", outsidePointer, true);
    };
  }, [expanded, suppressed]);
  const existingDescription = children.props["aria-describedby"];
  const triggerName = children.props["aria-label"] ?? children.props.label;
  const description = expanded && content !== triggerName ? id : undefined;
  const describedBy = [...new Set([...(existingDescription?.split(/\s+/).filter(Boolean) ?? []), ...(description ? [description] : [])])].join(" ") || undefined;
  return <>
    <span className="iris-tooltip-anchor" ref={anchor}
      onFocus={event => {
        focused.current = true;
        // A press, a tap or a script returning focus after one asks for no help.
        if (!event.defaultPrevented && showsKeyboardFocus(event.target)) show();
      }}
      onBlur={() => { focused.current = false; if (!hovered.current && !popupHovered.current) { dismiss(); reset(); } }}
      onPointerEnter={event => {
        if (event.defaultPrevented || event.pointerType === "touch") return;
        hovered.current = true; cancel();
        if (!suppressed) timer.current = setTimeout(show, Math.max(0, hoverDelay));
      }}
      onPointerLeave={() => { hovered.current = false; leave(); }}
      onPointerDown={event => { if (event.pointerType === "touch") { setSuppressed(true); dismiss(); } }}>
      {cloneElement(children, { "aria-describedby": describedBy })}
    </span>
    <span id={id} ref={popup} role="tooltip" className="iris-tooltip-popup" popover="manual" hidden={!expanded}>
      <span>{content}</span>{shortcut ? <kbd>{shortcut}</kbd> : null}
    </span>
  </>;
}
