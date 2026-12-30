package main

import (
	"bufio"
	"cmp"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/kylebegeman/conduit/internal/pool"
)

// Banked resets: what there is, using one now, and letting Conduit use them before they
// expire. Nobody can take a reset back, so using one first says what it does to that account,
// asks, and then names the very reset it spoke of.

const (
	resetsPath = "/api/v1/resets"
	// resetWait is how long using one may take. Conduit reads the account again first, and
	// asks for the balance when the provider's answer gets lost.
	resetWait = 2 * time.Minute
	mayBeUsed = "The reset may have been used. Look before you try again: conduit resets"
)

// resetsReply is GET /api/v1/resets.
type resetsReply struct {
	EvaluatedAt   string               `json:"evaluatedAt"`
	Automatic     bool                 `json:"automatic"`
	LeadMinutes   int                  `json:"leadMinutes"`
	DryRun        bool                 `json:"dryRun"`
	Accounts      []pool.AccountStatus `json:"accounts"`
	Titles        map[string]string    `json:"titles"`
	ProviderNames pool.ProviderNames   `json:"providerNames"`
}

func runResets(args []string) {
	flags, rest := splitOverrideArgs(args, map[string]bool{"control": true, "reset": true, "before": true})
	if len(rest) > 0 {
		switch strings.ToLower(rest[0]) {
		case "use":
			useReset(flags, rest[1:])
			return
		case "auto":
			autoResets(flags, rest[1:])
			return
		}
	}
	listResets(flags, rest)
}

func readResets(origin string, raw []byte) resetsReply {
	var resets resetsReply
	if json.Unmarshal(raw, &resets) != nil {
		fatalf("could not read the reply from %s", bareOrigin(origin))
	}
	return resets
}

// --- conduit resets ---

