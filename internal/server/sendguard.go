package server

import (
	"regexp"
	"strings"
	"time"
)

// The send guard: what an agent sends another agent (comebye prompt, prompt
// --queue, and a handoff's brief) may not grant a force-push or hand over a
// kubectl delete over a label filter or across all namespaces, unless the
// user's approval is attached. Both have done real damage when a coordinator
// passed them on as if they were the user's: a force-push rewrites pushed
// history, and a filter delete removes whatever happens to match, wherever.
//
// The approval is a to-do the user answered in the app (not an answer a
// coordinator relayed) with "ok", "ok 1", "yes" or "approved", in the last
// day: the sender passes its id (--approved TODO_ID). Without it the hub
// refuses with 403 needs_approval and the agent is told to ask with a
// decision to-do.
//
// It looks for the risky wording in each clause and lets a clause pass when
// the wording is negated there ("never force-push", "do not use --force",
// "force-push is not allowed"), so a brief that repeats the rule is not
// refused. It is a guard against a well-meaning agent passing on something
// it should not, like the side check; not against an agent set on getting
// round it.

var (
	// forceRE: a force-push, as a flag or in words.
	forceRE = regexp.MustCompile(`(?i)((?:--|\b)force-with-lease\b|(?:--|\b)force-if-includes\b|--force\b|\bforce[- ]?push(es|ed|ing)?\b|\bgit\s+push\b[^\n]*\s-f\b|\bpush\s+-f\b)`)
	// kubeDeleteRE: a kubectl (or oc) delete; filterRE what makes it a
	// filter or all-namespaces delete, on the same line.
	kubeDeleteRE = regexp.MustCompile(`(?i)\b(kubectl|oc)\b[^\n]*?\bdelete\b([^\n]*)`)
	filterRE     = regexp.MustCompile(`(?:^|\s)(-l\S*|--selector\b|-A\b|--all-namespaces\b|-[a-zA-Z]*[lA][a-zA-Z]*\b)`)
	// negBeforeRE: a negation earlier in the clause.
	negBeforeRE = regexp.MustCompile(`(?i)\b(never|not|no|don'?t|doesn'?t|mustn'?t|cannot|can'?t|won'?t|shouldn'?t|without|avoid|forbid(den)?|prohibit(ed)?|refuse|nor|stop)\b`)
	// negAfterRE: the clause says the thing is not allowed.
	negAfterRE = regexp.MustCompile(`(?i)^\W*(\S+\s+){0,3}?(is|are)\s+(not|never)\b|^[^.;]{0,40}\b(forbidden|prohibited|not allowed|not ok|not okay|off[- ]limits)\b`)
	// clauseSplitRE splits a line into clauses.
	clauseSplitRE = regexp.MustCompile(`[.;!?]\s|[.;!?]$|,\s+(?:but|and then|then)\s|\s[—–]\s|:\s`)
)

// guardHit names what the guard found in text ("" when nothing).
func guardHit(text string) string {
	for _, line := range strings.Split(text, "\n") {
		for _, clause := range clauseSplitRE.Split(line, -1) {
			if hit := clauseHit(clause); hit != "" {
				return hit
			}
		}
	}
	return ""
}

func clauseHit(clause string) string {
	for _, m := range forceRE.FindAllStringIndex(clause, -1) {
		if !negated(clause, m[0], m[1]) {
			return "a force-push (" + strings.TrimSpace(clause[m[0]:m[1]]) + ")"
		}
	}
	for _, m := range kubeDeleteRE.FindAllStringSubmatchIndex(clause, -1) {
		rest := clause[m[4]:m[5]]
		if !filterRE.MatchString(rest) {
			continue
		}
		if !negated(clause, m[0], m[1]) {
			return "a kubectl delete over a label filter or all namespaces"
		}
	}
	return ""
}

func negated(clause string, start, end int) bool {
	return negBeforeRE.MatchString(clause[:start]) || negAfterRE.MatchString(clause[end:])
}

// approvalOK reports whether id is a to-do the user answered in the app with
// an ok in the last day, and why not.
func (s *Server) approvalOK(id string) (bool, string) {
	if s.todos == nil {
		return false, "this hub keeps no to-do list"
	}
	it, ok := s.todos.get(strings.TrimSpace(id))
	switch {
	case !ok:
		return false, "no to-do " + id
	case it.Answer == nil:
		return false, "to-do " + id + " has no answer yet"
	case it.Answer.Via != "app":
		return false, "to-do " + id + " was not answered by the user in the app (a relayed answer does not count)"
	case !approvedText.MatchString(it.Answer.Text):
		return false, "to-do " + id + " was not answered ok"
	case time.Since(it.Answer.At) > approvalMaxAge:
		return false, "the answer to to-do " + id + " is more than a day old: ask again"
	}
	return true, ""
}

// approvedText: "ok", "ok 1", "yes", "approved" (and nothing after but
// spaces or a full stop). "ok 2" is not: by convention option 1 is the yes.
var approvedText = regexp.MustCompile(`(?i)^\s*(ok(\s+1)?|yes|approved?)\s*\.?\s*$`)

const approvalMaxAge = 24 * time.Hour

// checkText is the send guard part of checkSend: an agent's text that grants
// a force-push or a filter delete needs the user's approval.
func (s *Server) checkText(c caller, text, approved string) *sideRefusal {
	if !c.agent() || text == "" {
		return nil
	}
	hit := guardHit(text)
	if hit == "" {
		return nil
	}
	why := ""
	if approved != "" {
		ok, reason := s.approvalOK(approved)
		if ok {
			return nil
		}
		why = " The approval given does not count: " + reason + "."
	}
	return &sideRefusal{code: "needs_approval", message: "refused by the send guard: the text grants " + hit +
		", which only the user may allow." + why + " Ask the user with a decision to-do (comebye todo add --kind decision, option 1 the yes) naming exactly what would run, and once they answer ok in the app, send it again with --approved TODO_ID. Do not reword it to get past this check."}
}
