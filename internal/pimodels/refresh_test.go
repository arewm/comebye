package pimodels

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// piHome makes a temp home with .pi/agent/{models,auth,settings}.json for
// provider "gw" pointing at base, and returns the home and the agent dir.
func piHome(t *testing.T, base string, models []string) (home, dir string) {
	t.Helper()
	home = t.TempDir()
	dir = filepath.Join(home, ".pi", "agent")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var ms []map[string]any
	for _, id := range models {
		ms = append(ms, map[string]any{"id": id, "name": "Name " + id})
	}
	m, _ := json.MarshalIndent(map[string]any{"providers": map[string]any{
		"gw":    map[string]any{"baseUrl": base, "api": "openai-completions", "apiKey": "GW_KEY", "models": ms},
		"other": map[string]any{"baseUrl": "http://other.invalid", "models": []any{map[string]any{"id": "x"}}},
	}}, "", "  ")
	write := func(name, body string, mode os.FileMode) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
		os.Chmod(p, mode)
	}
	write("models.json", string(m), 0o640)
	write("auth.json", `{"gw": {"type": "api_key", "key": "`+testKey+`"}}`, 0o600)
	write("settings.json", `{"defaultProvider": "gw", "defaultModel": "m1"}`, 0o644)
	return home, dir
}

type fakeGateway struct {
	*httptest.Server
	hits  atomic.Int32
	mu    sync.Mutex
	ids   []string
	codes []int // status per hit; past the end, 200
}

func newGateway(t *testing.T, ids []string, codes ...int) *fakeGateway {
	g := &fakeGateway{ids: ids, codes: codes}
	g.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(g.hits.Add(1))
		if r.URL.Path != "/v1/models" || r.Header.Get("Authorization") != "Bearer "+testKey {
			w.WriteHeader(401)
			return
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if n <= len(g.codes) && g.codes[n-1] != 200 {
			w.WriteHeader(g.codes[n-1])
			return
		}
		var data []map[string]string
		for _, id := range g.ids {
			data = append(data, map[string]string{"id": id})
		}
		json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	t.Cleanup(g.Close)
	return g
}

type logs struct {
	mu    sync.Mutex
	lines []string
}

func (l *logs) logf(f string, a ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, fmt.Sprintf(f, a...))
}

func (l *logs) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

func refresher(home string, l *logs, sleeps *[]time.Duration) *Refresher {
	return &Refresher{
		Home: home, Provider: "gw", Logf: l.logf,
		Sleep: func(ctx context.Context, d time.Duration) error {
			*sleeps = append(*sleeps, d)
			return ctx.Err()
		},
	}
}

func readFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

func modelIDs(t *testing.T, dir string) []string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, "models.json"))
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		Providers map[string]struct {
			Models []struct{ ID string } `json:"models"`
		} `json:"providers"`
	}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, x := range m.Providers["gw"].Models {
		ids = append(ids, x.ID)
	}
	return ids
}

func TestRefreshWrites(t *testing.T) {
	g := newGateway(t, []string{"m3", "m1", "m2"})
	home, dir := piHome(t, g.URL+"/v1", []string{"m1", "gone"})
	before := readFiles(t, dir)
	var l logs
	var sleeps []time.Duration
	r := refresher(home, &l, &sleeps)
	var changed int
	r.Changed = func() { changed++ }

	o := r.Once(context.Background())
	if o.Err != nil || !o.Written || changed != 1 || o.Attempts != 1 || len(sleeps) != 0 {
		t.Fatalf("outcome %+v changed %d sleeps %v", o, changed, sleeps)
	}
	if got, want := modelIDs(t, dir), []string{"m1", "m2", "m3"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("models = %v, want %v", got, want)
	}
	after := readFiles(t, dir)
	if len(after) != len(before) {
		t.Fatalf("files %v: a temp file was left behind", keys(after))
	}
	for _, f := range []string{"auth.json", "settings.json"} {
		if after[f] != before[f] {
			t.Fatalf("%s changed", f)
		}
	}
	if fi, _ := os.Stat(filepath.Join(dir, "models.json")); fi.Mode().Perm() != 0o640 {
		t.Fatalf("mode = %v, want 0640", fi.Mode())
	}
	if !strings.Contains(after["models.json"], `"name": "Name m1"`) || !strings.Contains(after["models.json"], "other.invalid") {
		t.Fatalf("kept fields lost:\n%s", after["models.json"])
	}
	lines := l.all()
	if len(lines) != 1 || lines[0] != "pi models (gw): 3 (added 2, removed 1) from the gateway" {
		t.Fatalf("log = %q", lines)
	}

	// The same answer again: nothing written, nothing poked, still one line.
	o = r.Once(context.Background())
	if o.Err != nil || o.Written || changed != 1 {
		t.Fatalf("second run %+v changed %d", o, changed)
	}
	if lines = l.all(); len(lines) != 2 || lines[1] != "pi models (gw): 3 from the gateway, unchanged" {
		t.Fatalf("log = %q", lines)
	}
}

