package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"testing"
)

// The conformance test holds every command to the rules of issue #145:
// each is on a spec (spec.go), with help from the command's own flags and
// examples, usage errors that exit 2 and name what is valid, and none of it
// touching the hub. There is no allow-list: a new command fails
// TestConformanceEveryCommand until it has a spec.
//
// Enum flags check their values (TestConformanceEnums). Still to come
// with later slices: "0 …" empty states and "total":0, and a byte budget for --json lists.
// The front door (Front: a bare or unknown first word never reaches the
// server) is held at the end of this file.

// noNetwork fails the test on any HTTP request.
type noNetwork struct{ t *testing.T }

func (n noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	n.t.Errorf("%s %s: help and usage errors must not reach the hub", r.Method, r.URL)
	return nil, errors.New("no network in the conformance test")
}

// offlineEnv is an Env with no hub: COMEBYE_URL is a dead port and every
// request fails the test.
func offlineEnv(t *testing.T) (*Env, *bytes.Buffer, *bytes.Buffer) {
	dir := t.TempDir()
	env := map[string]string{"COMEBYE_URL": "http://127.0.0.1:1", "COMEBYE_STATE_DIR": dir, "HOME": dir}
	var out, errb bytes.Buffer
	return &Env{
		Stdout: &out, Stderr: &errb, Stdin: strings.NewReader(""),
		Getenv:   func(k string) string { return env[k] },
		Hostname: func() (string, error) { return "testhost", nil },
		HTTP:     &http.Client{Transport: noNetwork{t}},
	}, &out, &errb
}

func runOffline(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	e, out, errb := offlineEnv(t)
	code := Run(args, e)
	return code, out.String(), errb.String()
}

func specFlagNames(s *cmdSpec) []string {
	var n []string
	s.flagSet().VisitAll(func(f *flag.Flag) { n = append(n, f.Name) })
	return n
}

// Every command is on a spec; only help and version (no flags, no verbs)
// are not.
func TestConformanceEveryCommand(t *testing.T) {
	known := map[string]bool{}
	for _, c := range commands {
		known[c.name] = true
		if c.run == nil {
			if c.name != "help" && c.name != "version" {
				t.Errorf("command %s runs nothing", c.name)
			}
			continue
		}
		if specs[c.name] == nil {
			t.Errorf("command %s has no spec: describe it with a cmdSpec (spec.go) and add it to specs", c.name)
		}
	}
	if len(specs) != len(commands)-2 {
		t.Errorf("%d specs for %d commands besides help and version", len(specs), len(commands)-2)
	}
	for n := range specs {
		if !known[n] {
			t.Errorf("spec %s is no command", n)
		}
	}
}

var flagRefRE = regexp.MustCompile(`--([a-z][a-z0-9-]*)`)

