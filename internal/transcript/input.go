package transcript

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"strings"
)

// Input is the newest record in a session that gave the agent something to
// do: a prompt typed into its pane, or something its harness started a turn
// with on its own (a scheduled wake-up, a background task's notification, an
// extension's message). The hub reads it when an idle agent starts working,
// to tell whether the user set it going (see the server's unmark.go).
//
// A prompt typed into the pane looks the same whoever typed it: the user,
// or comebye typing for someone (herdr types into the terminal). Telling
// those apart is the hub's typed record's job, not this package's.
type Input struct {
	Time string `json:"time,omitempty"`
	// Text is the prompt as the agent took it, a Claude paste's wrapper
	// removed and a slash command as "/name args"; capped at maxInputChars.
	Text string `json:"text,omitempty"`
	// Source is InputPrompt for text typed into the pane, else what the
	// harness started the turn with (the Input* constants below).
	Source string `json:"source"`
	// Origin is who typed a prompt, as the server that owns the session
	// knows it from its typed record (see Message.Origin); "" when not set.
	Origin string `json:"origin,omitempty"`
}

// Input sources.
const (
	// InputPrompt: text typed into the pane (a message or a slash command).
	InputPrompt = "prompt"
	// InputScheduled: a scheduled wake-up or loop firing (Claude's
	// ScheduleWakeup and /loop, pi's loop extension).
	InputScheduled = "scheduled"
	// InputTaskNotification: a background task or subagent reported back.
	InputTaskNotification = "task-notification"
	// InputSystem: another input the harness made itself (Claude's
	// promptSource "system", a peer session's message, a hook's).
	InputSystem = "system"
	// InputExtension: a pi extension's message (custom_message).
	InputExtension = "extension"
	// InputUnknown: a user record that does not say who made it (a Claude
	// version that records no origin).
	InputUnknown = "unknown"
)

// maxInputChars caps Input.Text: enough to match it to what the hub typed
// (a brief can run to pages), small enough to pass between hosts.
const maxInputChars = 64 << 10

// LastInputOf reads the newest input of the session at path (nil when the
// tail of the file holds none). A missing file returns os.ErrNotExist.
func LastInputOf(path string) (*Input, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	format := sniffFormat(f)
	offset := int64(0)
	if fi.Size() > tailWindow {
		offset = fi.Size() - tailWindow
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, err
	}
	return lastInputFrom(f, format, offset > 0)
}

func lastInputFrom(r io.Reader, format string, skipFirst bool) (*Input, error) {
	var last *Input
	prevScheduled := false
	br := bufio.NewReaderSize(r, 256*1024)
	first := true
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 && !(first && skipFirst) { // the seek may land mid-record
			var in *Input
			if format == FormatClaude {
				in, prevScheduled = claudeInput(line, prevScheduled)
			} else {
				in = piInput(line)
			}
			if in != nil {
				last = in
			}
		}
		first = false
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	return last, nil
}

// claudeInputRecord is what claudeInput reads of a record.
type claudeInputRecord struct {
	claudeRecord
	PromptSource    string `json:"promptSource"`
	TurnOrigin      string `json:"turnOrigin"`
	WakeupSource    string `json:"wakeupSource"`
	ScheduledTaskID string `json:"scheduledTaskId"`
}

// turnSource maps the turn origin Claude records on a user record
// (turnOrigin, or the wake-up fields of a scheduled one) to an input source;
// "" when the record names none.
func (r *claudeInputRecord) turnSource() string {
	switch {
	case r.WakeupSource != "" || r.ScheduledTaskID != "" || r.TurnOrigin == "scheduled":
		return InputScheduled
	case r.TurnOrigin == "":
		return ""
	case r.TurnOrigin == "human":
		return InputPrompt
	case r.TurnOrigin == "task_notification":
		return InputTaskNotification
	}
	return InputSystem
}

