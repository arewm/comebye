package ledger

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/herdr"
)

// A worker whose report drew a format warning files a corrected one a few
// seconds later, in the same turn: the requester hears once (whether the
// first notice went out already or is still waiting), the count goes up,
// and the report on file is the corrected one. A real report later, after
// more work, still notifies; progress notes in between change nothing.
func TestRefiledReportIsOneNotice(t *testing.T) {
	for _, delivered := range []bool{true, false} {
		path := filepath.Join(t.TempDir(), "ledger.json")
		s, _ := Open(path)
		e, _ := s.Add(Entry{AgentID: "desk/w9:p1", Status: Running, ReplyTo: &Ref{AgentID: "desk/w1:p1"}})
		work := []herdr.AgentInfo{agent(e.AgentID, herdr.StatusWorking)}
		idle := []herdr.AgentInfo{agent(e.AgentID, herdr.StatusIdle)}
		now := time.Now()
		notices := 0
		count := func() {
			if len(s.PendingCallbacks()) == 1 {
				settle(t, s, e.ID)
				notices++
			}
		}
		s.Observe(work, now)
		if _, ok, _ := s.Note(e.AgentID, "tests running", "tests", now); !ok {
			t.Fatal("note refused")
		}
		if n := len(s.PendingCallbacks()); n != 0 {
			t.Fatalf("a progress note queued %d notices", n)
		}
		s.Report(e.AgentID, "## Summary\ndone\n## Verification\nok", now)
		if delivered {
			count()
		}
		now = now.Add(20 * time.Second)
		s.Observe(work, now) // still the report turn
		g, ok, _ := s.Report(e.AgentID, "## Summary\ndone\n## Verification\nVerified live: ok", now)
		if !ok || g.ReportSeq != 2 || g.FinalReport != "## Summary\ndone\n## Verification\nVerified live: ok" {
			t.Fatalf("refile = %+v", g)
		}
		count()
		now = now.Add(10 * time.Second)
		s.Observe(idle, now)
		count()
		if notices != 1 {
			t.Fatalf("delivered=%v: warned-then-fixed report gave %d notices, want 1", delivered, notices)
		}
		// Idle rounds with no report, and a restart, add nothing.
		s, _ = Open(path)
		for i := 0; i < 2; i++ {
			now = now.Add(5 * time.Minute)
			s.Observe(work, now)
			now = now.Add(time.Minute)
			s.Observe(idle, now)
			count()
		}
		if notices != 1 {
			t.Fatalf("delivered=%v: idle rounds after the refile gave %d notices", delivered, notices)
		}
		// More work, then a real report: a new notice.
		now = now.Add(time.Minute)
		s.Observe(work, now)
		if _, ok, _ := s.Note(e.AgentID, "follow-up running", "", now); !ok {
			t.Fatal("note refused")
		}
		s.Report(e.AgentID, "## Summary\nthe follow-up too", now)
		count()
		if notices != 2 {
			t.Fatalf("delivered=%v: a later real report gave %d notices total, want 2", delivered, notices)
		}
	}
}

// Past the window, or once the worker went idle on its report, a changed
// report is news.
func TestRefileOnlyInTheSameTurn(t *testing.T) {
	for name, between := range map[string]func(s *Store, id string, now time.Time) time.Time{
		"window": func(s *Store, id string, now time.Time) time.Time { return now.Add(ReportRefileWindow) },
		"idle": func(s *Store, id string, now time.Time) time.Time {
			s.Observe([]herdr.AgentInfo{agent(id, herdr.StatusIdle)}, now.Add(time.Second))
			return now.Add(2 * time.Second)
		},
	} {
		s, _ := Open(filepath.Join(t.TempDir(), "ledger.json"))
		e, _ := s.Add(Entry{AgentID: "desk/w9:p1", Status: Running, ReplyTo: &Ref{AgentID: "desk/w1:p1"}})
		now := time.Now()
		s.Observe([]herdr.AgentInfo{agent(e.AgentID, herdr.StatusWorking)}, now)
		s.Report(e.AgentID, "first", now)
		settle(t, s, e.ID)
		now = between(s, e.AgentID, now)
		s.Report(e.AgentID, "second", now)
		if n := len(s.PendingCallbacks()); n != 1 {
			t.Fatalf("%s: a changed report outside the turn queued %d notices, want 1", name, n)
		}
	}
}
