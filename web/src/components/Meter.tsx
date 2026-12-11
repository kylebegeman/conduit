import { formatPercent, shownPercent } from "../format";
import { LOW_PERCENT } from "../model";

/**
 * A compact allowance reading for table cells: a short bar and its figure.
 * `used` is always the percent used; `showRemaining` decides which side is drawn.
 * A null reading draws a dashed track and the word Unknown, never an empty bar.
 */
export function Meter({
  used,
  showRemaining,
  plain = false,
  series = "weekly",
}: {
  used: number | null | undefined;
  showRemaining: boolean;
  /** Which window this reading is: weekly takes the accent, the 5-hour window takes ember. */
  series?: "weekly" | "session";
  /** Draw the bar without a warning color, for figures where a low value is not a problem. */
  plain?: boolean;
}) {
  const value = shownPercent(used, showRemaining);
  const remaining = shownPercent(used, true);
  const tone =
    plain || remaining === null ? undefined : remaining <= 0 ? "empty" : remaining <= LOW_PERCENT ? "low" : undefined;
  return (
    <span className="cd-meter" data-tone={tone} data-series={series} data-unknown={value === null || undefined}>
      <span className="cd-meter-track" aria-hidden="true">
        {value === null ? null : <span className="cd-meter-fill" style={{ transform: `scaleX(${value / 100})` }} />}
      </span>
      <span className="cd-meter-value">{formatPercent(value)}</span>
    </span>
  );
}
