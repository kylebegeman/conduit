import { useEffect, useRef, type ReactNode } from "react";
import { Icon, IconButton } from "../iris/react";
import { useConduitData } from "../store";

/**
 * The panel beside the page. It leaves the page usable, so it is not modal: Escape and Back
 * close it, and focus returns to whatever opened it. On a phone it fills the screen.
 */
export function SidePanel({ title, note, lead, resetKey, children }: {
  title: string;
  note?: ReactNode;
  lead?: ReactNode;
  /** Changes when the panel shows something else, so the new thing is read out from its top. */
  resetKey: string;
  children: ReactNode;
}) {
  const { closePanel } = useConduitData();
  const panel = useRef<HTMLElement>(null);
  const body = useRef<HTMLDivElement>(null);
  const opener = useRef<HTMLElement | null>(null);

  useEffect(() => {
    if (document.activeElement instanceof HTMLElement && document.activeElement !== document.body) opener.current = document.activeElement;
    return () => {
      // The row may have been redrawn since. Its twin carries the same label.
      const back = opener.current;
      if (back?.isConnected) back.focus({ preventScroll: true });
      else document.getElementById("cd-main")?.focus({ preventScroll: true });
    };
  }, []);
  useEffect(() => {
    body.current?.scrollTo({ top: 0 });
    panel.current?.focus({ preventScroll: true });
  }, [resetKey]);
  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      // A dialog, a menu or a field being edited takes Escape first.
      if (document.querySelector("dialog[open], [popover]:popover-open:not(.iris-toast-region)")) return;
      event.preventDefault();
      closePanel();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [closePanel]);

  return (
    <aside ref={panel} className="cd-panel" data-entering="" role="dialog" aria-labelledby="cd-panel-title" tabIndex={-1}>
      <header className="cd-panel-head">
        {lead}
        <div>
          <h2 id="cd-panel-title">{title}</h2>
          {note ? <p>{note}</p> : null}
        </div>
        <IconButton label="Close" onClick={closePanel}><Icon name="x" size={18} /></IconButton>
      </header>
      <div className="cd-panel-body" ref={body}>{children}</div>
    </aside>
  );
}
