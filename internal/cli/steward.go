package cli

import (
	"flag"
	"os"
	"path/filepath"

	"github.com/jhjaggars/comebye/tools/steward"
)

// stewardOpts are steward pass's flags (stewardSpec.flags binds them);
// pass.py takes the same ones.
type stewardOpts struct {
	config                      string
	post, dry, baseline, asJSON bool
}

func (o *stewardOpts) bind(fs *flag.FlagSet) {
	fs.StringVar(&o.config, "config", "", "the steward's config (JSON; see tools/steward/config.example.json)")
	fs.BoolVar(&o.post, "post", false, "act on the findings: one queued message to the config's coordinator, to-dos for the user where a PR needs them, and the sent record, so each finding goes out once and is reminded once")
	fs.BoolVar(&o.dry, "dry-run", false, "with --post: print what it would send, change nothing")
	fs.BoolVar(&o.baseline, "baseline", false, "record every finding there is now as already sent, send nothing: once, when the steward starts, so its first pass does not send the whole backlog")
	fs.BoolVar(&o.asJSON, "json", false, "print the result as JSON")
}

// args are the flags again, for pass.py.
func (o *stewardOpts) args() []string {
	var a []string
	if o.config != "" {
		a = append(a, "--config", o.config)
	}
	for _, f := range []struct {
		on   bool
		name string
	}{{o.post, "--post"}, {o.dry, "--dry-run"}, {o.baseline, "--baseline"}, {o.asJSON, "--json"}} {
		if f.on {
			a = append(a, f.name)
		}
	}
	return a
}

var stewardSpec = &cmdSpec{
	name:         "steward",
	flags:        func(fs *flag.FlagSet) { new(stewardOpts).bind(fs) },
	summary:      "the steward's rule-based pass (no model): PRs, plans with idle slices, overdue loops, old queued prompts, answered to-dos nobody acted on, down hosts and watched PR comments; --post messages the config's coordinator once per finding (and reminds once), files a to-do where a PR needs the user, and keeps a sent record; the server runs it hourly with -steward FILE (COMEBYE_STEWARD; see tools/steward/README.md)",
	bareHelp:     true,
	placeholders: map[string]string{"config": "FILE"},
	examples: []string{
		`comebye steward pass --config steward.json`,
		`comebye steward pass --config steward.json --post --dry-run`,
		`comebye steward pass --config steward.json --baseline`,
	},
	verbs: []verbSpec{
		{name: "pass", args: "--config FILE", summary: "one pass (tools/steward/pass.py, built into this binary): print the findings, or act on them with --post",
			flags: []string{"config", "post", "dry-run", "baseline", "json"},
			examples: []string{
				`comebye steward pass --config steward.json --json`,
				`comebye steward pass --config steward.json --post`,
			}},
	},
}

// cmdSteward is `comebye steward pass`: the embedded pass.py under `api run`.
func cmdSteward(e *Env, args []string) error {
	var o stewardOpts
	fs := flag.NewFlagSet("steward", flag.ContinueOnError)
	o.bind(fs)
	_, pos, err := parseVerb(e, stewardSpec, fs, args)
	if err != nil {
		return err
	}
	if err := noArgs(pos); err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "comebye-steward-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	script := filepath.Join(dir, "pass.py")
	if err := os.WriteFile(script, steward.Pass, 0o600); err != nil {
		return err
	}
	return apiRun(e, script, o.args())
}
