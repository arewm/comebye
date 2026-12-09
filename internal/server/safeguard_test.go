package server

import (
	"strings"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/dialog"
	"github.com/jhjaggars/comebye/internal/herdr"
	"github.com/jhjaggars/comebye/internal/state"
)

// safeguardDialog is Claude Code 2.1.340's "Session paused" dialog as the
// parser reads it (internal/dialog/testdata/claude_safeguard_paused.txt).
func safeguardDialog() *dialog.Dialog {
	return &dialog.Dialog{
		Kind: dialog.KindClaudeSafeguard, Title: "Session paused", Question: "Opus 5.5's safeguards flagged this session.",
		Detail: "Edit and retry, or continue with Opus 4.8.\n\nDetails: `[cyber]`", Keys: dialog.KeysDigits, Answerable: true,
		CancelLabel: "Stop", Fingerprint: "0c85f8fbd8e66851",
		Options: []dialog.Option{{Label: "Switch to Opus 4.8"}, {Label: "Edit prompt and retry with Opus 5.5"}},
	}
}

func TestDescribeBlockedSafeguard(t *testing.T) {
	info, text := describeBlocked(safeguardDialog(), nil)
	if info.Kind != "safeguard" || info.Label != "safeguard stop (Switch to Opus 4.8 / Edit prompt and retry with Opus 5.5)" {
		t.Fatalf("info = %+v", info)
	}
	for _, want := range []string{"Session paused", "Opus 5.5's safeguards flagged this session.", "1. Switch to Opus 4.8", "2. Edit prompt and retry with Opus 5.5"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
}

// A safeguard stop ends the worker's turn until the user picks a model:
// the coordinator is told after the delay, not after half an hour, and
// told the hub files the to-do (so it does not file a second one).
func TestRelaySafeguardStopIsToldAtOnce(t *testing.T) {
	r := newRelayRig(t, coordRef())
	r.s.relay.escalate = relayEscalate
	r.dlg = safeguardDialog()
	r.step(0, herdr.StatusBlocked, 0)
	r.waitRead()
	r.step(10*time.Second, herdr.StatusBlocked, 0)
	r.waitSent(0)
	r.step(16*time.Second, herdr.StatusBlocked, 0)
	r.waitSent(1)
	txt := r.last()
	for _, want := range []string{
		"desk/w1:p1:", "stopped by Claude Code's safeguards", "do NOT answer it", "the hub files a to-do", "within 60 seconds",
		"do not file another", "Blocked on: safeguard stop (Switch to Opus 4.8 / Edit prompt and retry with Opus 5.5)",
		"/#/agent/w9:p1", "1. Switch to Opus 4.8",
	} {
		if !strings.Contains(txt, want) {
			t.Errorf("notice lacks %q:\n%s", want, txt)
		}
	}
	if evs := allEvents(r.s, "blocked"); len(evs) != 1 || !strings.Contains(evs[0].Text, "safeguard stop") {
		t.Fatalf("events = %+v", evs)
	}
	// Answered: the clearing notice follows.
	r.step(time.Minute, herdr.StatusWorking, time.Minute)
	r.step(2*time.Minute, herdr.StatusWorking, time.Minute)
	r.waitSent(2)
	if !strings.Contains(r.last(), "no longer blocked") {
		t.Fatalf("notice = %s", r.last())
	}
}

// The auto to-do for a safeguard stop is filed after a minute, not the
// configured ten, as a decision whose options answer the dialog. The kind
// comes from the relay's cached read: nothing reads the screen early.
func TestAutoBlockedSafeguardAfterAMinute(t *testing.T) {
	r := newAutoRig(t)
	r.dlg = safeguardDialog()
	r.s.initBlockedRelay(15 * time.Second)
	a := autoAgent("desk/w2:p1", "home", herdr.StatusBlocked, autoT0)
	r.step(autoT0.Add(50*time.Second), a)
	if len(r.items("all")) != 0 || r.reads != 0 {
		t.Fatalf("before the relay read: %d items, %d reads", len(r.items("all")), r.reads)
	}
	if got := r.s.autoNextDue([]herdr.AgentInfo{a}, autoT0.Add(50*time.Second)); got != 9*time.Minute+10*time.Second {
		t.Fatalf("next due %v before the dialog is known", got)
	}
	r.s.relay.mu.Lock()
	r.s.relay.dialogs[state.AgentKey(&a)] = &dlgState{tried: true, info: blockedOn{Kind: "safeguard"}}
	r.s.relay.mu.Unlock()
	if got := r.s.autoNextDue([]herdr.AgentInfo{a}, autoT0.Add(50*time.Second)); got != 10*time.Second {
		t.Fatalf("next due %v, want 10s", got)
	}
	r.step(autoT0.Add(50*time.Second), a)
	if len(r.items("all")) != 0 {
		t.Fatalf("50 s: %d items", len(r.items("all")))
	}
	r.step(autoT0.Add(61*time.Second), a)
	got := r.items("")
	if len(got) != 1 || r.reads != 1 {
		t.Fatalf("61 s: %d items, %d reads", len(got), r.reads)
	}
	it := got[0]
	if it.Kind != "decision" || it.Question != "home was stopped by Claude's safeguards: how should it go on?" || it.Dialog == nil ||
		it.Dialog.Fingerprint != "0c85f8fbd8e66851" || len(it.Options) != 2 || it.Options[0].Label != "Switch to Opus 4.8" {
		t.Fatalf("item = %+v", it)
	}
	if !strings.Contains(it.Context, "Choosing one here answers the dialog") {
		t.Errorf("context:\n%s", it.Context)
	}
	// A permission prompt keeps the configured threshold.
	b := autoAgent("desk/w3:p1", "other", herdr.StatusBlocked, autoT0)
	r.s.relay.mu.Lock()
	r.s.relay.dialogs[state.AgentKey(&b)] = &dlgState{tried: true, info: blockedOn{Kind: "permission"}}
	r.s.relay.mu.Unlock()
	r.dlg = &dialog.Dialog{Kind: dialog.KindClaudePermission, Question: "Do you want to proceed?", Options: []dialog.Option{{Label: "Yes"}, {Label: "No"}}}
	r.step(autoT0.Add(5*time.Minute), a, b)
	if len(r.items("")) != 1 {
		t.Fatalf("permission prompt filed early: %+v", r.items(""))
	}
}
