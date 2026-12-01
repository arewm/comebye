package goose

import (
	"os"
	"slices"
	"testing"
	"time"
)

func screen(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name + ".txt")
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The fixtures are goose 1.61.1 screens read from a herdr pane (paths
// scrubbed): an empty and a typed input box, the spinner after a prompt, a
// tool approval, a tool running after it was allowed, and idle afterwards.
func TestClassify(t *testing.T) {
	for name, want := range map[string]Status{
		"idle_empty":      Idle,
		"idle_typed":      Idle,
		"idle_after":      Idle,
		"working_spinner": Working,
		"working_tool":    Working,
		"approval":        Blocked,
	} {
		if got := Classify(screen(t, name)); got != want {
			t.Errorf("%s: Classify = %q, want %q", name, got, want)
		}
	}
	if got := Classify("user@host:~$ goose session\n"); got != Unknown {
		t.Errorf("a shell line: %q, want unknown", got)
	}
	starting := "    __( O)>  ● new session · openai mock\n   \\____)    20261201_1 · ~/src\n     L L     goose is ready\n"
	if got := Classify(starting); got != Working {
		t.Errorf("starting: %q, want working", got)
	}
	telemetry := "Help improve goose\n◆  Share anonymous usage data to help improve goose?\n│  ● Yes  / ○ No\n└\n"
	if got := Classify(telemetry); got != Blocked {
		t.Errorf("the first-run question: %q, want blocked", got)
	}
}

func TestInput(t *testing.T) {
	for name, want := range map[string]string{
		"idle_empty": "",
		"idle_after": "",
		"idle_typed": "first line typed\nsecond line",
	} {
		got, ok := Input(screen(t, name))
		if !ok || got != want {
			t.Errorf("%s: Input = %q, %v; want %q, true", name, got, ok, want)
		}
	}
	for _, name := range []string{"working_spinner", "approval", "working_tool"} {
		if got, ok := Input(screen(t, name)); ok {
			t.Errorf("%s: Input found %q in a busy screen", name, got)
		}
	}
}

func TestReadMeter(t *testing.T) {
	m, ok := ReadMeter(screen(t, "idle_after"))
	if !ok || m != (Meter{Percent: 1, Used: 1000, Window: 128000}) {
		t.Errorf("ReadMeter = %+v, %v", m, ok)
	}
	// Seen live with a real model: the bar fills with ━ as the context is used.
	partly := "Done.\n  ⏱ 44.90s\n  ━━╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌ 8% 10k/128k\n> Enter to send · Ctrl+J newline\n"
	if m, ok := ReadMeter(partly); !ok || m.Percent != 8 || m.Used != 10000 || Classify(partly) != Idle {
		t.Errorf("partly used: %+v, %v, %q", m, ok, Classify(partly))
	}
	if m, ok := ReadMeter("  ━━━━━━━━━━━━╌╌╌╌ 63% 80.6k/128k\n> x\n"); !ok || m.Used != 80600 || m.Percent != 63 {
		t.Errorf("fractional: %+v, %v", m, ok)
	}
}

func TestArgv(t *testing.T) {
	if got := Argv("w1-20261201-160000", []string{"--model", "gpt-5"}); !slices.Equal(got, []string{"goose", "session", "-n", "w1-20261201-160000", "--model", "gpt-5"}) {
		t.Errorf("new: %q", got)
	}
	got := Argv("ignored", []string{"-r", "--session-id", "20261201_3", "--model", "gpt-5", "-n", "old"})
	if !slices.Equal(got, []string{"goose", "session", "-r", "--session-id", "20261201_3", "--model", "gpt-5"}) {
		t.Errorf("resume: %q", got)
	}
}

func TestFromArgv(t *testing.T) {
	name, id, launch, ok := FromArgv([]string{"/home/u/.local/bin/goose", "session", "-n", "w1-x", "--provider", "openai", "--model=m"})
	if !ok || name != "w1-x" || id != "" || !slices.Equal(launch, []string{"--provider", "openai", "--model=m"}) {
		t.Errorf("new: %q %q %q %v", name, id, launch, ok)
	}
	_, id, launch, ok = FromArgv([]string{"goose", "session", "-r", "--session-id", "20261201_3", "--model", "m"})
	if !ok || id != "20261201_3" || !slices.Equal(launch, []string{"--model", "m"}) {
		t.Errorf("resume: %q %q %v", id, launch, ok)
	}
	if _, _, _, ok := FromArgv([]string{"goose", "run", "-t", "x"}); ok {
		t.Error("goose run is not an interactive session")
	}
}

func TestFindSession(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	rows := []Session{
		{ID: "20261201_1", Name: "w1-a", WorkingDir: "/src/a", UpdatedAt: t0},
		{ID: "20261201_2", Name: "w1-a", WorkingDir: "/src/a", UpdatedAt: t0.Add(time.Hour)},
		{ID: "20261201_3", Name: "w1-a", WorkingDir: "/src/b", UpdatedAt: t0.Add(2 * time.Hour)},
	}
	if s, ok := FindSession(rows, "w1-a", "", "/src/a"); !ok || s.ID != "20261201_2" {
		t.Errorf("by name: %+v %v", s, ok)
	}
	if s, ok := FindSession(rows, "", "20261201_1", ""); !ok || s.ID != "20261201_1" {
		t.Errorf("by id: %+v %v", s, ok)
	}
	if _, ok := FindSession(rows, "nope", "", ""); ok {
		t.Error("found a session that is not there")
	}
}
