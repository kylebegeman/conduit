import { type Tone, classes } from "../../internal/shared.js";
import { type ReactNode, type HTMLAttributes } from "react";
import { Icon } from "../../icons.js";

export function Badge({
  tone,
  children,
}: {
  tone?: Tone | "accent";
  children: ReactNode;
}) {
  return (
    <span className={classes("iris-chip", tone && `iris-${tone}`)}>
      {children}
    </span>
  );
}

export function Notice({
  tone = "info",
  icon,
  action,
  children,
  role,
  className,
}: {
  tone?: Tone;
  /** Decorative leading icon; the text carries the message. */
  icon?: ReactNode;
  action?: ReactNode;
  children: ReactNode;
  role?: "status" | "alert";
  className?: string;
}) {
  return (
    <div className={classes("iris-note", `iris-${tone}`, className)} role={role}>
      {icon ? <span className="iris-note-icon" aria-hidden="true">{icon}</span> : null}
      <div>{children}</div>
      {action ? <span className="iris-note-action">{action}</span> : null}
    </div>
  );
}

export function EmptyState({
  title,
  icon,
  heading: Heading = "h2",
  role,
  children,
  action,
  className,
}: {
  title: string;
  /** Decorative icon shown in a soft circle above the title. */
  icon?: ReactNode;
  heading?: "h1" | "h2" | "h3";
  role?: "status";
  children?: ReactNode;
  action?: ReactNode;
  className?: string;
}) {
  return (
    <div className={classes("iris-empty", className)} role={role}>
      {icon ? <span className="iris-art" aria-hidden="true">{icon}</span> : null}
      <Heading>{title}</Heading>
      {children ? <p>{children}</p> : null}
      {action}
    </div>
  );
}

export type ReadStatusProps = {
  /** Controlled by the host's persistent object. Rendering never marks an item read. */
  readonly unread: boolean;
  readonly variant?: "badge" | "dot";
  /** Hide a repeated cue when the containing row already announces its read state. */
  readonly decorative?: boolean;
  readonly className?: string;
};

/** A stable dot slot or a grouped envelope and word, with both read states explicit. */
export function ReadStatus({ unread, variant = "badge", decorative = false, className }: ReadStatusProps) {
  const label = unread ? "Unread" : "Read";
  return (
    <span
      className={classes("iris-read-status", className)}
      data-variant={variant}
      data-unread={unread}
      aria-hidden={decorative ? true : undefined}
    >
      {variant === "dot" ? (
        <>
          {unread ? <span className="iris-read-dot" aria-hidden="true" /> : null}
          {!decorative ? <span className="iris-sr-only">{label}</span> : null}
        </>
      ) : (
        <><Icon name={unread ? "mail" : "mail-open"} size={13} /><span>{label}</span></>
      )}
    </span>
  );
}

export function StatusIndicator({
  state,
  children,
  detail,
  ...props
}: HTMLAttributes<HTMLSpanElement> & {
  state: "ready" | "working" | "warning" | "error" | "disabled" | "checking";
  detail?: string;
}) {
  return (
    <span
      {...props}
      className={classes("iris-status-indicator", props.className)}
      data-state={state}
      title={detail}
    >
      <span className="iris-status-light" aria-hidden="true" />
      {children}
    </span>
  );
}
