import { type ButtonHTMLAttributes, type MouseEvent, type Ref } from "react";
import { Spinner } from "../../loading.js";
import { classes } from "../../internal/shared.js";

/** A press, Enter, Space or a form's implicit submission on a pending button does nothing. */
const refuse = (event: MouseEvent<HTMLButtonElement>) => {
  event.preventDefault();
  event.stopPropagation();
};

export function Button({
  pending,
  pendingLabel,
  children,
  disabled,
  buttonRef,
  variant = "default",
  size,
  className,
  type = "button",
  onClick,
  ...props
}: ButtonHTMLAttributes<HTMLButtonElement> & {
  /**
   * The button's work is under way. It keeps focus and stays in the Tab order, reads as
   * unavailable and busy, and ignores activation until the work settles. `disabled` still
   * removes it from use entirely.
   */
  pending?: boolean;
  /** Read in place of the children while pending, such as "Saving". */
  pendingLabel?: string;
  buttonRef?: Ref<HTMLButtonElement>;
  variant?: "default" | "primary" | "outline" | "danger" | "link";
  size?: "sm";
}) {
  const canPend = pending !== undefined || pendingLabel !== undefined;
  return (
    <button
      type={type}
      ref={buttonRef}
      className={classes(
        "iris-btn",
        variant !== "default" && `iris-${variant}`,
        size && `iris-${size}`,
        className,
      )}
      {...props}
      // Native disabled would drop focus to the page mid-work, so pending refuses activation here.
      disabled={disabled}
      aria-disabled={pending ? true : props["aria-disabled"]}
      onClick={pending ? refuse : onClick}
      aria-busy={pending || undefined}
      data-can-pend={canPend || undefined}
      data-pending={pending || undefined}
    >
      {canPend ? (
        <>
          <span className="iris-btn-spinner" aria-hidden="true">
            <Spinner />
          </span>
          <span
            className="iris-btn-labels"
            data-pending-label={pendingLabel ? true : undefined}
          >
            <span
              className="iris-btn-content"
              aria-hidden={pending && pendingLabel ? true : undefined}
            >
              {children}
            </span>
            {pendingLabel ? (
              <span className="iris-btn-pending-label" aria-hidden={!pending}>
                {pendingLabel}
              </span>
            ) : null}
          </span>
        </>
      ) : (
        children
      )}
    </button>
  );
}

export function IconButton({
  label,
  size,
  className,
  ...props
}: Omit<ButtonHTMLAttributes<HTMLButtonElement>, "aria-label"> & {
  label: string;
  size?: "sm";
}) {
  return (
    <button
      type="button"
      aria-label={label}
      className={classes("iris-icon-btn", size && `iris-${size}`, className)}
      {...props}
    />
  );
}