func keys(m map[string]string) []string {
	var k []string
	for n := range m {
		k = append(k, n)
	}
	return k
}

func TestRefreshGatewayDownKeepsFile(t *testing.T) {
	g := newGateway(t, []string{"m1", "new"}, 500, 502, 503, 500, 500)
	home, dir := piHome(t, g.URL+"/v1", []string{"m1", "m2"})
	before := readFiles(t, dir)
	var l logs
	var sleeps []time.Duration
	r := refresher(home, &l, &sleeps)
	r.Changed = func() { t.Fatal("Changed called") }
	o := r.Once(context.Background())
	if o.Err == nil || o.Written || o.Attempts != 5 || g.hits.Load() != 5 {
		t.Fatalf("outcome %+v hits %d", o, g.hits.Load())
	}
	if !reflect.DeepEqual(sleeps, DefaultBackoff) {
		t.Fatalf("sleeps = %v, want %v", sleeps, DefaultBackoff)
	}
	if after := readFiles(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatalf("files changed")
	}
	lines := l.all()
	if len(lines) != 1 || !strings.Contains(lines[0], "refresh failed after 5 tries, models.json kept") || strings.Contains(lines[0], testKey) {
		t.Fatalf("log = %q", lines)
	}
}

func TestRefreshUnreachableKeepsFile(t *testing.T) {
	g := newGateway(t, nil)
	url := g.URL
	g.Close()
	home, dir := piHome(t, url+"/v1", []string{"m1"})
	before := readFiles(t, dir)
	var l logs
	var sleeps []time.Duration
	o := refresher(home, &l, &sleeps).Once(context.Background())
	if o.Err == nil || o.Attempts != 5 || len(sleeps) != 4 {
		t.Fatalf("outcome %+v sleeps %v", o, sleeps)
	}
	if !reflect.DeepEqual(readFiles(t, dir), before) || len(l.all()) != 1 {
		t.Fatalf("file changed or log %q", l.all())
	}
}

func TestRefreshRetryThenSucceed(t *testing.T) {
	g := newGateway(t, []string{"m1", "m9"}, 503)
	home, dir := piHome(t, g.URL+"/v1", []string{"m1"})
	var l logs
	var sleeps []time.Duration
	o := refresher(home, &l, &sleeps).Once(context.Background())
	if o.Err != nil || !o.Written || o.Attempts != 2 || !reflect.DeepEqual(sleeps, DefaultBackoff[:1]) {
		t.Fatalf("outcome %+v sleeps %v", o, sleeps)
	}
	if got := modelIDs(t, dir); !reflect.DeepEqual(got, []string{"m1", "m9"}) {
		t.Fatalf("models = %v", got)
	}
	if lines := l.all(); len(lines) != 1 || lines[0] != "pi models (gw): 2 (added 1, removed 0) from the gateway after 2 tries" {
		t.Fatalf("log = %q", lines)
	}
}

