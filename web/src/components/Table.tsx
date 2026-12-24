import { useState, type ReactNode } from "react";
import { Icon } from "../iris/react";

export interface Column<T> {
  id: string;
  label: string;
  render: (row: T) => ReactNode;
  numeric?: boolean;
  /** Makes the heading a button that sorts by this. Null sorts last either way. */
  sortBy?: (row: T) => number | string | null;
  /** Leaves first when the table gets narrow. */
  minor?: boolean;
  /** Its heading is read out but not shown. */
  hidden?: boolean;
}

/** A plain table that keeps its headings in view, sorts on request, and drops minor columns before anything breaks. */
export function Table<T>({ caption, className, columns, rows, rowKey, rowGroup, empty }: {
  caption: string;
  className?: string;
  columns: readonly Column<T>[];
  rows: readonly T[];
  rowKey: (row: T) => string;
  /** Rows of one group stand together, with a stronger line between groups. */
  rowGroup?: (row: T) => string;
  empty?: ReactNode;
}) {
  const [sort, setSort] = useState<{ id: string; down: boolean } | null>(null);
  const by = columns.find((column) => column.id === sort?.id)?.sortBy;
  const sorted = by ? [...rows].sort((a, b) => {
    const x = by(a), y = by(b);
    if (x === null || y === null) return x === y ? 0 : x === null ? 1 : -1;
    const order = typeof x === "number" && typeof y === "number" ? x - y : String(x).localeCompare(String(y));
    return sort!.down ? -order : order;
  }) : rows;
  if (!rows.length) return <>{empty}</>;
  return (
    <div className={`cd-table ${className ?? ""}`}>
      <table>
        <caption className="cd-sr">{caption}</caption>
        <thead>
          <tr>
            {columns.map((column) => (
              <th
                key={column.id} scope="col" data-numeric={column.numeric || undefined} data-minor={column.minor || undefined}
                aria-sort={sort?.id === column.id ? (sort.down ? "descending" : "ascending") : undefined}
              >
                {column.sortBy ? (
                  <button type="button" onClick={() => setSort(sort?.id !== column.id ? { id: column.id, down: Boolean(column.numeric) } : sort.down === Boolean(column.numeric) ? { id: column.id, down: !sort.down } : null)}>
                    {column.label}
                    {sort?.id === column.id ? <Icon name={sort.down ? "arrow-down" : "arrow-up"} size={13} /> : null}
                  </button>
                ) : column.hidden ? <span className="cd-sr">{column.label}</span> : column.label}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {sorted.map((row, index) => (
            <tr key={rowKey(row)} data-group={(!by && rowGroup && index > 0 && rowGroup(row) !== rowGroup(sorted[index - 1]!)) || undefined}>
              {columns.map((column) => (
                <td key={column.id} data-label={column.label} data-col={column.id} data-numeric={column.numeric || undefined} data-minor={column.minor || undefined}>{column.render(row)}</td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}
