package cli

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"time"

	"github.com/jhjaggars/comebye/internal/stt"
)

// sttFiles is the pinned file list (tests replace it to fetch from a local
// server).
var sttFiles = stt.Files

// cmdSTT is `comebye stt`: install and check the files the app's voice
// input needs. Local to this host (no server call): it reads and writes the
// state directory the server serves them from.
type sttOpts struct {
	stateDir     string
	json, verify bool
}

func (o *sttOpts) bind(fs *flag.FlagSet) {
	fs.StringVar(&o.stateDir, "state-dir", "", "the server's state directory (default: COMEBYE_STATE_DIR, else ~/.local/state/comebye)")
	fs.BoolVar(&o.json, "json", false, "status: machine-readable output")
	fs.BoolVar(&o.verify, "verify", false, "status: hash every file against its pinned SHA-256 (reads about 290 MB)")
}

var sttSpec = &cmdSpec{
	name:         "stt",
	summary:      "voice input for the app's mic buttons: `fetch` downloads the speech model and runtime once on this host from pinned upstream URLs, checked against pinned SHA-256s; `status` says whether they are installed (this host only)",
	flags:        func(fs *flag.FlagSet) { new(sttOpts).bind(fs) },
	common:       []string{"state-dir"},
	placeholders: map[string]string{"state-dir": "DIR"},
	examples: []string{
		`comebye stt status`,
		`comebye stt fetch`,
	},
	verbs: []verbSpec{
		{name: "fetch", summary: "download the speech model and runtime (about 290 MB) and check them against their pinned SHA-256s",
			examples: []string{`comebye stt fetch`}},
		{name: "status", summary: "whether voice input is installed on this host; exits 1 when it is not", flags: []string{"json", "verify"},
			examples: []string{`comebye stt status --verify`, `comebye stt status --json`}},
	},
}

func cmdSTT(e *Env, args []string) error {
	var o sttOpts
	fs := flag.NewFlagSet("stt", flag.ContinueOnError)
	o.bind(fs)
	v, pos, err := parseVerb(e, sttSpec, fs, args)
	if err != nil {
		return err
	}
	sub, stateDir, asJSON, verify := v.name, &o.stateDir, &o.json, &o.verify
	if err := noArgs(pos); err != nil {
		return err
	}
	root := *stateDir
	if root == "" {
		root = StateDir(e.Getenv)
	}
	dir := stt.Dir(root)
	switch sub {
	case "fetch":
		fmt.Fprint(e.Stdout, stt.Licenses, "\n")
		client := e.HTTP
		if client == nil {
			// No overall timeout: the files are large. The context bounds the run.
			client = &http.Client{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		list := sttFiles()
		if err := stt.Fetch(ctx, client, dir, list, func(m string) { fmt.Fprintln(e.Stdout, m) }); err != nil {
			return err
		}
		fmt.Fprintf(e.Stdout, "voice input %s is installed in %s; the app offers it at the next tap of the mic (no restart needed)\n", stt.Version, dir)
		return nil
	case "status":
		installed, missing := stt.Status(dir)
		var bad []string
		if installed && *verify {
			bad = stt.Verify(dir)
			installed = len(bad) == 0
		}
		if *asJSON {
			if err := json.NewEncoder(e.Stdout).Encode(map[string]any{
				"version": stt.Version, "dir": dir, "installed": installed, "missing": missing, "mismatched": bad,
				"bytes": map[string]int64{"webgpu": stt.Bytes(stt.WebGPU), "wasm": stt.Bytes(stt.WASM)},
			}); err != nil {
				return err
			}
			if !installed {
				return fmt.Errorf("not installed")
			}
			return nil
		}
		switch {
		case installed:
			fmt.Fprintf(e.Stdout, "voice input %s: installed in %s", stt.Version, dir)
			if *verify {
				fmt.Fprint(e.Stdout, " (every file matches its pinned SHA-256)")
			}
			fmt.Fprintln(e.Stdout)
		case len(bad) > 0:
			fmt.Fprintf(e.Stdout, "voice input %s: %d file(s) in %s do not match their pinned SHA-256: %v\nrun: comebye stt fetch\n", stt.Version, len(bad), dir, bad)
		default:
			fmt.Fprintf(e.Stdout, "voice input %s: not installed (%d of %d files missing in %s)\nrun: comebye stt fetch   (downloads about %d MB)\n",
				stt.Version, len(missing), len(sttFiles()), dir, stt.Total()/1e6)
		}
		if !installed {
			return fmt.Errorf("not installed")
		}
		return nil
	}
	return sttSpec.wantVerbs(sub)
}