func TestConformanceSpecShape(t *testing.T) {
	for name, s := range specs {
		if s.name != name {
			t.Errorf("specs[%q] is named %q", name, s.name)
		}
		if n := len(s.examples); n < 2 || n > 3 {
			t.Errorf("%s: %d examples, want 2 or 3", name, n)
		}
		for _, ex := range s.examples {
			if ex != "comebye "+name && !strings.HasPrefix(ex, "comebye "+name+" ") {
				t.Errorf("%s: example %q is not a %s command", name, ex, name)
			}
		}
		defined := map[string]bool{}
		for _, f := range specFlagNames(s) {
			defined[f] = true
		}
		used := map[string]bool{}
		for _, f := range s.common {
			used[f] = true
		}
		for _, v := range s.verbs {
			if v.summary == "" {
				t.Errorf("%s %s: no summary", name, v.name)
			}
			if len(v.examples) == 0 {
				t.Errorf("%s %s: no example", name, v.name)
			}
			for _, ex := range v.examples {
				ok := false
				for _, spelling := range append([]string{v.name}, v.aliases...) {
					ok = ok || strings.Contains(ex, "comebye "+name+" "+spelling)
				}
				if !ok {
					t.Errorf("%s %s: example %q does not run the verb", name, v.name, ex)
				}
			}
			vf := map[string]bool{}
			for _, f := range s.verbFlags(&v) {
				vf[f] = true
				used[f] = true
				if !defined[f] {
					t.Errorf("%s %s names flag --%s, which the FlagSet does not define", name, v.name, f)
				}
			}
			for _, m := range flagRefRE.FindAllStringSubmatch(v.args, -1) {
				if !vf[m[1]] {
					t.Errorf("%s %s: its args name --%s, which is not one of its flags", name, v.name, m[1])
				}
			}
		}
		for f := range s.enums {
			if !defined[f] {
				t.Errorf("%s: enum --%s is no flag", name, f)
			}
		}
		for f := range s.placeholders {
			if !defined[f] {
				t.Errorf("%s: placeholder for --%s, which is no flag", name, f)
			}
		}
		if len(s.verbs) == 0 {
			for _, m := range flagRefRE.FindAllStringSubmatch(s.args, -1) {
				if !defined[m[1]] {
					t.Errorf("%s: its args name --%s, which is no flag", name, m[1])
				}
			}
			continue // a verbless command's flags are all its own
		}
		if s.args != "" {
			t.Errorf("%s has verbs and args: args belong to the verbs", name)
		}
		if s.defaultVerb != "" && !slices.Contains(s.verbNames(), s.defaultVerb) {
			t.Errorf("%s: default verb %q is not one of its verbs", name, s.defaultVerb)
		}
		if s.defaultVerb != "" && s.bareHelp {
			t.Errorf("%s: a default verb and bare help", name)
		}
		for f := range defined {
			if !used[f] {
				t.Errorf("%s: flag --%s belongs to no verb (add it to a verb's flags or to common)", name, f)
			}
		}
	}
}

// helpFlags are the flags a help text lists, one "  --name" line each.
var helpFlagRE = regexp.MustCompile(`(?m)^  --([a-z][a-z0-9-]*)`)

func listed(help string) []string {
	var n []string
	for _, m := range helpFlagRE.FindAllStringSubmatch(help, -1) {
		n = append(n, m[1])
	}
	sort.Strings(n)
	return n
}

func sorted(s []string) []string {
	s = append([]string{}, s...)
	sort.Strings(s)
	return s
}

func TestConformanceHelp(t *testing.T) {
	for name, s := range specs {
		all := sorted(specFlagNames(s))
		for _, args := range [][]string{{name, "--help"}, {name, "-h"}, {"help", name}} {
			code, out, errb := runOffline(t, args...)
			if code != 0 || errb != "" {
				t.Errorf("%v: exit %d, stderr %q", args, code, errb)
			}
			if !strings.Contains(out, "usage: comebye "+name+" ") || !strings.Contains(out, "\nExamples:\n  comebye "+name) {
				t.Errorf("%v: no usage line or example:\n%s", args, out)
			}
			if got := listed(out); strings.Join(got, " ") != strings.Join(all, " ") {
				t.Errorf("%v lists flags %v, want every flag %v", args, got, all)
			}
			for _, v := range s.verbs {
				if !strings.Contains(out, "\n  "+v.name) {
					t.Errorf("%v does not list verb %q", args, v.name)
				}
			}
		}
		for _, v := range s.verbs {
			args := append(append([]string{name}, strings.Fields(v.name)...), "--help")
			code, out, errb := runOffline(t, args...)
			if code != 0 || errb != "" {
				t.Errorf("%v: exit %d, stderr %q", args, code, errb)
			}
			if !strings.HasPrefix(out, "usage: comebye "+name+" "+v.name) || !strings.Contains(out, "\nExamples:\n  comebye "+name) {
				t.Errorf("%v: not the verb's own usage, or no example:\n%s", args, out)
			}
			if got, want := listed(out), sorted(s.verbFlags(&v)); strings.Join(got, " ") != strings.Join(want, " ") {
				t.Errorf("%v lists flags %v, want the verb's %v", args, got, want)
			}
			// Help wins wherever it sits on the line.
			args = append([]string{name, "--help"}, strings.Fields(v.name)...)
			if code, out2, _ := runOffline(t, args...); code != 0 || out2 != out {
				t.Errorf("%v: exit %d, or not the same help as with --help last", args, code)
			}
		}
	}
}

