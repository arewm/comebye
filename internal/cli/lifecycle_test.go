package cli

import (
	"os"
	"strings"
	"testing"
)

// The push and report rules are stated to workers twice: in the handoff
// template (internal/server) and in the land prompt. docs/lifecycle.md is
// the canonical statement; this keeps the two prompts saying the same.
func TestTemplateAndLandPromptAgree(t *testing.T) {
	src, err := os.ReadFile("../server/handoff.go")
	if err != nil {
		t.Fatal(err)
	}
	tmpl := string(src)
	land := landPrompt("main", false, "", 0, "")
	for _, rule := range []struct{ template, land string }{
		{"fast-forward pushes only", "Push as a fast-forward"},
		{"never force-push", "Never force-push"},
		{"never rewrite pushed history", "never rewrite pushed history"},
		{"plain commits", "as plain commits"},
		{"Verified live / Unit tests only / Not verified", "Verified live / Unit tests only / Not verified"},
		{"comebye report -", "comebye report -"},
	} {
		if !strings.Contains(tmpl, rule.template) {
			t.Errorf("the handoff template lacks %q", rule.template)
		}
		if !strings.Contains(land, rule.land) {
			t.Errorf("the land prompt lacks %q", rule.land)
		}
	}
	doc, err := os.ReadFile("../../docs/lifecycle.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Verified live", "Unit tests only", "Not verified", "fast-forward", "never force", "plain"} {
		if !strings.Contains(string(doc), want) {
			t.Errorf("docs/lifecycle.md lacks %q", want)
		}
	}
}

func TestLandPromptWaitsWhenQueued(t *testing.T) {
	up := landPrompt("main", false, "", 0, "")
	if strings.Contains(up, "QUEUED") || !strings.Contains(up, "You hold the landing slot") {
		t.Fatalf("first in line should land now: %q", up)
	}
	q := landPrompt("main", false, "", 2, "")
	for _, want := range []string{"QUEUED: 2 landing(s) are ahead", "You're up", "Do NOT push", "moved, rebase again"} {
		if !strings.Contains(q, want) {
			t.Errorf("queued prompt lacks %q", want)
		}
	}
}

// A repository's land check (.comebye.toml land_check, read by the hub)
// replaces "all of the project's tests" in step 2 and the queued text.
func TestLandPromptNamesLandCheck(t *testing.T) {
	plain := landPrompt("main", false, "", 2, "")
	if !strings.Contains(plain, "all of the project's tests") || strings.Contains(plain, "run nothing more") {
		t.Fatalf("no land check should keep the generic steps: %q", plain)
	}
	for _, ahead := range []int{0, 2} {
		p := landPrompt("main", false, "", ahead, "tools/ci/prelanding.sh")
		for _, want := range []string{"2. Run this repository's land check on the rebased result: `tools/ci/prelanding.sh`", "`.comebye.toml` on `origin/main`", "CI runs the full suite; run nothing more"} {
			if !strings.Contains(p, want) {
				t.Errorf("ahead %d: prompt lacks %q", ahead, want)
			}
		}
		if strings.Contains(p, "all of the project's tests") || strings.Contains(p, "the full ones") {
			t.Errorf("ahead %d: prompt still asks for the full suite: %q", ahead, p)
		}
	}
	q := landPrompt("main", false, "", 2, "tools/ci/prelanding.sh")
	if !strings.Contains(q, "rebase onto `origin/main` and run the land check (`tools/ci/prelanding.sh`)") || !strings.Contains(q, "rebase again and re-run the land check") {
		t.Errorf("queued text: %q", q)
	}
}

// After the push the worker keeps the slot through CI, reruns the failed
// jobs once, and reverts its own commits if CI is still red (#149).
func TestLandPromptRedCI(t *testing.T) {
	for _, ahead := range []int{0, 2} {
		p := landPrompt("main", false, "", ahead, "tools/ci/prelanding.sh")
		for _, want := range []string{
			"you keep the landing slot through CI, until you report",
			"`gh run rerun ID --failed`",
			"If it is still red, revert your own landed commits at once",
			"`git revert --no-edit`",
			"no force-push",
			"push them as a fast-forward (`git push origin HEAD:main`",
			"what failed (the job and the run link) and the revert SHA(s)",
			"whether you reverted",
		} {
			if !strings.Contains(p, want) {
				t.Errorf("ahead %d: prompt lacks %q", ahead, want)
			}
		}
		if strings.Contains(p, "report the failure; do not push fixes unasked") {
			t.Errorf("ahead %d: prompt still stops at a red CI", ahead)
		}
	}
	if up := landPrompt("main", false, "", 0, ""); !strings.Contains(up, "until you report, through CI after your push") {
		t.Errorf("first in line: %q", up)
	}
	if d := landPrompt("main", true, "", 0, ""); !strings.Contains(d, "once CI is green (not after a revert)") {
		t.Errorf("deploy step: %q", d)
	}
}
