package main

import (
	"fmt"
	"io"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Words, numbers and tables shared by every command that prints for a person.
// The dashboard rounds the same way (web/src/format.ts), so a figure read here
// matches the one on the page.

// lineWidth is what the tables are designed for. Longer notes wrap.
const lineWidth = 100

// percentLeft turns a used percentage into what is left, rounded once.
func percentLeft(used float64) int {
	if math.IsNaN(used) {
		return 0
	}
	return int(math.Round(min(100, max(0, 100-used))))
}

// distance is a length of time in its largest useful unit: "44m", "18h", "4d".
func distance(d time.Duration) string {
	minutes := int(math.Round(d.Minutes()))
	if minutes <= 0 {
		return "now"
	}
	if minutes < 60 {
		return fmt.Sprintf("%dm", minutes)
	}
	hours := int(math.Round(float64(minutes) / 60))
	if hours < 48 {
		return fmt.Sprintf("%dh", hours)
	}
	return fmt.Sprintf("%dd", int(math.Round(float64(hours)/24)))
}

// inTime says how far ahead a moment is: "in 44m", or "now".
func inTime(at, now time.Time) string {
	if d := distance(at.Sub(now)); d != "now" {
		return "in " + d
	}
	return "now"
}

// waitTime rounds up, so nobody is told to try again too early.
func waitTime(seconds int) string {
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", max(seconds, 1))
	case seconds < 3600:
		return fmt.Sprintf("%dm", (seconds+59)/60)
	default:
		return fmt.Sprintf("%dh", (seconds+3599)/3600)
	}
}

// ago is the age of a reading: "just now", "3m ago".
func ago(at, now time.Time) string {
	if d := now.Sub(at); d >= 45*time.Second {
		return distance(d) + " ago"
	}
	return "just now"
}

// clock is a local time that names the day only when it is not today.
func clock(at, now time.Time) string {
	at, now = at.Local(), now.Local()
	if at.Format(time.DateOnly) == now.Format(time.DateOnly) {
		return at.Format("3:04 PM")
	}
	if at.Sub(now).Abs() < 6*24*time.Hour {
		return at.Format("Mon 3:04 PM")
	}
	return at.Format("Jan 2, 3:04 PM")
}

// moment is a time ahead, both ways: "in 37h, Sat 1:00 AM".
func moment(at, now time.Time) string {
	return inTime(at, now) + ", " + clock(at, now)
}

// shortCount writes a token count: 640, 1.2K, 412K, 1.42M, 5M.
func shortCount(n int64) string {
	trim := func(v float64, digits int) string {
		s := strconv.FormatFloat(v, 'f', digits, 64)
		if strings.Contains(s, ".") {
			s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
		}
		return s
	}
	v := float64(n)
	switch {
	case n >= 10_000_000:
		return trim(v/1e6, 1) + "M"
	case n >= 999_500:
		return trim(v/1e6, 2) + "M"
	case n >= 100_000:
		return trim(v/1e3, 0) + "K"
	case n >= 1_000:
		return trim(v/1e3, 1) + "K"
	}
	return strconv.FormatInt(n, 10)
}

func latencyText(ms int64) string {
	if ms < 1000 {
		return fmt.Sprintf("%d ms", ms)
	}
	return fmt.Sprintf("%.1f s", float64(ms)/1000)
}

// countOf writes a number with its noun: "1 request", "3 requests".
func countOf(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// listWords joins names the way a sentence does: "Claude, Google and xAI".
func listWords(words []string) string {
	if len(words) < 2 {
		return strings.Join(words, "")
	}
	return strings.Join(words[:len(words)-1], ", ") + " and " + words[len(words)-1]
}

func sentence(text string) string {
	text = strings.TrimSpace(text)
	r, size := utf8.DecodeRuneInString(text)
	if size == 0 {
		return ""
	}
	text = strings.ToUpper(string(r)) + text[size:]
	if !strings.ContainsAny(text[len(text)-1:], ".?") {
		text += "."
	}
	return text
}

// printable drops what a terminal would obey instead of show. A model name in a request
// can be anything its sender likes.
func printable(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) {
			return -1
		}
		return r
	}, text)
}

