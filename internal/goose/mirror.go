package goose

// goose keeps its sessions in a SQLite database (sessions.db); comebye
// mirrors each goose agent's session as a file in Pi's session format, from
// `goose session export --session-id ID --format json`, the way it mirrors
// OpenCode's (opencode.Mirror, whose Convert and Valid this file supplies).
// The chat view, the archive and usage then read it like a Pi session, as
// kind "goose".

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

type exportDoc struct {
	ID          string    `json:"id"`
	WorkingDir  string    `json:"working_dir"`
	CreatedAt   time.Time `json:"created_at"`
	Provider    string    `json:"provider_name"`
	ModelConfig struct {
		Model string `json:"model_name"`
	} `json:"model_config"`
	Conversation []exportMsg `json:"conversation"`
}

type exportMsg struct {
	Role     string        `json:"role"`
	Created  int64         `json:"created"`
	Content  []exportBlock `json:"content"`
	Metadata struct {
		UserVisible  *bool `json:"userVisible"`
		AgentVisible *bool `json:"agentVisible"`
		Inference    struct {
			Provider string `json:"provider"`
			Model    string `json:"requestedModel"`
		} `json:"inference"`
		Usage *struct {
			Input  int `json:"inputTokens"`
			Output int `json:"outputTokens"`
			Total  int `json:"totalTokens"`
		} `json:"usage"`
	} `json:"metadata"`
}

type exportBlock struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	Thinking string `json:"thinking"`
	ID       string `json:"id"`
	ToolCall *struct {
		Status string `json:"status"`
		Value  struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		} `json:"value"`
		Error string `json:"error"`
	} `json:"toolCall"`
	ToolResult *struct {
		Status string          `json:"status"`
		Value  json.RawMessage `json:"value"`
		Error  string          `json:"error"`
	} `json:"toolResult"`
}

// resultText is a tool result's text: its content for the assistant (goose
// stores the output twice, once per audience), or its error.
func resultText(r *struct {
	Status string          `json:"status"`
	Value  json.RawMessage `json:"value"`
	Error  string          `json:"error"`
}) (string, bool) {
	if r.Status != "success" {
		if r.Error != "" {
			return r.Error, true
		}
		var s string
		if json.Unmarshal(r.Value, &s) == nil {
			return s, true
		}
		return string(r.Value), true
	}
	type part struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		Annotations *struct {
			Audience []string `json:"audience"`
		} `json:"annotations"`
	}
	// goose 1.61: {"content": [parts], "isError": bool, ...}; older: [parts].
	var parts []part
	isErr := false
	var wrapped struct {
		Content []part `json:"content"`
		IsError bool   `json:"isError"`
	}
	if json.Unmarshal(r.Value, &wrapped) == nil && wrapped.Content != nil {
		parts, isErr = wrapped.Content, wrapped.IsError
	} else if json.Unmarshal(r.Value, &parts) != nil {
		return string(r.Value), false
	}
	var first, forAssistant string
	for _, p := range parts {
		if p.Type != "text" {
			continue
		}
		if first == "" {
			first = p.Text
		}
		if p.Annotations == nil || len(p.Annotations.Audience) == 0 {
			continue
		}
		for _, a := range p.Annotations.Audience {
			if a == "assistant" && forAssistant == "" {
				forAssistant = p.Text
			}
		}
	}
	if forAssistant != "" {
		return forAssistant, isErr
	}
	return first, isErr
}

func msTime(sec int64) (int64, string) {
	t := time.Unix(sec, 0).UTC()
	return t.UnixMilli(), t.Format("2006-01-02T15:04:05.000Z")
}