func TestRefreshNoRetry(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(dir string)
		code  int
		hits  int32
	}{
		{name: "key refused", code: 401, hits: 1},
		{name: "unexpected status", code: 404, hits: 1},
		{name: "auth.json not 0600", setup: func(dir string) { os.Chmod(filepath.Join(dir, "auth.json"), 0o644) }},
		{name: "auth.json missing", setup: func(dir string) { os.Remove(filepath.Join(dir, "auth.json")) }},
		{name: "provider missing", setup: func(dir string) {
			os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers": {"other": {"baseUrl": "http://x.invalid"}}}`), 0o640)
		}},
		{name: "models.json missing", setup: func(dir string) { os.Remove(filepath.Join(dir, "models.json")) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := newGateway(t, []string{"m1", "m2"}, tc.code)
			home, dir := piHome(t, g.URL+"/v1", []string{"m1"})
			if tc.setup != nil {
				tc.setup(dir)
			}
			before := readFiles(t, dir)
			var l logs
			var sleeps []time.Duration
			o := refresher(home, &l, &sleeps).Once(context.Background())
			if o.Err == nil || o.Written || len(sleeps) != 0 || g.hits.Load() != tc.hits {
				t.Fatalf("outcome %+v sleeps %v hits %d", o, sleeps, g.hits.Load())
			}
			if !reflect.DeepEqual(readFiles(t, dir), before) {
				t.Fatal("files changed")
			}
			if lines := l.all(); len(lines) != 1 || !strings.Contains(lines[0], "refresh failed, models.json kept") || strings.Contains(lines[0], testKey) {
				t.Fatalf("log = %q", lines)
			}
		})
	}
}

func TestRefreshEmptyAndDefaultWarning(t *testing.T) {
	g := newGateway(t, []string{"bad name!"})
	home, dir := piHome(t, g.URL+"/v1", []string{"m1"})
	before := readFiles(t, dir)
	var l logs
	var sleeps []time.Duration
	r := refresher(home, &l, &sleeps)
	if o := r.Once(context.Background()); o.Err != nil || o.Written || !o.Result.Empty {
		t.Fatalf("empty: %+v", o)
	}
	if !reflect.DeepEqual(readFiles(t, dir), before) {
		t.Fatal("files changed on an empty answer")
	}

	g.mu.Lock()
	g.ids = []string{"m2"}
	g.mu.Unlock()
	if o := r.Once(context.Background()); o.Err != nil || !o.Written || !o.Result.DefaultNotAllowed {
		t.Fatalf("default: %+v", o)
	}
	if got := modelIDs(t, dir); !reflect.DeepEqual(got, []string{"m1", "m2"}) {
		t.Fatalf("models = %v", got)
	}
	lines := l.all()
	if len(lines) != 2 || !strings.Contains(lines[0], "allows no usable model") ||
		!strings.Contains(lines[1], "warning: the default model m1 is not allowed by the gateway (kept first)") {
		t.Fatalf("log = %q", lines)
	}
}

func TestRefreshThroughSymlink(t *testing.T) {
	g := newGateway(t, []string{"m1", "m2"})
	home, dir := piHome(t, g.URL+"/v1", []string{"m1"})
	real := filepath.Join(t.TempDir(), "real-models.json")
	os.Rename(filepath.Join(dir, "models.json"), real)
	if err := os.Symlink(real, filepath.Join(dir, "models.json")); err != nil {
		t.Fatal(err)
	}
	var l logs
	var sleeps []time.Duration
	if o := refresher(home, &l, &sleeps).Once(context.Background()); !o.Written {
		t.Fatalf("%+v", o)
	}
	if fi, _ := os.Lstat(filepath.Join(dir, "models.json")); fi.Mode()&os.ModeSymlink == 0 {
		t.Fatal("the symlink was replaced")
	}
	if got := modelIDs(t, dir); !reflect.DeepEqual(got, []string{"m1", "m2"}) {
		t.Fatalf("models = %v", got)
	}
}

func TestRefreshRunTicks(t *testing.T) {
	g := newGateway(t, []string{"m1"})
	home, _ := piHome(t, g.URL+"/v1", []string{"m1"})
	var l logs
	ctx, cancel := context.WithCancel(context.Background())
	var waits []time.Duration
	r := &Refresher{Home: home, Provider: "gw", Logf: l.logf, Every: time.Hour,
		Sleep: func(ctx context.Context, d time.Duration) error {
			waits = append(waits, d)
			if len(waits) == 3 {
				cancel()
			}
			return ctx.Err()
		}}
	done := make(chan struct{})
	go func() { r.Run(ctx); close(done) }()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not stop")
	}
	if g.hits.Load() != 3 || !reflect.DeepEqual(waits, []time.Duration{time.Hour, time.Hour, time.Hour}) || len(l.all()) != 3 {
		t.Fatalf("hits %d waits %v log %q", g.hits.Load(), waits, l.all())
	}
}
