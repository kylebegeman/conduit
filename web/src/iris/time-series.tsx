import { useEffect, useId, useRef, useState, type ReactNode } from "react";

export interface TimeSeriesPoint {
  readonly at: number;
  readonly values: Readonly<Record<string, number | null>>;
  /** Series IDs whose line must restart here, for example after a reset. */
  readonly breaks?: readonly string[];
}
export interface TimeSeries {
  readonly id: string;
  readonly label: string;
  readonly tone?: "primary" | "secondary";
}
export interface TimeSeriesChartProps {
  readonly label: string;
  readonly description?: ReactNode;
  readonly points: readonly TimeSeriesPoint[];
  readonly series: readonly TimeSeries[];
  readonly min?: number;
  readonly max?: number;
  readonly formatTime: (at: number) => string;
  readonly formatValue?: (value: number) => string;
  readonly activeIndex?: number;
  readonly onActiveIndexChange?: (index: number) => void;
  readonly empty?: ReactNode;
}
/** Recorded observations only. The host supplies gaps, units, timestamps and cursor state. */
export function TimeSeriesChart({
  label,
  description,
  points,
  series,
  min = 0,
  max = 100,
  formatTime,
  formatValue = (value) => String(value),
  activeIndex,
  onActiveIndexChange,
  empty = "No readings recorded yet.",
}: TimeSeriesChartProps) {
  const id = useId();
  const figure = useRef<HTMLElement>(null);
  const [width, setWidth] = useState(720);
  useEffect(() => {
    const element = figure.current;
    if (!element) return;
    const measure = () => {
      if (element.clientWidth > 0) setWidth(Math.max(240, element.clientWidth));
    };
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);
  const start = points[0]?.at ?? 0;
  const end = points.at(-1)?.at ?? start;
  const bottom = 220,
    top = 16,
    left = 50,
    right = width - 20;
  const range = Number.isFinite(max - min) && max > min ? max - min : 100;
  const lower = Number.isFinite(min) ? min : 0;
  const x = (at: number) =>
    left + ((at - start) / (end - start || 1)) * (right - left);
  const y = (value: number) =>
    bottom - Math.min(1, Math.max(0, (value - lower) / range)) * (bottom - top);
  const paths = series.map((item) => {
    let path = "",
      connected = false;
    for (const point of points) {
      const value = point.values[item.id];
      if (
        !Number.isFinite(point.at) ||
        typeof value !== "number" ||
        !Number.isFinite(value)
      ) {
        connected = false;
        continue;
      }
      if (point.breaks?.includes(item.id)) connected = false;
      const position = `${x(point.at).toFixed(2)},${y(value).toFixed(2)}`;
      path += connected ? `L${position} ` : `M${position} L${position} `;
      connected = true;
    }
    return { ...item, path };
  });
  const hasValues = paths.some((item) => item.path.length > 0);
  const index = Math.max(
    0,
    Math.min(points.length - 1, activeIndex ?? points.length - 1),
  );
  const active = points[index];
  const reading = active
    ? `${formatTime(active.at)}. ${series
        .map((item) => {
          const value = active.values[item.id];
          return `${item.label}: ${typeof value === "number" && Number.isFinite(value) ? formatValue(value) : "Unknown"}`;
        })
        .join(". ")}`
    : "";
  return (
    <figure
      ref={figure}
      className="iris-time-series"
      aria-labelledby={`${id}-label`}
    >
      <figcaption>
        <strong id={`${id}-label`}>{label}</strong>
        {description ? <p id={`${id}-description`}>{description}</p> : null}
      </figcaption>
      {hasValues ? (
        <>
          <ul className="iris-chart-legend" aria-label="Chart series">
            {series.map((item) => (
              <li key={item.id} data-tone={item.tone ?? "primary"}>
                <span aria-hidden="true" />
                {item.label}
              </li>
            ))}
          </ul>
          <svg
            viewBox={`0 0 ${width} 235`}
            role="img"
            aria-labelledby={`${id}-label`}
            aria-describedby={`${id}-reading`}
          >
            {[0, 0.5, 1].map((ratio) => {
              const value = lower + ratio * range;
              return (
                <g key={ratio} className="iris-chart-grid">
                  <line x1={left} x2={right} y1={y(value)} y2={y(value)} />
                  <text x={left - 10} y={y(value) + 4} textAnchor="end">
                    {formatValue(value)}
                  </text>
                </g>
              );
            })}
            {paths.map((item) => (
              <g
                key={item.id}
                className="iris-chart-series"
                data-tone={item.tone ?? "primary"}
              >
                <path d={item.path} />
                {points.length === 1 &&
                typeof points[0]?.values[item.id] === "number" ? (
                  <circle
                    cx={x(start)}
                    cy={y(points[0].values[item.id]!)}
                    r={4}
                  />
                ) : null}
              </g>
            ))}
            {active ? (
              <g className="iris-chart-cursor">
                <line
                  x1={x(active.at)}
                  x2={x(active.at)}
                  y1={top}
                  y2={bottom}
                />
                {series.map((item) => {
                  const value = active.values[item.id];
                  return typeof value === "number" && Number.isFinite(value) ? (
                    <circle
                      key={item.id}
                      cx={x(active.at)}
                      cy={y(value)}
                      r={4}
                    />
                  ) : null;
                })}
              </g>
            ) : null}
          </svg>
          <div className="iris-chart-axis" aria-hidden="true">
            <span>{formatTime(start)}</span>
            <span>{formatTime(end)}</span>
          </div>
          {onActiveIndexChange && points.length > 1 ? (
            <label className="iris-chart-scrubber">
              <span>Inspect readings</span>
              <input
                type="range"
                min={0}
                max={points.length - 1}
                step={1}
                value={index}
                aria-valuetext={reading}
                onChange={(event) =>
                  onActiveIndexChange(Number(event.target.value))
                }
              />
            </label>
          ) : null}
          <p id={`${id}-reading`} className="iris-chart-reading" role="status">
            {reading}
          </p>
        </>
      ) : (
        <p className="iris-chart-empty" role="status">
          {empty}
        </p>
      )}
    </figure>
  );
}

/** A persistent review/save surface. The host owns draft state, actions and persistence. */
export function ChangeBar({
  label = "Changes",
  status,
  actions,
}: {
  label?: string;
  status: ReactNode;
  actions: ReactNode;
}) {
  return (
    <div className="iris-change-bar" role="region" aria-label={label}>
      <div className="iris-change-status" role="status">
        {status}
      </div>
      <div className="iris-change-actions">{actions}</div>
    </div>
  );
}