// Convert turns the JSON of `goose session export --format json` into a
// Pi-format session file, and returns the session's id and working
// directory. What goose keeps only for itself (tool-approval bookkeeping,
// the per-turn context it adds) is left out, and so is an assistant turn
// whose tool calls have no result yet, with everything after it: the
// mirror only ever grows by whole, finished lines.
func Convert(export []byte) (jsonl []byte, id, cwd string, err error) {
	var d exportDoc
	if err := json.Unmarshal(export, &d); err != nil {
		return nil, "", "", fmt.Errorf("goose export: %w", err)
	}
	if d.ID == "" {
		return nil, "", "", errors.New("goose export: no session id")
	}
	var buf bytes.Buffer
	emit := func(v any) {
		b, _ := json.Marshal(v)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	type obj = map[string]any
	emit(obj{"type": "session", "version": 3, "id": d.ID, "timestamp": d.CreatedAt.UTC().Format("2006-01-02T15:04:05.000Z"), "cwd": d.WorkingDir})

	// Tool results by call id, and the tool each call is to.
	answered := map[string]bool{}
	for _, m := range d.Conversation {
		for _, b := range m.Content {
			if b.Type == "toolResponse" {
				answered[b.ID] = true
			}
		}
	}
	toolName := map[string]string{}
	parent := any(nil)
	for i, m := range d.Conversation {
		if v := m.Metadata.AgentVisible; v != nil && !*v {
			continue // tool-approval bookkeeping
		}
		mid := fmt.Sprintf("g%d", i)
		ms, stamp := msTime(m.Created)
		switch m.Role {
		case "user":
			var blocks []obj
			var results []obj
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					if v := m.Metadata.UserVisible; v != nil && !*v {
						continue // the turn context goose adds for the model
					}
					if b.Text != "" {
						blocks = append(blocks, obj{"type": "text", "text": b.Text})
					}
				case "toolResponse":
					if b.ToolResult == nil {
						continue
					}
					text, isErr := resultText(b.ToolResult)
					results = append(results, obj{"role": "toolResult", "toolCallId": b.ID, "toolName": toolName[b.ID],
						"content": []obj{{"type": "text", "text": text}}, "isError": isErr, "timestamp": ms})
				}
			}
			if len(blocks) > 0 {
				emit(obj{"type": "message", "id": mid, "parentId": parent, "timestamp": stamp,
					"message": obj{"role": "user", "content": blocks, "timestamp": ms}})
				parent = mid
			}
			for k, r := range results {
				rid := fmt.Sprintf("%s.%d", mid, k)
				emit(obj{"type": "message", "id": rid, "parentId": parent, "timestamp": stamp, "message": r})
				parent = rid
			}
		case "assistant":
			var blocks []obj
			for _, b := range m.Content {
				switch b.Type {
				case "text":
					if b.Text != "" {
						blocks = append(blocks, obj{"type": "text", "text": b.Text})
					}
				case "thinking":
					if b.Thinking != "" {
						blocks = append(blocks, obj{"type": "thinking", "thinking": b.Thinking})
					}
				case "toolRequest":
					if !answered[b.ID] {
						return buf.Bytes(), d.ID, d.WorkingDir, nil // still running
					}
					name, args := "", json.RawMessage("{}")
					if b.ToolCall != nil {
						name = b.ToolCall.Value.Name
						if len(b.ToolCall.Value.Arguments) > 0 {
							args = b.ToolCall.Value.Arguments
						}
					}
					toolName[b.ID] = name
					blocks = append(blocks, obj{"type": "toolCall", "id": b.ID, "name": name, "arguments": args})
				}
			}
			if len(blocks) == 0 {
				continue
			}
			provider, model := m.Metadata.Inference.Provider, m.Metadata.Inference.Model
			if model == "" {
				provider, model = d.Provider, d.ModelConfig.Model
			}
			msg := obj{"role": "assistant", "content": blocks, "provider": provider, "model": model, "timestamp": ms}
			if u := m.Metadata.Usage; u != nil {
				msg["usage"] = obj{"input": u.Input, "output": u.Output, "cacheRead": 0, "cacheWrite": 0, "totalTokens": u.Total}
			}
			emit(obj{"type": "message", "id": mid, "parentId": parent, "timestamp": stamp, "message": msg})
			parent = mid
		}
	}
	return buf.Bytes(), d.ID, d.WorkingDir, nil
}

// Export runs `goose session export` for session id with bin (goose's path).
func Export(ctx context.Context, bin, id string) ([]byte, error) {
	if bin == "" {
		return nil, errors.New("goose is not installed on this host")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "session", "export", "--session-id", id, "--format", "json").Output()
	if err != nil {
		return nil, fmt.Errorf("goose session export: %w", err)
	}
	if i := bytes.IndexByte(out, '{'); i > 0 {
		out = out[i:]
	}
	return out, nil
}

// DefaultDir is where goose sessions are mirrored when nothing else is set:
// beside OpenCode's mirror, in comebye's state directory.
func DefaultDir() string {
	if d := os.Getenv("COMEBYE_GOOSE_MIRROR_DIR"); d != "" {
		return d
	}
	if d := os.Getenv("COMEBYE_STATE_DIR"); d != "" {
		return filepath.Join(d, "goose-sessions")
	}
	if x := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(x) {
		return filepath.Join(x, "comebye", "goose-sessions")
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "state", "comebye", "goose-sessions")
}
