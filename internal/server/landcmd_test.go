package server

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// pushConf commits .comebye.toml with body on main and pushes it, so
// origin/main has it; body "" removes the file.
func (r landedRepo) pushConf(t *testing.T, body string) {
	t.Helper()
	p := filepath.Join(r.repo, ".comebye.toml")
	if body == "" {
		git(t, r.repo, "rm", "-q", ".comebye.toml")
	} else {
		os.WriteFile(p, []byte(body), 0o644)
		git(t, r.repo, "add", ".comebye.toml")
	}
	git(t, r.repo, "commit", "-q", "-m", "conf")
	git(t, r.repo, "push", "-q", "origin", "main")
}

// The land check is read from origin's copy of the base, not the worktree
// or the local base: what is pushed is what the repository says.
func TestLandCmdOf(t *testing.T) {
	r := newLandedRepo(t)
	ctx := context.Background()
	if cmd, why := landCmdOf(ctx, r.wt, "main"); cmd != "" || why != "" {
		t.Fatalf("no file = %q %q", cmd, why)
	}
	r.pushConf(t, "land = \"push\"\n")
	if cmd, why := landCmdOf(ctx, r.wt, "main"); cmd != "" || why != "" {
		t.Fatalf("unset = %q %q", cmd, why)
	}
	r.pushConf(t, "land_check = \"tools/ci/prelanding.sh\"\n")
	if cmd, why := landCmdOf(ctx, r.wt, "main"); cmd != "tools/ci/prelanding.sh" || why != "" {
		t.Fatalf("set = %q %q", cmd, why)
	}
	// Only on the worktree (not pushed): origin/main still says the above.
	os.WriteFile(filepath.Join(r.wt, ".comebye.toml"), []byte("land_check = \"other\"\n"), 0o644)
	if cmd, _ := landCmdOf(ctx, r.wt, "main"); cmd != "tools/ci/prelanding.sh" {
		t.Fatalf("read the worktree, not origin/main: %q", cmd)
	}
	if cmd, why := landCmdOf(ctx, r.wt, "nosuch"); cmd != "" || why != "" {
		t.Fatalf("no such base = %q %q", cmd, why)
	}
	r.pushConf(t, "land_check = make check\n")
	if cmd, why := landCmdOf(ctx, r.wt, "main"); cmd != "" || !strings.Contains(why, "land_check") {
		t.Fatalf("bad = %q %q", cmd, why)
	}
}

// The approval records the land check, and the "You're up" text names it.
func TestLandingRecordsLandCmd(t *testing.T) {
	s, r, e, _ := landingFix(t)
	r.pushConf(t, "land_check = 'tools/ci/prelanding.sh'\n")
	code, out := land(t, s, `{"agent_id":"desk/w2:p1","note":"user: land it","base":"main"}`)
	g, _ := s.ledger.Get(e.ID)
	if code != 200 || g.Approval == nil || g.Approval.LandCmd != "tools/ci/prelanding.sh" {
		t.Fatalf("landing = %d %v %+v", code, out, g.Approval)
	}
	ap, _ := out["entry"].(map[string]any)["approval"].(map[string]any)
	if ap["land_cmd"] != "tools/ci/prelanding.sh" {
		t.Fatalf("response approval = %v", ap)
	}
}

func TestUpTextNamesLandCmd(t *testing.T) {
	plain := upText("main", "")
	if !strings.Contains(plain, "re-run the tests") || strings.Contains(plain, "run nothing more") {
		t.Fatalf("no land check: %s", plain)
	}
	named := upText("main", "tools/ci/prelanding.sh")
	for _, want := range []string{"re-run the land check, `tools/ci/prelanding.sh`", "CI runs the full suite; run nothing more", "push at once"} {
		if !strings.Contains(named, want) {
			t.Errorf("up text lacks %q: %s", want, named)
		}
	}
}
