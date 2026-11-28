package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/jhjaggars/comebye/tools/steward"
)

const stewardUsage = `usage: comebye steward pass --config FILE [--post [--dry-run] | --baseline] [--json]

The steward's pass (tools/steward/pass.py, built into this binary): open PRs,
plans with idle slices, overdue loops, old queued prompts, failed handoffs,
answered to-dos nobody acted on, down hosts and the config's watches. No model
is called.

  (no flag)   print the findings
  --post      act on them: one queued message to the config's coordinator,
              to-dos for the user where a PR needs them, and the sent record,
              so each finding goes out once and is reminded once
  --dry-run   with --post: print what it would send, change nothing
  --baseline  record every finding there is now as already sent, send
              nothing: once, when the steward starts, so its first pass
              does not send the whole backlog

The server runs "steward pass --post" hourly where it was started with
-steward FILE (COMEBYE_STEWARD); see tools/steward/README.md.
`

// cmdSteward is `comebye steward pass`: the embedded pass.py under `api run`.
func cmdSteward(e *Env, args []string) error {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		fmt.Fprint(e.Stdout, stewardUsage)
		return nil
	}
	if args[0] != "pass" {
		return usageErr("unknown subcommand %q (pass)", args[0])
	}
	for _, a := range args[1:] {
		if a == "-h" || a == "--help" {
			fmt.Fprint(e.Stdout, stewardUsage)
			return nil
		}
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
	return apiRun(e, script, args[1:])
}
