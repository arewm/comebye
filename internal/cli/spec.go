package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
)

// A cmdSpec describes one command for help, usage errors and the
// conformance test (conformance_test.go): its verbs, its flags and how to
// use it. The command's own code binds the same flags (flags), so the help
// is rendered from the FlagSet the command parses and cannot drift from it.
type cmdSpec struct {
	name, summary string
	// verbs are the command's subcommands; a verb's name may be two words
	// ("set create").
	verbs []verbSpec
	// flags defines every flag the command takes on fs.
	flags func(fs *flag.FlagSet)
	// common names the flags every verb takes (e.g. "json").
	common   []string
	examples []string
	// schema describes an input the command reads (e.g. a JSON file).
	schema string
}

type verbSpec struct {
	name string
	// args are the positional arguments (and any required flag), as shown
	// in the usage line: "ID", "QUESTION", "--from FILE|-".
	args    string
	summary string
	aliases []string
	// flags names the flags (of cmdSpec.flags) this verb reads, besides
	// the command's common ones.
	flags    []string
	examples []string
	schema   string
}

// errHelpShown: the help was printed; the command exits 0.
var errHelpShown = errors.New("help shown")

// helpError is flag.ErrHelp with the FlagSet that saw it, so the help can
// list the command's own flags.
type helpError struct{ fs *flag.FlagSet }

func (h *helpError) Error() string { return flag.ErrHelp.Error() }
func (h *helpError) Unwrap() error { return flag.ErrHelp }

// flagSet returns a fresh FlagSet with the spec's flags defined.
func (s *cmdSpec) flagSet() *flag.FlagSet {
	fs := flag.NewFlagSet(s.name, flag.ContinueOnError)
	if s.flags != nil {
		s.flags(fs)
	}
	return fs
}

func (s *cmdSpec) verbNames() []string {
	var n []string
	for _, v := range s.verbs {
		n = append(n, v.name)
	}
	return n
}

// verbFlags are the flags a verb reads: its own and the common ones.
func (s *cmdSpec) verbFlags(v *verbSpec) []string {
	return append(append([]string{}, v.flags...), s.common...)
}

// match finds the verb that pos starts with (the longest name wins) and
// returns it with the arguments after it.
func (s *cmdSpec) match(pos []string) (*verbSpec, []string) {
	var best *verbSpec
	n := 0
	for i := range s.verbs {
		v := &s.verbs[i]
		for _, name := range append([]string{v.name}, v.aliases...) {
			w := strings.Fields(name)
			if len(w) > len(pos) || len(w) <= n {
				continue
			}
			if strings.Join(pos[:len(w)], " ") == name {
				best, n = v, len(w)
			}
		}
	}
	if best == nil {
		return nil, pos
	}
	return best, pos[n:]
}

// wantVerbs is the usage error for a missing or unknown verb: it lists
// exactly the spec's verbs.
func (s *cmdSpec) wantVerbs(got string) error {
	want := strings.Join(s.verbNames(), ", ")
	if got == "" {
		return usageErr("want a verb: %s", want)
	}
	return usageErr("unknown %s verb %q: want %s", s.name, got, want)
}

// parseVerb parses a command line of the spec's command: flags anywhere,
// then the verb and its arguments. --help (or -h) prints the command's or
// the verb's help and returns errHelpShown. Nothing here touches the hub.
func parseVerb(e *Env, s *cmdSpec, fs *flag.FlagSet, args []string) (*verbSpec, []string, error) {
	var rest []string
	asked := false
	for i, a := range args {
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if a == "-h" || a == "--help" || a == "-help" {
			asked = true
			continue
		}
		rest = append(rest, a)
	}
	pos, err := parse(fs, rest)
	if asked {
		// Help wins over any other mistake on the line.
		v, _ := s.match(pos)
		if v == nil {
			writeCmdHelp(e.Stdout, s, fs)
		} else {
			writeVerbHelp(e.Stdout, s, v, fs)
		}
		return nil, nil, errHelpShown
	}
	if err != nil {
		v, _ := s.match(pos)
		names := fs.Name()
		var valid []string
		if v != nil {
			valid = s.verbFlags(v)
			names += " " + v.name
		} else {
			fs.VisitAll(func(f *flag.Flag) { valid = append(valid, f.Name) })
		}
		sort.Strings(valid)
		for i := range valid {
			valid[i] = "--" + valid[i]
		}
		if len(valid) == 0 {
			return nil, nil, usageErr("%v (%s takes no flags)", err, names)
		}
		return nil, nil, usageErr("%v (%s takes %s)", err, names, strings.Join(valid, ", "))
	}
	if len(pos) == 0 {
		return nil, nil, s.wantVerbs("")
	}
	v, rest := s.match(pos)
	if v == nil {
		return nil, nil, s.wantVerbs(pos[0])
	}
	return v, rest, nil
}

