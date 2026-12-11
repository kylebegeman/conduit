import type { ReactNode } from "react";
import { useMediaQuery } from "../iris/react";

/** True when a table would be too cramped and a tab should draw compact rows instead. */
export function useNarrow(): boolean {
  return useMediaQuery("(width < 700px)");
}

/**
 * The phone form of a table: each item is two short lines instead of a column of labels.
 * Line one says what it is and its state; line two carries the figures.
 */
export function RowList<T>({
  label,
  rows,
  rowKey,
  empty,
  children,
}: {
  label: string;
  rows: readonly T[];
  rowKey: (row: T) => string;
  empty: ReactNode;
  children: (row: T) => ReactNode;
}) {
  if (rows.length === 0) return <>{empty}</>;
  return (
    <ul className="cd-rows" aria-label={label}>
      {rows.map((row) => (
        <li key={rowKey(row)} className="cd-row">
          {children(row)}
        </li>
      ))}
    </ul>
  );
}

/** One line of a row: what leads on the left, what trails on the right. */
export function RowLine({ start, end }: { start: ReactNode; end?: ReactNode }) {
  return (
    <div className="cd-row-line">
      <div className="cd-row-start">{start}</div>
      {end ? <div className="cd-row-end">{end}</div> : null}
    </div>
  );
}

/** A small labelled figure, such as "Weekly 38%". */
export function Figure({ label, children }: { label: string; children: ReactNode }) {
  return (
    <span className="cd-figure">
      {label} <b>{children}</b>
    </span>
  );
}