// shellWord quotes a name only when a shell would split or expand it.
func shellWord(s string) string {
	plain := s != "" && strings.IndexFunc(s, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-_./@+,:", r))
	}) < 0
	if plain {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// closest returns the option a mistyped word most likely meant, or "".
func closest(word string, options []string) string {
	word = strings.ToLower(strings.TrimSpace(word))
	best, bestDistance := "", 3
	for _, option := range options {
		d := editDistance(word, strings.ToLower(option))
		// A short word has to be nearly right: "zz" is not "run".
		if d < bestDistance && d*2 < max(len(word), len(option)) {
			best, bestDistance = option, d
		}
	}
	return best
}

// editDistance counts inserted, removed, changed and swapped letters.
func editDistance(a, b string) int {
	x, y := []rune(a), []rune(b)
	rows := make([][]int, len(x)+1)
	for i := range rows {
		rows[i] = make([]int, len(y)+1)
		rows[i][0] = i
	}
	for j := range rows[0] {
		rows[0][j] = j
	}
	for i := 1; i <= len(x); i++ {
		for j := 1; j <= len(y); j++ {
			cost := 1
			if x[i-1] == y[j-1] {
				cost = 0
			}
			d := min(rows[i-1][j]+1, rows[i][j-1]+1, rows[i-1][j-1]+cost)
			if i > 1 && j > 1 && x[i-1] == y[j-2] && x[i-2] == y[j-1] {
				d = min(d, rows[i-2][j-2]+1)
			}
			rows[i][j] = d
		}
	}
	return rows[len(x)][len(y)]
}

// --- colour ---

type tone int

const (
	plain tone = iota
	good
	warn
	bad
)

// useColour is true only for a person at a terminal who has not opted out.
func useColour(f *os.File) bool {
	if _, off := os.LookupEnv("NO_COLOR"); off || os.Getenv("TERM") == "dumb" {
		return false
	}
	// The old Windows console prints escape codes as text.
	if runtime.GOOS == "windows" && os.Getenv("WT_SESSION") == "" {
		return false
	}
	return terminal(f)
}

// terminal is true when a person is likely reading, and not a file, a pipe or a service log.
func terminal(f *os.File) bool {
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func paint(text string, t tone, colour bool) string {
	code := map[tone]string{good: "32", warn: "33", bad: "31"}[t]
	if !colour || code == "" || text == "" {
		return text
	}
	return "\x1b[" + code + "m" + text + "\x1b[0m"
}

// --- tables ---

type cell struct {
	text string
	tone tone
}

type tableRow struct {
	title string // a heading on its own line; the row has no cells
	cells []cell
	notes []string // sentences under the row, only when there is something to say
}

// table lines columns up by what is visible. text/tabwriter counts colour
// codes as characters, and would let one long note push every column apart.
type table struct {
	right map[int]bool // columns of numbers
	note  int          // the column notes line up under
	inset int          // how far rows sit in from the left, under a heading
	rows  []tableRow
}

func (t *table) add(notes []string, cells ...cell) {
	for i := range cells {
		cells[i].text = printable(cells[i].text)
	}
	t.rows = append(t.rows, tableRow{cells: cells, notes: notes})
}

func (t *table) head(names ...string) {
	cells := make([]cell, len(names))
	for i, name := range names {
		cells[i].text = name
	}
	t.add(nil, cells...)
}

func (t *table) group(title string) {
	t.rows = append(t.rows, tableRow{title: title})
}

func (t *table) write(w io.Writer, colour bool) {
	var widths []int
	for _, r := range t.rows {
		for i, c := range r.cells {
			if i == len(widths) {
				widths = append(widths, 0)
			}
			widths[i] = max(widths[i], utf8.RuneCountInString(c.text))
		}
	}
	indent := t.inset
	for i := 0; i < t.note && i < len(widths); i++ {
		indent += widths[i] + 2
	}
	for _, r := range t.rows {
		if r.title != "" {
			fmt.Fprintln(w, r.title)
			continue
		}
		var line strings.Builder
		at, start := 0, t.inset // visible width so far, and where this column begins
		for i, c := range r.cells {
			size, from := utf8.RuneCountInString(c.text), start
			if t.right[i] {
				from += widths[i] - size
			}
			if size > 0 {
				line.WriteString(strings.Repeat(" ", from-at) + paint(c.text, c.tone, colour))
				at = from + size
			}
			start += widths[i] + 2
		}
		fmt.Fprintln(w, line.String())
		for _, note := range r.notes {
			for _, part := range wrap(asTyped(note), lineWidth-indent) {
				fmt.Fprintln(w, strings.Repeat(" ", indent)+part)
			}
		}
	}
}

func wrap(text string, width int) []string {
	var lines []string
	var line string
	for _, word := range strings.Fields(text) {
		if line != "" && utf8.RuneCountInString(line)+1+utf8.RuneCountInString(word) > width {
			lines, line = append(lines, line), ""
		}
		if line != "" {
			line += " "
		}
		line += word
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}

// clip shortens a name that would push a table past its width.
func clip(text string, width int) string {
	if utf8.RuneCountInString(text) <= width {
		return text
	}
	return string([]rune(text)[:width-3]) + "..."
}
