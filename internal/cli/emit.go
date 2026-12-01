package cli

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"sort"
	"strings"
)

// One output path for lists (issue #145, slice 5). A list command builds a
// listOut, the items its filters kept, and emitList renders it: the same
// items (after --limit) as a text table or as JSON
//
//	{"items":[…],"total":N,"shown":N,"help":[…], …the list's extras}
//
// so a filter can never apply to one form and not the other. JSON items
// carry the list's few default fields (--fields picks others, --fields all
// every one), and strings longer than cutChars are cut unless --full.

const (
	// defaultLimit is --limit's default: how many items a list shows.
	defaultLimit = 50
	// cutChars: a JSON string longer than this is cut to it, as
	// {"text":…,"truncated":true,"chars":N}.
	cutChars = 500
	// cellChars: a text table cell longer than this is cut.
	cellChars = 120
)

// outOpts are a list's output flags. asJSON is bound by the command (its
// --json description differs); bindOut binds the rest.
type outOpts struct {
	asJSON bool
	fields string
	limit  int
	full   bool
}

func (o *outOpts) bindOut(fs *flag.FlagSet) {
	fs.StringVar(&o.fields, "fields", "", "with --json: the item fields to print, comma-separated, or all (default: the list's own few, named under Fields)")
	fs.IntVar(&o.limit, "limit", defaultLimit, "at most this many items (0: all); the output says how many there are in all")
	fs.BoolVar(&o.full, "full", false, fmt.Sprintf("do not cut long text (JSON strings over %d characters, table cells over %d)", cutChars, cellChars))
}

// check is the usage check of the output flags, before any hub call.
func (o *outOpts) check() error {
	if o.fields != "" && !o.asJSON {
		return usageErr("--fields picks the fields of --json output: add --json")
	}
	if o.limit < 0 {
		return usageErr("--limit wants 0 (all) or more, not %d", o.limit)
	}
	return nil
}

// cell cuts a text table cell longer than cellChars, unless --full.
func (o *outOpts) cell(s string) string {
	if o.full {
		return s
	}
	return cutText(s, cellChars)
}

// cutText cuts s to n characters, saying how long it was.
func cutText(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + fmt.Sprintf("… (%d chars; --full)", len(r))
}

// A listSpec describes a list's items for --fields and the help.
type listSpec struct {
	// cmd is the command line that lists them: "ledger", "todo list".
	cmd string
	// noun names the items in the total line: "handoffs".
	noun string
	// defaults are the fields --json prints without --fields (3 to 6).
	defaults []string
	// fields are every field an item may carry, for the help and for
	// checking --fields (a field the hub sends that is not named here is
	// accepted too).
	fields []string
	// tail: the list runs oldest first, so --limit keeps its end (the
	// newest items).
	tail bool
	// newest: the list runs newest first (so --limit keeps the newest).
	newest bool
	// extras names the keys beside items: always, and with --fields all.
	extras, allExtras []string
	// next are --json's help lines for the likely next command ("comebye
	// read ID --report reads a handoff's report"), given when there are
	// items.
	next []string
	// ownLimit: the list's --limit is its own (the index's row limit, sent
	// with the query), so emitList cuts nothing and the total is what came
	// back.
	ownLimit bool
}

