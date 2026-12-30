import assert from "node:assert/strict";
import test from "node:test";
import { canWaitUntil, bankedFirst, bankedResetAdvice, canUseNow, countText, dueAtOnce, expiryText, lastResetText, leadLabel, paysAtOnce, paysByItself, paysOff, refillOf, resetAdviceText, resetEffect, resetPlanText, whyWait } from "../src/banked.ts";
import { capacityForecast } from "../src/capacity.ts";

const MINUTE = 60_000, HOUR = 60 * MINUTE, DAY = 24 * HOUR, WEEK = 7 * DAY;
const now = Date.UTC(2026, 5, 4, 10, 0, 9);
const iso = (at) => new Date(at).toISOString();
/** A Codex account with banked resets. `used` is of its week, which resets after `resets`. Each of `expires` is one reset. */
const account = ({ used = 60, resets = 5 * DAY, expires = [12 * HOUR], session, weekly, ...rest } = {}) => {
  const list = expires.map((after, i) => ({ id: `rc-${i + 1}`, ...(after === null ? {} : { expiresAt: iso(now + after) }) }));
  return {
    id: "one", name: "one.json", provider: "codex", state: "ready", usageAt: iso(now - 1000), excludedModels: [], models: [], priority: 1, stale: false,
    usage: { provider: "codex", weekly: { usedPercent: used, resetsAt: now + resets, ...weekly }, ...(session === undefined ? {} : { session: { usedPercent: session, resetsAt: now + 2 * HOUR } }), bankedResets: list.length },
    resetCredits: { checkedAt: iso(now), availableCount: list.length, nextCreditId: list[0]?.id, nextExpiresAt: list[0]?.expiresAt, resets: list }, ...rest,
  };
};
/** An account that has used `perHour` points of its week in each of the last hours, and what that comes to. */
const paced = (acct, perHour) => {
  const { usedPercent, resetsAt } = acct.usage.weekly;
  const points = [40, 30, 20, 10, 0].map((ago) => ({ account: acct.name, provider: "codex", at: now - ago * MINUTE - 500, weeklyUsed: usedPercent - perHour * ago / 60, weeklyResetsAt: resetsAt }));
  return capacityForecast([acct], points, now, { hours: 1, multiplier: 1 })[0];
};
const says = (options, perHour) => {
  const acct = account(options), advice = bankedResetAdvice(acct, now, perHour === undefined ? undefined : paced(acct, perHour));
  return { ...advice, text: resetAdviceText(advice, now), does: resetEffect(advice, now), wait: whyWait(advice, now), may: canUseNow(advice) };
};

test("the rule is the gateway's: a reset has to give back more than it takes away", () => {
  // The cases of internal/pool/reset_plan_test.go.
  const week = (used, resets, period = WEEK) => ({ used, resetsAt: now + resets, period });
  assert.equal(paysOff(week(60, 5 * DAY), now), true);
  assert.equal(paysOff(week(50, DAY), now), false, "half used with a day to go");
  assert.equal(paysOff(week(0, 5 * DAY), now), false, "nothing used");
  assert.equal(paysOff(week(100, MINUTE), now), true);
  assert.equal(paysOff({ ...week(5), resetsAt: null }, now), true, "no date to compare with");
  // A month is judged as a month. Ten days in, a third of it has passed.
  assert.deepEqual([40, 30].map((used) => paysOff(week(used, 20 * DAY, 30 * DAY), now)), [true, false]);

  const atOnce = (used, resets, ...lasts) => paysAtOnce(week(used, resets), now, lasts.map((last) => now + last));
  assert.equal(atOnce(100, 4 * DAY, 2 * DAY), true, "it would sit idle until the reset is lost");
  assert.equal(atOnce(100, 3 * DAY, 4 * DAY), true, "it would expire a day into the next week");
  assert.equal(atOnce(100, HOUR, DAY), false, "the week resets in an hour");
  assert.equal(atOnce(99, 4 * DAY, 2 * DAY), false, "not used up");
  // One with credits stops before the end. The gateway says so, and nothing else does.
  const stopped = (fullSince) => paysAtOnce({ ...week(98, 4 * DAY), fullSince }, now, [now + 2 * DAY]);
  assert.deepEqual([stopped(now - HOUR), stopped(undefined), stopped(0)], [true, false, false]);
  // With weeks to go it gives back as much later. That is a tie, and no rounding may decide it.
  for (let resets = 17 * HOUR; resets < WEEK; resets += 7 * HOUR + 1) assert.equal(atOnce(100, resets, 20 * DAY), false, `${resets}`);
  // One keeps for the next time the account runs out. For three there is no such time.
  const early = (...lasts) => paysAtOnce({ ...week(100, 4.5 * DAY), fullSince: now }, now, lasts);
  assert.deepEqual([early(now + 10 * DAY), early(now + 10 * DAY, now + 10 * DAY, now + 10 * DAY)], [false, true]);
  // How long the week lasted is what counts, not how long the account has sat idle since.
  const idle = (since) => paysAtOnce({ ...week(100, 1.5 * DAY), fullSince: now - since }, now, [now + 4 * DAY]);
  assert.deepEqual([idle(0), idle(3 * DAY)], [true, false]);
});

