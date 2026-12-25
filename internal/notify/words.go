package notify

import "github.com/kylebegeman/conduit/internal/pool"

// Desktop notifications can appear on a locked screen, so every sentence is fixed text. The
// one part that changes is the provider's own name, never the name the reader gave it. The
// alert rules in internal/alerts say the same things in the same words.
const (
	CannotCheck = "Conduit cannot check usage right now."
	CanCheck    = "Conduit can check usage again."
)

// label is empty for anything but a provider Conduit knows.
func label(p pool.Provider) string {
	if !pool.IsValidProvider(string(p)) {
		return ""
	}
	return pool.ProviderNames(nil).Label(p)
}

// one names something of a provider without saying which: "A Claude account".
func one(p pool.Provider, noun string) string {
	switch name := label(p); {
	case name == "" && noun == "account":
		return "An account"
	case name == "":
		return "A " + noun
	case p == pool.ProviderXAI:
		return "An " + name + " " + noun
	default:
		return "A " + name + " " + noun
	}
}

// Account begins a sentence about one account of a provider.
func Account(p pool.Provider) string { return one(p, "account") }

// NobodyLeft says that a provider has stopped.
func NobodyLeft(p pool.Provider) string {
	if name := label(p); name != "" {
		return "No " + name + " account can take requests."
	}
	return "No account can take requests."
}

// RunningAgain says that NobodyLeft is over.
func RunningAgain(p pool.Provider) string {
	if name := label(p); name != "" {
		return name + " can take requests again."
	}
	return "Conduit can take requests again."
}

func signInAgain(p pool.Provider) string { return Account(p) + " needs you to sign in again." }

func unchecked(p pool.Provider) string {
	return Account(p) + "'s usage has not been checked for 30 minutes."
}

func checkedAgain(p pool.Provider) string { return Account(p) + "'s usage can be checked again." }

func paidOn(p pool.Provider) string {
	return Account(p) + " has paid extra usage on. Requests may cost money."
}

func paidUnknown(p pool.Provider) string {
	return "Conduit cannot tell whether a " + label(p) + " account has paid extra usage on."
}

func paidOff(p pool.Provider) string { return Account(p) + " has paid extra usage off." }

func onlyCredits(p pool.Provider) string { return label(p) + " can only run on credits now." }

func withoutCredits(p pool.Provider) string { return label(p) + " can run without credits again." }

func resetsSoon(p pool.Provider) string {
	return Account(p) + " has allowance left that resets soon."
}

func usedReset(p pool.Provider) string {
	return "Conduit used a banked reset. " + Account(p) + " is refilled."
}

func modelBack(p pool.Provider) string {
	return one(p, "model") + " you are waiting for can run again."
}

func modelOnCredits(p pool.Provider) string {
	return one(p, "model") + " you are waiting for can run again, but only on credits."
}
