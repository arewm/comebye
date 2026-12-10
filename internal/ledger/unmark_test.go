package ledger

import (
	"path/filepath"
	"testing"
	"time"
)

func TestClearMarkFor(t *testing.T) {
	s, err := Open(filepath.Join(t.TempDir(), "ledger.json"))
	if err != nil {
		t.Fatal(err)
	}
	at := time.Now().UTC().Add(-time.Hour)
	if _, err := s.SetMark(Mark{AgentID: "h/w1:p1", Name: "one", By: "coord", Reason: "done", At: at}); err != nil {
		t.Fatal(err)
	}
	// Another mark's time: left alone.
	if ok, err := s.ClearMarkFor("h/w1:p1", at.Add(time.Second), Unmark{Reason: "x"}); ok || err != nil {
		t.Fatalf("cleared a mark made at another time: %v %v", ok, err)
	}
	if ok, err := s.ClearMarkFor("h/w1:p1", at, Unmark{By: "hub", Reason: "unmarked: you chatted with it at 10:00"}); !ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	if len(s.Marks()) != 0 {
		t.Fatalf("marks = %+v", s.Marks())
	}
	us := s.Unmarks()
	if len(us) != 1 || us[0].Name != "one" || us[0].MarkBy != "coord" || us[0].MarkReason != "done" || !us[0].MarkAt.Equal(at) || us[0].At.IsZero() {
		t.Fatalf("unmarks = %+v", us)
	}
	// It survives a reopen, and marking again drops it.
	s2, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	if len(s2.Unmarks()) != 1 {
		t.Fatalf("reopened unmarks = %+v", s2.Unmarks())
	}
	if _, err := s2.SetMark(Mark{AgentID: "h/w1:p1"}); err != nil {
		t.Fatal(err)
	}
	if len(s2.Unmarks()) != 0 {
		t.Fatalf("unmarks after a new mark = %+v", s2.Unmarks())
	}
	// Old records are pruned.
	s2.mu.Lock()
	s2.data.Unmarks = []*Unmark{{AgentID: "h/old", At: time.Now().Add(-unmarkKeep - time.Hour)}, {AgentID: "h/new", At: time.Now()}}
	s2.mu.Unlock()
	if us := s2.Unmarks(); len(us) != 1 || us[0].AgentID != "h/new" {
		t.Fatalf("pruned = %+v", us)
	}
}
