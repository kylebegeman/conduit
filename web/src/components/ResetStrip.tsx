import { useEffect, useRef, useState } from "react";
import { accountShortName, formatWhen, plural } from "../format";
import { likelyUnused } from "../headline";
import { gatherMarks, isResting } from "../line";
import type { PoolCell } from "../model";
import { useConduit } from "../store";
import type { Provider } from "../types";
import { ProviderDisc } from "./Identity";

const DAY = 86_400_000;
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });
/** Room one label needs, in pixels. */
const LABEL = 128;

interface Coming { cell: PoolCell; at: number; provider: Provider; back: boolean }

/** When more arrives: every weekly reset of the coming week, and accounts coming back from a rest. */
export function ResetStrip() {
  const { pools, scope, now, ahead, setTab, openAccount } = useConduit();
  const frame = useRef<HTMLDivElement>(null);
  const [width, setWidth] = useState(1200);
  useEffect(() => {
    if (!frame.current) return;
    const observer = new ResizeObserver(([entry]) => setWidth(entry!.contentRect.width));
    observer.observe(frame.current);
    return () => observer.disconnect();
  }, []);
  const coming: Coming[] = [];
  for (const pool of pools) {
    if (scope && pool.provider !== scope) continue;
    for (const cell of pool.cells) {
      if (cell.tone === "blocked") continue;
      if (cell.weeklyResetAt && cell.weeklyResetAt > now && cell.weeklyResetAt < now + 7 * DAY) coming.push({ cell, at: cell.weeklyResetAt, provider: pool.provider, back: false });
      if (isResting(cell) && cell.weeklyLeft && cell.sessionResetAt && cell.sessionResetAt > now) coming.push({ cell, at: cell.sessionResetAt, provider: pool.provider, back: true });
    }
  }
  if (!coming.length) return null;
  const x = (at: number) => ((at - now) / (7 * DAY)) * 100;
  const gap = (LABEL / width) * 100;
  const marks = gatherMarks(coming.map((item) => ({ left: x(item.at), item })), gap);
  // The last label opens to the left, so it needs its neighbor's room as well.
  const last = marks.at(-1), before = marks.at(-2);
  if (last && before && last.left > 100 - gap && last.left - before.left < 2 * gap) before.items.push(...marks.pop()!.items);
  const unused = new Map(likelyUnused(ahead, now).map((item) => [item.cell.account.id, item.percent]));
  const days: { left: number; text: string }[] = [];
  const day = new Date(now);
  day.setHours(24, 0, 0, 0);
  for (let at = day.getTime(); at < now + 7 * DAY; at += DAY) if ((x(at) * width) / 100 > 40) days.push({ left: x(at), text: weekday.format(at) });
  return (
    <section className="cd-strip-section" aria-labelledby="cd-strip-title">
      <header>
        <h2 id="cd-strip-title">Coming up</h2>
        <button type="button" className="cd-link" data-quiet="" onClick={() => setTab("resets")}>Open the forecast</button>
      </header>
      <div className="cd-coming" ref={frame}>
        <ul>
          {marks.map(({ left, items }) => {
            const first = items[0]!;
            const one = items.length === 1;
            const lost = Math.max(...items.map((item) => item.back ? 0 : unused.get(item.cell.account.id) ?? 0));
            const names = items.length < 3 ? items.map((item) => accountShortName(item.cell.account)).join(", ") : plural(items.length, "account");
            return (
              // Near the end of the axis a label opens to the left, so it never leaves the page.
              <li key={`${first.cell.account.id}:${first.at}`} style={left > 100 - gap ? { right: `${100 - left}%` } : { left: `${left}%` }} data-flip={left > 100 - gap || undefined} data-back={items.every((item) => item.back) || undefined}>
                <button type="button" onClick={() => one ? openAccount(first.cell.account.id) : setTab("resets")}>
                  <span className="cd-coming-dots">{[...new Set(items.map((item) => item.provider))].map((provider) => <ProviderDisc key={provider} provider={provider} size="dot" />)}</span>
                  <strong>{names}</strong>
                  <small>{items.every((item) => item.back) ? "back from a rest" : formatWhen(first.at, now)}</small>
                  {lost ? <small className="cd-coming-lost">{one ? "" : "up to "}{Math.round(lost)}% unused</small> : null}
                </button>
              </li>
            );
          })}
        </ul>
        <div className="cd-coming-axis" aria-hidden="true"><b style={{ left: 0 }}>Now</b>{days.map((item) => <b key={item.left} style={{ left: `${item.left}%` }}>{item.text}</b>)}</div>
      </div>
    </section>
  );
}
