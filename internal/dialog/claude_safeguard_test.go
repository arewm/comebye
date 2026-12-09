package dialog

import (
	"reflect"
	"strings"
	"testing"
)

// Claude Code's safeguard stop. When a model's safeguards stop a response
// (API stop_reason "refusal"), Claude Code 2.1.340 notes it and continues
// once; when the continuation is stopped too and "Switch models when a
// message is flagged" is "Ask each time", it shows a "Session paused"
// dialog. herdr reads that as blocked only through its generic footer
// rule, and comebye's numbered-list parser took it for a permission prompt
// or (under a task list's ☐ rows) a question whose text was a wrapped line
// of the body.
//
// claude_safeguard_paused.txt is a real capture: claude 2.1.340 in a
// throwaway herdr session, talking to a local stand-in API that ends every
// response with stop_reason "refusal" (nothing reached a real model).
// claude_safeguard_paused_narrow.txt is that dialog re-wrapped at 80
// columns under a task list, the layout the old parser called a question.
// claude_safeguard_first_flag.txt is not a capture: Claude Code's
// first-flag prompt (shown when the setting is unset, if Claude Code asks
// at all) was never seen rendered; it is laid out like the captured dialog
// from the 2.1.340 bundle's strings.
func TestClaudeSafeguard(t *testing.T) {
	for _, c := range []struct {
		file, title, question string
		detail                []string // substrings
		options               []string
	}{
		{
			file: "claude_safeguard_paused.txt", title: "Session paused",
			question: "Opus 5.5's safeguards flagged this session.",
			detail:   []string{"You may be seeing this for the first time", "Edit and retry, or continue with Opus 4.8.", "\n\nDetails: `[cyber]`"},
			options:  []string{"Switch to Opus 4.8", "Edit prompt and retry with Opus 5.5"},
		},
		{
			file: "claude_safeguard_paused_narrow.txt", title: "Session paused",
			question: "Opus 5.5's safeguards flagged this session.",
			detail:   []string{"has stronger safeguards as a result, which can sometimes flag", "Edit and retry, or continue with Opus 4.8."},
			options:  []string{"Switch to Opus 4.8", "Edit prompt and retry with Opus 5.5"},
		},
		{
			file: "claude_safeguard_first_flag.txt", title: "Safeguards stopped the response",
			question: "Switch to Opus 4.8 and keep going whenever this happens? You can change this later in /config.",
			detail:   []string{"Opus 5.5's safeguards flagged this message. This sometimes happens with safe, normal conversations."},
			options: []string{
				"Continue on Opus 4.8 now, and switch without asking from now on",
				"Continue on Opus 4.8 now, and ask me each time a message is flagged",
				"Stop here without switching",
			},
		},
	} {
		d := Resolve(readFixture(t, c.file), "claude", nil)
		if d == nil {
			t.Fatalf("%s: not detected", c.file)
		}
		if d.Kind != KindClaudeSafeguard || d.Keys != KeysDigits || !d.Answerable || d.Selected != 0 || d.Multi || d.CancelLabel != "Stop" {
			t.Errorf("%s: %+v", c.file, d)
		}
		if d.Title != c.title || d.Question != c.question {
			t.Errorf("%s: title %q question %q", c.file, d.Title, d.Question)
		}
		for _, s := range c.detail {
			if !strings.Contains(d.Detail, s) {
				t.Errorf("%s: detail %q lacks %q", c.file, d.Detail, s)
			}
		}
		var labels []string
		for _, o := range d.Options {
			labels = append(labels, o.Label)
		}
		if !reflect.DeepEqual(labels, c.options) {
			t.Errorf("%s: options %q", c.file, labels)
		}
		// Each option is its digit (checked live: "1" switches model, "2"
		// puts the prompt back to edit); Esc stops on the same model.
		for i := range d.Options {
			keys, err := Keys(d, ActionSelect, i)
			if err != nil || !reflect.DeepEqual(keys, []string{string(rune('1' + i))}) {
				t.Errorf("%s: option %d keys %v %v", c.file, i, keys, err)
			}
		}
		if keys, err := Keys(d, ActionCancel, 0); err != nil || !reflect.DeepEqual(keys, []string{"esc"}) {
			t.Errorf("%s: cancel keys %v %v", c.file, keys, err)
		}
	}
}

// The body is unwrapped, so the same dialog at another width is the same
// dialog: an answer quoting the fingerprint still applies after a resize.
func TestClaudeSafeguardFingerprintIgnoresWrapping(t *testing.T) {
	wide := Detect(readFixture(t, "claude_safeguard_paused.txt"), "claude")
	screen := readFixture(t, "claude_safeguard_paused.txt")
	var out []string
	for l := range strings.SplitSeq(screen, "\n") {
		// Re-wrap the body: join its first two lines into one.
		if strings.HasPrefix(l, "  Opus 5.5's safeguards flagged") {
			l += " has stronger safeguards as a result, which can sometimes flag non-cybersecurity work. We're improving these"
		} else if strings.HasPrefix(l, "  has stronger safeguards") {
			continue
		}
		out = append(out, l)
	}
	re := Detect(strings.Join(out, "\n"), "claude")
	if wide == nil || re == nil || wide.Fingerprint != re.Fingerprint {
		t.Fatalf("fingerprints differ:\n%+v\n%+v", wide, re)
	}
}

// A permission prompt whose command mentions safeguards is still a
// permission prompt: the options are not the safeguard choices.
func TestClaudePermissionMentioningSafeguardsIsNotASafeguardStop(t *testing.T) {
	screen := `────────────────────────────────────────
 Bash command

   grep -rn "safeguards flagged" docs/

 Do you want to proceed?
 ❯ 1. Yes
   2. Yes, and don't ask again for grep commands
   3. No

 Esc to cancel · Tab to amend
`
	d := Detect(screen, "claude")
	if d == nil || d.Kind != KindClaudePermission {
		t.Fatalf("%+v", d)
	}
}

// Numbered lines typed into Claude Code's prompt box are not a dialog.
func TestClaudePromptBoxNumberedTextIsNotADialog(t *testing.T) {
	screen := `● Done.

────────────────────────────────────────
❯ 1. fix the flaky test
  2. then push
────────────────────────────────────────
  ? for shortcuts
`
	if d := Detect(screen, "claude"); d != nil {
		t.Fatalf("prompt box text read as a dialog: %+v", d)
	}
	if LooksLikeChoice(screen) {
		t.Fatal("prompt box text looks like a choice")
	}
}

func TestLooksLikeChoice(t *testing.T) {
	for _, c := range []struct {
		name, screen string
		want         bool
	}{
		{"marked rows with ) and a footer", "Update?\n\n› 1) Update now\n  2) Skip\n\n  Press enter to continue\n", true},
		{"marked rows, no footer", "Pick one\n> 1. a\n  2. b\n", true},
		{"unmarked rows with a footer", "Pick one\n  1. a\n  2. b\n\n  ↑/↓ to navigate · Enter to select\n", true},
		{"the captured safeguard dialog", readFixture(t, "claude_safeguard_paused.txt"), true},
		{"a reply's list under the prompt box", "● Options:\n  1. a\n  2. b\n\n────────\n❯\n────────\n  ? for shortcuts\n", false},
		{"a reply's list, no footer, no marker", "Options:\n  1. a\n  2. b\n", false},
		{"one row", "> 1. a\n\n Enter to select\n", false},
		{"blank screen", "\n\n", false},
	} {
		if got := LooksLikeChoice(c.screen); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
