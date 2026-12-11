package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/ledger"
)

// A scoped coordinator cannot reach another project's entry by ?ticket=,
// and the filter narrows plans to those with a matching member.
func TestLedgerFilterScope(t *testing.T) {
	rg := newScopeReadRig(t, "work", true)
	s := rg.s
	for _, id := range []string{rg.homePlanE.ID, rg.workPlanE.ID} {
		s.ledger.Update(id, func(e *ledger.Entry) { e.Ticket = "LWLP-1" })
	}
	body := get(t, s, "/api/ledger?ticket=lwlp-1", coordHdr)
	if !strings.Contains(body, "feat/work-plan") || strings.Contains(body, "feat/home-plan") || strings.Contains(body, rg.homePlan) {
		t.Fatalf("scoped ?ticket= = %s", body)
	}
	if strings.Contains(body, "feat/work-land") {
		t.Fatalf("filter let an untagged entry through: %s", body)
	}
	body = get(t, s, "/api/ledger?ticket=LWLP-1", userHdr)
	if !strings.Contains(body, "feat/home-plan") || strings.Contains(body, rg.barePlan) {
		t.Fatalf("user ?ticket= = %s", body)
	}
	body = get(t, s, "/api/ledger?plan="+rg.workPlan+"&repo=work-proj", userHdr)
	var v ledgerView
	json.Unmarshal([]byte(body), &v)
	if len(v.Entries) != 1 || v.Entries[0].ID != rg.workPlanE.ID || len(v.Plans) != 1 || v.Plans[0].ID != rg.workPlan {
		t.Fatalf("?plan&repo = %s", body)
	}
}

// The filter runs before the removed-entries cut: an old removed member of
// a ticket is still listed.
func TestLedgerFilterBeforeCut(t *testing.T) {
	s := newServer(t, Config{HostName: "desk", StateDir: t.TempDir()}, nil, nil)
	s.ledger.Add(ledger.Entry{Host: "desk", RepoName: "r", Branch: "fix/OLD-1", Status: ledger.Removed, Ticket: "OLD-1"})
	for i := 0; i < removedShown+3; i++ {
		s.ledger.Add(ledger.Entry{Host: "desk", RepoName: "r", Branch: fmt.Sprintf("b%d", i), Status: ledger.Removed})
	}
	if body := get(t, s, "/api/ledger", userHdr); strings.Contains(body, "fix/OLD-1") {
		t.Fatalf("unfiltered list kept the old removed entry")
	}
	if body := get(t, s, "/api/ledger?ticket=OLD-1", userHdr); !strings.Contains(body, "fix/OLD-1") {
		t.Fatalf("?ticket= lost the old removed entry: %s", body)
	}
}

