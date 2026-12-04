package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const piRefreshTestKey = "sk-pirefresh-test-key-0123456789"

// piRefreshHome makes a temp HOME with pi's files for provider "gw" at
// gateway base and returns the agent dir.
func piRefreshHome(t *testing.T, base string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".pi", "agent")
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "models.json"), []byte(`{"providers": {"gw": {"baseUrl": "`+base+`", "models": [{"id": "m1"}]}}}`), 0o644)
	os.WriteFile(filepath.Join(dir, "auth.json"), []byte(`{"gw": {"type": "api_key", "key": "`+piRefreshTestKey+`"}}`), 0o600)
	return dir
}

func piGateway(t *testing.T, hits *atomic.Int32) *httptest.Server {
	g := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+piRefreshTestKey {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"data": [{"id": "m1"}, {"id": "m2"}]}`))
	}))
	t.Cleanup(g.Close)
	return g
}

func TestPiRefreshUnsetDoesNothing(t *testing.T) {
	var hits atomic.Int32
	g := piGateway(t, &hits)
	dir := piRefreshHome(t, g.URL+"/v1")
	t.Setenv(PiRefreshEnv, "")
	os.Unsetenv(PiRefreshEnv)
	before, _ := os.ReadFile(filepath.Join(dir, "models.json"))
	s := newTest("me@example.com")
	done := make(chan struct{})
	go func() { s.RunPiRefresh(context.Background()); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("RunPiRefresh did not return with the env unset")
	}
	after, _ := os.ReadFile(filepath.Join(dir, "models.json"))
	if hits.Load() != 0 || string(after) != string(before) {
		t.Fatalf("hits %d, models.json changed: %v", hits.Load(), string(after) != string(before))
	}
}

func TestPiRefreshRewritesAndPokesCatalog(t *testing.T) {
	var hits atomic.Int32
	g := piGateway(t, &hits)
	dir := piRefreshHome(t, g.URL+"/v1")
	t.Setenv(PiRefreshEnv, "gw")
	s := newTest("me@example.com")
	var lists atomic.Int32
	s.listModels = func(ctx context.Context, kind string) *modelCatalog {
		lists.Add(1)
		return &modelCatalog{Kind: kind, Source: "test", Models: piConfigModels(filepath.Join(dir, "models.json"))}
	}
	if c := s.modelCatalog(context.Background(), "pi"); len(c.Models) != 1 {
		t.Fatalf("catalog before = %+v", c.Models)
	}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.RunPiRefresh(ctx); close(done) }()
	defer func() {
		cancel()
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("RunPiRefresh did not stop")
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		b, _ := os.ReadFile(filepath.Join(dir, "models.json"))
		var m struct {
			Providers map[string]struct{ Models []struct{ ID string } } `json:"providers"`
		}
		json.Unmarshal(b, &m)
		if len(m.Providers["gw"].Models) == 2 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("models.json not rewritten: %s", b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// The rewrite dropped the cached catalog; wait for the poke, which follows the rename.
	for {
		s.models.mu.Lock()
		_, cached := s.models.data["pi"]
		s.models.mu.Unlock()
		if !cached {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("pi catalog still cached after the rewrite")
		}
		time.Sleep(20 * time.Millisecond)
	}
	c := s.modelCatalog(context.Background(), "pi")
	if lists.Load() != 2 || len(c.Models) != 2 {
		t.Fatalf("lists %d, catalog after = %+v", lists.Load(), c.Models)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "auth.json")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("auth.json mode %v", fi.Mode())
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "models.json")); strings.Contains(string(b), piRefreshTestKey) {
		t.Fatal("the key reached models.json")
	}
}
