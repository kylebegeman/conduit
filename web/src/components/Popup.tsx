import { useCallback, useEffect, useId, useRef, useState, type ReactNode } from "react";
import { useAnchoredPopup } from "../iris/anchored-popup";

/**
 * A small window that belongs to the button that opens it. It closes on Escape, on a press
 * elsewhere and when focus leaves, and hands focus back to its button.
 */
export function Popup({ label, className, trigger, children }: {
  label: string;
  className?: string;
  trigger: (props: { ref: (node: HTMLButtonElement | null) => void; "aria-haspopup": "dialog"; "aria-expanded": boolean; "aria-controls"?: string; onClick: () => void }) => ReactNode;
  children: (close: () => void) => ReactNode;
}) {
  const id = useId();
  const anchor = useRef<HTMLButtonElement | null>(null);
  const popup = useRef<HTMLDivElement | null>(null);
  const [open, setOpen] = useState(false);
  useAnchoredPopup(anchor, popup, open);
  const close = useCallback(() => {
    // A choice goes dead while it is carried out, and the browser then drops focus on the body.
    const { activeElement } = document;
    if (activeElement === document.body || popup.current?.contains(activeElement)) anchor.current?.focus();
    setOpen(false);
  }, []);
  useEffect(() => {
    if (!open) return;
    const chosen = popup.current?.querySelector<HTMLElement>('[aria-pressed="true"]') ?? popup.current?.querySelector<HTMLElement>("button, input");
    chosen?.focus({ preventScroll: true });
    chosen?.scrollIntoView?.({ block: "nearest" });
    const outside = (event: PointerEvent) => {
      const target = event.target as Node;
      if (!anchor.current?.contains(target) && !popup.current?.contains(target)) setOpen(false);
    };
    document.addEventListener("pointerdown", outside);
    return () => document.removeEventListener("pointerdown", outside);
  }, [open]);
  return (
    <>
      {trigger({
        ref: (node) => { anchor.current = node; }, "aria-haspopup": "dialog", "aria-expanded": open,
        "aria-controls": open ? id : undefined, onClick: () => setOpen((value) => !value),
      })}
      <div
        ref={popup} id={id} role="dialog" aria-label={label} popover="manual" hidden={!open} className={`cd-popup ${className ?? ""}`}
        onKeyDown={(event) => {
          if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            close();
          }
        }}
        onBlur={(event) => {
          const next = event.relatedTarget as Node | null;
          if (next && !event.currentTarget.contains(next) && next !== anchor.current) setOpen(false);
        }}
      >
        {open ? children(close) : null}
      </div>
    </>
  );
}
