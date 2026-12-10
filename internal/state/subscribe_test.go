package state

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jhjaggars/comebye/internal/herdr"
)

// waitFor polls cond until it holds or 3 s pass.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

// lastSubscribed reports whether the newest subscribe asked for pane's
// status changes.
func lastSubscribed(fh *fakeHerdr, pane string) bool {
	subs := fh.subscribedPanes()
	return len(subs) > 0 && slices.Contains(subs[len(subs)-1], pane)
}

// An agent started in a pane created after the manager subscribed gets its
// own status subscription when herdr announces the pane. herdr pushes its
// lifecycle events with underscores (pane_created, pane_agent_detected) and
// only the per-pane ones dotted; matching only the dotted names left every
// new pane unsubscribed until the stream happened to reconnect, and its
// status changes reached the app only through the 30 s poll.
func TestNewPaneGetsStatusSubscription(t *testing.T) {
	for _, ev := range []string{"pane_created", "pane_agent_detected", "pane_updated", "pane.agent_detected"} {
		t.Run(ev, func(t *testing.T) {
			fh, client := startFakeHerdr(t)
			fh.hold = true
			fh.set(herdr.AgentInfo{Name: "old", PaneID: "w1:p1", Status: herdr.StatusIdle})
			m := New(client, nil)
			m.SetDebounce(time.Millisecond)
			ctx := context.Background()
			if err := m.refresh(ctx); err != nil {
				t.Fatal(err)
			}
			m.resubscribe(ctx)
			t.Cleanup(m.stream.Stop)
			waitFor(t, "the first subscribe", func() bool { return lastSubscribed(fh, "w1:p1") })

			fh.set(herdr.AgentInfo{Name: "old", PaneID: "w1:p1", Status: herdr.StatusIdle},
				herdr.AgentInfo{Name: "new", PaneID: "w2:p1", Status: herdr.StatusIdle})
			m.onEvent(herdr.PushEvent{Event: ev, Data: []byte(`{"pane_id":"w2:p1","agent":"claude","workspace_id":"w2"}`)})
			waitFor(t, "a subscribe with the new pane", func() bool { return lastSubscribed(fh, "w2:p1") })
		})
	}
}

// The safety poll rebuilds the subscriptions too: a pane whose lifecycle
// event never arrived is subscribed to within one poll.
func TestPollSubscribesMissedPanes(t *testing.T) {
	fh, client := startFakeHerdr(t)
	fh.hold = true
	fh.set(herdr.AgentInfo{Name: "old", PaneID: "w1:p1", Status: herdr.StatusIdle})
	m := New(client, nil)
	m.SetDebounce(time.Millisecond)
	m.pollEvery = 20 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = m.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-done })
	waitFor(t, "the first subscribe", func() bool { return lastSubscribed(fh, "w1:p1") })

	fh.set(herdr.AgentInfo{Name: "old", PaneID: "w1:p1", Status: herdr.StatusIdle},
		herdr.AgentInfo{Name: "new", PaneID: "w2:p1", Status: herdr.StatusWorking})
	// No event: only the poll can find it.
	waitFor(t, "a subscribe with the new pane", func() bool { return lastSubscribed(fh, "w2:p1") })
}

// A steady stream of events (any busy pane's pane_updated) cannot postpone a
// refresh for longer than refreshMaxWaits debounces: each used to push it
// back by a whole debounce, so events closer together than that held off
// every refresh, the safety poll's included, for as long as they came.
func TestRefreshNotStarvedByEventStream(t *testing.T) {
	fh, client := startFakeHerdr(t)
	fh.set(herdr.AgentInfo{Name: "a", PaneID: "w1:p1", Status: herdr.StatusIdle})
	m := New(client, nil)
	m.SetDebounce(40 * time.Millisecond)
	if err := m.refresh(context.Background()); err != nil {
		t.Fatal(err)
	}
	fh.set(herdr.AgentInfo{Name: "a", PaneID: "w1:p1", Status: herdr.StatusWorking})

	var stop atomic.Bool
	pumped := make(chan struct{})
	go func() {
		defer close(pumped)
		for !stop.Load() {
			m.onEvent(herdr.PushEvent{Event: "pane_updated", Data: []byte(`{}`)})
			time.Sleep(5 * time.Millisecond)
		}
	}()
	defer func() { stop.Store(true); <-pumped }()
	// refreshMaxWaits*40ms = 200 ms; allow plenty, but well under "never".
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		if a := m.Agents(); len(a) == 1 && a[0].Status == herdr.StatusWorking {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("no refresh while events kept coming: status %s", m.Agents()[0].Status)
}

func TestEventKind(t *testing.T) {
	for in, want := range map[string]string{
		"pane_created":              "pane.created",
		"pane_agent_detected":       "pane.agent_detected",
		"pane_agent_status_changed": "pane.agent_status_changed",
		"pane.agent_status_changed": "pane.agent_status_changed",
		"workspace_created":         "workspace.created",
		"tab_closed":                "tab.closed",
		"layout_updated":            "layout.updated",
		"something":                 "something",
	} {
		if got := herdr.EventKind(in); got != want {
			t.Errorf("EventKind(%q) = %q, want %q", in, got, want)
		}
	}
}
