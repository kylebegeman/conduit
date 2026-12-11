import {
  useEffect,
  useId,
  useRef,
  useState,
  type CSSProperties,
  type ReactNode,
} from "react";
import { Button, Icon } from "./react.js";

/** A responsive composition grid. Data and breakpoints specific to a product stay with its host. */
export function DashboardGrid({
  children,
  layout = "cards",
  className = "",
}: {
  children: ReactNode;
  layout?: "metrics" | "cards" | "split";
  className?: string;
}) {
  return (
    <div className={`iris-dashboard-grid ${className}`} data-layout={layout}>
      {children}
    </div>
  );
}

/** Capacity is a measurement, not task progress. Null means unknown, never zero. */
export function CapacityMeter({
  label,
  value,
  max = 100,
  description,
  valueLabel,
  tone = "accent",
  className = "",
}: {
  label: string;
  value: number | null;
  max?: number;
  description?: ReactNode;
  valueLabel?: string;
  tone?: "accent" | "ok" | "warn" | "danger";
  className?: string;
}) {
  const id = useId();
  const total = Number.isFinite(max) && max > 0 ? max : 100;
  const current =
    value !== null && Number.isFinite(value)
      ? Math.min(total, Math.max(0, value))
      : null;
  const text =
    valueLabel ??
    (current === null ? "Unknown" : `${Math.round((current / total) * 100)}%`);
  return (
    <div
      className={`iris-capacity ${className}`}
      data-tone={tone}
      data-unknown={current === null || undefined}
    >
      <div className="iris-capacity-head">
        <span id={`${id}-label`}>{label}</span>
        <strong>{text}</strong>
      </div>
      {current === null ? (
        <div className="iris-capacity-track" aria-labelledby={`${id}-label`}>
          <span className="iris-sr-only">Unknown</span>
        </div>
      ) : (
        <>
          <meter className="iris-capacity-native iris-sr-only" min={0} max={total} value={current}
            aria-labelledby={`${id}-label`} aria-valuetext={text}
            aria-describedby={description ? `${id}-description` : undefined} />
          <div className="iris-capacity-track" aria-hidden="true">
            <span className="iris-capacity-fill" style={{ transform: `scaleX(${current / total})` }} />
          </div>
        </>
      )}
      {description ? (
        <span id={`${id}-description`} className="iris-capacity-description">
          {description}
        </span>
      ) : null}
    </div>
  );
}

