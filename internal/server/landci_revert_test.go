package server

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/ledger"
)

// Red CI after a landing push (#149): while the worker is on its turn
// (landed, no landing report yet) the hub keeps the slot and holds the
// "CI failed" notice; the worker reruns, reverts its own commit and
// reports; the notice then says it reverted, with the revert commit.
func TestRedCIHeldThenToldWithRevert(t *testing.T) {
	s, r, e, _ := landingFix(t)
	land(t, s, `{"agent_id":"desk/w2:p1","note":"ok"}`)
	landed := r.landCherryPick(t)
	git(t, r.wt, "fetch", "-q", "origin")
	runs := `[{"status":"completed","conclusion":"failure","url":"https://ci/1","name":"test"}]`
	old := ghRuns
	ghRuns = func(_ context.Context, _, sha string) ([]byte, error) { return []byte(runs), nil }
	defer func() { ghRuns = old }()
	again := func() {
		s.coord.mu.Lock()
		delete(s.coord.landSched, e.ID)
		s.coord.mu.Unlock()
		settleOnce(t, s)
	}
	settleOnce(t, s) // landed, before the worker's report
	g, _ := s.ledger.Get(e.ID)
	if g.Status != ledger.Landed || !g.AwaitLandReport {
		t.Fatalf("landed early: %s await=%v", g.Status, g.AwaitLandReport)
	}
	if q := s.queueStateOf("desk/w2:p1"); q == nil || !q.Turn {
		t.Fatalf("the landed worker should keep its slot through CI: %+v", q)
	}
	s.ledger.CallbackDone(g.ID, g.Callback.At, ledger.CallbackDelivered, "desk/w1:p1", time.Now())

	again() // CI red: held, not told
	g, _ = s.ledger.Get(e.ID)
	if g.LandCheck.CI == nil || g.LandCheck.CI.State != ledger.CIFailure || g.LandCheck.CI.Told || g.Callback.State == ledger.CallbackPending {
		t.Fatalf("red CI on the worker's turn was told: %+v %+v", g.LandCheck.CI, g.Callback)
	}
	if g.LandCheck.CI.Revert != ledger.RevertNo {
		t.Fatalf("not reverted yet: %+v", g.LandCheck.CI)
	}
	if got := s.ledger.LandingsToCheck(); len(got) != 1 || ciOver(got[0], time.Now()) {
		t.Fatal("an untold red CI must stay watched")
	}

	// Still red after the rerun: the worker reverts its commit and reports.
	git(t, r.repo, "revert", "--no-edit", landed)
	git(t, r.repo, "push", "-q", "origin", "main")
	revert := git(t, r.repo, "rev-parse", "HEAD")
	if _, ok, _ := s.ledger.Report("desk/w2:p1", "## Summary\nCI red after a rerun; reverted", time.Now()); !ok {
		t.Fatal("landing report refused")
	}
	if q := s.queueStateOf("desk/w2:p1"); q != nil {
		t.Fatalf("the report frees the slot: %+v", q)
	}
	again()
	g, _ = s.ledger.Get(e.ID)
	ci := g.LandCheck.CI
	if !ci.Told || g.Callback == nil || g.Callback.State != ledger.CallbackPending || ci.Revert != ledger.RevertYes || ci.RevertSHA != revert {
		t.Fatalf("after the report: ci %+v callback %+v (revert %s)", ci, g.Callback, revert)
	}
	txt := callbackText(g, false)
	if !strings.Contains(txt, "CI FAILED") || !strings.Contains(txt, "the worker reverted its commits") || !strings.Contains(txt, shortSHA(revert)) {
		t.Fatalf("notice = %s", txt)
	}
	if got := s.ledger.LandingsToCheck(); len(got) != 0 {
		t.Fatalf("told: nothing left to follow: %+v", got)
	}
}

func TestCIPhraseRevert(t *testing.T) {
	for _, c := range []struct {
		ci   ledger.CI
		want string
	}{
		{ledger.CI{State: ledger.CIFailure, Revert: ledger.RevertYes, RevertSHA: "0123456789abcdef"}, "the worker reverted its commits on the base (revert 0123456789ab)"},
		{ledger.CI{State: ledger.CIFailure, Revert: ledger.RevertNo}, "did NOT revert its commits"},
		{ledger.CI{State: ledger.CIFailure}, "could not tell whether the worker reverted"},
	} {
		if got := ciPhrase(&c.ci); !strings.Contains(got, c.want) || !strings.Contains(got, "CI FAILED") {
			t.Errorf("%+v: %q lacks %q", c.ci, got, c.want)
		}
	}
	if got := ciPhrase(&ledger.CI{State: ledger.CISuccess, Revert: ledger.RevertNo}); got != " (CI is green)" {
		t.Errorf("green = %q", got)
	}
}

func TestUpTextHoldsThroughCI(t *testing.T) {
	up := upText("main", "tools/ci/prelanding.sh")
	for _, want := range []string{"you hold the slot until you report, through CI after your push", "one rerun of failed jobs; still red, revert your own commits"} {
		if !strings.Contains(up, want) {
			t.Errorf("up text lacks %q: %s", want, up)
		}
	}
}