func listResets(flags, rest []string) {
	fs := flag.NewFlagSet("resets", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Print the reply as JSON, with the ID of each reset")
	describe(fs, "conduit resets [--json]",
		"List the banked resets of your Codex accounts: how many there are, when the first one expires, and",
		"what Conduit does with it. OpenAI gives them out. Each can be used once, until it expires.",
		"",
		"Use one now: conduit resets use <account>",
		"Let Conduit use them before they expire: conduit resets auto on",
		"",
		"Claude and Grok resets are used on the providers' own pages: Anthropic shows them only to its own",
		"software, and xAI offers no public way to use them safely. Google has announced none yet.")
	_ = fs.Parse(flags)
	if len(rest) > 1 || len(rest) == 1 && !strings.EqualFold(rest[0], "list") {
		fatalf("usage: conduit resets, conduit resets use <account> [--reset ID] [--yes] or conduit resets auto on|off [--before 1h]")
	}
	origin := strings.TrimRight(*ctrl, "/")
	raw := mustGET(origin, resetsPath)
	if *asJSON {
		fmt.Println(strings.TrimSpace(string(raw)))
		return
	}
	resets := readResets(origin, raw)
	usage, _ := readUsage(origin)
	writeResets(os.Stdout, resets, usage)
}

// resetCount is how many banked resets an account has. confirmed is false when that could not
// be read just now, which is not the same as none.
func resetCount(a pool.AccountStatus, now time.Time) (count int, confirmed bool) {
	switch info := a.ResetCredits; {
	case a.Stale || a.Usage != nil && a.Usage.ResetCountUnknown:
		return 0, false
	case info != nil:
		return info.AvailableCount, info.Error == ""
	}
	return 0, hasReading(a, now) && a.Usage.BankedResets == 0
}

// resetAccounts is every account that can have banked resets to use here. The reply about
// resets leaves out one whose usage could not be read, and that must not look like none.
func resetAccounts(resets resetsReply, usage usageReply) []pool.AccountStatus {
	accounts := slices.Clone(resets.Accounts)
	for _, a := range usage.Accounts {
		listed := slices.ContainsFunc(resets.Accounts, func(b pool.AccountStatus) bool { return b.Name == a.Name })
		if a.Provider == pool.ProviderCodex && !listed {
			accounts = append(accounts, a)
		}
	}
	return accounts
}

// resetEnd is when a reset is lost, or false for one that does not expire.
func resetEnd(r pool.BankedReset) (time.Time, bool) {
	at, err := time.Parse(time.RFC3339, r.ExpiresAt)
	return at, err == nil
}

// firstEnd is when an account loses its first reset. The server lists that one in front.
func firstEnd(a pool.AccountStatus) (time.Time, bool) {
	if a.ResetCredits == nil || len(a.ResetCredits.Resets) == 0 {
		return time.Time{}, false
	}
	return resetEnd(a.ResetCredits.Resets[0])
}

func writeResets(w io.Writer, resets resetsReply, usage usageReply) {
	now := evaluatedAt(resets.EvaluatedAt)
	var accounts []pool.AccountStatus
	for _, a := range resetAccounts(resets, usage) {
		if count, confirmed := resetCount(a, now); count > 0 || !confirmed {
			accounts = append(accounts, a)
		}
	}
	if len(accounts) == 0 {
		fmt.Fprintln(w, "No account has a banked reset.")
	} else {
		writeResetTable(w, resets, accounts, now)
		fmt.Fprintln(w)
		writeResetRule(w, resets, accounts)
	}
	if text := lastReset(resets, now); text != "" {
		say(w, text)
	}
}

// writeResetTable has a row for each account, with the one that loses a reset first on top.
func writeResetTable(w io.Writer, resets resetsReply, accounts []pool.AccountStatus, now time.Time) {
	order := func(a pool.AccountStatus) int64 {
		if end, ok := firstEnd(a); ok {
			return end.Unix()
		}
		return math.MaxInt64
	}
	slices.SortStableFunc(accounts, func(a, b pool.AccountStatus) int { return cmp.Compare(order(a), order(b)) })

	t := table{right: map[int]bool{1: true}, inset: 2}
	add := func(account, banked, ends, does string) {
		cells := []cell{{text: account}, {text: banked}, {text: ends}}
		if resets.Automatic && !resets.DryRun {
			cells = append(cells, cell{text: does})
		}
		t.add(nil, cells...)
	}
	add("ACCOUNT", "BANKED", "FIRST EXPIRES", "WHAT CONDUIT DOES")
	t.group(providerHeading(resets.ProviderNames, pool.ProviderCodex))
	for _, a := range accounts {
		name := clip(shortTitle(accountTitle(resets.Titles, a), a.Provider, resets.ProviderNames), 28)
		count, confirmed := resetCount(a, now)
		if !confirmed {
			add(name, "?", "Not confirmed", "Reads them again first")
			continue
		}
		ends := "Never"
		if end, ok := firstEnd(a); ok {
			ends = moment(end, now)
		}
		add(name, strconv.Itoa(count), ends, conduitDoes(a, now))
	}
	t.write(w, false)
}

// writeResetRule says who uses the resets, and how to change that.
func writeResetRule(w io.Writer, resets resetsReply, accounts []pool.AccountStatus) {
	if resets.DryRun {
		fmt.Fprintln(w, "Dry run is on, so none of them is used, not by hand either.")
		return
	}
	if !resets.Automatic {
		fmt.Fprintln(w, asTyped("They are left to you. Use one: conduit resets use <account>"))
		fmt.Fprintln(w, asTyped("To let Conduit use them before they expire: conduit resets auto on"))
		return
	}
	doubts, sooner := map[string]bool{}, false
	for _, a := range accounts {
		if at, planned := plannedReset(a.ResetPlan); planned && refillsBefore(a, at) {
			doubts[pool.DoubtLasts] = true // It can come to that.
		} else if planned && a.ResetPlan.Doubt != "" {
			doubts[a.ResetPlan.Doubt] = true
		} else if planned && !a.ResetPlan.Due(evaluatedAt(resets.EvaluatedAt)) {
			sooner = true
		}
	}
	var text []string
	if sooner {
		text = append(text, "Conduit uses one sooner when the account is used up and waiting would give back less, and not at all if nothing would come back by then.")
	}
	if doubts[pool.DoubtLasts] || doubts[pool.DoubtNothingUsed] {
		text = append(text, "It decides from "+leadText(resets.LeadMinutes)+" before each one expires, so this can still change.")
	}
	if doubts[pool.DoubtLasts] {
		text = append(text, "A reset begins a new week: while enough is left, it would only move the next refill back.")
	}
	if len(text) > 0 {
		say(w, strings.Replace(strings.Join(text, " "), "It decides", map[bool]string{true: "It decides", false: "Conduit decides"}[sooner], 1))
	}
}

// say prints a paragraph. A line with a command in it is printed whole instead, to be pasted.
func say(w io.Writer, text string) {
	for _, line := range wrap(printable(text), lineWidth) {
		fmt.Fprintln(w, line)
	}
}

// refillsBefore reports whether an account refills by itself before Conduit would use its reset.
// Then nobody knows yet how much of the next week will be used by that time.
func refillsBefore(a pool.AccountStatus, at time.Time) bool {
	if a.Usage == nil {
		return false
	}
	w := firstWindow(a.Usage.Weekly, a.Usage.Session)
	return w != nil && w.ResetsAt != nil && *w.ResetsAt < at.UnixMilli()
}

// conduitDoes says when Conduit uses the next reset of an account, or why it would not.
func conduitDoes(a pool.AccountStatus, now time.Time) string {
	at, planned := plannedReset(a.ResetPlan)
	_, ends := firstEnd(a)
	switch {
	case !planned && ends:
		return "Not decided yet"
	case !planned:
		return "Leaves it to you" // One that does not expire cannot be lost.
	case a.ResetPlan.Doubt == pool.DoubtSettling:
		return "Waits: one was just used"
	case refillsBefore(a, at):
		return "Decides " + moment(at, now)
	case a.ResetPlan.Doubt == pool.DoubtNothingUsed:
		return "Leaves it: nothing is used"
	case a.ResetPlan.Doubt == pool.DoubtLasts:
		return "Leaves it: enough is left"
	case a.ResetPlan.Doubt != "":
		return "Leaves it for now"
	case at.After(now):
		return "Uses it by " + clock(at, now)
	case a.ResetPlan.Why == pool.ResetUsedUp:
		return "Uses it now: nothing is left"
	}
	return "Uses it now"
}

// lastReset tells of the last reset that was used on any account.
func lastReset(resets resetsReply, now time.Time) string {
	var last pool.AccountStatus
	var used time.Time
	for _, a := range resets.Accounts {
		if a.LastReset == nil {
			continue
		}
		if at, err := time.Parse(time.RFC3339, a.LastReset.At); err == nil && at.After(used) {
			last, used = a, at
		}
	}
	if used.IsZero() {
		return ""
	}
	by, window := "by hand", "week"
	if last.LastReset.Automatic {
		by = "by Conduit itself"
	}
	switch last.LastReset.Window {
	case "session":
		window = "5-hour window"
	case "monthly":
		window = "month"
	}
	text := fmt.Sprintf("The last one was used %s on %s, %s.", ago(used, now), accountTitle(resets.Titles, last), by)
	if back := int(math.Round(last.LastReset.Refilled)); back > 0 {
		text += fmt.Sprintf(" %d%% of the %s came back.", back, window)
	}
	return text
}

// --- conduit resets use ---

func useReset(flags, rest []string) {
	fs := flag.NewFlagSet("resets use", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Print the reply as JSON. This needs --yes")
	id := fs.String("reset", "", "Use the reset with this `ID` instead of the first to expire. conduit resets --json lists them")
	yes := fs.Bool("yes", false, "Use it without asking")
	describe(fs, "conduit resets use <account> [--reset ID] [--yes] [--json]",
		"Use a banked reset on a Codex account now. Name the account by its id, email or name.",
		"",
		"A reset refills what is used and begins a new week at that moment, so the refill that was due",
		"anyway moves back. It cannot be undone. This command first says what you would get, then asks.",
		"",
		"OpenAI takes a reset once more than 20% of an allowance is used, or for any use at all in the",
		"reset's last 48 hours.",
		"",
		"In a script, add --yes. Name the reset as well, so that a repeated command cannot use another one.")
	_ = fs.Parse(flags)
	if len(rest) != 1 {
		fatalf("usage: conduit resets use <account> [--reset ID] [--yes]   (its id, email or name)")
	}
	if *asJSON && !*yes {
		fatalf("--json does not ask, and a reset cannot be taken back. To use it, add --yes")
	}

	origin := strings.TrimRight(*ctrl, "/")
	resets := readResets(origin, mustGET(origin, resetsPath))
	usage, _ := readUsage(origin)
	now := evaluatedAt(resets.EvaluatedAt)
	a, err := findResetAccount(resets, usage, rest[0])
	if err != nil {
		fatalf("%v", err)
	}
	title := accountTitle(resets.Titles, a)
	if resets.DryRun {
		fatalf("a dry run is on, and no reset is used during one. Turn it off in Settings first: conduit dashboard")
	}
	reset, err := pickReset(a, title, *id, now)
	if err != nil {
		fatalf("%v", err)
	}
	if at, unseen := unseenReset(a, now); unseen && a.LastReset.ID != reset.ID {
		fatalf("a reset was used on %s %s, and OpenAI does not show it yet. Another one now could be wasted. Try again in a few minutes", title, ago(at, now))
	}
	account := firstNonEmpty(a.ID, a.Name)
	if !*yes {
		// Conduit reads the account again before it uses a reset, so --yes leaves these to it.
		switch {
		case !hasReading(a, now):
			fatalf("Conduit has no current usage reading of %s, so it cannot say what a reset would give back. To use one anyway, add --yes", title)
		case spent(a.Usage.Weekly)+spent(a.Usage.Session) == 0:
			fatalf("there is nothing to refill on %s yet. The reset is still there", title)
		}
	}
	if !*asJSON {
		say(os.Stdout, whichReset(a, title, reset, now))
		for _, text := range resetEffect(a, now) {
			fmt.Println()
			say(os.Stdout, text)
		}
		fmt.Println()
	}
	if !*yes {
		confirmReset(fmt.Sprintf("conduit resets use %s --reset %s%s --yes", shellWord(account), shellWord(printable(reset.ID)), controlArg(fs, *ctrl)))
	}

	csrf, err := fetchControlCSRF(origin)
	if err != nil {
		fatalf("%s", alsoSay(err.Error(), "Nothing was used"))
	}
	out, status, err := sendControlMutation(http.MethodPost, origin+resetsPath, csrf,
		map[string]any{"op": "use", "account": account, "reset": reset.ID}, resetWait)
	if err != nil {
		fatalf("%s", alsoSay(err.Error(), mayBeUsed))
	}
	if *asJSON {
		fmt.Println(strings.TrimSpace(string(out)))
		if status >= 300 {
			os.Exit(1)
		}
		return
	}
	if status >= 300 {
		why := extractAPIError(out)
		if status >= 500 && strings.HasPrefix(why, "HTTP ") {
			why = alsoSay(why, mayBeUsed) // Something between here and Conduit answered, not Conduit.
		}
		fatalf("%s", why)
	}
	var done struct {
		Summary string `json:"summary"`
		Detail  string `json:"detail"`
	}
	_ = json.Unmarshal(out, &done)
	say(os.Stdout, sentence(done.Summary)+" "+done.Detail)
}

// unseenReset is when Conduit used the last reset of an account, while the usage does not show
// it. Within the hour that means that the figure is old.
func unseenReset(a pool.AccountStatus, now time.Time) (at time.Time, unseen bool) {
	if a.LastReset == nil || !hasReading(a, now) || a.LastReset.Shows(a.Usage) {
		return time.Time{}, false
	}
	at, err := time.Parse(time.RFC3339, a.LastReset.At)
	return at, err == nil && now.Sub(at) < time.Hour
}

// alsoSay adds a sentence to a message, which may already end in a full stop.
func alsoSay(message, more string) string {
	return strings.TrimSuffix(message, ".") + ". " + more
}

// findResetAccount finds the account a person means. An address or a name that an account of
// another provider shares still means one account, because only Codex has resets to use here.
func findResetAccount(resets resetsReply, usage usageReply, query string) (pool.AccountStatus, error) {
	a, err := pool.PoolSnapshot{Accounts: usage.Accounts}.FindAccount(query)
	if err == nil && a.Provider != pool.ProviderCodex {
		why := map[pool.Provider]string{
			pool.ProviderClaude:      ". Anthropic shows Claude resets only to its own software, so use one on Claude's own page",
			pool.ProviderXAI:         ". xAI offers no public way to use a reset safely, so use one on Grok's own page",
			pool.ProviderAntigravity: ". Google has announced no banked resets yet",
		}[a.Provider]
		return a, errors.New("Conduit can use banked resets on Codex accounts only" + why)
	}
	return pool.PoolSnapshot{Accounts: resetAccounts(resets, usage)}.FindAccount(firstNonEmpty(a.Name, query))
}

// pickReset is the reset a command means: the one it names, or else the first to expire.
func pickReset(a pool.AccountStatus, title, id string, now time.Time) (pool.BankedReset, error) {
	count, confirmed := resetCount(a, now)
	if !confirmed {
		switch {
		case id != "":
			return pool.BankedReset{ID: id}, nil // Conduit reads the balance again before it uses one.
		case a.LoginRejected || a.State == pool.StateSignedOut:
			return pool.BankedReset{}, fmt.Errorf("%s is signed out, so its banked resets cannot be read. Sign in again: conduit login codex", title)
		}
		return pool.BankedReset{}, fmt.Errorf("the banked resets of %s are not confirmed, because Conduit could not read them just now. Try again after the next usage check, or choose Check usage in the dashboard: conduit dashboard", title)
	}
	var ids []string
	if count > 0 {
		for _, r := range a.ResetCredits.Resets {
			if end, ok := resetEnd(r); ok && !end.After(now) {
				continue
			}
			if id == "" || r.ID == id {
				return r, nil
			}
			ids = append(ids, printable(r.ID))
		}
	}
	if len(ids) == 0 {
		return pool.BankedReset{}, fmt.Errorf("%s has no banked reset", title)
	}
	return pool.BankedReset{}, fmt.Errorf("%s has no banked reset %q. It has %s", title, id, listWords(ids))
}

// whichReset says which reset is about to be used, and how many there are.
func whichReset(a pool.AccountStatus, title string, r pool.BankedReset, now time.Time) string {
	count, confirmed := resetCount(a, now)
	if !confirmed {
		return fmt.Sprintf("This uses the banked reset %s on %s. Conduit could not read when it expires.", r.ID, title)
	}
	ends := "does not expire"
	if end, ok := resetEnd(r); ok {
		ends = "expires " + moment(end, now)
		if count > 1 && r == a.ResetCredits.Resets[0] {
			ends = "expires first, " + moment(end, now)
		}
	}
	if count == 1 {
		return fmt.Sprintf("%s has 1 banked reset, which %s (%s). This uses it.", title, ends, r.ID)
	}
	return fmt.Sprintf("%s has %s. This uses the one that %s (%s).", title, countOf(count, "banked reset"), ends, r.ID)
}

// spent is how much of an allowance is gone, in whole percent. It is 0 only when nothing is.
func spent(w *pool.UsageWindow) int {
	if w == nil || w.UsedPercent <= 0 {
		return 0
	}
	return max(1, 100-percentLeft(w.UsedPercent))
}

// windowSpan is how long an allowance runs from one refill to the next.
func windowSpan(w *pool.UsageWindow, usual time.Duration) time.Duration {
	if w != nil && w.PeriodSeconds > 0 {
		return time.Duration(w.PeriodSeconds) * time.Second
	}
	return usual
}

// resetEffect says in the numbers of the last reading what a reset does to an account now: what
// comes back, when it would next refill, and whether waiting would give more. It is empty when
// there is no reading, or nothing to refill.
func resetEffect(a pool.AccountStatus, now time.Time) []string {
	if !hasReading(a, now) {
		return nil
	}
	// The longest allowance in use decides, as it does for automatic use.
	week, session := a.Usage.Weekly, a.Usage.Session
	w, name, span := week, "week", windowSpan(week, 7*24*time.Hour)
	if span > 27*24*time.Hour {
		name = "month" // The smallest plan is counted by the month.
	}
	var text string
	switch {
	case spent(week) > 0:
		text = fmt.Sprintf("%d%% of the %s comes back", spent(week), name)
		if spent(session) > 0 {
			text += fmt.Sprintf(", and %d%% of the 5-hour window", spent(session))
		}
		text += fmt.Sprintf(". A new %s begins, so the account next refills about a %s from now, on %s", name, name, now.Add(span).Local().Format("Mon, Jan 2"))
		if week.ResetsAt != nil {
			text += ", instead of " + moment(time.UnixMilli(*week.ResetsAt), now)
		}
		text += "."
	case spent(session) > 0:
		text = fmt.Sprintf("%d%% of the 5-hour window comes back.", spent(session))
		if week != nil {
			text += " The " + name + " is still full, so it goes on as it is."
		}
		w, name, span = session, "5-hour window", windowSpan(session, 5*time.Hour)
	default:
		return nil
	}
	said := []string{text}
	if resetDoubt(a.Usage, now) == pool.DoubtLasts {
		passed := 100 * (1 - float64(time.UnixMilli(*w.ResetsAt).Sub(now))/float64(span))
		said = append(said, fmt.Sprintf("That gives back less than waiting would: %d%% of the %s is used and %d%% of it has passed. At this pace the rest lasts until the %s resets by itself.",
			spent(w), name, 100-percentLeft(passed), name))
	} else if w == week && (spent(week) == 100 || week.FullSince > 0) && w.ResetsAt != nil && canWait(a, now) {
		keeps := "this one does not expire"
		if end, ok := firstEnd(a); ok {
			keeps = "this one keeps until " + clock(end, now)
		}
		said = append(said, fmt.Sprintf("It can wait: the %s resets by itself %s, and %s.", name, ahead(w.ResetsAt, now), keeps))
	}
	return append(said, "This cannot be undone.")
}

// canWait reports whether waiting gives a used up account as much as its next reset would now.
// A pause has no say in that: it only keeps Conduit from using one early by itself.
func canWait(a pool.AccountStatus, now time.Time) bool {
	return !pool.PlanReset(a.Usage, a.ResetCredits, pool.PolicySettings{UseBankedResets: true}, now).Due(now)
}

// resetDoubt is what speaks against using a reset at this moment. It asks the rule that
// automatic use goes by, about a reset in its last minute.
func resetDoubt(u *pool.Usage, now time.Time) string {
	last := pool.BankedReset{ID: "last", ExpiresAt: now.Add(time.Minute).Format(time.RFC3339)}
	plan := pool.PlanReset(u, &pool.ResetCreditsInfo{Resets: []pool.BankedReset{last}}, pool.PolicySettings{UseBankedResets: true}, now)
	if plan == nil {
		return ""
	}
	return plan.Doubt
}

// confirmReset returns only when a person at a terminal says yes. exact is the command that
// uses this very reset without a question.
func confirmReset(exact string) {
	if !confirmed("Use it? [y/N] ", "nothing was used", exact) {
		fmt.Println("Nothing was used.")
		os.Exit(1)
	}
}

// confirmed asks a person at a terminal. Where nobody can answer, it says what did not happen,
// and which command does it without a question.
func confirmed(question, outcome, exact string) bool {
	refuse := func(why string) {
		fatalf("%s, because %s. If this is what you want: %s", outcome, why, exact)
	}
	if !terminal(os.Stdin) || !terminal(os.Stdout) {
		refuse("there is no terminal to ask in")
	}
	fmt.Print(question)
	yes, answered := readYes(os.Stdin)
	if !answered {
		fmt.Println()
		refuse("there was no answer") // Also what the null device gives, which passes for a terminal.
	}
	return yes
}

// controlArg repeats the address in a command to paste. Without it, that command would go to
// another Conduit than the one that was asked.
func controlArg(fs *flag.FlagSet, address string) string {
	if !flagVisited(fs, "control") {
		return ""
	}
	return " --control " + shellWord(printable(address))
}

// readYes reads one answer. Anything but a yes is a no, and no line at all is no answer.
func readYes(in io.Reader) (yes, answered bool) {
	line, err := bufio.NewReader(in).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, true
	}
	return false, err == nil
}

// --- conduit resets auto ---

func autoResets(flags, rest []string) {
	fs := flag.NewFlagSet("resets auto", flag.ExitOnError)
	ctrl := endpointFlag(fs, "control", defaultControlURL(), "Dashboard address")
	asJSON := jsonFlag(fs, "Print the reply as JSON")
	yes := fs.Bool("yes", false, "Do not ask, even if this uses a reset at once")
	before := fs.String("before", "", "The `time` between using a reset and its end, from 5m to 48h or 2d. Without it the saved time stays, 5m at first")
	describe(fs, "conduit resets auto on|off [--before 1h] [--yes] [--json]",
		"Let Conduit use banked resets before they expire, or leave them to you. It is off until you turn",
		"it on, because a reset cannot be taken back.",
		"",
		"Conduit uses the reset that expires first, 5 minutes before the end or as long before as you say.",
		"It uses one sooner when an account is used up and waiting would give back less. It leaves one alone",
		"when using it would cost more than it gives: a reset begins a new week, so while enough is left it",
		"only moves the next refill back. In the burn order, a reset that Conduit is going to use counts as",
		"the date the account resets, because what is left by then is refilled anyway. On a paused account",
		"Conduit waits for the time you chose, even when it is used up.",
		"",
		"Conduit has to be running at that time and its computer awake. If it sleeps, choose a longer time.",
		"Before the last ten minutes, a reset then has to give back at least a tenth of the week.",
		"",
		"If this would use a reset at once, it says on which account and asks first.")
	_ = fs.Parse(flags)
	on, ok := map[string]bool{"on": true, "off": false}[strings.ToLower(strings.Join(rest, " "))]
	if !ok {
		fatalf("usage: conduit resets auto on|off [--before 1h] [--yes] [--control URL] [--json]")
	}
	body, exact := map[string]any{"op": "automatic", "on": on}, "conduit resets auto on"
	if flagVisited(fs, "before") {
		minutes, err := parseLead(*before)
		if err != nil {
			fatalf("%v", err)
		}
		body["leadMinutes"] = minutes
		exact += " --before " + *before
	}
	if *yes {
		body["named"] = []string{"*"}
	}
	origin := strings.TrimRight(*ctrl, "/")
	mustGET(origin, resetsPath) // An older Conduit says so here.
	out, status, err := mutateAsking(origin, resetsPath, body, *asJSON, "Turn it on? [y/N] ", exact+controlArg(fs, *ctrl)+" --yes")
	if err != nil {
		fatalf("%v", err)
	}
	if *asJSON {
		fmt.Println(strings.TrimSpace(string(out)))
		if status >= 300 {
			os.Exit(1)
		}
		return
	}
	if status >= 300 {
		fatalf("%s", extractAPIError(out))
	}
	writeAutomatic(os.Stdout, out)
}

// mutateAsking sends a change that can use banked resets in the same second. Then Conduit names
// the accounts and changes nothing until it hears that somebody knows. exact is the command that
// does it without a question.
func mutateAsking(origin, path string, body map[string]any, asJSON bool, question, exact string) ([]byte, int, error) {
	out, status, err := doControlMutation(http.MethodPost, origin, path, body)
	if err != nil || status != http.StatusPreconditionRequired {
		return out, status, err
	}
	var asks struct {
		Error  string `json:"error"`
		AtOnce []struct {
			Account string `json:"account"`
		} `json:"atOnce"`
	}
	if json.Unmarshal(out, &asks) != nil || asks.Error == "" {
		fatalf("could not read the reply from %s", bareOrigin(origin))
	}
	if asJSON {
		fatalf("%s. To do it, add --yes", asks.Error)
	}
	say(os.Stdout, sentence(asks.Error))
	if !confirmed(question, "nothing was changed", exact) {
		fmt.Println("Nothing was changed.")
		os.Exit(1)
	}
	named := []string{}
	for _, a := range asks.AtOnce {
		named = append(named, a.Account)
	}
	body["named"] = named
	return doControlMutation(http.MethodPost, origin, path, body)
}

// parseLead reads how long before its end a reset is used: 90m or 12h, and 1d or 2d as well.
// The server takes whole minutes. A part of one counts as a whole, which is sooner and so safe.
func parseLead(text string) (int, error) {
	lead, err := time.ParseDuration(text)
	if days, ok := strings.CutSuffix(text, "d"); ok {
		var n int64
		n, err = strconv.ParseInt(days, 10, 16)
		lead = time.Duration(n) * 24 * time.Hour
	}
	if err != nil {
		return 0, fmt.Errorf("--before takes a time such as 30m, 12h or 2d, not %q", text)
	}
	if lead < pool.DefaultResetLeadMinutes*time.Minute || lead > pool.MaxResetLeadMinutes*time.Minute {
		return 0, errors.New("choose between 5 minutes and 48 hours")
	}
	return int((lead + time.Minute - 1) / time.Minute), nil
}

// leadText is a number of minutes as people say it: "5 minutes", "1 hour".
func leadText(minutes int) string {
	if minutes >= 60 && minutes%60 == 0 {
		return countOf(minutes/60, "hour")
	}
	return countOf(minutes, "minute")
}

func writeAutomatic(w io.Writer, raw []byte) {
	var saved struct {
		Summary     string `json:"summary"`
		Automatic   bool   `json:"automatic"`
		LeadMinutes int    `json:"leadMinutes"`
	}
	_ = json.Unmarshal(raw, &saved)
	lead := leadText(saved.LeadMinutes) + " before the end"
	if !saved.Automatic {
		say(w, sentence(saved.Summary)+" The time is kept for later: "+lead+".")
		return
	}
	say(w, saved.Summary+": "+lead+", or sooner when an account is used up and waiting would give back less.")
	say(w, "Conduit has to be running then, and its computer awake.")
	if saved.LeadMinutes < 12*60 {
		fmt.Fprintln(w, asTyped("If it sleeps, choose a longer time: conduit resets auto on --before 12h"))
	}
}
