package ledger

import (
	"regexp"
	"strings"
)

// ticketRE is a tracker key such as LWLP-7108. Boundaries are any
// character that is not a letter or digit, so "/", "_", "-" and "." in a
// branch all separate it.
var ticketRE = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])([A-Z][A-Z0-9]+-[0-9]+)(?:$|[^A-Za-z0-9])`)

// TicketRE bounds an explicit ticket value (`comebye handoff --ticket`).
var TicketRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)

// DeriveTicket returns the first tracker key in a branch name, upper-cased,
// or "" when there is none. Only the branch is read, never the brief.
func DeriveTicket(branch string) string {
	m := ticketRE.FindStringSubmatch(branch)
	if m == nil {
		return ""
	}
	return strings.ToUpper(m[1])
}

// ResolveTicket picks an entry's ticket: an explicit value wins ("none"
// turns derivation off), else the branch's key. It returns the ticket and
// its source ("request", "branch", or "" for none).
func ResolveTicket(explicit, branch string) (ticket, source string) {
	switch t := strings.TrimSpace(explicit); {
	case strings.EqualFold(t, "none"):
		return "", ""
	case t != "":
		return t, "request"
	}
	if t := DeriveTicket(branch); t != "" {
		return t, "branch"
	}
	return "", ""
}