func TestConformanceUsageErrors(t *testing.T) {
	for name, s := range specs {
		want := strings.Join(s.verbNames(), ", ")
		var noVerb [][]string
		switch {
		case len(s.verbs) == 0:
		case s.defaultVerb != "" || s.bareHelp:
			// The bare command lists (a hub call) or prints its help.
			noVerb = [][]string{{name, "zz-unknown-verb"}}
		default:
			noVerb = [][]string{{name}, {name, "zz-unknown-verb"}}
		}
		for _, args := range noVerb {
			code, out, errb := runOffline(t, args...)
			if code != 2 || out != "" {
				t.Errorf("%v: exit %d, stdout %q; want 2 and nothing on stdout", args, code, out)
			}
			first, _, _ := strings.Cut(errb, "\n")
			_, got, _ := strings.Cut(first, "want ")
			if got = strings.TrimPrefix(got, "a verb: "); got != want {
				t.Errorf("%v: the error lists %q, want exactly the spec's verbs %q", args, got, want)
			}
		}
		check := func(args []string, valid []string) {
			code, out, errb := runOffline(t, args...)
			if code != 2 || out != "" {
				t.Errorf("%v: exit %d, stdout %q; want 2 and nothing on stdout", args, code, out)
			}
			if !strings.Contains(errb, "-zz-unknown") {
				t.Errorf("%v: the error does not name the flag: %q", args, errb)
			}
			if len(valid) > 0 && !strings.Contains(errb, "--"+valid[0]) {
				t.Errorf("%v: the error names no valid flag: %q", args, errb)
			}
		}
		check([]string{name, "--zz-unknown"}, sorted(specFlagNames(s)))
		for _, v := range s.verbs {
			check(append(append([]string{name}, strings.Fields(v.name)...), "--zz-unknown"), sorted(s.verbFlags(&v)))
			// Another verb's flag is not this verb's.
			fs := s.flagSet()
			for _, f := range specFlagNames(s) {
				if slices.Contains(s.verbFlags(&v), f) {
					continue
				}
				args := append(append([]string{name}, strings.Fields(v.name)...), "--"+f)
				if b, ok := fs.Lookup(f).Value.(interface{ IsBoolFlag() bool }); !ok || !b.IsBoolFlag() {
					args = append(args, fs.Lookup(f).DefValue) // a value its type takes
				}
				if code, out, errb := runOffline(t, args...); code != 2 || out != "" || !strings.Contains(errb, "is not a flag of") {
					t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2: not a flag of the verb", args, code, out, errb)
				}
				break
			}
		}
	}
	if code, out, _ := runOffline(t, "zz-unknown"); code != 2 || out != "" {
		t.Errorf("comebye zz-unknown: exit %d, stdout %q; want 2", code, out)
	}
}

// Every enum flag fed a bogus value exits 2 and lists the valid values;
// the help shows them.
func TestConformanceEnums(t *testing.T) {
	n := 0
	for name, s := range specs {
		for f, en := range s.enums {
			args := []string{name}
			for _, v := range s.verbs {
				if slices.Contains(s.verbFlags(&v), f) {
					args = append(args, strings.Fields(v.name)...)
					break
				}
			}
			help := append(append([]string{}, args...), "--help")
			args = append(args, "--"+f, "zz-bogus")
			code, out, errb := runOffline(t, args...)
			if code != 2 || out != "" || !strings.Contains(errb, `"zz-bogus" is not one of: `+strings.Join(en.values, ", ")) {
				t.Errorf("%v: exit %d, stdout %q, stderr %q; want 2 listing %v", args, code, out, errb, en.values)
			}
			if en.list {
				args[len(args)-1] = en.values[0] + ",zz-bogus"
				if code, _, _ := runOffline(t, args...); code != 2 {
					t.Errorf("%v: exit %d, want 2", args, code)
				}
			}
			if _, out, _ := runOffline(t, help...); !strings.Contains(out, "  --"+f+" "+strings.Join(en.values, "|")) && !strings.Contains(out, ": "+strings.Join(en.values, ", ")+"\n") {
				t.Errorf("%v does not show --%s's values %v:\n%s", help, f, en.values, out)
			}
			n++
		}
	}
	if n == 0 {
		t.Fatal("no enum flags")
	}
}

