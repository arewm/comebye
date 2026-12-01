package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"path/filepath"
	"strconv"
	"time"

	"github.com/jhjaggars/comebye/internal/herdr"
	"github.com/jhjaggars/comebye/internal/idle"
)

// errNotIdle is the exit status 1 of `comebye idle`: an answer, not a failure.
var errNotIdle = errors.New("not idle")

// cmdIdle exits 0 when this host has been idle for the limit: no herdr agent
// working or blocked, no hold (work in flight, an upgrade) and no
// interactive session for that long. Meant to be polled (the
// VM's timer, a sandbox's init loop); each poll that sees activity renews
// the clock. It works on this host only and does not need the server.
// idleOpts are idle's flags (idleSpec.flags binds them).
type idleOpts struct {
	minutes, blockedMax int
	asJSON, noTouch     bool
	stamp, sock         string
}

// bind defines the flags; getenv gives --minutes its default
// (COMEBYE_IDLE_MINUTES), nil for none.
func (o *idleOpts) bind(fs *flag.FlagSet, getenv func(string) string) {
	def := 120
	if getenv != nil {
		if v, err := strconv.Atoi(getenv("COMEBYE_IDLE_MINUTES")); err == nil && v >= 0 {
			def = v
		}
	}
	fs.IntVar(&o.minutes, "minutes", def, "idle limit in minutes (COMEBYE_IDLE_MINUTES; default 120); 0 asks only whether anything is active now")
	fs.BoolVar(&o.asJSON, "json", false, "machine-readable answer")
	fs.BoolVar(&o.noTouch, "dry-run", false, "never write the clock (the stamp file)")
	fs.StringVar(&o.stamp, "stamp", "", "the clock file (default <state dir>/idle-stamp)")
	fs.IntVar(&o.blockedMax, "blocked-max-minutes", int(idle.DefaultBlockedMax/time.Minute), "how long a blocked agent (waiting on the user) keeps this host up; 0 is no limit")
	fs.StringVar(&o.sock, "sock", "", "herdr socket (default $COMEBYE_SOCK, $HERDR_SOCKET_PATH, herdr's default)")
}

var idleSpec = &cmdSpec{
	name:         "idle",
	flags:        func(fs *flag.FlagSet) { new(idleOpts).bind(fs, nil) },
	summary:      "exit 0 when this host has been idle for N minutes (default 120): no herdr agent working or blocked (blocked counts for a day), no hold from work in flight or an upgrade, and no interactive ssh session; exit 1 otherwise. Poll it: a poll that sees activity renews the clock. This host only",
	placeholders: map[string]string{"minutes": "N", "blocked-max-minutes": "N", "stamp": "FILE", "sock": "PATH"},
	examples: []string{
		`comebye idle --minutes 60`,
		`comebye idle --minutes 0 --json`,
		`comebye idle --dry-run`,
	},
}

func cmdIdle(e *Env, args []string) error {
	var opts idleOpts
	fs := flag.NewFlagSet("idle", flag.ContinueOnError)
	opts.bind(fs, e.Getenv)
	pos, err := parseCmd(e, idleSpec, fs, args)
	if err != nil {
		return err
	}
	minutes, asJSON, noTouch, stamp, blockedMax, sock := &opts.minutes, &opts.asJSON, &opts.noTouch, &opts.stamp, &opts.blockedMax, &opts.sock
	if err := noArgs(pos); err != nil {
		return err
	}
	if *minutes < 0 {
		return usageErr("--minutes must not be negative")
	}
	if *blockedMax < 0 {
		return usageErr("--blocked-max-minutes must not be negative")
	}
	if *stamp == "" {
		*stamp = filepath.Join(StateDir(e.Getenv), "idle-stamp")
	}
	o := idle.Options{Minutes: *minutes, Stamp: *stamp, NoTouch: *noTouch,
		Holds: idle.HoldsDir(StateDir(e.Getenv)), BlockedMax: time.Duration(*blockedMax) * time.Minute}
	if *blockedMax == 0 {
		o.BlockedMax = -1
	}
	if e.Now != nil {
		o.Now = e.Now
	}
	path := *sock
	if path == "" {
		path = e.Getenv("COMEBYE_SOCK")
	}
	if path == "" {
		path = e.Getenv("HERDR_SOCKET_PATH")
	}
	if path != "" {
		o.Herdr = herdr.NewClient(expandHome(path, e.Getenv))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r, err := idle.Check(ctx, o)
	if err != nil {
		return err
	}
	if *asJSON {
		b, _ := json.Marshal(r)
		fmt.Fprintln(e.Stdout, string(b))
	} else {
		fmt.Fprintln(e.Stdout, r.Summary())
	}
	if !r.Idle {
		return errNotIdle
	}
	return nil
}
