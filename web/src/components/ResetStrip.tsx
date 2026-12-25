import { useState } from "react";
import { fullAgain } from "../ahead";
import { accountShortName, formatAbout, formatRange, formatWhen, plural } from "../format";
import { likelyUnused } from "../headline";
import { gatherMarks, gatherMoments, restEnds, type Moment } from "../line";
import type { PoolCell } from "../model";
import { refillTime } from "../outlook";
import { useConduit } from "../store";
import type { Provider } from "../types";
import { labelsThatFit, NOW, useWidth } from "./axis";
import { ProviderDisc } from "./Identity";

const DAY = 86_400_000;
const weekday = new Intl.DateTimeFormat(undefined, { weekday: "short" });
/** Room one label needs, in pixels. */
const LABEL = 128;
/** Below this width the moments are listed under the axis instead of written along it. */
const LISTED = 640;
const OPENING = 4;

interface Coming { cell: PoolCell; at: number; provider: Provider; back: boolean; banked?: "planned" | "early" }

/** When more arrives: every reset of the coming week, by itself or a banked one, and accounts coming back from a rest. */
export function ResetStrip() {
  const { pools, scope, now, ahead, setTab, openAccount } = useConduit();
  const [width, frame] = useWidth(1200);
  const [open, setOpen] = useState(false);
  const coming: Coming[] = [];
  for (const pool of pools) {
    if (scope && pool.provider !== scope) continue;
    for (const cell of pool.cells) {
      if (cell.tone === "blocked") continue;
      const next = fullAgain(cell, ahead.get(pool.provider), now);
      if (next && next.at < now + 7 * DAY) coming.push({ cell, ...next, provider: pool.provider, back: false });
      const rested = cell.weeklyLeft ? restEnds(cell, now) : null;
      if (rested && rested < now + 7 * DAY) coming.push({ cell, at: rested, provider: pool.provider, back: true });
    }
  }
  if (!coming.length) return null;
  const moments = gatherMoments(coming);
  const listed = width < LISTED;
  // One more line costs no more room than the button that would hide it.
  const folds = moments.length > OPENING + 1;
  const x = (at: number) => ((at - now) / (7 * DAY)) * 100;
  const unused = new Map(likelyUnused(ahead, now).map((item) => [item.cell.account.id, item.percent]));
  const days: { at: number; left: number; text: string }[] = [];
  const day = new Date(now);
  day.setHours(24, 0, 0, 0);
  for (let at = day.getTime(); at < now + 7 * DAY; at += DAY) days.push({ at, left: x(at) / 100 * width, text: weekday.format(at) });

  /** Who a label speaks for, when, and what one of them is about to lose. */
  const tell = (group: readonly Moment<Coming>[]) => {
    const items = group.flatMap((moment) => moment.items);
    const lost = Math.max(...items.map((item) => item.back ? 0 : unused.get(item.cell.account.id) ?? 0));
    const [first] = items as [Coming];
    // The time a banked reset is planned for is on the clock. One that waits for an account to run out is not.
    const when = items.every((item) => item.at === first.at) ? refillTime({ from: first.at, banked: first.banked }, now) : formatRange(group[0]!.at, group.at(-1)!.at, now);
    return {
      who: items.length < 3 ? [...new Set(items.map((item) => accountShortName(item.cell.account)))].join(", ") : plural(items.length, "account"),
      when, what: first.back ? "back" : items.every((item) => item.banked) ? "refilled" : "",
      lost: lost ? `${items.length === 1 ? "" : "up to "}${Math.round(lost)}% unused` : "",
      providers: [...new Set(items.map((item) => item.provider))],
      go: () => items.length === 1 ? openAccount(items[0]!.cell.account.id) : setTab("resets"),
    };
  };
  const discs = (providers: readonly Provider[]) => <span className="cd-coming-discs">{providers.map((provider) => <ProviderDisc key={provider} provider={provider} size="sm" />)}</span>;
  return (
    <section className="cd-strip-section" aria-labelledby="cd-strip-title">
      <header>
        <h2 id="cd-strip-title">Coming up</h2>
        <button type="button" className="cd-link" data-quiet="" onClick={() => setTab("resets")}>Open the forecast</button>
      </header>
      <div className="cd-coming" ref={frame} data-listed={listed || undefined}>
        {listed ? null : (
          <ul>
            {place(moments, x, (LABEL / width) * 100).map(({ left, items: group, flip }) => {
              const { who, when, what, lost, providers, go } = tell(group);
              const back = group[0]!.back;
              return (
                // Near the end of the axis a label opens to the left, so it never leaves the page.
                <li key={`${back}:${group[0]!.at}`} style={flip ? { right: `${100 - left}%` } : { left: `${left}%` }} data-flip={flip || undefined}>
                  <button type="button" onClick={go}>
                    {discs(providers)}
                    <strong>{who}</strong>
                    <small>{what} {when}</small>
                    {lost ? <small className="cd-coming-lost">{lost}</small> : null}
                  </button>
                </li>
              );
            })}
          </ul>
        )}
        {/* Every moment keeps its own place on the axis, whatever its label had to share. */}
        <div className="cd-coming-ticks" aria-hidden="true">{moments.map((moment) => <i key={`${moment.back}:${moment.at}`} data-back={moment.back || undefined} style={{ left: `${x(moment.at)}%` }} />)}</div>
        <div className="cd-coming-axis" aria-hidden="true"><b style={{ left: 0 }}>Now</b>{labelsThatFit(days, NOW, width).map((item) => <b key={item.at} style={{ left: `${x(item.at)}%` }}>{item.text}</b>)}</div>
      </div>
      {listed ? (
        <>
          <ol className="cd-moments">
            {(folds && !open ? moments.slice(0, OPENING) : moments).map((moment) => {
              const { who, lost, providers, go } = tell([moment]), { banked } = moment.items[0]!;
              return (
                <li key={`${moment.back}:${moment.at}`}>
                  <button type="button" onClick={go}>
                    <span className="cd-num">{banked === "early" ? formatAbout(moment.at, now) : formatWhen(moment.at, now)}</span>
                    {discs(providers)}
                    <strong>{who}</strong>
                    <small>{moment.back ? "back from a rest" : [banked === "early" ? "around then" : "", banked ? "by a banked reset" : "", lost].filter(Boolean).join(", ")}</small>
                  </button>
                </li>
              );
            })}
          </ol>
          {folds ? (
            <button type="button" className="cd-link cd-moments-more" data-quiet="" aria-expanded={open} onClick={() => setOpen(!open)}>
              {open ? `Show the next ${OPENING}` : `${moments.length - OPENING} more this week`}
            </button>
          ) : null}
        </>
      ) : null}
    </section>
  );
}

/** Where each label goes, and which moments have to share one because they stand too close. */
function place(moments: readonly Moment<Coming>[], x: (at: number) => number, gap: number): { left: number; items: Moment<Coming>[]; flip: boolean }[] {
  const at = (list: readonly Moment<Coming>[]) => gatherMarks(list.map((item) => ({ left: x(item.at), item })), gap);
  const marks = at(moments.filter((moment) => !moment.back));
  // The last label opens to the left, so it needs its neighbor's room as well.
  const last = marks.at(-1), before = marks.at(-2);
  if (last && before && last.left > 100 - gap && last.left - before.left < 2 * gap) before.items.push(...marks.pop()!.items);
  // A return within hours stands at the very start. An account's own row says it too, so it
  // is written here only when no reset needs the room, and never as if it were one.
  const [back] = at(moments.filter((moment) => moment.back));
  if (back && back.left + gap <= (marks[0]?.left ?? 100)) marks.unshift(back);
  return marks.map((mark) => ({ ...mark, flip: mark.left > 100 - gap }));
}