// claudeInput classifies one Claude record: an input, or nil when the
// record is not one. Claude records who made each user record, in its
// turnOrigin ("human", "scheduled", "task_notification", "peer",
// "auto_continuation", ...; a scheduled one also carries wakeupSource and
// scheduledTaskId, even a slash command a /loop fires), and before that in
// origin and promptSource:
//
//	{"type":"user","origin":{"kind":"human"},"promptSource":"typed"|"queued",..}
//	    a prompt typed into the terminal;
//	{"type":"user","origin":{"kind":"task-notification"},"promptSource":"system",..}
//	    a background task's notification (also as a queued_command
//	    attachment with commandMode "task-notification" mid-turn);
//	{"type":"user","origin":{"kind":"peer",..},"isMeta":true,..}
//	    another session's message;
//	{"type":"system","subtype":"scheduled_task_fire",..} then
//	{"type":"user","isMeta":true,"promptSource":"system",..}
//	    a ScheduleWakeup or /loop firing;
//
// and a slash command typed into the terminal is a user record with no
// origin whose text is <command-name>/x</command-name>... Other isMeta
// records (an image's path, command caveats, system reminders) go with an
// input rather than being one, as do tool results, compaction summaries,
// shell (!) commands and their output. sawScheduled says the record
// before was a scheduled_task_fire; the second result is that for the next.
func claudeInput(line []byte, sawScheduled bool) (*Input, bool) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return nil, sawScheduled
	}
	var r claudeInputRecord
	if json.Unmarshal(line, &r) != nil || r.IsSidechain {
		return nil, sawScheduled
	}
	switch r.Type {
	case "system":
		if r.Subtype == "scheduled_task_fire" {
			return &Input{Time: r.Timestamp, Source: InputScheduled}, true
		}
		return nil, sawScheduled
	case "attachment":
		a := r.Attachment
		if a == nil || a.Type != "queued_command" {
			return nil, sawScheduled
		}
		blocks, s, isStr := decodeClaudeBlocks(a.Prompt)
		if !isStr {
			s = claudeText(blocks)
		}
		in := &Input{Time: r.Timestamp, Text: inputText(s)}
		switch {
		case a.CommandMode == "task-notification":
			in.Source = InputTaskNotification
		case a.CommandMode != "prompt":
			return nil, sawScheduled
		case a.IsMeta || r.IsMeta:
			in.Source = InputSystem
		default:
			in.Source = claudeOriginSource(a.Origin, "")
		}
		return in, false
	case "user":
	default:
		return nil, sawScheduled
	}
	if r.Message == nil || r.IsCompactSummary {
		return nil, sawScheduled
	}
	blocks, s, isStr := decodeClaudeBlocks(r.Message.Content)
	if !isStr {
		for _, b := range blocks {
			if b.Type == "tool_result" {
				return nil, sawScheduled
			}
		}
		s = claudeText(blocks)
	}
	in := &Input{Time: r.Timestamp, Text: inputText(s)}
	t := strings.TrimSpace(s)
	if strings.Contains(t, "<command-name>") {
		// A slash command: as the hub would have typed it, for the typed
		// record.
		name, _ := tagInner(t, "command-name")
		args, _ := tagInner(t, "command-args")
		in.Text = strings.TrimSpace(name + " " + args)
	}
	switch {
	case r.IsMeta && r.Origin == nil && r.PromptSource == "" && r.TurnOrigin == "" && r.WakeupSource == "":
		return nil, sawScheduled // goes with an input (an image's path, a caveat, a reminder)
	case r.turnSource() != "":
		in.Source = r.turnSource()
		if in.Source == InputPrompt && !r.IsMeta {
			if kind, _ := classifyClaudeText(s); kind != "user" || strings.HasPrefix(t, "<bash-input>") {
				return nil, sawScheduled // ! commands and their output, interruptions
			}
		} else if in.Source == InputPrompt {
			in.Source = InputSystem
		}
	case r.Origin != nil:
		in.Source = claudeOriginSource(r.Origin, r.PromptSource)
		if r.IsMeta && in.Source == InputPrompt {
			in.Source = InputSystem
		}
	case r.PromptSource == "system":
		in.Source = InputSystem
		if sawScheduled {
			in.Source = InputScheduled
		}
	case r.IsMeta:
		return nil, sawScheduled // goes with an input
	default:
		switch {
		case strings.HasPrefix(t, "<task-notification>"):
			in.Source = InputTaskNotification
		case strings.Contains(t, "<command-name>"):
			in.Source = InputPrompt // a slash command typed into the terminal
		default:
			kind, _ := classifyClaudeText(s)
			if kind != "user" {
				return nil, sawScheduled // shell (!) commands, output, reminders
			}
			if strings.HasPrefix(t, "<bash-input>") {
				return nil, sawScheduled // a ! command does not start a turn
			}
			in.Source = InputUnknown
		}
	}
	return in, false
}

// claudeOriginSource maps a Claude origin to an input source.
func claudeOriginSource(o *claudeOrigin, promptSource string) string {
	switch {
	case o == nil:
		if promptSource == "system" {
			return InputSystem
		}
		return InputUnknown
	case o.Kind == "human":
		return InputPrompt
	case o.Kind == "task-notification":
		return InputTaskNotification
	}
	return InputSystem
}

// piInput classifies one pi record. pi writes a prompt typed into the
// terminal as a user message, and an extension's own input (a loop firing,
// a subagent's notification) as a custom_message, whether it is shown or
// not.
func piInput(line []byte) *Input {
	line = bytes.TrimSpace(line)
	if len(line) == 0 || line[0] != '{' {
		return nil
	}
	var r rawRecord
	if json.Unmarshal(line, &r) != nil {
		return nil
	}
	switch r.Type {
	case "message":
		if r.Message == nil || r.Message.Role != "user" {
			return nil
		}
		return &Input{Time: r.Timestamp, Text: inputText(firstText(decodeBlocks(r.Message.Content))), Source: InputPrompt}
	case "custom_message":
		src := InputExtension
		if r.CustomType == "loop-execution" {
			src = InputScheduled
		}
		return &Input{Time: r.Timestamp, Text: inputText(r.Content), Source: src}
	}
	return nil
}

// inputText removes Claude's wrapper around pasted text (a prompt that is
// one paste, as a prompt herdr types usually is) and caps the result.
func inputText(s string) string {
	s = UnwrapPaste(s)
	if len(s) > maxInputChars {
		s = s[:maxInputChars]
	}
	return s
}

// UnwrapPaste returns the text of a prompt that is a single Claude paste,
// <pasted_content id="X">\n…\n</pasted_content id="X">, and any other
// text unchanged.
func UnwrapPaste(s string) string {
	t := strings.TrimSpace(s)
	const open = `<pasted_content id="`
	if !strings.HasPrefix(t, open) {
		return s
	}
	end := strings.Index(t, `">`)
	if end < 0 {
		return s
	}
	id := t[len(open):end]
	closeTag := `</pasted_content id="` + id + `">`
	if id == "" || strings.ContainsAny(id, "\"<>\n") || !strings.HasSuffix(t, closeTag) {
		return s
	}
	inner := t[end+2 : len(t)-len(closeTag)]
	if strings.Contains(inner, `<pasted_content id="`) {
		return s // several pastes, or text around them
	}
	return strings.TrimSuffix(strings.TrimPrefix(inner, "\n"), "\n")
}
