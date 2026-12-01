// Package goose is what comebye knows of goose (github.com/block/goose), the
// one agent kind herdr neither starts nor recognises: comebye types its
// command into a pane's shell and reports its state to herdr, read from the
// screen (see herdr.ReportedKinds). Written against goose 1.61.
//
// goose's interactive screen, bottom up:
//
//	  ━━╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌ 8% 10k/128k    the context meter (━ fills as it is used)
//	> Enter to send · Ctrl+J newline     the input box: idle (placeholder)
//
// While it works the box's text stays as the echoed prompt and a spinner
// line follows ("◐  Levitating logic gates...  (Ctrl+C to interrupt)"), or
// a tool's call and output do (no spinner while a tool runs). A tool that
// needs approval (GOOSE_MODE approve) asks with a select list at the bottom:
//
//	◆  Goose would like to call the above tool, do you allow?
//	│  ● Allow (Allow the tool call once)
//	│  ○ Always Allow
//	│  ○ Deny
//	│  ○ Cancel
//	└
//
// and once it is answered the "◆" turns into "◇".
package goose

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Kind is herdr's (reported) agent kind for goose.
const Kind = "goose"

// Status is a goose screen's lifecycle state, in herdr's words.
type Status string

const (
	Idle    Status = "idle"
	Working Status = "working"
	Blocked Status = "blocked"
	// Unknown: not goose's interactive screen (yet).
	Unknown Status = ""
)

var (
	meterRe   = regexp.MustCompile(`^\s*[━╌]+\s+(\d{1,3})%\s+(\d+(?:\.\d+)?[kKmM]?)/(\d+(?:\.\d+)?[kKmM]?)\s*$`)
	spinnerRe = regexp.MustCompile(`\(Ctrl\+C to interrupt\)\s*$`)
	// workMarks start lines goose prints while it works, below the
	// echoed prompt: never part of text typed in the box.
	workMarks = []string{"✓ ", "▸ ", "◇ ", "◆ ", "⏱ ", "⏳ ", "───", "Tool approval request"}
)

// Placeholder is the empty input box's hint.
const Placeholder = "Enter to send · Ctrl+J newline"

// lines splits a screen into lines without trailing blanks or blank lines.
func lines(screen string) []string {
	raw := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	for i, l := range raw {
		raw[i] = strings.TrimRight(strings.ReplaceAll(l, " ", " "), " \t")
	}
	for len(raw) > 0 && raw[len(raw)-1] == "" {
		raw = raw[:len(raw)-1]
	}
	return raw
}

// box finds the input box: the index of its "> " line right under the
// last context meter, -1 when the bottom of the screen is not the box.
func box(ls []string) int {
	m := -1
	for i := len(ls) - 1; i >= 0 && i >= len(ls)-40; i-- {
		if meterRe.MatchString(ls[i]) {
			m = i
			break
		}
	}
	if m < 0 || m+1 >= len(ls) {
		return -1
	}
	if l := ls[m+1]; l != ">" && !strings.HasPrefix(l, "> ") {
		return -1
	}
	for _, l := range ls[m+2:] {
		t := strings.TrimSpace(l)
		if spinnerRe.MatchString(l) {
			return -1
		}
		for _, w := range workMarks {
			if strings.HasPrefix(t, w) {
				return -1
			}
		}
	}
	return m + 1
}

// dialogAt is the index of the "◆" heading of the select list at the bottom
// of the screen, -1 when none is open.
func dialogAt(ls []string) int {
	i := len(ls) - 1
	for i >= 0 {
		t := strings.TrimSpace(ls[i])
		if t == "└" || t == "│" || strings.HasPrefix(t, "│ ") || t == "" {
			i--
			continue
		}
		break
	}
	if i >= 0 && i < len(ls)-1 && strings.HasPrefix(strings.TrimSpace(ls[i]), "◆ ") {
		return i
	}
	return -1
}

// Classify reads goose's state off its screen (the pane's visible text).
func Classify(screen string) Status {
	ls := lines(screen)
	switch {
	case len(ls) == 0:
		return Unknown
	case dialogAt(ls) >= 0:
		return Blocked
	case box(ls) >= 0:
		return Idle
	}
	for _, l := range ls {
		if meterRe.MatchString(l) || spinnerRe.MatchString(l) || strings.Contains(l, "goose is ready") {
			return Working
		}
	}
	return Unknown
}

// Input is the text typed in goose's input box, "" when it is empty;
// found is false when the box is not on screen (goose is working or at a
// dialog).
func Input(screen string) (text string, found bool) {
	ls := lines(screen)
	if dialogAt(ls) >= 0 {
		return "", false
	}
	b := box(ls)
	if b < 0 {
		return "", false
	}
	first := strings.TrimPrefix(strings.TrimPrefix(ls[b], ">"), " ")
	if strings.TrimSpace(first) == Placeholder && b == len(ls)-1 {
		return "", true
	}
	return strings.TrimSpace(strings.Join(append([]string{first}, ls[b+1:]...), "\n")), true
}

