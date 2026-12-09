package server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jhjaggars/comebye/internal/herdr"
	"github.com/jhjaggars/comebye/internal/ledger"
)

// Regression tests for the coordinator scope review (the hardening branch):
// each fails on the code before it and passes after.

// H1: a scoped coordinator reads another coordinator (its screen,
// transcript, git state) only when its reach contains that one's. Prompting
// it stays allowed.
func TestHardenH1CoordinatorReads(t *testing.T) {
	s := scopeServer(t, "work", true)
	if err := s.recordRole("desk/w2:p1", agentNamed(t, s, "w2:p1").Name, RoleCoordinator, "me", ScopeAll()); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/agents/w2:p1/output", "/api/agents/w2:p1/transcript", "/api/inspect?agent=desk/w2:p1"} {
		w := do(s, "GET", path, agentHdr("w1:p1"), "")
		if !refusedFor(w.Code, w.Body.String(), "out_of_scope") || !strings.Contains(w.Body.String(), "coordinator home") {
			t.Errorf("work coordinator reads an all coordinator: %s = %d %s", path, w.Code, w.Body)
		}
	}
	if w := do(s, "POST", "/api/agents/w2:p1/prompt", agentHdr("w1:p1"), `{"text":"hello"}`); scopeRefused(w.Body.String()) {
		t.Errorf("prompting another coordinator refused: %s", w.Body)
	}
	// Its non-prompt writes need the same reach (a model switch).
	if w := do(s, "POST", "/api/agents/w2:p1/model", agentHdr("w1:p1"), `{"model":"x"}`); !refusedFor(w.Code, w.Body.String(), "out_of_scope") {
		t.Errorf("model switch of a wider coordinator = %d %s", w.Code, w.Body)
	}
	// The all coordinator reads the work one.
	if w := do(s, "GET", "/api/agents/w1:p1/output", agentHdr("w2:p1"), ""); scopeRefused(w.Body.String()) {
		t.Errorf("all coordinator refused reading a work one: %s", w.Body)
	}
	// Two coordinators of the same scope read each other.
	if err := s.roles.setScope("desk/w2:p1", &Scope{Sides: []Side{SideWork}}); err != nil {
		t.Fatal(err)
	}
	if w := do(s, "GET", "/api/agents/w2:p1/output", agentHdr("w1:p1"), ""); strings.Contains(w.Body.String(), "out_of_scope") {
		t.Errorf("same-scope coordinator read refused: %s", w.Body)
	}
}

// H2: removing a coordinator's role does not lift the scope of the agent
// still running in its pane.
func TestHardenH2RemovedCoordinatorKeepsCeiling(t *testing.T) {
	s := scopeServer(t, "work", true)
	before := do(s, "GET", "/api/agents/w2:p1/output", agentHdr("w1:p1"), "")
	if !refusedFor(before.Code, before.Body.String(), "out_of_scope") {
		t.Fatalf("before: %d %s", before.Code, before.Body)
	}
	if w := do(s, "POST", "/api/roles", userHdr, `{"agent_id":"desk/w1:p1","role":""}`); w.Code != 200 {
		t.Fatalf("remove role = %d %s", w.Code, w.Body)
	}
	for name, call := range sideRoutes(s) {
		code, body := call()
		if !refusedFor(code, body, "out_of_scope") {
			t.Errorf("removed coordinator: %s = %d %s, want out_of_scope", name, code, body)
		}
	}
	w := do(s, "GET", "/api/agents", agentHdr("w1:p1"), "")
	if strings.Contains(w.Body.String(), `"w2:p1"`) && strings.Contains(w.Body.String(), "home-proj") {
		t.Errorf("removed coordinator lists the out-of-scope agent's project: %s", w.Body)
	}
	// A removed coordinator with no scope is read-only.
	s = scopeServer(t, "read-only", true)
	if w := do(s, "POST", "/api/roles", userHdr, `{"agent_id":"desk/w1:p1","role":""}`); w.Code != 200 {
		t.Fatalf("remove role = %d %s", w.Code, w.Body)
	}
	if code, body := sideRoutes(s)["prompt"](); !refusedFor(code, body, "out_of_scope") || !strings.Contains(body, "removed") {
		t.Errorf("removed read-only coordinator prompts = %d %s", code, body)
	}
}

// H2: the ceiling is tied to the session the pane ran when it was removed.
func TestHardenH2SessionBound(t *testing.T) {
	rc := retiredCoord{Session: "s1"}
	a := herdr.AgentInfo{AgentSession: &herdr.AgentSessionInfo{Value: "s1"}}
	if !rc.sameSession(a) {
		t.Error("same session not matched")
	}
	a.AgentSession.Value = "s2"
	if rc.sameSession(a) {
		t.Error("a new session in the pane still held")
	}
	if !(retiredCoord{}).sameSession(a) || !rc.sameSession(herdr.AgentInfo{}) {
		t.Error("an unknown session must fail closed")
	}
}