test("the time of a reset passes unused when the week begins again just then", () => {
  const lead = 48 * HOUR, wait = (resets, ends) => canWaitUntil({ used: 100, resetsAt: now + resets, period: WEEK }, now + ends, lead, now) - now;
  assert.equal(wait(HOUR, 48.5 * HOUR), 48.5 * HOUR - 10 * MINUTE);
  assert.equal(wait(30 * HOUR, 50 * HOUR), 2 * HOUR, "a day would be lost");
  assert.equal(wait(128 * HOUR, 172 * HOUR), 124 * HOUR, "it would sit idle for days, and come back for a tenth");
  assert.equal(wait(HOUR, 60 * HOUR), 12 * HOUR, "the week has begun by then");
});

test("by itself Conduit wants a real gain, until the last minutes", () => {
  const little = { used: 1, resetsAt: now + WEEK - HOUR, period: WEEK };
  assert.deepEqual([paysByItself(little, now, now + 47 * HOUR), paysByItself(little, now, now + 9 * MINUTE)], [false, true]);
  assert.equal(paysByItself({ used: 60, resetsAt: now + 5 * DAY, period: WEEK }, now, now + 47 * HOUR), true);
});

test("a reset is judged by the week, and by the 5-hour window only where there is no week", () => {
  const span = (usage) => refillOf(usage)?.span ?? null;
  const five = { usedPercent: 80, resetsAt: now + HOUR };
  assert.equal(span({ weekly: { usedPercent: 3, resetsAt: now + DAY }, session: five }), "week");
  assert.equal(span({ weekly: { usedPercent: 0, resetsAt: null }, session: five }), null);
  assert.equal(span({ session: five }), "5-hour window");
  assert.equal(span({ weekly: { usedPercent: 3, resetsAt: now + DAY, periodSeconds: 30 * 86_400 } }), "month");
  assert.equal(span({ weekly: { usedPercent: 0, resetsAt: null }, session: { usedPercent: 0, resetsAt: null } }), null);
  assert.equal(span(null), null);
});

test("used up, the advice weighs now against later", () => {
  const lost = says({ used: 100, resets: 4 * DAY, expires: [38 * HOUR] });
  assert.equal(lost.action, "use");
  assert.match(lost.text, /^The week is used up until .+, and waiting would give back less\.$/);
  assert.equal(lost.wait, "");
  const kept = says({ used: 100, resets: 18 * HOUR, expires: [11 * DAY, 20 * DAY] });
  assert.equal(kept.action, "save");
  assert.match(kept.text, /^The week is used up, and resets by itself .+\. This one keeps, so use it only if work cannot wait\.$/);
  assert.match(kept.wait, /^It can wait\. The week resets by itself .+, and this one keeps until .+\.$/);
  assert.match(says({ used: 100, resets: 18 * HOUR, expires: [null] }).wait, /, and this one does not expire\.$/);
});

test("what is left and lasts is no reason to use a reset", () => {
  // A third is used, and nearly half of the week is over.
  const first = says({ used: 31, resets: 4 * DAY, expires: [38 * HOUR] });
  assert.equal(first.action, "leave");
  assert.match(first.text, /^Not worth using for now\. What is left lasts until the week resets by itself .+, and a reset would only move that date back\.$/);
  assert.match(first.wait, /^What is left would last until .+ anyway, so this costs more than it gives\.$/);
  // It can still be used, by someone who knows better.
  assert.equal(first.may, true);
  assert.match(says({ used: 31, resets: 4 * DAY, expires: [11 * DAY] }).text, /^Keep it for now\. What is left lasts until the week resets by itself [^,]+\.$/);
});

