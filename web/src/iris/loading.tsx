import { type CSSProperties, type HTMLAttributes, type ReactNode } from "react";
import { classes } from "./internal/shared.js";

/** Omit label inside a region that already announces its loading state. */
export function Spinner({
  label,
  className = "",
}: {
  label?: string;
  className?: string;
}) {
  return (
    <span
      className={classes("iris-spinner", className)}
      role={label ? "status" : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
    />
  );
}

/** Decorative, layout-preserving placeholder. Put a single announcement on LoadingRegion. */
export function Skeleton({
  width = "100%",
  height = "1em",
  lines = 1,
  className,
  style,
  ...props
}: Omit<HTMLAttributes<HTMLDivElement>, "children"> & {
  width?: CSSProperties["width"];
  height?: CSSProperties["height"];
  lines?: number;
}) {
  const count = Math.min(
    30,
    Math.max(1, Math.floor(Number.isFinite(lines) ? lines : 1)),
  );
  return (
    <div
      {...props}
      aria-hidden="true"
      className={classes("iris-skeleton", className)}
      style={{ width, ...style }}
    >
      {Array.from({ length: count }, (_, i) => (
        <span key={i} style={{ height }} />
      ))}
    </div>
  );
}

/** Initial load replaces content; refresh retains it. The announcement sits outside aria-busy. */
export function LoadingRegion({
  label,
  busy,
  hasContent = false,
  loadingLabel = "Loading…",
  refreshingLabel = "Refreshing…",
  placeholder,
  children,
  className,
}: {
  label: string;
  busy: boolean;
  hasContent?: boolean;
  loadingLabel?: string;
  refreshingLabel?: string;
  placeholder?: ReactNode;
  children: ReactNode;
  className?: string;
}) {
  return (
    <div className={classes("iris-loading", className)}>
      <div
        role="region"
        aria-label={label}
        aria-busy={busy}
        data-refreshing={(busy && hasContent) || undefined}
      >
        {busy && !hasContent
          ? (placeholder ?? <Skeleton lines={3} />)
          : children}
      </div>
      <span className="iris-loading-status" role="status" aria-atomic="true">
        {busy ? (
          <>
            <Spinner />
            {hasContent ? refreshingLabel : loadingLabel}
          </>
        ) : null}
      </span>
    </div>
  );
}