// agents --host names a host the hub knows, or exits 2 with "no such
// host"; a known host with no agents (bee) is an empty list, not an error.
func TestAgentsNoSuchHost(t *testing.T) {
	_, e, out, errb := newFake(t)
	if code := run(e, "agents", "--host", "nosuchhost"); code != 2 || out.Len() != 0 ||
		!strings.Contains(errb.String(), `no such host "nosuchhost" (the hub knows bee, kube, laharl)`) {
		t.Fatalf("agents --host nosuchhost: exit %d, stdout %q, stderr %q", code, out, errb)
	}
	errb.Reset()
	if code := run(e, "agents", "--host", "bee", "--json"); code != 0 || errb.Len() != 0 || !strings.Contains(out.String(), `"agents": []`) {
		t.Fatalf("agents --host bee: exit %d, stdout %q, stderr %q", code, out, errb)
	}
}

// A bare command with bare help prints it; one with a default verb runs
// that verb, the same as naming it.
func TestConformanceBare(t *testing.T) {
	for name, s := range specs {
		if !s.bareHelp {
			continue
		}
		_, help, _ := runOffline(t, name, "--help")
		if code, out, errb := runOffline(t, name); code != 0 || errb != "" || out != help {
			t.Errorf("comebye %s: exit %d, stderr %q; want its help", name, code, errb)
		}
	}
	f, e, out, errb := newFake(t)
	f.answers["GET /api/archived"] = answer{body: `{"archived":[],"count":0}`}
	if code := run(e, "archived"); code != 0 || errb.Len() != 0 || !strings.Contains(out.String(), "(nothing archived)") {
		t.Errorf("comebye archived: exit %d, stdout %q, stderr %q; want the list", code, out, errb)
	}
}

// --help of a command that moved in slice 4 lists every flag with its
// description and placeholder.
func TestConformanceMovedHelp(t *testing.T) {
	for args, want := range map[string]string{
		"sweep --help":        "  --mark-delivered\n      also mark the report-only workers",
		"settings --help":     "usage: comebye settings [VERB] [flags]",
		"settings set --help": "  --max-workers N\n",
		"upgrade --help":      "  --restart auto|systemd|launchd|exit\n",
		"parked --help":       "  --host HOST\n      the host (default: this one)",
		"restart --help":      "  --kind claude|pi|opencode\n",
		"models --help":       "  --kind pi|claude|codex|gemini|opencode\n",
	} {
		code, out, errb := runOffline(t, strings.Fields(args)...)
		if code != 0 || errb != "" || !strings.Contains(out, want) {
			t.Errorf("%s: exit %d, stderr %q; no %q in:\n%s", args, code, errb, want, out)
		}
	}
}

// parked --host, models --host, resume --host and restart --all --host name a host the
// hub knows, or exit 2 with "no such host".
func TestNoSuchHost(t *testing.T) {
	for _, args := range [][]string{
		{"parked", "--host", "nosuchhost"},
		{"models", "--host", "nosuchhost"},
		{"resume", "pk_0123456789", "--host", "nosuchhost", "--login", "you@example.com"},
		{"restart", "--all", "--kind", "claude", "--host", "nosuchhost", "--login", "you@example.com"},
	} {
		_, e, out, errb := newFake(t)
		if code := run(e, args...); code != 2 || out.Len() != 0 || !strings.Contains(errb.String(), `no such host "nosuchhost" (the hub knows bee, kube, laharl)`) {
			t.Errorf("%v: exit %d, stdout %q, stderr %q", args, code, out, errb)
		}
	}
}