test("spent faster than the week passes, it is best used at the end, or once nothing is left", () => {
  const end = says({ used: 60, expires: [3 * DAY] });
  assert.equal(end.action, "expiry");
  assert.match(end.text, /^Use it shortly before it expires\./);
  assert.match(end.wait, /^Waiting would give back more\. This one keeps until .+, and the more is used by then, the more comes back\.$/);
  const later = says({ used: 60, expires: [9 * DAY] });
  assert.deepEqual([later.action, later.text], ["keep", "Keep it until the week is used up."]);
  assert.equal(says({ used: 60, expires: [null] }).action, "keep");
  // Nobody comes back for the last five minutes.
  const last = says({ used: 60, expires: [50 * MINUTE] });
  assert.deepEqual([last.action, last.text, last.wait], ["use", "This is the last hour to use it.", ""]);
});

test("the recent pace says when the week will be used up, and only the observed one counts", () => {
  // 40 points at 2 an hour are gone in 20 hours, and the reset is lost in 2 days.
  const soon = says({ used: 60, expires: [2 * DAY] }, 2);
  assert.equal(soon.action, "consider");
  assert.ok(Math.abs(soon.runsOut - (now + 20 * HOUR)) < MINUTE);
  assert.match(soon.text, /^At the recent pace the week is used up around .+\. That is the time to use one\.$/);
  assert.match(soon.wait, /^Waiting would give back more\. Around .+ the week is used up, and then all of it comes back\.$/);
  // A slower pace does not get there, and a pace someone tries out changes nothing.
  assert.equal(says({ used: 60, expires: [2 * DAY] }, 0.5).action, "expiry");
  const acct = account({ expires: [2 * DAY] }), tried = { ...paced(acct, 2), exhaustsAt: now + HOUR };
  assert.equal(bankedResetAdvice(acct, now, tried).runsOut, soon.runsOut);
  // One that belongs to another reading says nothing about this one.
  assert.equal(bankedResetAdvice({ ...acct, usageAt: iso(now - 2000) }, now, paced(acct, 2)).action, "expiry");
  // What runs out tonight does not last until the week resets, even where waiting gives back as much.
  for (const expires of [[20 * DAY], [null]]) {
    const { action, text, wait } = says({ used: 45, resets: 3.5 * DAY, expires }, 5);
    assert.deepEqual([action, text], ["keep", "Keep it until the week is used up."]);
    assert.match(wait, /^Waiting would give back more\./);
  }
});

test("OpenAI takes one above a fifth, or for any use in its last two days", () => {
  const little = says({ used: 20, resets: 6.5 * DAY, expires: [5 * DAY] });
  assert.deepEqual([little.action, little.may], ["early", false]);
  assert.equal(little.text, "Keep it for now. OpenAI takes one once more than 20% is used, or in its last 48 hours.");
  assert.equal(says({ used: 20, resets: 6.5 * DAY, expires: [null] }).text, "Keep it for now. OpenAI takes one once more than 20% is used.");
  assert.equal(says({ used: 21, resets: 6.5 * DAY, expires: [5 * DAY] }).may, true);
  assert.equal(says({ used: 3, resets: 6.9 * DAY, expires: [47 * HOUR] }).may, true);
  // Any allowance above a fifth is enough.
  assert.equal(says({ used: 5, resets: 6.9 * DAY, session: 60, expires: [5 * DAY] }).may, true);
  const none = says({ used: 0, session: 0, expires: [HOUR] });
  assert.deepEqual([none.action, none.may, none.text], ["nothing", false, "Nothing is used yet, so there is nothing to refill."]);
});

test("the question before using one gives the effect in numbers, and names the reset it means", () => {
  const { does, reset } = says({ used: 31.4, resets: 4 * DAY, expires: [38 * HOUR, 11 * DAY] });
  assert.equal(reset.id, "rc-1");
  assert.match(does, /^This is the one that expires .+\. 31% of the week comes back\. The week then resets Jun 11 instead of .+\. This cannot be undone\.$/);
  assert.match(says({ used: 31, resets: 4 * DAY, expires: [38 * HOUR] }).does, /^31% of the week comes back\. The week then/);
  // OpenAI takes it for the smallest use, and that is never nothing.
  assert.match(says({ used: 0.2, resets: 6.9 * DAY }).does, /^1% of the week/);
  assert.match(says({ used: 40, session: 96 }).does, /^40% of the week comes back, and the 5-hour window is full again\./);
  const five = account({ session: 80 });
  delete five.usage.weekly;
  assert.match(resetEffect(bankedResetAdvice(five, now), now), /^80% of the 5-hour window comes back\. The 5-hour window then resets .+ instead of /);
  assert.match(says({ used: 60, resets: 20 * DAY, weekly: { periodSeconds: 30 * 86_400 } }).does, /^60% of the month comes back\. The month then resets Jul 4 instead of /);
});

