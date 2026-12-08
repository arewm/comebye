package cli

import (
	"strings"
	"testing"
)

func TestApprovedIsSent(t *testing.T) {
	agents := `{"agents":[{"id":"laptop/w2:p1","host":"laptop","pane_id":"w2:p1","name":"worker","agent":"pi","agent_status":"idle"}],"hosts":[{"name":"laptop","local":true,"status":"ok"}]}`
	e, out, _, reqs := peerEnv(t, nil, map[string]answer{
		"GET /api/agents": {200, agents},
		"POST /api/hosts/laptop/agents/w2:p1/prompt": {200, `{}`},
		"POST /api/agents/w2:p1/prompt":              {200, `{}`},
		"POST /api/queue":                            {200, `{"queued":{"id":"q1"}}`},
		"POST /api/handoffs":                         {200, `{"entry":{"id":"h1"}}`},
	})
	if code := run(e, "prompt", "worker", "OK to force-push.", "--approved", "t0123456789"); code != 0 {
		t.Fatalf("prompt exit %d %s", code, out)
	}
	if code := run(e, "prompt", "--queue", "--approved", "t0123456789", "worker", "OK to force-push."); code != 0 {
		t.Fatalf("queue exit %d %s", code, out)
	}
	seen := 0
	for _, r := range *reqs {
		if r.method == "POST" && strings.Contains(r.body, `"approved":"t0123456789"`) {
			seen++
		}
	}
	if seen != 2 {
		t.Fatalf("approved sent %d times: %+v", seen, *reqs)
	}
}