// usageLine is the command's one-line usage, generated from its verbs.
func (s *cmdSpec) usageLine() string {
	var parts []string
	for _, v := range s.verbs {
		parts = append(parts, strings.TrimSpace(v.name+" "+v.args))
	}
	return strings.Join(parts, " | ") + "  [flags]"
}

func writeCmdHelp(w io.Writer, s *cmdSpec, fs *flag.FlagSet) {
	fmt.Fprintf(w, "usage: comebye %s VERB [flags]\n\n%s\n\nVerbs:\n", s.name, s.summary)
	for _, v := range s.verbs {
		fmt.Fprintf(w, "  %s\n      %s\n", strings.TrimSpace(v.name+" "+v.args), v.summary)
	}
	fmt.Fprintln(w, "\nFlags:")
	writeFlags(w, fs, nil)
	writeExamples(w, s.examples)
	if s.schema != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(s.schema, "\n"))
	}
	fmt.Fprintf(w, "\n`comebye %s VERB --help` shows one verb's flags and examples.\n", s.name)
}

func writeVerbHelp(w io.Writer, s *cmdSpec, v *verbSpec, fs *flag.FlagSet) {
	fl := " [flags]"
	if len(s.verbFlags(v)) == 0 {
		fl = ""
	}
	fmt.Fprintf(w, "usage: comebye %s %s%s\n\n%s\n", s.name, strings.TrimSpace(v.name+" "+v.args), fl, v.summary)
	if len(v.aliases) > 0 {
		fmt.Fprintf(w, "Also spelled: %s.\n", strings.Join(v.aliases, ", "))
	}
	if names := s.verbFlags(v); len(names) > 0 {
		fmt.Fprintln(w, "\nFlags:")
		writeFlags(w, fs, names)
	}
	writeExamples(w, v.examples)
	if v.schema != "" {
		fmt.Fprintf(w, "\n%s\n", strings.TrimRight(v.schema, "\n"))
	}
}

func writeExamples(w io.Writer, ex []string) {
	if len(ex) == 0 {
		return
	}
	fmt.Fprintln(w, "\nExamples:")
	for _, e := range ex {
		fmt.Fprintf(w, "  %s\n", e)
	}
}

// writeFlags prints fs's flags (only those named in only, when it is not
// nil), sorted, each with its value placeholder, description and default.
func writeFlags(w io.Writer, fs *flag.FlagSet, only []string) {
	keep := map[string]bool{}
	for _, n := range only {
		keep[n] = true
	}
	fs.VisitAll(func(f *flag.Flag) {
		if only != nil && !keep[f.Name] {
			return
		}
		fmt.Fprintf(w, "  --%s", f.Name)
		if p := flagPlaceholder(f); p != "" {
			fmt.Fprintf(w, " %s", p)
		}
		fmt.Fprintf(w, "\n      %s", strings.ReplaceAll(f.Usage, "\n", "\n      "))
		if !zeroDefault(f) {
			fmt.Fprintf(w, " (default %s)", f.DefValue)
		}
		fmt.Fprintln(w)
	})
}

// flagPlaceholder names a flag's value by its type: STRING, INT, DURATION,
// VALUE (repeatable); "" for a boolean.
func flagPlaceholder(f *flag.Flag) string {
	if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
		return ""
	}
	// Without backquotes, UnquoteUsage names the value by its type.
	name, _ := flag.UnquoteUsage(&flag.Flag{Value: f.Value, Usage: strings.ReplaceAll(f.Usage, "`", "")})
	if name == "" {
		name = "value"
	}
	return strings.ToUpper(name)
}

func zeroDefault(f *flag.Flag) bool {
	switch f.DefValue {
	case "", "0", "false", "0s", "[]":
		return true
	}
	return false
}

// flagHelp is the generic help of a command not yet on a spec: its usage
// line and summary, then the flags its FlagSet defines.
func flagHelp(w io.Writer, c command, fs *flag.FlagSet) {
	fmt.Fprintf(w, "usage: comebye %s %s\n\n%s\n", c.name, c.args, c.summary)
	if fs == nil {
		return
	}
	n := 0
	fs.VisitAll(func(*flag.Flag) { n++ })
	if n > 0 {
		fmt.Fprintln(w, "\nFlags:")
		writeFlags(w, fs, nil)
	}
}