test("without a balance that can be trusted nothing is advised and nothing can be used", () => {
  const credit = (patch) => { const acct = account({ expires: [12 * HOUR, 9 * DAY] }); return bankedResetAdvice({ ...acct, resetCredits: { ...acct.resetCredits, ...patch } }, now); };
  for (const patch of [{ checkedAt: iso(now - 31 * MINUTE) }, { checkedAt: iso(now + 1) }, { error: "unknown" }, { error: "incomplete", availableCount: 0 }, { availableCount: 3 }, { nextExpiresAt: "bad date" }, { nextExpiresAt: iso(now - 1) }]) {
    const advice = credit(patch);
    assert.deepEqual([advice.action, advice.count, canUseNow(advice), expiryText(advice, now)], ["verify", null, false, "Not confirmed"]);
  }
  // The list leaves out what this plan cannot use, and what is on it still counts. With nothing on it there is nothing to say.
  assert.equal(credit({ availableCount: 1 }).count, 1);
  assert.equal(credit({ availableCount: 0, resets: [] }), null);
  // The server asks at most every ten minutes, so an older answer than that is still the latest.
  assert.equal(credit({ checkedAt: iso(now - 29 * MINUTE) }).count, 2);
  assert.match(expiryText(credit({}), now), /^One expires /);
  assert.equal(expiryText(says({ expires: [null] }), now), "Does not expire");
  // A server that names none of them still counts them, and then there is nothing to send.
  const old = bankedResetAdvice({ ...account(), resetCredits: null }, now);
  assert.deepEqual([old.count, old.reset, canUseNow(old), expiryText(old, now)], [1, null, false, "No expiry reported"]);
  for (const patch of [{ stale: true }, { usageAt: iso(now - 31 * MINUTE) }]) {
    const acct = account(patch), advice = bankedResetAdvice(acct, now);
    // What was last known stays on the page, and the words beside it say that it is not confirmed.
    assert.deepEqual([advice.action, advice.count, countText(advice, acct)], ["refresh", null, 1]);
  }
  assert.equal(says({ used: 100, resets: 0 }).action, "refresh");
  assert.equal(bankedResetAdvice(account({ provider: "claude" }), now), null);
  assert.equal(bankedResetAdvice(account({ expires: [] }), now), null);
});

test("after one was used, everything waits for a reading that shows it", () => {
  const used = (ago, patch = {}) => bankedResetAdvice(account({ lastReset: { id: "rc-0", at: iso(now - ago), window: "weekly", refilled: 60 }, ...patch }), now);
  // The reading is older than the reset, and then newer without showing it yet.
  assert.deepEqual([used(0).action, used(0).count, countText(used(0), account()), canUseNow(used(0))], ["settling", null, "?", false]);
  assert.equal(used(MINUTE).action, "settling");
  assert.equal(used(MINUTE, { used: 0 }).action, "nothing");
  assert.notEqual(used(MINUTE, { used: 4 }).action, "settling");
  // The gateway holds back the next one for an hour, or until it shows: here the week has begun again since.
  assert.equal(used(50 * MINUTE).action, "settling");
  assert.notEqual(used(50 * MINUTE, { resets: WEEK - 40 * MINUTE }).action, "settling");
  assert.notEqual(used(61 * MINUTE).action, "settling");
  // Held back for the rest of the hour, the next one is still there, and a person may use it.
  const plan = { id: "rc-1", at: iso(now), expiresAt: iso(now + DAY), why: "expiring", doubt: "settling" };
  const held = used(40 * MINUTE, { used: 15, resets: WEEK - 40 * MINUTE, resetPlan: plan });
  assert.deepEqual([held.count, canUseNow(held)], [1, true]);
  assert.match(resetPlanText(plan, held, now), /^One was used within the last hour, or may have been\. Conduit waits/);
  // Days later the account is simply in use again.
  assert.notEqual(used(3 * DAY).action, "settling");
});

