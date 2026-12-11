package cli

import (
	"encoding/json"
	"strings"
	"testing"
)

const groupLedger = `{"entries":[
	{"id":"h1","host":"kube","repo_name":"app","branch":"fix/LWLP-1-a","status":"running","ticket":"LWLP-1","plan_id":"p1"},
	{"id":"h2","host":"kube","repo_name":"app","branch":"main-fix","status":"running"},
	{"id":"h3","host":"kube","repo_name":"lib","branch":"fix/LWLP-1-b","status":"running","ticket":"LWLP-1","plan_id":"p1"}],
	"marks":[]}`

func TestLedgerByTicket(t *testing.T) {
	f, e, out, errb := newFake(t)
	f.answers["GET /api/ledger"] = answer{body: groupLedger}
	if code := run(e, "ledger", "--by", "ticket", "--ticket", "LWLP-1"); code != 0 {
		t.Fatalf("ledger: %d %s", code, errb)
	}
	if r := f.find("GET", "/api/ledger"); r.query != "ticket=LWLP-1" {
		t.Fatalf("query = %q", r.query)
	}
	s := out.String()
	i, j, k := strings.Index(s, "ticket LWLP-1 (2)"), strings.Index(s, "fix/LWLP-1-b"), strings.Index(s, "ticket (none) (1)")
	if i < 0 || j < i || k < j || !strings.Contains(s, "3 handoffs") {
		t.Fatalf("grouped table:\n%s", s)
	}
	if strings.Contains(s, "; ticket LWLP-1") || strings.Contains(s, "  ticket LWLP-1\n") {
		t.Errorf("ticket note repeated under its own group:\n%s", s)
	}
}

func TestLedgerByJSONShape(t *testing.T) {
	f, e, out, errb := newFake(t)
	f.answers["GET /api/ledger"] = answer{body: groupLedger}
	if code := run(e, "ledger", "--by", "repo", "--json", "--fields", "id,group"); code != 0 {
		t.Fatalf("ledger: %d %s", code, errb)
	}
	var v struct {
		Items []map[string]string `json:"items"`
		Total int                 `json:"total"`
	}
	if err := json.Unmarshal(out.Bytes(), &v); err != nil {
		t.Fatal(err, out.String())
	}
	if v.Total != 3 || len(v.Items) != 3 || v.Items[0]["id"] != "h1" || v.Items[2]["group"] != "lib" || v.Items[1]["group"] != "app" {
		t.Fatalf("json = %s", out)
	}
}

func TestPlanAttachCLI(t *testing.T) {
	f, e, out, errb := newFake(t)
	f.answers["POST /api/plans/p1/members"] = answer{body: `{"entry":{"id":"h2","branch":"main-fix"},"plan":{"id":"p1","title":"T","size":3,"members":[{},{},{}]}}`}
	if code := run(e, "plan", "attach", "p1", "--entry", "main-fix"); code != 0 {
		t.Fatalf("attach: %d %s", code, errb)
	}
	if r := f.find("POST", "/api/plans/p1/members"); !strings.Contains(r.body, `"entry":"main-fix"`) {
		t.Fatalf("body = %s", r.body)
	}
	if !strings.Contains(out.String(), "3 of 3 members") {
		t.Fatalf("out = %s", out)
	}
}
