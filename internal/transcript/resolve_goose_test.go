package transcript

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jhjaggars/comebye/internal/herdr"
)

func TestGooseSessionFromItsMirror(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "-w-demo", "20261201_2.jsonl")
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, []byte(`{"type":"session"}`+"\n"), 0o600)
	r := &Resolver{GooseDir: dir}
	a := herdr.AgentInfo{Agent: "goose", CWD: "/w/demo", AgentSession: &herdr.AgentSessionInfo{Agent: "goose", Kind: "id", Value: "20261201_2"}}
	if got, ok := r.reported(a); !ok || got != p {
		t.Fatalf("reported = %q, %v", got, ok)
	}
	a.AgentSession.Value = "20261201_3"
	if _, ok := r.reported(a); ok {
		t.Fatal("found a session that is not mirrored")
	}
}
