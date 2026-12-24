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

  useEffect(() => () => {
    // Focus that has already moved on, such as to the next account in line, stays where it is.
    if (document.activeElement !== document.body) return;
    opener.current?.focus({ preventScroll: true });
    // What opened it may be gone by now. The page itself is the next best place.
    if (document.activeElement === document.body) document.getElementById("cd-main")?.focus({ preventScroll: true });
  }, []);
  useEffect(() => {
    body.current?.scrollTo({ top: 0 });
    const enter = () => {
      const from = document.activeElement;
      if (!opener.current && from instanceof HTMLElement && from !== document.body && !panel.current?.contains(from)) opener.current = from;
      panel.current?.focus({ preventScroll: true });
    };
    // Search keeps the page out of reach until it has faded out, and then hands focus back. The panel takes it from there.
    const search = document.querySelector("dialog[open]");
    if (!search) return enter();
    search.addEventListener("close", enter, { once: true });
    return () => search.removeEventListener("close", enter);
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