test("a plan says when Conduit uses it, or why it would leave it alone", () => {
  const refill = (used, resets) => ({ span: "week", used, resetsAt: now + resets, period: WEEK });
  const plan = (after, patch) => ({ id: "rc-1", expiresAt: iso(now + after + 5 * MINUTE), at: iso(now + after), why: "expiring", ...patch });
  const text = (after, patch, left = refill(60, 4 * DAY), runsOut = null, parked = false) => resetPlanText(plan(after, patch), { refill: left, runsOut }, now, parked);
  // Used up sooner, it goes at once, and at a slow pace it may never go. An account that is out of the line waits.
  assert.match(text(DAY), /^Conduit uses it as soon as the week is used up, and by .+ if that still gives something back\.$/);
  assert.match(text(DAY, {}, undefined, null, true), /^Conduit uses it by .+, if that gives something back by then\.$/);
  assert.equal(text(-1000), "Conduit is about to use it.");
  assert.equal(text(0, { why: "used-up" }), "The week is used up, so Conduit is about to use it.");
  assert.match(text(DAY, { doubt: "lasts" }), /^Conduit decides .+\. For now it would leave it alone, because what is left lasts until the week resets by itself .+\.$/);
  assert.match(text(-1000, { doubt: "lasts" }), /^Conduit leaves it alone as long as what is left lasts until the week resets by itself .+\.$/);
  assert.match(text(DAY, { doubt: "nothing-used" }, null), /^Conduit uses it by .+, if anything is used by then\.$/);
  // At the recent pace it does not last, whatever the week as a whole says.
  assert.match(text(DAY, { doubt: "lasts" }, refill(31, 4 * DAY), now + 14 * HOUR), /^Conduit uses it as soon as the week is used up, and by /);
  // Once this week is over, how it stands today says nothing any more.
  for (const doubt of [undefined, "lasts"]) assert.match(text(11 * DAY, { doubt }), /^Conduit uses it by .+, if that gives something back by then\.$/);
});

test("the place in line goes by the banked reset only where it comes first", () => {
  const at = (after, why = "expiring", doubt) => bankedFirst({ resetPlan: { at: iso(now + after), why, doubt } }, now + 2 * DAY);
  assert.equal(at(DAY), now + DAY);
  assert.equal(at(DAY, "expiring", "lasts"), null, "it would be left to expire, so nothing is lost by going later");
  assert.equal(at(3 * DAY), null);
  assert.equal(at(0, "used-up"), null);
  assert.equal(bankedFirst({}, now + DAY), null);
});

test("whoever would be refilled at once is known before it is turned on", () => {
  const due = (options, lead = 5) => dueAtOnce(bankedResetAdvice(account(options), now), lead * MINUTE, now);
  assert.equal(due({ used: 100, resets: 4 * DAY, expires: [38 * HOUR] }), true);
  assert.equal(due({ used: 100, resets: 18 * HOUR, expires: [11 * DAY] }), false);
  assert.equal(due({ used: 60, expires: [38 * HOUR] }), false);
  // With two days before the end, this one's time has come. One that lasts is left alone even then.
  assert.equal(due({ used: 60, expires: [38 * HOUR] }, 2880), true);
  assert.equal(due({ used: 31, resets: 4 * DAY, expires: [38 * HOUR] }, 2880), false);
  assert.equal(due({ used: 100, resets: 4 * DAY, expires: [null] }), false);
  assert.equal(due({ used: 45, resets: 4 * DAY, expires: [38 * HOUR] }, 2880), false, "next to nothing, with a day and a half to go");
  // Its time has come, and it still waits for the week that begins in an hour.
  assert.equal(due({ used: 100, resets: HOUR, expires: [47 * HOUR] }, 2880), false);
  // Out of the line, an account waits for that time even when it is used up. Then it goes like any other.
  const parked = (options, lead) => dueAtOnce(bankedResetAdvice(account(options), now), lead * MINUTE, now, true);
  assert.deepEqual([parked({ used: 100, resets: 4 * DAY, expires: [38 * HOUR] }, 5), parked({ used: 60, expires: [38 * HOUR] }, 2880)], [false, true]);
});

test("the last one that was used says what came back, and who used it", () => {
  const use = { id: "rc-0", at: iso(now - 2 * HOUR), window: "weekly", refilled: 63.4 };
  assert.equal(lastResetText(use, now), "Conduit last used one 2h ago. 63% of the week came back.");
  assert.equal(lastResetText({ ...use, automatic: true, window: "session" }, now), "Conduit last used one 2h ago, by itself. 63% of the 5-hour window came back.");
  assert.equal(lastResetText({ ...use, window: "monthly" }, now), "Conduit last used one 2h ago. 63% of the month came back.");
  assert.deepEqual([5, 15, 60, 90, 360, 1440, 2880].map(leadLabel), ["5 minutes", "15 minutes", "1 hour", "90 minutes", "6 hours", "1 day", "2 days"]);
});
