package server

import (
	"net/http"
	"strings"

	"github.com/jhjaggars/comebye/internal/ledger"
)

// ledgerFilter narrows GET /api/ledger: ?ticket=, ?repo= and ?plan=, all
// of which must match (AND). It runs before the removed-entries cut and
// before the read-scope filters, which still apply to what it keeps.
type ledgerFilter struct {
	ticket, repo, plan string
}

func ledgerFilterOf(r *http.Request) ledgerFilter {
	q := r.URL.Query()
	return ledgerFilter{
		ticket: strings.TrimSpace(q.Get("ticket")),
		repo:   strings.TrimSpace(q.Get("repo")),
		plan:   strings.TrimSpace(q.Get("plan")),
	}
}

func (f ledgerFilter) on() bool { return f.ticket != "" || f.repo != "" || f.plan != "" }

func (f ledgerFilter) match(e ledger.Entry) bool {
	return (f.ticket == "" || strings.EqualFold(e.Ticket, f.ticket)) &&
		(f.repo == "" || e.RepoName == f.repo) &&
		(f.plan == "" || e.PlanID == f.plan)
}

func (f ledgerFilter) entries(es []ledger.Entry) []ledger.Entry {
	if !f.on() {
		return es
	}
	out := []ledger.Entry{}
	for _, e := range es {
		if f.match(e) {
			out = append(out, e)
		}
	}
	return out
}

// plans keeps the named plan for ?plan=, and for ?ticket= or ?repo= the
// plans with a member among the kept entries.
func (f ledgerFilter) plans(ps []planView, kept []ledger.Entry) []planView {
	if !f.on() {
		return ps
	}
	in := map[string]bool{}
	for _, e := range kept {
		if e.PlanID != "" {
			in[e.PlanID] = true
		}
	}
	out := []planView{}
	for _, p := range ps {
		if (f.plan == "" || p.ID == f.plan) && ((f.ticket == "" && f.repo == "") || in[p.ID]) {
			out = append(out, p)
		}
	}
	return out
}
