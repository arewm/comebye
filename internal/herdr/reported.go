package herdr

import (
	"context"
	"errors"
	"slices"
	"time"
)

// Reported agents.
//
// herdr starts and recognises a fixed set of agent kinds (AgentKinds). A kind
// outside that set (goose) is started by comebye itself: it types the
// command into the pane's shell and then reports the agent's lifecycle with
// pane.report_agent, reading its state off the screen. herdr then lists the
// pane as an agent of that kind, names it (agent.rename), reads it
// (agent.read) and waits on it (agent.wait) like any other, but refuses
// agent.prompt and agent.send_keys ("is not an active named agent"), since it
// did not launch it: for those the client falls back to the pane's own
// input (pane.send_text, pane.send_keys). Checked live against herdr 0.9.5.

// ReportedKinds are the agent kinds comebye starts and reports itself.
var ReportedKinds = []string{"goose"}

// ReportSource is the source comebye reports agent lifecycles under.
const ReportSource = "comebye"

// LaunchKinds are every kind comebye can launch: herdr's, then its own.
var LaunchKinds = append(slices.Clone(AgentKinds), ReportedKinds...)

// IsReported reports whether kind is one comebye starts and reports itself.
func IsReported(kind string) bool { return slices.Contains(ReportedKinds, kind) }

// ReportAgent sets the lifecycle state herdr shows for the agent in a pane
// (pane.report_agent). seq orders reports from one source: herdr drops one
// older than the last it took. resume is the command that resumes the
// agent's session after a herdr restart (nil for none).
func (c *Client) ReportAgent(ctx context.Context, paneID, agent string, state AgentStatus, seq uint64, resume []string) error {
	_, err := c.Call(ctx, "pane.report_agent", struct {
		PaneID string   `json:"pane_id"`
		Source string   `json:"source"`
		Agent  string   `json:"agent"`
		State  string   `json:"state"`
		Seq    uint64   `json:"seq"`
		Resume []string `json:"resume_argv,omitempty"`
	}{paneID, ReportSource, agent, string(state), seq, resume})
	return err
}

// ReleaseAgent gives up comebye's report on a pane (pane.release_agent).
func (c *Client) ReleaseAgent(ctx context.Context, paneID, agent string, seq uint64) error {
	_, err := c.Call(ctx, "pane.release_agent", struct {
		PaneID string `json:"pane_id"`
		Source string `json:"source"`
		Agent  string `json:"agent"`
		Seq    uint64 `json:"seq"`
	}{paneID, ReportSource, agent, seq})
	return err
}

// SendText writes text into a pane as typed input (pane.send_text). It is not
// submitted; send "enter" with PaneKeys for that.
func (c *Client) SendText(ctx context.Context, paneID, text string) error {
	_, err := c.Call(ctx, "pane.send_text", struct {
		PaneID string `json:"pane_id"`
		Text   string `json:"text"`
	}{paneID, text})
	return err
}

// PaneKeys sends whitelisted key names to a pane (pane.send_keys).
func (c *Client) PaneKeys(ctx context.Context, paneID string, keys []string) error {
	for _, k := range keys {
		if !allowedKeys[k] {
			return errors.New("key " + k + " not allowed")
		}
	}
	_, err := c.Call(ctx, "pane.send_keys", struct {
		PaneID string   `json:"pane_id"`
		Keys   []string `json:"keys"`
	}{paneID, keys})
	return err
}

// WaitAgent waits until target reaches one of until (agent.wait); timeout 0
// waits for ctx alone.
func (c *Client) WaitAgent(ctx context.Context, target string, until []AgentStatus, timeout time.Duration) (AgentInfo, error) {
	params := struct {
		Target string `json:"target"`
		waitParams
	}{Target: target}
	for _, s := range until {
		params.Until = append(params.Until, string(s))
	}
	if timeout > 0 {
		ms := timeout.Milliseconds()
		params.TimeoutMs = &ms
	}
	raw, err := c.Call(ctx, "agent.wait", params)
	if err != nil {
		return AgentInfo{}, err
	}
	return parseAgentAnswer(raw, "agent.wait")
}

// reportedTarget is the reported agent behind a refused agent.prompt or
// agent.send_keys: herdr answers agent_not_ready for an agent it did not
// launch. ok is false for any other error or kind.
func (c *Client) reportedTarget(ctx context.Context, target string, err error) (AgentInfo, bool) {
	var he *Error
	if !errors.As(err, &he) || he.Code != "agent_not_ready" {
		return AgentInfo{}, false
	}
	a, gerr := c.GetAgent(ctx, target)
	if gerr != nil || !IsReported(a.Agent) || a.PaneID == "" {
		return AgentInfo{}, false
	}
	return a, true
}

// promptSettle is how long a prompt to a reported agent waits for it to
// start working before its wait counts as stalled (herdr's own gate is
// five seconds; comebye's screen watch polls about once a second).
const promptSettle = 8 * time.Second

// promptReported submits text to a reported agent through its pane, then
// does what agent.prompt's wait would.
func (c *Client) promptReported(ctx context.Context, a AgentInfo, text string, opts PromptOptions) (AgentInfo, error) {
	if a.Status == StatusBlocked {
		return a, &Error{Code: "agent_blocked", Message: "agent " + a.DisplayName() + " is waiting at a dialog"}
	}
	if err := c.SendText(ctx, a.PaneID, CleanPromptText(text)); err != nil {
		return a, err
	}
	if err := c.PaneKeys(ctx, a.PaneID, []string{"enter"}); err != nil {
		return a, err
	}
	if h := c.OnReportedInput; h != nil {
		h(a.PaneID)
	}
	if !opts.Wait {
		return a, nil
	}
	target := a.PaneID
	if a.Name != "" {
		target = a.Name
	}
	got, err := c.WaitAgent(ctx, target, []AgentStatus{StatusWorking, StatusBlocked}, promptSettle)
	if err != nil {
		var he *Error
		if errors.As(err, &he) && he.Code == "timeout" {
			return a, &Error{Code: "agent_prompt_stalled", Message: "agent " + a.DisplayName() + " did not start working on the prompt"}
		}
		return a, err
	}
	until := opts.Until
	if len(until) == 0 {
		until = []AgentStatus{StatusIdle, StatusDone, StatusBlocked}
	} else if slices.Contains(until, got.Status) {
		return got, nil
	}
	var timeout time.Duration
	if opts.TimeoutMs > 0 {
		timeout = time.Duration(opts.TimeoutMs) * time.Millisecond
	}
	return c.WaitAgent(ctx, target, until, timeout)
}