// H3: a worker of a coordinator the user removed, with no scope, keeps a
// ceiling (its own handoff's project).
func TestHardenH3WorkerOfRemovedReadOnly(t *testing.T) {
	s := scopeServer(t, "read-only", true)
	if _, err := s.ledger.Add(ledger.Entry{Host: "desk", RepoName: "home-proj", Branch: "feat/h", AgentID: "desk/w2:p1", PaneID: "w2:p1", Status: ledger.Running, ReplyTo: &ledger.Ref{AgentID: "desk/w1:p1", Name: "coordinator"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.removeCoordinator(t.Context(), "desk/w1:p1", "me"); err != nil {
		t.Fatal(err)
	}
	h, ok := s.scopeOf(agentNamed(t, s, "w2:p1"))
	if !ok || h.scope.empty() || !h.scope.covers(s.labels.get(), "home-proj") || h.scope.covers(s.labels.get(), "work-proj") {
		t.Fatalf("worker ceiling = %+v %v", h.scope, ok)
	}
}

// H5: an agent-token request the hub cannot match to a live agent fails
// closed: reads as a work-side agent, writes only a prompt to a coordinator.
func TestHardenH5UnknownCaller(t *testing.T) {
	s := scopeServer(t, "all", true)
	for _, pane := range []string{"", "w99:p9"} {
		hdr := agentHdr(pane)
		if w := do(s, "GET", "/api/agents/w2:p1/output", hdr, ""); w.Code != 403 {
			t.Errorf("pane %q reads a personal agent = %d %s", pane, w.Code, w.Body)
		}
		if w := do(s, "POST", "/api/agents/w2:p1/prompt", hdr, `{"text":"hello"}`); !refusedFor(w.Code, w.Body.String(), "unknown_caller") {
			t.Errorf("pane %q prompts an agent = %d %s", pane, w.Code, w.Body)
		}
		if w := do(s, "POST", "/api/queue", hdr, `{"agent":"desk/w2:p1","text":"later"}`); !refusedFor(w.Code, w.Body.String(), "unknown_caller") {
			t.Errorf("pane %q queues to an agent = %d %s", pane, w.Code, w.Body)
		}
		// The steward stage's prompt to the coordinator still goes.
		if w := do(s, "POST", "/api/queue", hdr, `{"agent":"desk/w1:p1","text":"Steward check"}`); w.Code/100 != 2 {
			t.Errorf("pane %q queues to the coordinator = %d %s", pane, w.Code, w.Body)
		}
		w := do(s, "GET", "/api/agents", hdr, "")
		var v struct {
			Agents []herdr.AgentInfo `json:"agents"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &v)
		for _, a := range v.Agents {
			if a.PaneID == "w2:p1" && a.CWD != "" {
				t.Errorf("pane %q sees the personal agent's details: %+v", pane, a)
			}
		}
	}
	// No labels: scope is off, nothing changes.
	s = scopeServer(t, "", false)
	if w := do(s, "POST", "/api/agents/w2:p1/prompt", agentHdr(""), `{"text":"hello"}`); w.Code == 403 {
		t.Errorf("no labels: paneless prompt refused: %s", w.Body)
	}
}

// H5: a forwarded agent request's host is the node Serve relayed it from
// (WhoIs), not the host it claims.
func TestHardenH5ForwardedHost(t *testing.T) {
	s, _, _ := coordServer(t)
	req := func(xff ...string) *http.Request {
		r := httptest.NewRequest("GET", "/api/agents", nil)
		r.Header.Set(HeaderForwarded, "1")
		r.Header.Set(HeaderAgentHost, "desk")
		for _, v := range xff {
			r.Header.Add("X-Forwarded-For", v)
		}
		return r
	}
	if got := s.forwardedHost(req("100.64.0.9")); got != "desk" {
		t.Errorf("no WhoIs: host = %q, want the claimed desk", got)
	}
	who := &fakeWhoIs{}
	who.set("peerbox.example.ts.net")
	s.cfg.WhoIs = who
	if got := s.forwardedHost(req("100.64.0.9")); got != "peerbox" {
		t.Errorf("WhoIs peerbox claiming desk: host = %q", got)
	}
	if got := s.forwardedHost(req("10.0.0.1", "100.64.0.9")); got != "" {
		t.Errorf("two X-Forwarded-For values (not from Serve): host = %q", got)
	}
	if got := s.forwardedHost(req()); got != "desk" {
		t.Errorf("loopback (no X-Forwarded-For): host = %q", got)
	}
}
