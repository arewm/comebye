package pimodels

// The loop that keeps a worker's models.json in step with its gateway:
// read the files, ask the gateway, rebuild, write when something changed.
// comebye serve runs it when COMEBYE_PI_REFRESH_PROVIDER is set.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// DefaultEvery is how often the refresh runs while the host stays up.
const DefaultEvery = 12 * time.Hour

// DefaultBackoff are the waits before each retry of a fetch that failed in
// a way worth retrying soon (unreachable, 5xx, not a model list, too large):
// a tailnet that comes up late after boot is covered. After the last one
// the run gives up until the next tick.
var DefaultBackoff = []time.Duration{5 * time.Second, 15 * time.Second, 30 * time.Second, 60 * time.Second}

// Refresher rebuilds Provider's model list in Home/.pi/agent/models.json
// from the ids the gateway allows. It never writes auth.json or
// settings.json, and it keeps models.json as it is on every failure.
type Refresher struct {
	// Home is the home directory holding .pi/agent.
	Home string
	// Provider is the models.json provider to refresh.
	Provider string
	// Fetcher asks the gateway; leave its Logf unset (Once logs the
	// outcome itself, in one line).
	Fetcher Fetcher
	// Every is the time between runs (DefaultEvery).
	Every time.Duration
	// Backoff are the retry waits (DefaultBackoff); an empty, non-nil
	// slice means no retries.
	Backoff []time.Duration
	// Logf gets exactly one line per run. Nil: no log.
	Logf func(format string, args ...any)
	// Changed is called after models.json was rewritten.
	Changed func()
	// Sleep waits d or until ctx ends (tests replace it).
	Sleep func(ctx context.Context, d time.Duration) error
}

// Outcome is what one run did, for the log line and for tests.
type Outcome struct {
	Result   Result
	Written  bool
	Attempts int // fetches sent
	Err      error
}

func (r *Refresher) dir() string { return filepath.Join(r.Home, ".pi", "agent") }

// Run refreshes once now and then every r.Every until ctx ends.
func (r *Refresher) Run(ctx context.Context) {
	every := r.Every
	if every <= 0 {
		every = DefaultEvery
	}
	for {
		r.Once(ctx)
		if r.sleep(ctx, every) != nil {
			return
		}
	}
}

// Once runs one refresh, logs its one line and reports what it did.
func (r *Refresher) Once(ctx context.Context) Outcome {
	o := r.once(ctx)
	if r.Logf != nil && ctx.Err() == nil {
		r.Logf("%s", o.line(r.Provider))
	}
	return o
}

func (r *Refresher) once(ctx context.Context) (o Outcome) {
	modelsPath := filepath.Join(r.dir(), "models.json")
	b, err := os.ReadFile(modelsPath)
	if err != nil {
		o.Err = err
		return o
	}
	base, err := BaseURL(b, r.Provider)
	if err != nil {
		o.Err = err
		return o
	}
	key, err := ReadKey(filepath.Join(r.dir(), "auth.json"), r.Provider)
	if err != nil {
		o.Err = err
		return o
	}
	backoff := r.Backoff
	if backoff == nil {
		backoff = DefaultBackoff
	}
	var ids []string
	for i := 0; ; i++ {
		o.Attempts++
		ids, err = r.Fetcher.Fetch(ctx, base, key)
		if err == nil || !retryable(err) || i >= len(backoff) || ctx.Err() != nil {
			break
		}
		if r.sleep(ctx, backoff[i]) != nil {
			break
		}
	}
	if err != nil {
		o.Err = err
		return o
	}
	// Read the file again: it may have been edited while the fetch waited.
	if b, err = os.ReadFile(modelsPath); err != nil {
		o.Err = err
		return o
	}
	settings, _ := os.ReadFile(filepath.Join(r.dir(), "settings.json"))
	out, res, err := Rebuild(b, settings, r.Provider, ids)
	o.Result = res
	if err != nil {
		o.Err = err
		return o
	}
	if !res.Changed {
		return o
	}
	if err := writeAtomic(modelsPath, out); err != nil {
		o.Err = err
		return o
	}
	o.Written = true
	if r.Changed != nil {
		r.Changed()
	}
	return o
}

// retryable: worth another try in a few seconds.
func retryable(err error) bool {
	return errors.Is(err, ErrNetwork) || errors.Is(err, ErrGatewayDown) || errors.Is(err, ErrNotJSON) || errors.Is(err, ErrTooLarge)
}

func (r *Refresher) sleep(ctx context.Context, d time.Duration) error {
	if r.Sleep != nil {
		return r.Sleep(ctx, d)
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// line is the run's one log line. It never carries the key or a response
// body (Fetch's errors are scrubbed and carry neither).
func (o Outcome) line(provider string) string {
	p := "pi models (" + provider + "): "
	tries := ""
	if o.Attempts > 1 {
		tries = fmt.Sprintf(" after %d tries", o.Attempts)
	}
	if o.Err != nil {
		return p + "refresh failed" + tries + ", models.json kept: " + o.Err.Error()
	}
	res := o.Result
	var s string
	switch {
	case res.Empty:
		s = p + "the gateway allows no usable model" + tries + ", models.json kept"
	case !o.Written:
		s = fmt.Sprintf("%s%d from the gateway%s, unchanged", p, len(res.Models), tries)
	default:
		s = fmt.Sprintf("%s%d (added %d, removed %d) from the gateway%s", p, len(res.Models), len(res.Added), len(res.Removed), tries)
	}
	if len(res.Skipped) > 0 {
		s += fmt.Sprintf(", skipped %d (%s)", len(res.Skipped), strings.Join(res.Skipped, " "))
	}
	if res.DefaultNotAllowed {
		s += "; warning: the default model " + res.Default + " is not allowed by the gateway (kept first)"
	}
	return s
}

// writeAtomic replaces path with b: a temp file in the same directory,
// fsynced, then renamed over it, with the old file's mode. A symlink is
// followed, so the link stays and its target is replaced.
func writeAtomic(path string, b []byte) error {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file", real)
	}
	dir := filepath.Dir(real)
	f, err := os.CreateTemp(dir, ".models.json.tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	ok := false
	defer func() {
		if !ok {
			f.Close()
			os.Remove(tmp)
		}
	}()
	if err := f.Chmod(fi.Mode().Perm()); err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, real); err != nil {
		return err
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		d.Sync() // best effort: the rename survives a crash
		d.Close()
	}
	return nil
}
