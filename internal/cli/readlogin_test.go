package cli

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// loginHub answers the read commands like the hub: a read as the user from
// an agent's pane (refusePane) is 403 agent_origin; an agent-token read
// carries the work-side-only header.
type loginHub struct {
	mu         sync.Mutex
	refusePane string
	refuseAll  bool
	seen       []http.Header
}

func (h *loginHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	io.ReadAll(r.Body)
	h.mu.Lock()
	h.seen = append(h.seen, r.Header.Clone())
	h.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	user := r.Header.Get("Tailscale-User-Login") != ""
	if user && (h.refuseAll || h.refusePane != "" && r.Header.Get(headerAgent) == h.refusePane) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"code":"agent_origin","message":"refused: acting as the user (--login) is the user's alone, reads included, and this request was made from agent pane `+h.refusePane+`"}`)
		return
	}
	if !user {
		w.Header().Set(headerWorkSideOnly, "1")
	}
	body := map[string]string{
		"/api/ledger":       `{"entries":[]}`,
		"/api/board":        `{"lanes":[]}`,
		"/api/todos":        `{"items":[]}`,
		"/api/agents":       `{"agents":[],"hosts":[]}`,
		"/api/queue":        `{"queue":[]}`,
		"/api/pages":        `{"pages":[]}`,
		"/api/whoami":       `{"role":"user"}`,
		"/api/recall/query": `{}`,
	}[r.URL.Path]
	if body == "" {
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"code":"not_found","message":"no route"}`)
		return
	}
	io.WriteString(w, body)
}

func loginEnv(t *testing.T, h *loginHub, env map[string]string) (*Env, *strings.Builder, *strings.Builder) {
	t.Helper()
	_, e, _, _ := newFake(t)
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	base := e.Getenv
	e.Getenv = func(k string) string {
		if v, ok := env[k]; ok {
			return v
		}
		if k == "COMEBYE_URL" {
			return srv.URL
		}
		return base(k)
	}
	var out, errb strings.Builder
	e.Stdout, e.Stderr = &out, &errb
	return e, &out, &errb
}

var loginReads = [][]string{
	{"ledger"}, {"board"}, {"todo", "list"}, {"agents"}, {"queue"}, {"pages", "list"}, {"recall", "list"},
}

func TestReadLoginFlag(t *testing.T) {
	for _, args := range loginReads {
		h := &loginHub{}
		e, _, errb := loginEnv(t, h, map[string]string{"HERDR_PANE_ID": ""})
		if code := run(e, append(args, "--login", "me@example.com")...); code != 0 {
			t.Fatalf("%v --login: exit %d %s", args, code, errb)
		}
		for _, hd := range h.seen {
			if hd.Get("Tailscale-User-Login") != "me@example.com" || hd.Get(headerToken) != "" {
				t.Fatalf("%v --login: sent %v", args, hd)
			}
		}
		if strings.Contains(errb.String(), "only the work side") {
			t.Fatalf("%v --login: notes the work side: %s", args, errb)
		}
	}
}

func TestReadWithoutLoginNotesTheWorkSide(t *testing.T) {
	for _, args := range loginReads {
		h := &loginHub{}
		e, _, errb := loginEnv(t, h, map[string]string{"HERDR_PANE_ID": ""})
		if code := run(e, args...); code != 0 {
			t.Fatalf("%v: exit %d %s", args, code, errb)
		}
		if h.seen[0].Get(headerToken) == "" || h.seen[0].Get("Tailscale-User-Login") != "" {
			t.Fatalf("%v: not read with the agent token: %v", args, h.seen[0])
		}
		if !strings.Contains(errb.String(), "only the work side") || !strings.Contains(errb.String(), "--login") {
			t.Fatalf("%v: no note pointing at --login: %q", args, errb)
		}
	}
}

// --login from an agent's pane: the hub's refusal is the answer, and the
// command does not read with the agent token instead.
func TestReadLoginFromAgentPaneRefused(t *testing.T) {
	for _, args := range loginReads {
		h := &loginHub{refusePane: "w1:p1"}
		e, _, errb := loginEnv(t, h, map[string]string{"HERDR_PANE_ID": "w1:p1"})
		if code := run(e, append(args, "--login", "me@example.com")...); code == 0 || !strings.Contains(errb.String(), "agent_origin") && !strings.Contains(errb.String(), "the user's alone") {
			t.Fatalf("%v --login from an agent pane: exit %d %s", args, code, errb)
		}
		for _, hd := range h.seen {
			if hd.Get(headerToken) != "" {
				t.Fatalf("%v: fell back to the agent token after an explicit --login", args)
			}
		}
	}
}

// COMEBYE_LOGIN is the default only outside a herdr pane; when the hub
// refuses it anyway (an agent's child with no pane id), the read is made
// again with the agent token.
func TestReadLoginFromEnv(t *testing.T) {
	h := &loginHub{}
	e, _, errb := loginEnv(t, h, map[string]string{"HERDR_PANE_ID": "", "COMEBYE_LOGIN": "me@example.com"})
	if code := run(e, "ledger"); code != 0 || h.seen[0].Get("Tailscale-User-Login") != "me@example.com" {
		t.Fatalf("paneless with COMEBYE_LOGIN: exit %d %v %s", code, h.seen, errb)
	}
	h = &loginHub{}
	e, _, _ = loginEnv(t, h, map[string]string{"HERDR_PANE_ID": "w1:p1", "COMEBYE_LOGIN": "me@example.com"})
	if code := run(e, "ledger"); code != 0 || h.seen[0].Get("Tailscale-User-Login") != "" || h.seen[0].Get(headerToken) == "" {
		t.Fatalf("in a pane, COMEBYE_LOGIN is not a read default: exit %d %v", code, h.seen)
	}
	// The hub finds an agent's child by its process tree, whatever the
	// CLI sends: refuseAll stands in for that.
	h = &loginHub{refuseAll: true}
	e, _, errb = loginEnv(t, h, map[string]string{"HERDR_PANE_ID": "", "COMEBYE_LOGIN": "me@example.com"})
	if code := run(e, "ledger"); code != 0 || len(h.seen) != 2 || h.seen[1].Get(headerToken) == "" || h.seen[1].Get("Tailscale-User-Login") != "" {
		t.Fatalf("an implicit login the hub refuses did not read again with the agent token: exit %d %v %s", code, h.seen, errb)
	}
}
