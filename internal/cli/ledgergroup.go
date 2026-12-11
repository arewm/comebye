package cli

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// groupKey is an entry's group for `comebye ledger --by`: "(none)" when it
// has no value.
func groupKey(en apiEntry, by string) string {
	v := ""
	switch by {
	case "plan":
		v = en.PlanID
	case "ticket":
		v = en.Ticket
	case "repo":
		v = en.RepoName
	}
	if v == "" {
		return "(none)"
	}
	return v
}

// groupEntries orders entries by group (groups by first appearance, so the
// newest-last order holds within each, "(none)" last) and returns the
// header line to print before the first entry of each group: "<group> (N)".
// The entries are the same ones: grouping never changes what is shown.
func groupEntries(entries []apiEntry, by string) ([]apiEntry, map[int]string) {
	if by == "" || len(entries) == 0 {
		return entries, nil
	}
	var order []string
	byKey := map[string][]apiEntry{}
	for _, en := range entries {
		k := groupKey(en, by)
		if _, ok := byKey[k]; !ok {
			order = append(order, k)
		}
		byKey[k] = append(byKey[k], en)
	}
	sort.SliceStable(order, func(i, j int) bool { return order[i] != "(none)" && order[j] == "(none)" })
	out := make([]apiEntry, 0, len(entries))
	heads := map[int]string{}
	for _, k := range order {
		heads[len(out)] = fmt.Sprintf("%s %s (%d)", by, k, len(byKey[k]))
		out = append(out, byKey[k]...)
	}
	return out, heads
}

// groupRaw adds "group" to each raw JSON item (--json with --by): the
// items and their order stay as they are.
func groupRaw(raw []json.RawMessage, items []apiEntry, by string) []json.RawMessage {
	if raw == nil || len(raw) != len(items) {
		return raw
	}
	out := make([]json.RawMessage, len(raw))
	for i, r := range raw {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(r, &m); err != nil {
			return raw
		}
		g, _ := json.Marshal(groupKey(items[i], by))
		m["group"] = g
		b, err := json.Marshal(m)
		if err != nil {
			return raw
		}
		out[i] = b
	}
	return out
}

// ledgerFilterText names the server-side filters in an empty list's line.
func ledgerFilterText(o ledgerOpts) string {
	var p []string
	for _, f := range [][2]string{{"ticket", o.ticket}, {"repo", o.repo}, {"plan", o.plan}} {
		if strings.TrimSpace(f[1]) != "" {
			p = append(p, "--"+f[0]+" "+strings.TrimSpace(f[1]))
		}
	}
	return strings.Join(p, " ")
}
