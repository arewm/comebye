package goose

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// testdata/export.json is a live goose 1.61.1 export (paths scrubbed, the
// brief shortened): a handoff's brief and two approved shell calls, a
// prompt, and two catch-up notes.
func TestConvert(t *testing.T) {
	raw, err := os.ReadFile("testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	jsonl, id, cwd, err := Convert(raw)
	if err != nil || id != "20261201_2" || cwd != "/home/user/.worktrees/demo/goose-live" {
		t.Fatalf("Convert: %q %q %v", id, cwd, err)
	}
	type line struct {
		Type    string `json:"type"`
		Message struct {
			Role       string            `json:"role"`
			ToolName   string            `json:"toolName"`
			Model      string            `json:"model"`
			Content    []json.RawMessage `json:"content"`
			Usage      map[string]int    `json:"usage"`
			ToolCallID string            `json:"toolCallId"`
		} `json:"message"`
	}
	var roles []string
	var lines []line
	for _, l := range bytes.Split(bytes.TrimSpace(jsonl), []byte("\n")) {
		var x line
		if err := json.Unmarshal(l, &x); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, x)
		roles = append(roles, x.Type+":"+x.Message.Role)
	}
	want := "session:,message:user,message:assistant,message:toolResult,message:assistant,message:toolResult,message:assistant," +
		"message:user,message:assistant,message:toolResult,message:assistant,message:user,message:assistant,message:user,message:assistant"
	if got := strings.Join(roles, ","); got != want {
		t.Fatalf("lines:\n%s\nwant\n%s", got, want)
	}
	var res struct {
		Text string `json:"text"`
	}
	json.Unmarshal(lines[3].Message.Content[0], &res)
	if lines[3].Message.ToolName != "shell" || res.Text != "goose was here" {
		t.Errorf("tool result: %+v", lines[3].Message)
	}
	if lines[2].Message.Model != "mock" || lines[2].Message.Usage["input"] != 1200 {
		t.Errorf("assistant: %+v", lines[2].Message)
	}
	if bytes.Contains(jsonl, []byte("turn-context")) || bytes.Contains(jsonl, []byte("actionRequired")) {
		t.Error("goose's own bookkeeping leaked into the mirror")
	}
}

func TestConvertStopsAtARunningTool(t *testing.T) {
	raw := []byte(`{"id":"20261201_9","working_dir":"/w","created_at":"2026-12-01T00:00:00Z","conversation":[
	 {"role":"user","created":1,"content":[{"type":"text","text":"go"}],"metadata":{"userVisible":true,"agentVisible":true}},
	 {"role":"assistant","created":2,"content":[{"type":"toolRequest","id":"c1","toolCall":{"status":"success","value":{"name":"shell","arguments":{"command":"sleep 9"}}}}],"metadata":{"userVisible":true,"agentVisible":true}}]}`)
	jsonl, _, _, err := Convert(raw)
	if err != nil || bytes.Count(jsonl, []byte("\n")) != 2 || bytes.Contains(jsonl, []byte("sleep 9")) {
		t.Fatalf("%s %v", jsonl, err)
	}
}
