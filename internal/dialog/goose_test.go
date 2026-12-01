package dialog

import (
	"os"
	"slices"
	"testing"
)

// goose_approval.{txt,ansi} are a live goose 1.61.1 tool approval, read
// from a herdr pane (paths scrubbed).
func TestDetectGooseApproval(t *testing.T) {
	for _, f := range []string{"testdata/goose_approval.txt", "testdata/goose_approval.ansi"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		d := Detect(string(b), "goose")
		if d == nil {
			t.Fatalf("%s: no dialog", f)
		}
		var labels []string
		for _, o := range d.Options {
			labels = append(labels, o.Label)
		}
		if d.Kind != KindGooseSelect || !d.Answerable || d.Selected != 0 ||
			!slices.Equal(labels, []string{"Allow", "Always Allow", "Deny", "Cancel"}) ||
			d.Options[0].Description != "Allow the tool call once" ||
			d.Question != "Goose would like to call the above tool, do you allow?" ||
			d.Title != "shell" || d.Detail != "▸ shell\n  command: sleep 4; echo slept" {
			t.Errorf("%s: %+v", f, d)
		}
		keys, err := Keys(d, ActionSelect, 2)
		if err != nil || !slices.Equal(keys, []string{"down", "down", "enter"}) {
			t.Errorf("%s: Deny = %q, %v", f, keys, err)
		}
	}
}

func TestDetectGooseConfirmIsKeyPadOnly(t *testing.T) {
	d := Detect("Help improve goose\n◆  Share anonymous usage data to help improve goose?\n│  ● Yes  / ○ No\n└\n", "goose")
	if d == nil || d.Kind != KindGooseConfirm || d.Answerable || len(d.Options) != 2 || d.Options[1].Label != "No" || d.Selected != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestDetectGooseNoDialog(t *testing.T) {
	// An answered approval ("◇") further up is history, not a dialog.
	idle := "◇  Goose would like to call the above tool, do you allow?\n│  Allow\n│\n    hi\nDone.\n  ╌╌╌╌ 1% 1k/128k\n> Enter to send · Ctrl+J newline\n"
	if d := Detect(idle, "goose"); d != nil {
		t.Errorf("idle screen: %+v", d)
	}
}

func TestDetectGooseInput(t *testing.T) {
	b, err := os.ReadFile("testdata/goose_idle_typed.ansi")
	if err != nil {
		t.Fatal(err)
	}
	in := DetectInput(string(b), "goose")
	if !in.Known || !in.Busy || in.Text != "first line typed second line" {
		t.Errorf("typed: %+v", in)
	}
	in = DetectInput("  ╌╌╌╌ 1% 1k/128k\n> \x1b[2mEnter to send · Ctrl+J newline\x1b[0m\n", "goose")
	if !in.Known || in.Busy {
		t.Errorf("empty: %+v", in)
	}
}
