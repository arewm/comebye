package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"sort"
	"strings"
	"text/tabwriter"
)

// comebye labels: the sides (work or personal) of projects, hosts and models,
// kept on the hub (labels.json). The hub's side check refuses a work-side
// agent (one on a work host or a work model, or an unlabelled one) that tries
// to touch a project that is not labelled work. Anyone reads the labels;
// setting them is the user's alone. propose files one to-do with a guess for
// everything the hub has seen; confirming it writes the labels.

type apiLabels struct {
	Rule      string            `json:"rule,omitempty"`
	Projects  map[string]string `json:"projects,omitempty"`
	Hosts     map[string]string `json:"hosts,omitempty"`
	Models    map[string]string `json:"models,omitempty"`
	Origins   map[string]string `json:"origins,omitempty"`
	Rev       int               `json:"rev"`
	UpdatedBy string            `json:"updated_by,omitempty"`
	UpdatedAt string            `json:"updated_at,omitempty"`
}

type apiProposalItem struct {
	Kind string `json:"kind"`
	Name string `json:"name"`
	Side string `json:"side,omitempty"`
	Why  string `json:"why"`
}

type apiLabelsView struct {
	Enabled  bool       `json:"enabled"`
	Labels   *apiLabels `json:"labels"`
	Proposal *struct {
		TodoID string            `json:"todo_id"`
		Items  []apiProposalItem `json:"items"`
		By     string            `json:"by"`
	} `json:"proposal,omitempty"`
	Sides map[string]struct {
		Side    string `json:"side"`
		Why     string `json:"why"`
		Project string `json:"project"`
	} `json:"sides"`
}

type labelsOpts struct {
	asJSON         bool
	login          string
	work, personal string
	dryRun         bool
	overrides      string
	origin, scopes string
}

func (o *labelsOpts) bind(fs *flag.FlagSet) {
	fs.BoolVar(&o.asJSON, "json", false, "machine-readable output")
	fs.StringVar(&o.login, "login", "", "set, confirm, clear: the Tailscale login to act as (default $COMEBYE_LOGIN, else the first of $COMEBYE_TS_ALLOW_LOGIN)")
	fs.StringVar(&o.work, "work", "", "propose: what you already know is work, KIND:NAME,… (project:x, host:y, model:pi/acme/*)")
	fs.StringVar(&o.personal, "personal", "", "propose: what you already know is personal, KIND:NAME,…")
	fs.StringVar(&o.overrides, "set", "", "confirm: lines or ;-separated items KIND NAME SIDE that change a guess (\"project x personal; host y work\")")
	fs.StringVar(&o.origin, "origin", "", "set project: pin the project to its repository's git origin URL, so only checkouts of that repository are it, whatever their folder is called")
	fs.StringVar(&o.scopes, "scope", "", "rule: new scopes for coordinators the new rule needs, NAME=SCOPE[,NAME=SCOPE…] (under both ways none may keep scope all)")
	fs.BoolVar(&o.dryRun, "dry-run", false, "propose: list the guesses without filing the to-do; rule: show what would change")
}