export interface DataColumn<T> {
  id: string;
  label: string;
  render: (row: T) => ReactNode;
  numeric?: boolean;
  sortable?: boolean;
}
export interface DataSort {
  column: string;
  direction: "ascending" | "descending";
}
export interface DataTableProps<T> {
  caption: string;
  columns: readonly DataColumn<T>[];
  rows: readonly T[];
  rowKey: (row: T) => string;
  sort?: DataSort;
  onSort?: (sort: DataSort) => void;
  loading?: boolean;
  loadingLabel?: string;
  empty?: ReactNode;
  density?: "comfortable" | "compact";
  responsive?: "scroll" | "stack";
  /** Stack at this container width in pixels or narrower. Defaults to 600. */
  stackBelow?: number;
  className?: string;
}
/** Semantic table. The host owns fetching, sorting and row actions; this is never a grid. */
export function DataTable<T>({
  caption,
  columns,
  rows,
  rowKey,
  sort,
  onSort,
  loading = false,
  loadingLabel = "Loading…",
  empty = "No items to show.",
  density,
  responsive = "scroll",
  stackBelow,
  className = "",
}: DataTableProps<T>) {
  const id = useId(),
    scroll = useRef<HTMLDivElement>(null);
  const [overflow, setOverflow] = useState(false);
  const [stacked, setStacked] = useState(false);
  const breakpoint = stackBelow !== undefined && Number.isFinite(stackBelow) && stackBelow > 0 ? stackBelow : 600;
  useEffect(() => {
    const element = scroll.current;
    if (!element) return;
    const measure = () => {
      setOverflow(element.scrollWidth > element.clientWidth + 1);
      if (stackBelow !== undefined) setStacked(responsive === "stack" && element.clientWidth <= breakpoint);
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    if (element.firstElementChild) observer.observe(element.firstElementChild);
    return () => observer.disconnect();
  }, [rows, columns, responsive, breakpoint, stackBelow]);
  return (
    <div
      ref={scroll}
      className={`iris-table-scroll ${className}`}
      data-responsive={responsive}
      data-stack-below={stackBelow === undefined ? undefined : breakpoint}
      data-stacked={stackBelow === undefined ? undefined : String(stacked)}
      role={overflow ? "region" : undefined}
      tabIndex={overflow ? 0 : undefined}
      aria-labelledby={overflow ? id : undefined}
    >
      <table
        className="iris-data-table"
        role={responsive === "stack" ? "table" : undefined}
        data-density={density}
        aria-busy={loading || undefined}
      >
        <caption id={id}>{caption}</caption>
        <thead role={responsive === "stack" ? "rowgroup" : undefined}>
          <tr role={responsive === "stack" ? "row" : undefined}>
            {columns.map((column, columnIndex) => (
              <th
                key={column.id}
                scope="col"
                id={`${id}-${columnIndex}`}
                role={responsive === "stack" ? "columnheader" : undefined}
                data-sortable={column.sortable && onSort ? true : undefined}
                data-numeric={column.numeric || undefined}
                aria-sort={
                  column.sortable
                    ? sort?.column === column.id
                      ? sort.direction
                      : "none"
                    : undefined
                }
              >
                {column.sortable && onSort ? (
                  <button
                    type="button"
                    onClick={() =>
                      onSort({
                        column: column.id,
                        direction:
                          sort?.column === column.id &&
                          sort.direction === "ascending"
                            ? "descending"
                            : "ascending",
                      })
                    }
                  >
                    {column.label}
                    <Icon
                      name={
                        sort?.column === column.id &&
                        sort.direction === "descending"
                          ? "arrow-down"
                          : "arrow-up"
                      }
                      size={14}
                    />
                  </button>
                ) : (
                  column.label
                )}
              </th>
            ))}
          </tr>
        </thead>
        <tbody role={responsive === "stack" ? "rowgroup" : undefined}>
          {loading && rows.length === 0 ? (
            <tr role={responsive === "stack" ? "row" : undefined}>
              <td colSpan={Math.max(1, columns.length)} role={responsive === "stack" ? "cell" : undefined}>
                <span role="status">{loadingLabel}</span>
              </td>
            </tr>
          ) : rows.length === 0 ? (
            <tr role={responsive === "stack" ? "row" : undefined}>
              <td colSpan={Math.max(1, columns.length)} role={responsive === "stack" ? "cell" : undefined}>
                <div className="iris-table-empty" role="status">
                  {empty}
                </div>
              </td>
            </tr>
          ) : (
            rows.map((row) => (
              <tr key={rowKey(row)} role={responsive === "stack" ? "row" : undefined}>
                {columns.map((column, columnIndex) => (
                  <td
                    key={column.id}
                    role={responsive === "stack" ? "cell" : undefined}
                    headers={`${id}-${columnIndex}`}
                    data-numeric={column.numeric || undefined}
                  >
                    {responsive === "stack" ? (
                      <>
                        <span className="iris-table-cell-label" aria-hidden="true">{column.label}</span>
                        <div className="iris-table-cell-value">{column.render(row)}</div>
                      </>
                    ) : column.render(row)}
                  </td>
                ))}
              </tr>
            ))
          )}
        </tbody>
      </table>
    </div>
  );
}

export interface EventListItem {
  id: string;
  title: ReactNode;
  description?: ReactNode;
  meta?: ReactNode;
  marker?: ReactNode;
  actions?: ReactNode;
}
/** A chronological list with host-owned timestamps and meaning, including an explicit empty state. */
export function EventList({
  label,
  items,
  empty = "No activity yet.",
}: {
  label: string;
  items: readonly EventListItem[];
  empty?: ReactNode;
}) {
  return items.length ? (
    <ol className="iris-event-list" aria-label={label}>
      {items.map((item) => (
        <li key={item.id}>
          {item.marker ? (
            <span className="iris-event-marker" aria-hidden="true">
              {item.marker}
            </span>
          ) : null}
          <div className="iris-event-content">
            <strong>{item.title}</strong>
            {item.description ? <p>{item.description}</p> : null}
            {item.meta ? <small>{item.meta}</small> : null}
          </div>
          {item.actions ? (
            <div className="iris-event-actions">{item.actions}</div>
          ) : null}
        </li>
      ))}
    </ol>
  ) : (
    <p className="iris-event-empty" role="status">
      {empty}
    </p>
  );
}

/** A named copyable command or value. The host performs clipboard access and reports its result. */
export function CopyBlock({
  label,
  value,
  onCopy,
  pending = false,
  copied = false,
}: {
  label: string;
  value: string;
  onCopy: () => void;
  pending?: boolean;
  copied?: boolean;
}) {
  const id = useId();
  return (
    <div className="iris-copy-block">
      <div className="iris-copy-head">
        <span id={id}>{label}</span>
        <Button
          size="sm"
          disabled={pending}
          aria-label={`${copied ? "Copied" : "Copy"} ${label}`}
          onClick={onCopy}
        >
          <Icon name={copied ? "check" : "copy"} size={14} />
          {pending ? "Copying…" : copied ? "Copied" : "Copy"}
        </Button>
      </div>
      <pre tabIndex={0} aria-labelledby={id}>
        <code>{value}</code>
      </pre>
    </div>
  );
}
