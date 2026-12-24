package pool

import (
	"cmp"
	"slices"
	"time"
)

// Older readings are thinned, so that a week fits for forty accounts. Forecasts read the last
// six hours and alerts the last one. The chart needs the shape of the week.
const (
	historyComplete  = 8 * time.Hour
	historyQuarterly = 24 * time.Hour
	// thinEvery is how often the readings are gone over. A pass costs about as much as
	// answering one request for the whole history.
	thinEvery = 15 * time.Minute
)

// thinStep is how far apart the readings of one account are kept at an age. Zero keeps all.
func thinStep(age time.Duration) time.Duration {
	switch {
	case age <= historyComplete:
		return 0
	case age <= historyQuarterly:
		return 15 * time.Minute
	default:
		return time.Hour
	}
}

// thinHistoryLocked keeps the first reading of every step per account, and both readings
// around every drop in use, so a reset keeps its place and its shape. Whatever a pass keeps,
// the next one keeps too until it is old enough for the longer step.
func (c *Controller) thinHistoryLocked(now time.Time) {
	c.histThinned = now
	if c.histCount == 0 {
		return
	}
	if !c.histSorted {
		// The clock was set back once. Steps and drops need the readings in order.
		points := c.historySliceCopyLocked(c.histCount)
		slices.SortStableFunc(points, func(a, b HistoryPoint) int { return cmp.Compare(a.At, b.At) })
		c.setHistoryLocked(points)
		c.historyDirty = true
	}
	size := len(c.histBuf)
	point := func(i int) *HistoryPoint { return &c.histBuf[(c.histHead+i)%size] }
	type account struct {
		provider Provider
		name     string
	}
	type place struct {
		last        int
		step, start int64
	}
	places := make(map[account]place)
	keep := make([]bool, c.histCount)
	for i := range keep {
		p := point(i)
		id := account{p.Provider, p.Account}
		was, seen := places[id]
		step := thinStep(now.Sub(time.UnixMilli(p.At))).Milliseconds()
		next := place{last: i, step: step}
		if step > 0 {
			next.start = p.At - p.At%step
		}
		keep[i] = step == 0 || !seen || next.step != was.step || next.start != was.start
		if seen && useDropped(point(was.last), p) {
			keep[was.last], keep[i] = true, true
		}
		places[id] = next
	}
	kept := 0
	for i, wanted := range keep {
		if !wanted {
			continue
		}
		if kept != i {
			*point(kept) = *point(i)
		}
		kept++
	}
	if kept == c.histCount {
		return
	}
	for i := kept; i < c.histCount; i++ {
		*point(i) = HistoryPoint{}
	}
	c.histCount = kept
	c.historyDirty = true
}

// useDropped reports whether any limit is less used in the later of two readings. A limit
// that is gone counts too: some providers stop naming a window once it has reset.
func useDropped(before, after *HistoryPoint) bool {
	less := func(was, is *float64) bool { return was != nil && (is == nil || *is < *was) }
	if less(before.SessionUsed, after.SessionUsed) || less(before.WeeklyUsed, after.WeeklyUsed) {
		return true
	}
	for _, was := range before.Scoped {
		if !slices.ContainsFunc(after.Scoped, func(is ScopedLimit) bool { return is.Model == was.Model && is.UsedPercent >= was.UsedPercent }) {
			return true
		}
	}
	for _, was := range before.Windows {
		if !slices.ContainsFunc(after.Windows, func(is SubscriptionWindow) bool { return is.ID == was.ID && is.UsedPercent >= was.UsedPercent }) {
			return true
		}
	}
	return false
}
