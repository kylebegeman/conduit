import { isCompositionKey } from "./internal/composition.js";
import {
  useId,
  type CSSProperties,
  type HTMLAttributes,
  type InputHTMLAttributes,
  type ReactNode,
  type Ref,
} from "react";
import { Button, IconButton } from "./react.js";
import { Icon } from "./icons.js";

/** Three balanced slots; consumers place navigation and responsive actions in each slot. */
export function ApplicationBar({
  start,
  center,
  end,
  className = "",
  compactCenter = true,
  ...rest
}: HTMLAttributes<HTMLElement> & {
  compactCenter?: boolean;
  start: ReactNode;
  center?: ReactNode;
  end: ReactNode;
}) {
  return (
    <header {...rest} className={`iris-application-bar ${className}`} data-compact-center={compactCenter ? undefined : "hidden"}>
      <div className="iris-application-start">{start}</div>
      {center}
      <div className="iris-application-end">{end}</div>
    </header>
  );
}
/** Controlled search. No decorative icons; an optional trailing slot holds real actions. */
export function SearchField({
  label,
  actions,
  inputRef,
  className = "",
  onKeyDown,
  onClear,
  ...input
}: Omit<InputHTMLAttributes<HTMLInputElement>, "className"> & {
  label: string;
  actions?: ReactNode;
  inputRef?: Ref<HTMLInputElement>;
  className?: string;
  onClear?: () => void;
}) {
  const id = useId();
  return (
    <div className={`iris-search-field ${className}`}>
      <input
        {...input}
        id={input.id ?? id}
        ref={inputRef}
        type="search"
        aria-label={label}
        onKeyDown={(event) => {
          onKeyDown?.(event);
          if (
            !event.defaultPrevented &&
            event.key === "Escape" &&
            !isCompositionKey(event.nativeEvent)
          ) {
            event.preventDefault();
            event.stopPropagation();
            if (event.currentTarget.value && onClear) onClear();
            else event.currentTarget.blur();
          }
        }}
      />
      {actions ? <span className="iris-search-actions">{actions}</span> : null}
    </div>
  );
}
export function PaneHeader({
  title,
  description,
  marker,
  leading,
  actions,
  children,
  className = "",
  heading: Heading = "h1",
  ...rest
}: Omit<HTMLAttributes<HTMLElement>, "title"> & {
  title?: ReactNode;
  description?: ReactNode;
  marker?: ReactNode;
  leading?: ReactNode;
  actions?: ReactNode;
  heading?: "h1" | "h2" | "h3";
}) {
  return (
    <header {...rest} className={`iris-pane-header ${className}`}>
      {children ?? (
        <>
          {leading ? <div className="iris-pane-leading">{leading}</div> : null}
          {marker ? (
            <span className="iris-pane-marker" aria-hidden="true">
              {marker}
            </span>
          ) : null}
          <div className="iris-pane-copy">
            <Heading>{title}</Heading>
            {description ? <p>{description}</p> : null}
          </div>
          {actions ? <div className="iris-pane-actions">{actions}</div> : null}
        </>
      )}
    </header>
  );
}
export function FilterBar({
  label = "Filters",
  align = "center",
  children,
  actions,
  className = "",
  ...rest
}: HTMLAttributes<HTMLDivElement> & { label?: string; actions?: ReactNode; align?: "center" | "end" }) {
  return (
    <div
      {...rest}
      className={`iris-filter-bar ${className}`}
      data-align={align}
      role="group"
      aria-label={label}
    >
      <div className="iris-filter-controls">{children}</div>
      {actions ? <div className="iris-filter-actions">{actions}</div> : null}
    </div>
  );
}
export function SelectionTray({
  title = "Selected items",
  count,
  announceCount = true,
  children,
  actions,
  onClear,
  disabled = false,
  className = "",
}: {
  title?: string;
  count: number;
  /** The host can announce selection through its own persistent status region. */
  announceCount?: boolean;
  children: ReactNode;
  actions?: ReactNode;
  onClear?: () => void;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <section className={`iris-selection-tray ${className}`} aria-label={title}>
      <div className="iris-selection-head">
        <strong>{title}</strong>
        <span role={announceCount ? "status" : undefined}>{count} selected</span>
        {onClear ? (
          <Button size="sm" disabled={disabled} onClick={onClear}>
            Clear selection
          </Button>
        ) : null}
      </div>
      <div className="iris-selection-items">{children}</div>
      {actions}
    </section>
  );
}
export type FileListItem = {
  id: string;
  label: string;
  href?: string;
  /** Primary open/preview action. Takes precedence over href. */
  onOpen?: () => void;
  /** Host-owned row actions, disabled together with the list. */
  actions?: ReactNode;
  description?: ReactNode;
  onRemove?: () => void;
};
export function FileList({
  files,
  label = "Files",
  disabled = false,
  className = "",
}: {
  files: readonly FileListItem[];
  label?: string;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <ul className={`iris-file-list ${className}`} aria-label={label}>
      {files.map((file) => (
        <li key={file.id}>
          <Icon name="file-text" size={16} />
          <div>
            {file.onOpen ? (
              <button type="button" className="iris-file-open" disabled={disabled} onClick={file.onOpen}>{file.label}</button>
            ) : file.href ? (
              <a href={file.href}>{file.label}</a>
            ) : (
              <span>{file.label}</span>
            )}
            {file.description ? <small>{file.description}</small> : null}
          </div>
          {file.actions ? <fieldset className="iris-file-actions" aria-label={`Actions for ${file.label}`} disabled={disabled}>{file.actions}</fieldset> : null}
          {file.onRemove ? (
            <IconButton
              size="sm"
              label={`Remove ${file.label}`}
              disabled={disabled}
              onClick={file.onRemove}
            >
              <Icon name="x" size={15} />
            </IconButton>
          ) : null}
        </li>
      ))}
    </ul>
  );
}
export function StatusDot({
  tone,
  hue,
  pulse = false,
  className = "",
}: {
  tone?: "accent" | "ok" | "warn" | "danger" | "note";
  hue?: string;
  pulse?: boolean;
  className?: string;
}) {
  return (
    <span
      className={`iris-dot ${tone ? `iris-${tone}` : ""} ${pulse ? "iris-pulse" : ""} ${className}`}
      style={hue ? { background: hue } : undefined}
      aria-hidden="true"
    />
  );
}
export function StatusLabel({
  tone,
  word,
  reason,
  pulse,
  hue,
  className = "",
}: {
  tone?: "accent" | "ok" | "warn" | "danger";
  word: string;
  reason?: string;
  pulse?: boolean;
  hue?: string;
  className?: string;
}) {
  return (
    <span className={`iris-status ${className}`} data-tone={tone}>
      <StatusDot tone={tone} hue={hue} pulse={pulse} />
      <span>
        <b>{word}</b>
        {reason ? ` · ${reason}` : ""}
      </span>
    </span>
  );
}
export function DescriptionList({
  children,
  className = "",
  ...rest
}: HTMLAttributes<HTMLDListElement>) {
  return (
    <dl {...rest} className={`iris-description-list ${className}`}>
      {children}
    </dl>
  );
}
export function Progress({
  label,
  value,
  max = 100,
  className = "",
}: {
  label: string;
  value: number;
  max?: number;
  className?: string;
}) {
  const total = Number.isFinite(max) && max > 0 ? max : 100;
  const current = Number.isFinite(value)
    ? Math.min(total, Math.max(0, value))
    : 0;
  return (
    <div
      className={`iris-progress ${className}`}
      role="progressbar"
      aria-label={label}
      aria-valuemin={0}
      aria-valuemax={total}
      aria-valuenow={Math.round(current)}
    >
      <span
        style={
          { "--iris-progress": `${(current / total) * 100}%` } as CSSProperties
        }
      />
    </div>
  );
}
