package server

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/goose"
	"github.com/jhjaggars/comebye/internal/herdr"
)

const gooseIdleScreen = "    __( O)>  ● new session · openai m\n     L L     goose is ready\n  ╌╌╌╌╌╌╌╌ 0% 0/128k\n> Enter to send · Ctrl+J newline\n"

// fakeGoose plays herdr for a goose launch: the pane is at its shell until
// a command is typed, then runs goose; reports make it a goose agent, and
// herdr refuses agent.prompt for it as herdr 0.9.5 does.
func fakeGoose(fh *fakeLaunchHerdr) {
	started := false
	fh.set(func(f *fakeLaunchHerdr) {
		f.screens = map[string]string{"w9:p1": gooseIdleScreen}
		f.hook = func(method string, p map[string]any) (any, *herdr.Error, bool) {
			pane, _ := p["pane_id"].(string)
			switch method {
			case "pane.process_info":
				procs := []any{map[string]any{"pid": 100, "name": "bash", "argv": []string{"bash"}}}
				if started {
					procs = []any{map[string]any{"pid": 200, "name": "goose", "argv": []string{"goose", "session", "-n", "fixer-x"}}}
				}
				return map[string]any{"type": "pane_process_info", "process_info": map[string]any{"pane_id": pane, "shell_pid": 100, "foreground_process_group_id": 100, "foreground_processes": procs}}, nil, true
			case "pane.send_text":
				started = true
				return map[string]any{"type": "ok"}, nil, true
			case "pane.send_keys":
				return map[string]any{"type": "ok"}, nil, true
			case "pane.report_agent":
				for i := range f.agents {
					if f.agents[i].PaneID == pane {
						f.agents[i].Status = herdr.AgentStatus(p["state"].(string))
						return map[string]any{"type": "ok"}, nil, true
					}
				}
				f.agents = append(f.agents, herdr.AgentInfo{PaneID: pane, WorkspaceID: "w9", Agent: p["agent"].(string), Status: herdr.AgentStatus(p["state"].(string))})
				return map[string]any{"type": "ok"}, nil, true
			case "agent.rename":
				for i := range f.agents {
					if f.agents[i].PaneID == p["target"] {
						f.agents[i].Name = p["name"].(string)
					}
				}
				return map[string]any{"type": "agent_info"}, nil, true
			case "agent.prompt":
				for _, a := range f.agents {
					if (a.Name == p["target"] || a.PaneID == p["target"]) && a.Agent == "goose" {
						return nil, &herdr.Error{Code: "agent_not_ready", Message: "agent " + a.Name + " is not an active named agent"}, true
					}
				}
			case "agent.wait":
				for _, a := range f.agents {
					if a.Name == p["target"] || a.PaneID == p["target"] {
						a.Status = herdr.StatusWorking
						return map[string]any{"type": "agent_info", "agent": a}, nil, true
					}
				}
			}
			return nil, nil, false
		}
	})
}

func fakeGooseBin(t *testing.T) {
	t.Helper()
	bin := t.TempDir()
	os.WriteFile(filepath.Join(bin, "goose"), []byte("#!/bin/sh\n"), 0o755)
	t.Setenv("PATH", bin)
	t.Setenv("HOME", t.TempDir())
}

func TestLaunchGoose(t *testing.T) {
	root, _ := launchTree(t)
	fakeGooseBin(t)
	fh, client := startFakeLaunchHerdr(t)
	fakeGoose(fh)
	s := newLaunchServer(t, client, nil, root)
	s.findExec = func(name string) bool { return name == "goose" }

	code, r := launch(t, s, `{"dir":"`+root+`/repo","kind":"goose","name":"fixer","model":"gpt-5.5","prompt":"fix the tests"}`)
	if code != 200 || r.Agent.Name != "fixer" || r.Agent.Agent != "goose" || r.PromptError != "" {
		t.Fatalf("launch = %d %+v", code, r)
	}
	var texts, states []string
	fh.mu.Lock()
	for _, c := range fh.calls {
		switch c.Method {
		case "pane.send_text":
			texts = append(texts, c.Params["text"].(string))
		case "pane.report_agent":
			states = append(states, c.Params["state"].(string))
			if c.Params["source"] != "comebye" || c.Params["agent"] != "goose" {
				t.Errorf("report = %v", c.Params)
			}
		case "agent.start":
			t.Errorf("agent.start was called for goose")
		}
	}
	fh.mu.Unlock()
	if len(texts) != 2 || !strings.Contains(texts[0], "/goose session -n fixer-") || !strings.HasSuffix(texts[0], " --model gpt-5.5") || texts[1] != "fix the tests" {
		t.Fatalf("typed = %q", texts)
	}
	if strings.Join(states[:2], ",") != "working,idle" {
		t.Fatalf("reported = %q", states)
	}
	if rn := fh.call("agent.rename"); rn == nil || rn.Params["name"] != "fixer" {
		t.Fatalf("rename = %+v", rn)
	}
}

func TestGooseNext(t *testing.T) {
	now := time.Now()
	tr := &gooseTrack{reported: herdr.StatusIdle}
	if st := gooseNext(tr, goose.Working, now); st != herdr.StatusWorking {
		t.Fatalf("working: %q", st)
	}
	tr.reported = herdr.StatusWorking
	if st := gooseNext(tr, goose.Idle, now); st != "" {
		t.Fatalf("one idle read flips a working goose: %q", st)
	}
	if st := gooseNext(tr, goose.Idle, now); st != herdr.StatusIdle {
		t.Fatalf("two idle reads: %q", st)
	}
	tr.reported, tr.idleRun, tr.grace = herdr.StatusWorking, 5, now.Add(time.Second)
	if st := gooseNext(tr, goose.Idle, now); st != "" {
		t.Fatalf("idle within a prompt's grace: %q", st)
	}
	if st := gooseNext(tr, goose.Blocked, now); st != herdr.StatusBlocked {
		t.Fatalf("blocked: %q", st)
	}
	// After an approval is answered, a tool's output can fill the screen
	// with nothing goose-like on it: still working (seen live).
	tr.reported = herdr.StatusBlocked
	if st := gooseNext(tr, goose.Unknown, now); st != herdr.StatusWorking {
		t.Fatalf("unknown screen after a dialog: %q", st)
	}
}

func TestGooseCommandQuotes(t *testing.T) {
	if got := gooseCommand([]string{"/home/u/.local/bin/goose", "session", "-n", "a b", "--model", "it's"}); got != `/home/u/.local/bin/goose session -n 'a b' --model 'it'\''s'` {
		t.Fatal(got)
	}
}

func TestAnnotateGooseStampsTheSession(t *testing.T) {
	s := newTest("me@example.com")
	s.goose.track("w1:p1").session = "20261201_2"
	agents := []herdr.AgentInfo{{PaneID: "w1:p1", Agent: "goose"}, {PaneID: "w2:p1", Agent: "goose"}, {PaneID: "w3:p1", Agent: "pi"}}
	s.annotateGoose(agents)
	if a := agents[0].AgentSession; a == nil || a.Kind != "id" || a.Value != "20261201_2" || a.Agent != "goose" {
		t.Fatalf("stamped: %+v", a)
	}
	if agents[1].AgentSession != nil || agents[2].AgentSession != nil {
		t.Fatalf("stamped others: %+v %+v", agents[1].AgentSession, agents[2].AgentSession)
	}
	s.goose.track("w1:p1").meter = goose.Meter{Percent: 1, Used: 1000, Window: 128000}
	if w := s.gooseWindow("w1:p1"); w != 128000 {
		t.Fatalf("window = %d", w)
	}
}