// Meter is goose's context meter: the share of the context window in use,
// and the tokens used and available as goose rounds them.
type Meter struct {
	Percent      int
	Used, Window int
}

// ReadMeter reads the last context meter on the screen.
func ReadMeter(screen string) (Meter, bool) {
	ls := lines(screen)
	for i := len(ls) - 1; i >= 0; i-- {
		if m := meterRe.FindStringSubmatch(ls[i]); m != nil {
			p, _ := strconv.Atoi(m[1])
			return Meter{Percent: p, Used: tokens(m[2]), Window: tokens(m[3])}, true
		}
	}
	return Meter{}, false
}

func tokens(s string) int {
	mult := 1.0
	switch {
	case strings.HasSuffix(s, "k"), strings.HasSuffix(s, "K"):
		mult, s = 1e3, s[:len(s)-1]
	case strings.HasSuffix(s, "m"), strings.HasSuffix(s, "M"):
		mult, s = 1e6, s[:len(s)-1]
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int(f * mult)
}

// ---- the command line ----

// sessionFlags are goose's flags that pick a session; Command drops them
// from launch arguments (a resume puts its own in front).
var sessionFlags = map[string]bool{"-n": true, "--name": true, "--session-id": true, "--path": true}

// SessionName is the name a new goose session of agent is given: the agent's
// name and the time, so a later agent of the same name starts its own.
func SessionName(agent string, now time.Time) string {
	return agent + "-" + now.UTC().Format("20060102-150405")
}

// Argv is the command that starts goose in a pane: an interactive session
// with args (launch flags such as --model), named session, or, when args
// start with "-r --session-id ID" (a resume, see park.ResumeArgs), that
// session resumed.
func Argv(session string, args []string) []string {
	argv := []string{"goose", "session"}
	if len(args) >= 3 && (args[0] == "-r" || args[0] == "--resume") && args[1] == "--session-id" {
		return append(append(argv, "-r", "--session-id", args[2]), dropSession(args[3:])...)
	}
	if session != "" {
		argv = append(argv, "-n", session)
	}
	return append(argv, dropSession(args)...)
}

func dropSession(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		name, _, eq := strings.Cut(a, "=")
		if a == "-r" || a == "--resume" {
			continue
		}
		if sessionFlags[name] {
			if !eq {
				i++
			}
			continue
		}
		out = append(out, a)
	}
	return out
}

// FromArgv reads a running goose's command line: the session it names
// (-n NAME) or resumes (--session-id ID), and the launch flags that are not
// about the session. ok is false when argv is not an interactive goose.
func FromArgv(argv []string) (name, id string, launch []string, ok bool) {
	if len(argv) < 2 || !strings.HasSuffix(argv[0], "goose") || (argv[1] != "session" && argv[1] != "s") {
		return "", "", nil, false
	}
	rest := argv[2:]
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		n, v, eq := strings.Cut(a, "=")
		if (n == "-n" || n == "--name" || n == "--session-id") && !eq && i+1 < len(rest) {
			v = rest[i+1]
		}
		switch n {
		case "-n", "--name":
			name = v
		case "--session-id":
			id = v
		}
	}
	return name, id, dropSession(rest), true
}

// ---- sessions ----

// Session is one row of `goose session list --format json`.
type Session struct {
	ID         string    `json:"id"`
	Name       string    `json:"name"`
	WorkingDir string    `json:"working_dir"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

var idRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,127}$`)

// ValidID reports whether id can be a goose session id.
func ValidID(id string) bool { return idRe.MatchString(id) }

// ListSessions runs `goose session list --format json` with bin (goose's path).
func ListSessions(ctx context.Context, bin string) ([]Session, error) {
	if bin == "" {
		return nil, errors.New("goose is not installed on this host")
	}
	out, err := exec.CommandContext(ctx, bin, "session", "list", "--format", "json").Output()
	if err != nil {
		return nil, errors.New("goose session list failed: " + err.Error())
	}
	var rows []Session
	if err := json.Unmarshal(out, &rows); err != nil {
		return nil, errors.New("goose session list gave unreadable output: " + err.Error())
	}
	return rows, nil
}

// FindSession picks the session an agent's goose runs on: id when its
// command line names one, else the newest session called name in dir.
func FindSession(rows []Session, name, id, dir string) (Session, bool) {
	var best Session
	found := false
	for _, r := range rows {
		switch {
		case id != "" && r.ID == id:
			return r, true
		case id == "" && name != "" && r.Name == name && (dir == "" || r.WorkingDir == dir):
			if !found || r.UpdatedAt.After(best.UpdatedAt) {
				best, found = r, true
			}
		}
	}
	return best, found
}