var labelsSpec = &cmdSpec{
	name:        "labels",
	flags:       func(fs *flag.FlagSet) { new(labelsOpts).bind(fs) },
	summary:     "the sides (work or personal) of projects, hosts and models, on the hub: the side check refuses a work-side agent (a work or unlabelled host or model) that touches a project not labelled work; it is off until labels exist. Anyone reads them and may propose; setting, confirming and clearing are the user's alone",
	common:      []string{"json", "login"},
	defaultVerb: "show",
	placeholders: map[string]string{
		"login": "LOGIN", "work": "KIND:NAME[,…]", "personal": "KIND:NAME[,…]", "set": "TEXT", "origin": "URL", "scope": "NAME=SCOPE[,…]",
	},
	examples: []string{
		`comebye labels`,
		`comebye labels set host laptop personal --login you@example.com`,
		`comebye labels propose --work host:office-mac,model:pi/acme/* --personal host:laptop`,
	},
	verbs: []verbSpec{
		{name: "show", summary: "the labels, the rule, whether the check is on, a pending proposal, and each agent's side",
			examples: []string{`comebye labels show`, `comebye labels show --json`}},
		{name: "set", args: "KIND NAME SIDE", summary: "label a project (its folder name; --origin pins it to its repository), a host or a model (KIND[/MODEL][@HOST], * for any text) work or personal; SIDE none removes it (the user's alone; the first label turns the check on)",
			flags: []string{"origin"},
			examples: []string{
				`comebye labels set project my-repo work --origin git@github.com:acme/my-repo.git --login you@example.com`,
				`comebye labels set project my-repo work --login you@example.com`,
				`comebye labels set model claude@laptop personal --login you@example.com`,
				`comebye labels set model 'pi/acme/*' work --login you@example.com`,
			}},
		{name: "propose", summary: "file one to-do listing every project, host and model the hub has seen with a guessed side; nothing is enforced until the user confirms it",
			flags: []string{"work", "personal", "dry-run"},
			examples: []string{
				`comebye labels propose --dry-run`,
				`comebye labels propose --personal host:laptop,model:claude@laptop`,
			}},
		{name: "confirm", summary: "write the pending proposal's guesses (what the to-do's ok 1 does), changed by --set (the user's alone)", flags: []string{"set"},
			examples: []string{`comebye labels confirm --set "project scratch personal" --login you@example.com`}},
		{name: "origin", args: "PROJECT URL", summary: "pin a labelled project to its repository's git origin (URL none unpins it): a checkout of that repository is the project whatever its folder is called, and one with the name but another origin is a different, unlabelled project (the user's alone; the hub pins a project seen with one origin by itself)",
			examples: []string{`comebye labels origin my-repo https://github.com/acme/my-repo --login you@example.com`}},
		{name: "rule", args: "[one-way|both]", summary: "show or set the rule's direction: one-way (the default: a work-side agent touches only work projects) or both (also: a personal-side agent touches only personal ones); refused while a coordinator's scope would cross, unless --scope gives it a new one (the user's alone)",
			flags:    []string{"scope", "dry-run"},
			examples: []string{`comebye labels rule`, `comebye labels rule both --scope main-coord=personal --login you@example.com`, `comebye labels rule one-way --login you@example.com`}},
		{name: "clear", summary: "remove every label: the side check is off again (the user's alone)",
			examples: []string{`comebye labels clear --login you@example.com`}},
	},
}

