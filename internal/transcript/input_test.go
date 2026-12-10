package transcript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures in testdata/input are records of the shapes Claude Code and
// pi write (field for field, from real sessions), with neutral text.
func TestLastInputOf(t *testing.T) {
	for _, tc := range []struct {
		file, source, text, time string
	}{
		{"claude_user.jsonl", InputPrompt, "now run the race suite", "2026-12-01T11:00:00.000Z"},
		{"claude_paste.jsonl", InputPrompt, "Your worker finished.\nIts report follows.", ""},
		{"claude_wakeup.jsonl", InputScheduled, "", ""},
		{"claude_loop_command.jsonl", InputScheduled, "/steward --tend 12", ""},
		{"claude_command.jsonl", InputPrompt, "/review main", ""},
		{"claude_task_notification.jsonl", InputTaskNotification, "", ""},
		{"claude_task_notification_queued.jsonl", InputTaskNotification, "", ""},
		{"claude_peer.jsonl", InputSystem, "", ""},
		{"claude_auto_continuation.jsonl", InputSystem, "", ""},
		{"claude_compaction.jsonl", InputPrompt, "keep going", "2026-12-01T11:00:00.000Z"},
		{"claude_queued_prompt.jsonl", InputPrompt, "also update the docs", ""},
		{"claude_shell.jsonl", InputPrompt, "look at the failing test in the parser", "2026-12-01T10:00:00.000Z"},
		{"claude_no_origin.jsonl", InputUnknown, "", ""},
		{"pi_user.jsonl", InputPrompt, "now run the race suite", "2026-12-01T11:00:00.000Z"},
		{"pi_loop.jsonl", InputScheduled, "", ""},
		{"pi_extension.jsonl", InputExtension, "", ""},
		{"pi_compaction.jsonl", InputPrompt, "look at the failing test", "2026-12-01T10:00:01.000Z"},
	} {
		t.Run(tc.file, func(t *testing.T) {
			in, err := LastInputOf(filepath.Join("testdata", "input", tc.file))
			if err != nil {
				t.Fatal(err)
			}
			if in == nil {
				t.Fatal("no input")
			}
			if in.Source != tc.source {
				t.Errorf("source = %q, want %q (text %q)", in.Source, tc.source, in.Text)
			}
			if tc.text != "" && in.Text != tc.text {
				t.Errorf("text = %q, want %q", in.Text, tc.text)
			}
			if tc.time != "" && in.Time != tc.time {
				t.Errorf("time = %q, want %q", in.Time, tc.time)
			}
		})
	}
}

func TestLatestOfCarriesInput(t *testing.T) {
	l, err := LatestOf(filepath.Join("testdata", "input", "claude_wakeup.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if l.Input == nil || l.Input.Source != InputScheduled {
		t.Fatalf("input = %+v", l.Input)
	}
	if l.Text != "Done: the parser test passes." {
		t.Errorf("text = %q", l.Text)
	}
}

// A file larger than the tail window is read from its end; the cut record
// is skipped.
func TestLastInputOfLongFile(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "input", "claude_user.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	pad := `{"type":"user","isSidechain":false,"message":{"role":"user","content":"` + strings.Repeat("x", 4000) + `"},"origin":{"kind":"human"},"turnOrigin":"human","timestamp":"2026-11-01T00:00:00.000Z"}` + "\n"
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, append([]byte(strings.Repeat(pad, tailWindow/len(pad)+10)), b...), 0o600); err != nil {
		t.Fatal(err)
	}
	in, err := LastInputOf(path)
	if err != nil || in == nil || in.Text != "now run the race suite" {
		t.Fatalf("in = %+v, err %v", in, err)
	}
}

func TestUnwrapPaste(t *testing.T) {
	for in, want := range map[string]string{
		"\n\n<pasted_content id=\"ab12\">\nhello\nthere\n</pasted_content id=\"ab12\">\n": "hello\nthere",
		"plain": "plain",
		"<pasted_content id=\"a\">\nx\n</pasted_content id=\"b\">":          "<pasted_content id=\"a\">\nx\n</pasted_content id=\"b\">",
		"<pasted_content id=\"a\">\nx\n</pasted_content id=\"a\"> and more": "<pasted_content id=\"a\">\nx\n</pasted_content id=\"a\"> and more",
	} {
		if got := UnwrapPaste(in); got != want {
			t.Errorf("UnwrapPaste(%q) = %q, want %q", in, got, want)
		}
	}
}
