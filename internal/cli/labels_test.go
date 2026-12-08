package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const labelsJSON = `{"enabled":true,"labels":{"rule":"one-way","projects":{"my-repo":"personal"},"hosts":{"laptop":"personal"},"models":{"claude@laptop":"personal"},"rev":3,"updated_by":"me@example.com"},
 "sides":{"laptop/w1:p1":{"side":"personal","why":"host laptop and model claude are labelled personal","project":"my-repo"}}}`

func TestLabelsShow(t *testing.T) {
	e, out, _, reqs := peerEnv(t, nil, map[string]answer{"GET /api/labels": {200, labelsJSON}})
	if code := run(e, "labels"); code != 0 {
		t.Fatalf("exit %d", code)
	}
	for _, want := range []string{"The side check is on (rule one-way, rev 3, set by me@example.com)", "project  my-repo        personal", "model    claude@laptop  personal", "laptop/w1:p1  personal"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if h := (*reqs)[0].hdr; h.Get(headerToken) == "" || h.Get("Tailscale-User-Login") != "" {
		t.Fatalf("an agent reads with its token: %v", h)
	}
	e, out, _, _ = peerEnv(t, nil, map[string]answer{"GET /api/labels": {200, `{"enabled":false,"labels":null,"sides":{}}`}})
	if code := run(e, "labels", "show"); code != 0 || !strings.Contains(out.String(), "The side check is off") {
		t.Fatalf("off: %d %s", code, out)
	}
}

func TestLabelsSetSendsTheRevisionAsTheUser(t *testing.T) {
	e, out, _, reqs := peerEnv(t, map[string]string{"COMEBYE_LOGIN": "me@example.com"}, map[string]answer{
		"GET /api/labels": {200, labelsJSON},
		"PUT /api/labels": {200, labelsJSON},
	})
	if code := run(e, "labels", "set", "host", "Office-Mac", "work"); code != 0 {
		t.Fatalf("exit %d %s", code, out)
	}
	put := (*reqs)[1]
	var sent apiLabels
	json.Unmarshal([]byte(put.body), &sent)
	if put.method != "PUT" || sent.Rev != 3 || sent.Hosts["office-mac"] != "work" || sent.Hosts["laptop"] != "personal" || sent.Projects["my-repo"] != "personal" {
		t.Fatalf("sent %s", put.body)
	}
	if strings.Contains(put.body, "updated_at") {
		t.Fatalf("sent the read-only fields: %s", put.body)
	}
	if h := put.hdr; h.Get(headerToken) != "" || h.Get("Tailscale-User-Login") != "me@example.com" {
		t.Fatalf("a write goes out as the user: %v", h)
	}
	// none removes one.
	e, _, _, reqs = peerEnv(t, map[string]string{"COMEBYE_LOGIN": "me@example.com"}, map[string]answer{
		"GET /api/labels": {200, labelsJSON},
		"PUT /api/labels": {200, labelsJSON},
	})
	if code := run(e, "labels", "set", "project", "my-repo", "none"); code != 0 || strings.Contains((*reqs)[1].body, "my-repo") {
		t.Fatalf("none: %d %s", code, (*reqs)[1].body)
	}
	// Without a login, nothing is sent; bad arguments are usage errors.
	e, _, errb, reqs := peerEnv(t, nil, nil)
	if code := run(e, "labels", "set", "host", "x", "work"); code != 2 || !strings.Contains(errb.String(), "--login") || len(*reqs) != 0 {
		t.Fatalf("no login: %d %s", code, errb)
	}
	e, _, _, _ = peerEnv(t, map[string]string{"COMEBYE_LOGIN": "me@example.com"}, nil)
	for _, args := range [][]string{{"labels", "set", "host", "x"}, {"labels", "set", "planet", "x", "work"}, {"labels", "set", "host", "x", "mine"}, {"labels", "show", "extra"}} {
		if code := run(e, args...); code != 2 {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestLabelsPropose(t *testing.T) {
	e, out, _, reqs := peerEnv(t, nil, map[string]answer{
		"POST /api/labels/propose": {200, `{"items":[{"kind":"host","name":"laptop","side":"personal","why":"given when proposing"},{"kind":"project","name":"scratch","why":"not enough is labelled"}],"todo":{"id":"t0123456789"}}`},
	})
	if code := run(e, "labels", "propose", "--personal", "host:laptop, model:claude@laptop", "--work", "model:pi/acme/*"); code != 0 {
		t.Fatalf("exit %d %s", code, out)
	}
	var sent struct {
		Work, Personal []string
		DryRun         bool `json:"dry_run"`
	}
	json.Unmarshal([]byte((*reqs)[0].body), &sent)
	if strings.Join(sent.Personal, ",") != "host:laptop,model:claude@laptop" || strings.Join(sent.Work, ",") != "model:pi/acme/*" || sent.DryRun {
		t.Fatalf("sent %s", (*reqs)[0].body)
	}
	for _, want := range []string{"host     laptop   personal", "project  scratch  ask", "Filed t0123456789", "Open: "} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestAgentsSideColumn(t *testing.T) {
	e, out, _, _ := peerEnv(t, nil, map[string]answer{
		"GET /api/agents": {200, `{"agents":[{"id":"laptop/w1:p1","host":"laptop","pane_id":"w1:p1","name":"coord","agent":"claude","agent_status":"idle","cwd":"/home/u/code/my-repo"}],"hosts":[{"name":"laptop","local":true,"status":"ok"}]}`},
		"GET /api/labels": {200, labelsJSON},
	})
	if code := run(e, "agents"); code != 0 {
		t.Fatalf("exit %d %s", code, out)
	}
	if !strings.Contains(out.String(), "SIDE") || !strings.Contains(out.String(), "personal") {
		t.Fatalf("no side:\n%s", out)
	}
}