func cmdLabels(e *Env, args []string) error {
	var o labelsOpts
	fs := flag.NewFlagSet("labels", flag.ContinueOnError)
	o.bind(fs)
	v, pos, err := parseVerb(e, labelsSpec, fs, args)
	if err != nil {
		return err
	}
	verb := v.name
	switch {
	case verb == "set" && len(pos) != 3:
		return usageErr("labels set takes KIND NAME SIDE (KIND: project, host or model; SIDE: work, personal or none)")
	case verb == "origin" && len(pos) != 2:
		return usageErr("labels origin takes PROJECT URL (URL none unpins it)")
	case verb == "rule" && len(pos) > 1:
		return usageErr("labels rule takes one-way or both, or nothing to show it")
	case verb == "rule" && len(pos) == 1 && pos[0] != "one-way" && pos[0] != "both":
		return usageErr("the rule is one-way or both, not %q", pos[0])
	case verb == "set" && o.origin != "" && strings.ToLower(pos[0]) != "project":
		return usageErr("--origin goes with a project")
	case verb != "set" && verb != "origin" && verb != "rule":
		if err := noArgs(pos); err != nil {
			return err
		}
	}
	c, err := newClient(e)
	if err != nil {
		return err
	}
	if verb == "rule" && len(pos) == 0 {
		verb = "show"
	}
	switch verb {
	case "set", "confirm", "clear", "origin", "rule":
		// The user's alone: an agent token is refused, so the call goes out
		// as the user's Tailscale login, like settings set.
		if c.user = peerLogin(e, o.login); c.user == "" {
			return usageErr("labels %s needs the user's login: pass --login you@example.com (or set COMEBYE_LOGIN)", verb)
		}
	default:
		if o.login != "" {
			c.user = peerLogin(e, o.login)
		}
	}
	var view apiLabelsView
	switch verb {
	case "show":
		if err := c.call("GET", "/api/labels", nil, nil, &view); err != nil {
			return err
		}
	case "set":
		kind, name, side := strings.ToLower(pos[0]), pos[1], strings.ToLower(pos[2])
		if kind != "project" && kind != "host" && kind != "model" {
			return usageErr("KIND is project, host or model, not %q", pos[0])
		}
		if side != "work" && side != "personal" && side != "none" {
			return usageErr("SIDE is work, personal or none, not %q", pos[2])
		}
		var cur apiLabelsView
		if err := c.call("GET", "/api/labels", nil, nil, &cur); err != nil {
			return err
		}
		l := apiLabels{Rule: "one-way"}
		if cur.Labels != nil {
			l = *cur.Labels
		}
		m := map[string]*map[string]string{"project": &l.Projects, "host": &l.Hosts, "model": &l.Models}[kind]
		if *m == nil {
			*m = map[string]string{}
		}
		if kind == "host" {
			name = strings.ToLower(name)
		}
		if side == "none" {
			delete(*m, name)
			if kind == "project" {
				delete(l.Origins, name)
			}
		} else {
			(*m)[name] = side
		}
		if o.origin != "" && side != "none" {
			if l.Origins == nil {
				l.Origins = map[string]string{}
			}
			l.Origins[name] = o.origin
		}
		l.UpdatedBy, l.UpdatedAt = "", ""
		if err := c.call("PUT", "/api/labels", nil, l, &view); err != nil {
			return err
		}
		if cur.Labels == nil {
			fmt.Fprintln(e.Stderr, "The side check is on now: labels exist.")
			warnReadOnlyCoordinators(e, c)
		}
	case "propose":
		body := map[string]any{"work": splitList(o.work), "personal": splitList(o.personal), "dry_run": o.dryRun}
		var res struct {
			Items []apiProposalItem `json:"items"`
			Todo  *struct {
				ID string `json:"id"`
			} `json:"todo"`
		}
		if err := c.call("POST", "/api/labels/propose", nil, body, &res); err != nil {
			return err
		}
		if o.asJSON {
			return jsonOut(e, res)
		}
		printProposal(e, res.Items)
		if res.Todo != nil {
			fmt.Fprintf(e.Stdout, "Filed %s for the user to confirm; nothing is enforced until then.\n", res.Todo.ID)
			printOpen(e, c, res.Todo.ID)
		}
		return nil
	case "confirm":
		ov := strings.ReplaceAll(o.overrides, ";", "\n")
		if err := c.call("POST", "/api/labels/confirm", nil, map[string]string{"overrides": ov}, &view); err != nil {
			return err
		}
	case "clear":
		if err := c.call("DELETE", "/api/labels", nil, nil, &view); err != nil {
			return err
		}
	case "origin":
		var cur apiLabelsView
		if err := c.call("GET", "/api/labels", nil, nil, &cur); err != nil {
			return err
		}
		if cur.Labels == nil {
			return usageErr("there are no labels yet: label the project first (comebye labels set project %s SIDE --origin URL)", pos[0])
		}
		l := *cur.Labels
		if l.Origins == nil {
			l.Origins = map[string]string{}
		}
		if strings.EqualFold(pos[1], "none") {
			delete(l.Origins, pos[0])
		} else {
			l.Origins[pos[0]] = pos[1]
		}
		l.UpdatedBy, l.UpdatedAt = "", ""
		if err := c.call("PUT", "/api/labels", nil, l, &view); err != nil {
			return err
		}
	case "rule":
		scopes := map[string]string{}
		for _, kv := range splitList(o.scopes) {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || k == "" || v == "" {
				return usageErr("--scope is NAME=SCOPE[,NAME=SCOPE…], not %q", kv)
			}
			scopes[k] = v
		}
		var res struct {
			Labels    apiLabelsView `json:"labels"`
			Handovers []apiHandover `json:"handovers"`
		}
		data, err := c.raw("PUT", "/api/labels/rule", nil, map[string]any{"rule": pos[0], "scopes": scopes, "dry_run": o.dryRun})
		if err != nil {
			return err
		}
		if o.asJSON {
			return rawJSON(e, data)
		}
		_ = json.Unmarshal(data, &res)
		if o.dryRun {
			fmt.Fprintf(e.Stdout, "The %s rule would be allowed. Its scope changes would:\n", pos[0])
			for _, h := range res.Handovers {
				fmt.Fprintf(e.Stdout, "%s:\n", h.Coordinator)
				printHandover(e, h, true)
			}
			return nil
		}
		for _, h := range res.Handovers {
			printHandover(e, h, false)
		}
		view = res.Labels
	}
	if o.asJSON {
		return jsonOut(e, view)
	}
	printLabels(e, view)
	return nil
}

