import { type ReactNode, type KeyboardEventHandler, useRef, useId, useState, useLayoutEffect } from "react";
import { FOCUSABLE } from "../segmented/index.js";
import { afterMotion, classes } from "../../internal/shared.js";
import { IconButton } from "../actions/index.js";
import { Icon } from "../../icons.js";
import { useMediaQuery } from "../../hooks/use-media-query.js";

/** Iris presents every dialog as a bottom sheet at this width and narrower, unless `sheetBelow` says otherwise. */
const SHEET_MAX_WIDTH = 640;

export function Dialog({
  open,
  title,
  description,
  marker,
  actions,
  children,
  toolbar,
  footer,
  size = "md",
  closeLabel = "Close dialog",
  onClose,
  onAfterClose,
  onKeyDown,
  sheetBelow,
  className,
}: {
  open: boolean;
  title: string;
  description?: ReactNode;
  /** Decorative, before the title, such as the color dot of what the dialog acts for. */
  marker?: ReactNode;
  /** Beside the close button, such as a chip that names the dialog's state. */
  actions?: ReactNode;
  children: ReactNode;
  /** Controls that stay put above the scrolling body, such as a search field. A body that is one Tabs already keeps its tab list in place. */
  toolbar?: ReactNode;
  /** Actions, right-aligned below the body. They stay in view while the body scrolls. */
  footer?: ReactNode;
  /** Width: sm 420px, md 560px, lg 760px, xl 960px. Full uses the available viewport for document viewing and editing. On a phone every size is a keyboard-aware sheet. */
  size?: "sm" | "md" | "lg" | "xl" | "full";
  closeLabel?: string;
  onClose: () => void;
  /** Called after the exit and native focus return; the host can now release its subject. */
  onAfterClose?: () => void;
  /** Keys pressed anywhere in the dialog, such as a shortcut for its main action. */
  onKeyDown?: KeyboardEventHandler<HTMLDialogElement>;
  /**
   * Present the dialog as a keyboard-aware bottom sheet in windows narrower than this many CSS
   * pixels, such as an app's own phone breakpoint. Leave it out for Iris's 640px and narrower;
   * 0 keeps it a centered card at every width.
   */
  sheetBelow?: number;
  className?: string;
}) {
  const ref = useRef<HTMLDialogElement>(null);
  const id = useId();
  const requestingClose = useRef(false);
  const requestClose = () => {
    if (!open || requestingClose.current) return;
    // Coalesce synchronous requests before React commits the host's decision.
    // A host that keeps the dialog open can receive the next user action.
    requestingClose.current = true;
    try {
      onClose();
    } finally {
      queueMicrotask(() => { requestingClose.current = false; });
    }
  };
  const afterClose = useRef(onAfterClose);
  afterClose.current = onAfterClose;
  // Closing plays the exit first; the native close then returns focus to the opener. Keep the
  // Dialog mounted with open={false} rather than unmounting it, or there is nothing to animate.
  const [shown, setShown] = useState(open);
  if (open && !shown) setShown(true);
  const closing = shown && !open;
  const sheet = useMediaQuery(sheetBelow === undefined ? undefined : `(width < ${sheetBelow}px)`);
  useLayoutEffect(() => {
    if (!open) return;
    const dialog = ref.current;
    const viewport = window.visualViewport;
    if (!dialog || !viewport) return;
    const fit = () => {
      // Read the window here rather than the rendered state: a resize can reach this listener
      // before the media query's change re-renders the dialog.
      const phone = sheetBelow === undefined ? window.innerWidth <= SHEET_MAX_WIDTH : window.innerWidth < sheetBelow;
      dialog.style.maxHeight = `${Math.max(80, phone ? viewport.height - 24 : size === "full" ? viewport.height - 32 : Math.min(860, viewport.height * .92))}px`;
      // Fixed modal positioning already follows Safari's viewport panning. Subtracting
      // offsetTop again hides the footer when Safari also shrinks innerHeight.
      const keyboardInset = phone ? Math.max(0, window.innerHeight - viewport.height) : 0;
      const layoutHeight = Math.max(window.innerHeight, document.documentElement.clientHeight);
      const keyboardOpen = phone && layoutHeight - viewport.height > 80;
      // Safari's form accessory can overlap the visual viewport boundary. Keep footer buttons clear.
      const keyboardClearance = keyboardOpen ? 16 : 0;
      dialog.style.setProperty("--iris-dialog-keyboard-inset", `${keyboardInset + keyboardClearance}px`);
    };
    fit(); viewport.addEventListener("resize", fit); viewport.addEventListener("scroll", fit);
    return () => { viewport.removeEventListener("resize", fit); viewport.removeEventListener("scroll", fit); dialog.style.removeProperty("max-height"); dialog.style.removeProperty("--iris-dialog-keyboard-inset"); };
  }, [open, size, sheetBelow]);
  useLayoutEffect(() => {
    const dialog = ref.current;
    if (!dialog) return;
    if (open) {
      requestingClose.current = false;
      const reopened = dialog.open;
      if (reopened && !dialog.inert) return;
      dialog.inert = false;
      if (!reopened) dialog.showModal?.();
      // The browser initially focuses the first control, usually the close button.
      // On entry or exit reversal, prefer the first marked control that accepts focus.
      const focusFirst = (selector: string) => {
        for (const control of dialog.querySelectorAll<HTMLElement>(selector)) {
          if (control.matches(":disabled") || control.closest("[hidden], [inert]")) continue;
          control.focus();
          if (control.matches(":focus")) return true;
        }
        return false;
      };
      if (!focusFirst("[data-autofocus]") && reopened && !dialog.matches(":focus-within")) {
        focusFirst(FOCUSABLE);
      }
      return;
    }
    if (!shown) return;
    const finish = () => {
      if (dialog.open) dialog.close?.();
      setShown(false);
      afterClose.current?.();
    };
    // Inert while it leaves, so a second press cannot act on what is going away.
    dialog.inert = true;
    return dialog.open ? afterMotion([dialog], finish) : finish();
  }, [open, shown]);
  return (
    <dialog
      ref={ref}
      className={classes("iris-dialog", className)}
      data-size={size}
      data-sheet={sheetBelow === undefined ? undefined : String(sheet)}
      data-state={closing ? "closing" : undefined}
      aria-labelledby={id}
      aria-describedby={description ? `${id}-description` : undefined}
      onCancel={(event) => {
        // The browser cancels only the topmost modal, but React bubbles that event through
        // the dialogs that contain it. Leave a nested dialog's Escape to the nested dialog.
        if (event.target !== event.currentTarget) return;
        event.preventDefault();
        requestClose();
      }}
      onClose={(event) => {
        // Controlled closing completes through onAfterClose. Late native events must
        // also leave a reopened dialog alone.
        if (event.target === event.currentTarget && !event.currentTarget.open) requestClose();
      }}
      onKeyDown={onKeyDown}
    >
      <div className="iris-dialog-head">
        {marker ? (
          <span className="iris-dialog-marker" aria-hidden="true">
            {marker}
          </span>
        ) : null}
        <div className="iris-dialog-title">
          <h2 id={id}>{title}</h2>
          {description ? (
            <p id={`${id}-description`} className="iris-sub">
              {description}
            </p>
          ) : null}
        </div>
        {actions ? <div className="iris-dialog-actions">{actions}</div> : null}
        <IconButton label={closeLabel} onClick={requestClose}>
          <Icon name="x" size={18} />
        </IconButton>
      </div>
      {toolbar ? <div className="iris-dialog-toolbar">{toolbar}</div> : null}
      <div className="iris-dialog-body">{children}</div>
      {footer ? <div className="iris-dialog-foot">{footer}</div> : null}
    </dialog>
  );
}
