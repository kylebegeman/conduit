import { useId, type CSSProperties, type ReactNode } from "react";
import { tagColor, type TagColor } from "./spectrum.js";

/** A decorative spectrum marker. The surrounding content supplies its meaning. */
export function IconTile({
  color,
  children,
  size = "md",
}: {
  color?: TagColor;
  children: ReactNode;
  size?: "sm" | "md" | "lg";
}) {
  return (
    <span
      aria-hidden="true"
      className="iris-icon-tile"
      data-size={size}
      style={
        {
          "--iris-tile-color": `var(--iris-tag-${tagColor(color)})`,
        } as CSSProperties
      }
    >
      {children}
    </span>
  );
}
/** One native, fully clickable selection row. Never put interactive children inside its label. */
export function PickerRow({
  title,
  description,
  meta,
  marker,
  badge,
  checked,
  onCheckedChange,
  disabled = false,
}: {
  title: string;
  description?: ReactNode;
  meta?: ReactNode;
  marker?: ReactNode;
  badge?: ReactNode;
  checked: boolean;
  onCheckedChange: (checked: boolean) => void;
  disabled?: boolean;
}) {
  const id = useId();
  return (
    <label
      className="iris-picker-row"
      data-selected={checked || undefined}
      data-disabled={disabled || undefined}
    >
      <input
        type="checkbox"
        checked={checked}
        disabled={disabled}
        onChange={(event) => onCheckedChange(event.currentTarget.checked)}
        aria-labelledby={`${id}-title`}
        aria-describedby={description || meta ? `${id}-detail` : undefined}
      />
      <span className="iris-picker-check" aria-hidden="true">
        ✓
      </span>
      {marker}
      <span className="iris-picker-content">
        <strong id={`${id}-title`}>{title}</strong>
        <span id={`${id}-detail`}>
          {meta ? <small>{meta}</small> : null}
          {description ? (
            <span className="iris-picker-preview">{description}</span>
          ) : null}
        </span>
      </span>
      {badge ? <span className="iris-picker-badge">{badge}</span> : null}
    </label>
  );
}
/** A labelled metric with a host-owned value. Supply onClick only when it navigates or acts. */
export function MetricCard({
  label,
  value,
  description,
  marker,
  onClick,
  selected,
  variant = "card",
  size,
  disabled = false,
}: {
  label: string;
  value: ReactNode;
  description?: string;
  marker?: ReactNode;
  onClick?: () => void;
  selected?: boolean;
  variant?: "card" | "plain";
  size?: "sm";
  disabled?: boolean;
}) {
  const content = (
    <>
      <span className="iris-metric-top">
        {marker}
        <span>{label}</span>
      </span>
      <strong className="iris-metric-value">{value}</strong>
      {description ? (
        <span className="iris-metric-description">{description}</span>
      ) : null}
    </>
  );
  if (!onClick) return <div className="iris-metric-card" data-variant={variant} data-size={size}>{content}</div>;
  return (
    <button
      type="button"
      className="iris-metric-card"
      data-variant={variant}
      data-size={size}
      aria-pressed={selected}
      disabled={disabled}
      onClick={onClick}
    >
      {content}
    </button>
  );
}
/** A padded, labelled content surface. The host chooses its heading level and actions. */
export function SectionCard({
  title,
  description,
  marker,
  actions,
  children,
  heading = "h2",
  variant = "card",
  className = "",
}: {
  title: ReactNode;
  description?: ReactNode;
  marker?: ReactNode;
  actions?: ReactNode;
  children: ReactNode;
  heading?: "h2" | "h3" | "h4";
  variant?: "card" | "plain";
  className?: string;
}) {
  const id = useId(),
    Heading = heading;
  return (
    <section aria-labelledby={id} className={`iris-section-card ${className}`} data-variant={variant}>
      <header className="iris-section-card-head">
        {marker}
        <div>
          <Heading id={id}>{title}</Heading>
          {description ? <p>{description}</p> : null}
        </div>
        {actions ? (
          <div className="iris-section-card-actions">{actions}</div>
        ) : null}
      </header>
      <div className="iris-section-card-body">{children}</div>
    </section>
  );
}