func splitList(s string) []string {
	out := []string{}
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func printProposal(e *Env, items []apiProposalItem) {
	tw := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "ITEM\tNAME\tGUESS\tWHY")
	for _, it := range items {
		guess := it.Side
		if guess == "" {
			guess = "ask"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", it.Kind, it.Name, guess, it.Why)
	}
	tw.Flush()
}

func printLabels(e *Env, v apiLabelsView) {
	if !v.Enabled || v.Labels == nil {
		fmt.Fprintln(e.Stdout, "The side check is off: no labels yet (comebye labels propose files them for the user to confirm).")
	} else {
		l := v.Labels
		rule := l.Rule
		if rule == "" {
			rule = "one-way"
		}
		fmt.Fprintf(e.Stdout, "The side check is on (rule %s, rev %d", rule, l.Rev)
		if l.UpdatedBy != "" {
			fmt.Fprintf(e.Stdout, ", set by %s", l.UpdatedBy)
		}
		fmt.Fprintln(e.Stdout, ").")
		tw := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "ITEM\tNAME\tSIDE\tORIGIN")
		for _, g := range []struct {
			kind string
			m    map[string]string
		}{{"project", l.Projects}, {"host", l.Hosts}, {"model", l.Models}} {
			keys := make([]string, 0, len(g.m))
			for k := range g.m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				origin := ""
				if g.kind == "project" {
					origin = dash(l.Origins[k])
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", g.kind, k, g.m[k], origin)
			}
		}
		tw.Flush()
		fmt.Fprintln(e.Stdout, "Unlabelled hosts and models count as work; an unlabelled project is closed to work-side agents.")
	}
	if p := v.Proposal; p != nil {
		fmt.Fprintf(e.Stdout, "A proposal of %d items waits for the user (to-do %s).\n", len(p.Items), p.TodoID)
	}
	if len(v.Sides) > 0 {
		ids := make([]string, 0, len(v.Sides))
		for id := range v.Sides {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		tw := tabwriter.NewWriter(e.Stdout, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "AGENT\tSIDE\tPROJECT\tWHY")
		for _, id := range ids {
			s := v.Sides[id]
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", id, s.Side, dash(s.Project), s.Why)
		}
		tw.Flush()
	}
}

// agentSides fetches each live agent's side from the hub; nil when the check
// is off or the hub does not say.
func agentSides(c *client) map[string]string {
	var v apiLabelsView
	if err := c.call("GET", "/api/labels", nil, nil, &v); err != nil || !v.Enabled {
		return nil
	}
	out := map[string]string{}
	for id, s := range v.Sides {
		out[id] = s.Side
	}
	return out
}

// warnReadOnlyCoordinators says which coordinators are read-only now that
// labels exist (they have no scope).
func warnReadOnlyCoordinators(e *Env, c *client) {
	cs, err := c.getCoordinators()
	if err != nil {
		return
	}
	for _, co := range cs {
		if co.Scope == "read-only" {
			fmt.Fprintf(e.Stderr, "Coordinator %s has no scope, so it is read-only now: `comebye coordinator scope %s all` (or work, or project:NAME) gives it one.\n", orDashStr(co.Name), firstNonEmpty(co.Name, co.ID))
		}
	}
}