// ledger --active filters --json the way it filters the table.
func TestLedgerActiveJSON(t *testing.T) {
	_, e, out, _ := newFake(t)
	if code := run(e, "ledger", "--active", "--json"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	var got struct {
		Entries []struct{ ID, Status string }
		Marks   []any
		Roles   map[string]any
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, en := range got.Entries {
		ids = append(ids, en.ID)
	}
	if strings.Join(ids, ",") != "h1,h2" || len(got.Marks) != 1 || len(got.Roles) != 1 {
		t.Fatalf("ledger --active --json: %s", out)
	}
}

// noServe is a ServeFunc that fails the test: the line must not reach
// server setup.
func noServe(t *testing.T) ServeFunc {
	return func(args []string, bare bool) int {
		t.Errorf("server setup reached with %v (bare %v)", args, bare)
		return 99
	}
}

// An unknown first word is a usage error and never reaches the server.
func TestFrontUnknownWord(t *testing.T) {
	for word, hint := range map[string]string{
		"zz-unknown": "",
		"versoin":    "; did you mean version?",
		"agnets":     "; did you mean agents?",
		"serv":       "; did you mean serve?",
	} {
		e, out, errb := offlineEnv(t)
		code := Front([]string{word, "--addr", "127.0.0.1:1"}, e, noServe(t))
		first, _, _ := strings.Cut(errb.String(), "\n")
		if want := "comebye: unknown command \"" + word + "\"" + hint; code != 2 || out.Len() != 0 || first != want {
			t.Errorf("comebye %s: exit %d, stdout %q, stderr %q; want 2 and %q", word, code, out, errb, want)
		}
	}
}

// -v, -V and version print the bare version.
func TestFrontVersion(t *testing.T) {
	old := Version
	Version = "v9.8.7"
	t.Cleanup(func() { Version = old })
	for _, args := range [][]string{{"-v"}, {"-V"}, {"version"}} {
		e, out, errb := offlineEnv(t)
		if code := Front(args, e, noServe(t)); code != 0 || out.String() != "v9.8.7\n" || errb.Len() != 0 {
			t.Errorf("comebye %v: exit %d, stdout %q, stderr %q; want the bare version", args, code, out, errb)
		}
	}
	e, _, _ := offlineEnv(t)
	if code := Front([]string{"version", "extra"}, e, noServe(t)); code != 2 {
		t.Errorf("comebye version extra: exit %d, want 2", code)
	}
}

// Bare comebye in an agent environment prints the home view and starts
// nothing; with server flags it starts nothing either.
func TestFrontBareInAgentEnv(t *testing.T) {
	f, e, out, errb := newFake(t) // HERDR_PANE_ID is set
	f.answers["GET /api/board"] = answer{body: `{"lanes":[{"key":"needs","name":"Needs you","count":2},{"key":"running","name":"Running","count":5}]}`}
	if code := Front(nil, e, noServe(t)); code != 0 || errb.Len() != 0 {
		t.Fatalf("bare comebye: exit %d, stderr %q", code, errb)
	}
	h := out.String()
	for _, want := range []string{
		"comebye " + Version + " (",
		"whoami: coordinator (laharl/w1:p1), agent role, host laharl; this host is the hub\n",
		"board:  needs you 2 · running 5\n",
		"help: comebye help ",
	} {
		if !strings.Contains(h, want) {
			t.Errorf("home view lacks %q:\n%s", want, h)
		}
	}
	if n := strings.Count(h, "\nhelp: "); n != 3 {
		t.Errorf("home view has %d help lines, want 3:\n%s", n, h)
	}
	out.Reset()
	if code := Front([]string{"-addr", "127.0.0.1:1"}, e, noServe(t)); code != 2 || !strings.Contains(errb.String(), "comebye serve") {
		t.Errorf("server flags in an agent env: exit %d, stderr %q; want 2 naming comebye serve", code, errb)
	}
}

// Outside an agent environment bare comebye (or only flags) still starts
// the server, marked bare; "serve" starts it with the flags after it.
func TestFrontServe(t *testing.T) {
	e, _, _ := offlineEnv(t) // no HERDR_PANE_ID
	type call struct {
		args string
		bare bool
	}
	var got []call
	serve := func(args []string, bare bool) int {
		got = append(got, call{strings.Join(args, " "), bare})
		return 0
	}
	Front(nil, e, serve)
	Front([]string{"-addr", "127.0.0.1:1"}, e, serve)
	Front([]string{"serve", "-addr", "127.0.0.1:1"}, e, serve)
	want := []call{{"", true}, {"-addr 127.0.0.1:1", true}, {"-addr 127.0.0.1:1", false}}
	if len(got) != len(want) {
		t.Fatalf("serve calls %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("serve call %d: %v, want %v", i, got[i], want[i])
		}
	}
	// -h and --version only ask; they reach the flag parser even in an
	// agent environment.
	_, ae, _, _ := newFake(t)
	n := 0
	Front([]string{"--version"}, ae, func([]string, bool) int { n++; return 0 })
	if n != 1 {
		t.Errorf("--version in an agent env did not reach the flag parser")
	}
}