func TestPlanAttach(t *testing.T) {
	rg := newScopeReadRig(t, "work", true)
	s := rg.s
	p, _ := s.ledger.AddPlan(ledger.Plan{Title: "new", Size: 2})
	free, _ := s.ledger.Add(ledger.Entry{Host: "desk", RepoName: "work-proj", Branch: "feat/free", AgentID: "desk/w6:p6", Status: ledger.Running})
	home, _ := s.ledger.Add(ledger.Entry{Host: "desk", RepoName: "home-proj", Branch: "feat/home-free", AgentID: "desk/w7:p7", Status: ledger.Running})
	post := func(hdr map[string]string, plan, body string) (int, string) {
		w := do(s, "POST", "/api/plans/"+plan+"/members", hdr, body)
		return w.Code, w.Body.String()
	}
	cases := []struct {
		name       string
		hdr        map[string]string
		plan, body string
		code       int
		want       string
	}{
		{"unknown plan", userHdr, "pl_nope", `{"entry":"` + free.ID + `"}`, 404, "unknown_plan"},
		{"unknown entry", userHdr, p.ID, `{"entry":"nope"}`, 404, "unknown_entry"},
		{"not a coordinator", agentHdr("w2:p1"), p.ID, `{"entry":"` + free.ID + `"}`, 403, "not_yours"},
		{"out of scope", coordHdr, p.ID, `{"entry":"` + home.ID + `"}`, 403, "out_of_scope"},
		{"in another plan", userHdr, p.ID, `{"entry":"` + rg.workPlanE.ID + `"}`, 409, "in_other_plan"},
		{"by branch", coordHdr, p.ID, `{"entry":"feat/free"}`, 200, `"plan_id":"` + p.ID},
		{"own entry", agentHdr("w2:p1"), p.ID, `{"entry":"` + rg.home.ID + `"}`, 200, p.ID},
		{"full", userHdr, p.ID, `{"entry":"` + home.ID + `"}`, 409, "plan_full"},
	}
	for _, c := range cases {
		if code, body := post(c.hdr, c.plan, c.body); code != c.code || !strings.Contains(body, c.want) {
			t.Errorf("%s: %d %s", c.name, code, body)
		}
	}
	q, _ := s.ledger.AddPlan(ledger.Plan{Title: "settled", Size: 1})
	done, _ := s.ledger.Add(ledger.Entry{Host: "desk", RepoName: "home-proj", Branch: "feat/done", Status: ledger.Failed, PlanID: q.ID})
	_ = done
	s.evalPlans()
	if code, body := post(userHdr, q.ID, `{"entry":"`+home.ID+`"}`); code != http.StatusConflict || !strings.Contains(body, "plan_settled") {
		t.Errorf("settled: %d %s", code, body)
	}
}

// A queued step is tagged with its ticket when it is queued and keeps it
// when it starts; an explicit ticket wins and "none" turns derivation off.
func TestHandoffTicket(t *testing.T) {
	s, _ := afterServer(t)
	p := newPlanOn(t, s, `{"title":"t","size":4}`)
	research, _ := s.ledger.Add(ledger.Entry{Host: "kube", RepoName: "proj", Branch: "research/x", AgentID: "kube/wR:p1", PaneID: "wR:p1",
		Status: ledger.Running, PlanID: p.ID})
	code, q := queue(t, s, p.ID, "fix/lwlp-5-x", `"research/x"`)
	if code != 200 || q.Ticket != "LWLP-5" || q.TicketSource != "branch" {
		t.Fatalf("queued = %d %+v", code, q)
	}
	s.ledger.Report(research.AgentID, "## Summary\nok", time.Now())
	s.observeLedger(nil)
	waitFor(t, func() bool { g, _ := s.ledger.Get(q.ID); return g.Status == ledger.Running })
	if g, _ := s.ledger.Get(q.ID); g.Ticket != "LWLP-5" {
		t.Fatalf("started entry lost its ticket: %+v", g)
	}
	hand := func(branch, ticket string) *httptest.ResponseRecorder {
		return do(s, "POST", "/api/handoffs", nil, `{"host":"kube","repo":"/home/k/code/proj","branch":"`+branch+`","kind":"claude","brief":"b","ticket":"`+ticket+`"}`)
	}
	if w := hand("fix/LWLP-6", "bad ticket!"); w.Code != 400 || !strings.Contains(w.Body.String(), "bad_ticket") {
		t.Fatalf("bad ticket = %d %s", w.Code, w.Body)
	}
	for _, c := range []struct{ branch, ticket, want, src string }{
		{"fix/LWLP-6", "OPS-1", "OPS-1", "request"},
		{"fix/LWLP-7", "none", "", ""},
	} {
		w := hand(c.branch, c.ticket)
		var r struct{ Entry ledger.Entry }
		json.Unmarshal(w.Body.Bytes(), &r)
		if w.Code != 200 || r.Entry.Ticket != c.want || r.Entry.TicketSource != c.src {
			t.Errorf("%s/%s = %d %s", c.branch, c.ticket, w.Code, w.Body)
		}
	}
}