// helpText is the help's Fields section.
func (ls *listSpec) helpText() string {
	var more []string
	for _, f := range ls.fields {
		if !slices.Contains(ls.defaults, f) {
			more = append(more, f)
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Fields (--json --fields a,b or --fields all):\n  default: %s\n", strings.Join(ls.defaults, ","))
	if len(more) > 0 {
		fmt.Fprintf(&b, "  also:    %s\n", strings.Join(more, ","))
	}
	fmt.Fprintf(&b, "--json prints {items, total, shown, help[]}")
	if len(ls.extras) > 0 {
		fmt.Fprintf(&b, ", with %s", strings.Join(ls.extras, ", "))
	}
	if len(ls.allExtras) > 0 {
		fmt.Fprintf(&b, " (and %s with --fields all)", strings.Join(ls.allExtras, ", "))
	}
	fmt.Fprintf(&b, ". Without --limit it shows %d of the %s", defaultLimit, ls.noun)
	if ls.tail || ls.newest {
		b.WriteString(", the newest")
	}
	fmt.Fprintf(&b, "; a string over %d characters is cut to {\"text\":…,\"truncated\":true,\"chars\":N} unless --full.", cutChars)
	return b.String()
}

// A listOut is what a list command hands emitList: the items its filters
// kept, in order.
type listOut[T any] struct {
	items []T
	// raw, when set, holds each item as the hub sent it (every field, in
	// JSON), parallel to items.
	raw []json.RawMessage
	// extra are keys beside items in JSON (ledger: marks, roles); more are
	// added with --fields all.
	extra, more map[string]any
	help        []string
	// searched says what was searched, for the line an empty list prints:
	// "0 " + noun + " " + searched ("0 handoffs match --active", "0 events
	// in the last 24h"). Empty: "on the hub".
	searched string
	// hints are the help lines of an empty list (at most two): what to try
	// instead. Text prints them as "help: …" lines; JSON carries them in
	// help.
	hints []string
}

// emptyLine is the line an empty list prints: what was searched.
func emptyLine(ls *listSpec, searched string) string {
	if searched == "" {
		searched = "on the hub"
	}
	return "0 " + ls.noun + " " + searched
}

// emitList prints a list. text renders the items (after --limit) as a
// table; total is the line to print after it ("12 handoffs", "50 of 135
// handoffs; …"), or for an empty list the "0 …" line that says what was
// searched (emptyLine), which text prints in place of the table. An empty
// list's hints follow as "help: …" lines.
func emitList[T any](e *Env, o *outOpts, ls *listSpec, l listOut[T], text func(items []T, total string) error) error {
	total := len(l.items)
	lo, hi := 0, total
	if o.limit > 0 && total > o.limit && !ls.ownLimit {
		if ls.tail {
			lo = total - o.limit
		} else {
			hi = o.limit
		}
	}
	items := l.items[lo:hi]
	help := append([]string{}, l.help...)
	more := ""
	if len(items) < total {
		more = fmt.Sprintf("%s %d of %d %s; --limit 0 shows all", which(ls), len(items), total, ls.noun)
		help = append(help, more)
	}
	var hints []string // an empty list's, at most two
	if total == 0 {
		hints = l.hints[:min(len(l.hints), 2)]
	}
	if !o.asJSON {
		var line string
		switch {
		case more != "":
			line = fmt.Sprintf("%d of %d %s (%s; --limit 0 shows all)", len(items), total, ls.noun, which(ls))
		case total > 0:
			line = fmt.Sprintf("%d %s", total, ls.noun)
		default:
			line = emptyLine(ls, l.searched)
		}
		if err := text(items, line); err != nil {
			return err
		}
		for _, h := range hints {
			fmt.Fprintln(e.Stdout, "help: "+h)
		}
		return nil
	}
	if total == 0 {
		help = append(append(help, emptyLine(ls, l.searched)), hints...)
	} else {
		help = append(help, ls.next...)
	}
	maps := make([]map[string]any, len(items))
	for i := range items {
		b := []byte(nil)
		if l.raw != nil {
			b = l.raw[lo+i]
		} else {
			var err error
			if b, err = json.Marshal(items[i]); err != nil {
				return err
			}
		}
		d := json.NewDecoder(bytes.NewReader(b))
		d.UseNumber()
		if err := d.Decode(&maps[i]); err != nil {
			return err
		}
	}
	fields, err := pickFields(o.fields, ls, maps)
	if err != nil {
		return err
	}
	cut := false
	objs := make([]ordered, len(maps))
	for i, m := range maps {
		keys := fields
		if keys == nil {
			keys = sortedKeys(m)
		}
		for _, k := range keys {
			v, ok := m[k]
			if !ok {
				continue
			}
			if !o.full {
				var c bool
				v, c = cutValue(v)
				cut = cut || c
			}
			objs[i] = append(objs[i], kv{k, v})
		}
		if objs[i] == nil {
			objs[i] = ordered{}
		}
	}
	extra := map[string]any{}
	for k, v := range l.extra {
		extra[k] = v
	}
	if o.fields == "all" {
		for k, v := range l.more {
			extra[k] = v
		}
	}
	for k, v := range extra {
		if !o.full {
			var c bool
			v, c = cutValue(v)
			cut = cut || c
		}
		extra[k] = v
	}
	if cut {
		help = append(help, fmt.Sprintf("text over %d characters is cut ({\"text\",\"truncated\":true,\"chars\":N}); --full prints it whole", cutChars))
	}
	if fields != nil && o.fields == "" && total > 0 {
		help = append(help, "--fields all prints every field (`comebye "+ls.cmd+" --help` names them)")
	}
	out := ordered{{"items", objs}, {"total", total}, {"shown", len(items)}, {"help", help}}
	for _, k := range sortedKeys(extra) {
		out = append(out, kv{k, extra[k]})
	}
	return jsonOut(e, out)
}

func which(ls *listSpec) string {
	if ls.tail || ls.newest {
		return "the newest"
	}
	return "the first"
}

// pickFields resolves --fields: nil is every field.
func pickFields(spec string, ls *listSpec, items []map[string]any) ([]string, error) {
	switch spec {
	case "":
		return ls.defaults, nil
	case "all":
		return nil, nil
	}
	var out []string
	for _, f := range strings.Split(spec, ",") {
		f = strings.TrimSpace(f)
		if f == "" || slices.Contains(out, f) {
			continue
		}
		known := slices.Contains(ls.fields, f)
		for _, m := range items {
			if _, ok := m[f]; ok {
				known = true
				break
			}
		}
		if !known {
			return nil, usageErr("--fields: %s have no field %q (they have %s; or all)", ls.noun, f, strings.Join(ls.fields, ", "))
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return nil, usageErr("--fields wants field names, comma-separated, or all")
	}
	return out, nil
}

// cutValue cuts every string longer than cutChars inside v.
func cutValue(v any) (any, bool) {
	switch x := v.(type) {
	case string:
		r := []rune(x)
		if len(r) <= cutChars {
			return x, false
		}
		return ordered{{"text", string(r[:cutChars])}, {"truncated", true}, {"chars", len(r)}}, true
	case map[string]any:
		cut := false
		out := make(map[string]any, len(x))
		for k, w := range x {
			var c bool
			out[k], c = cutValue(w)
			cut = cut || c
		}
		return out, cut
	case []any:
		cut := false
		out := make([]any, len(x))
		for i, w := range x {
			var c bool
			out[i], c = cutValue(w)
			cut = cut || c
		}
		return out, cut
	case ordered:
		cut := false
		out := make(ordered, len(x))
		for i, p := range x {
			var c bool
			out[i].k = p.k
			out[i].v, c = cutValue(p.v)
			cut = cut || c
		}
		return out, cut
	}
	// Typed extras (a struct, a typed slice): through JSON, so their
	// strings are cut too.
	if v == nil {
		return v, false
	}
	switch v.(type) {
	case bool, json.Number, float64, int, int64:
		return v, false
	}
	b, err := json.Marshal(v)
	if err != nil {
		return v, false
	}
	var g any
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	if d.Decode(&g) != nil {
		return v, false
	}
	return cutValue(g)
}

func sortedKeys[V any](m map[string]V) []string {
	k := make([]string, 0, len(m))
	for n := range m {
		k = append(k, n)
	}
	sort.Strings(k)
	return k
}

// ordered is a JSON object that keeps its keys in order.
type ordered []kv

type kv struct {
	k string
	v any
}

func (o ordered) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, p := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		k, _ := json.Marshal(p.k)
		b.Write(k)
		b.WriteByte(':')
		v, err := json.Marshal(p.v)
		if err != nil {
			return nil, err
		}
		b.Write(v)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// isTerminal says whether f is a terminal (a character device).
func isTerminal(f *os.File) bool {
	st, err := f.Stat()
	return err == nil && st.Mode()&os.ModeCharDevice != 0
}
