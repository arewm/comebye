package server

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/jhjaggars/comebye/internal/herdr"
	"github.com/jhjaggars/comebye/internal/ledger"
	"github.com/jhjaggars/comebye/internal/state"
	"github.com/jhjaggars/comebye/internal/transcript"
)

// Taking a mark off when the user talks to the agent.
//
// A mark says an agent is ready to remove. If the user then starts talking
// to it, it is not: the hub takes the mark off by itself and records why
// ("unmarked: you chatted with it at 15:04", ledger.Unmark), where the mark
// was, so the app and the ledger say what happened to it.
//
// Two ways in:
//
//   - In its pane. A marked agent that goes to work after it was marked
//     (idle or done before) set the hub looking at what started the turn:
//     the newest input in its session (transcript.Input). Its harness's
//     own inputs (a scheduled wake-up, a background task's notification,
//     an extension's message, a hook) are not the user. A prompt typed
//     into the pane is the user's unless the hub typed it (a notice, a
//     queued prompt from an agent, a brief, the "is it safe to remove you?"
//     ask, another agent's `comebye prompt`): the typed record (typed.go)
//     says. A prompt the hub typed for the user (a queued one from the
//     app) is the user's.
//   - In the app: a prompt the user sends to the agent, now or queued.
//
// Every doubt keeps the mark: a harness whose session the hub cannot read
// (logged once per agent), an input older than the mark, none recorded
// within unmarkWait of the agent going to work, a session that does not
// say who typed it. Keeping a mark too long only means the user takes it
// off; taking it off wrongly only means the agent is not swept, so a
// prompt with no record of the hub typing it counts as the user's.
//
// Notices: none. The unmark is in the ledger (an entry's unmarked, the
// ledger's unmarks), which a coordinator reads within its scope; the hub
// prompts no one about it.

const (
	// unmarkWait is how long after an agent went to work the hub waits for
	// the input that started it to be written.
	unmarkWait = 30 * time.Second
	// unmarkPoll is how often it looks meanwhile.
	unmarkPoll = 2 * time.Second
	// unmarkLead is how long before the hub saw the agent working its input
	// may be: the input is written first, and the status is polled.
	unmarkLead = time.Minute
)

// unmarkReadable are the harnesses whose sessions say who started a turn.
var unmarkReadable = map[string]bool{"claude": true, "pi": true}

type unmarkState struct {
	mu sync.Mutex
	// spell is the working spell last looked at, per agent (the time it
	// started), so each is checked once.
	spell map[string]time.Time
	// seen is when the hub first saw an agent working, for an agent whose
	// host does not say since when.
	seen    map[string]time.Time
	running map[string]bool
	logged  map[string]bool // agents whose unreadable session was logged
	// wait and poll are unmarkWait and unmarkPoll (tests shorten them).
	wait, poll time.Duration
}

func newUnmarkState() *unmarkState {
	return &unmarkState{spell: map[string]time.Time{}, seen: map[string]time.Time{}, running: map[string]bool{},
		logged: map[string]bool{}, wait: unmarkWait, poll: unmarkPoll}
}

// markOf is the agent's current mark.
func (s *Server) markOf(agentID string) (ledger.Mark, bool) {
	if e, ok := s.ledger.ByAgent(agentID); ok && e.Status == ledger.ReadyToRemove && e.Mark != nil {
		return *e.Mark, true
	}
	for _, m := range s.ledger.Marks() {
		if m.AgentID == agentID {
			return m, true
		}
	}
	return ledger.Mark{}, false
}

// unmarkStep looks at each marked agent that is working: a working spell
// that began after the mark is checked once, in the background.
func (s *Server) unmarkStep(agents []herdr.AgentInfo, now time.Time) {
	if s.ledger == nil || s.unmark == nil {
		return
	}
	u := s.unmark
	marked := map[string]ledger.Mark{}
	for _, e := range s.ledger.Entries() {
		if e.Status == ledger.ReadyToRemove && e.Mark != nil {
			marked[e.AgentID] = *e.Mark
		}
	}
	for _, m := range s.ledger.Marks() {
		marked[m.AgentID] = m
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	for _, a := range agents {
		if a.Status != herdr.StatusWorking {
			delete(u.seen, a.ID)
			continue
		}
		since := now
		if a.StatusSince != nil {
			since = *a.StatusSince
		} else if t, ok := u.seen[a.ID]; ok {
			since = t
		} else {
			u.seen[a.ID] = now
		}
		m, ok := marked[a.ID]
		if !ok || !since.After(m.At) || u.running[a.ID] || u.spell[a.ID].Equal(since) {
			continue
		}
		u.spell[a.ID] = since
		if !unmarkReadable[a.Agent] {
			if !u.logged[a.ID] {
				u.logged[a.ID] = true
				log.Printf("unmark: %s (%s) is marked and working, but a %s session does not say who started it: the mark stays", a.DisplayName(), a.ID, orDefault(a.Agent, "unknown"))
			}
			continue
		}
		u.running[a.ID] = true
		a := a
		s.spawn(func() {
			defer func() {
				u.mu.Lock()
				delete(u.running, a.ID)
				u.mu.Unlock()
			}()
			s.checkUnmark(a, m, since)
		})
	}
	for id := range u.spell {
		if _, ok := marked[id]; !ok {
			delete(u.spell, id)
		}
	}
}

// checkUnmark waits for the input that set a working: the newest one,
// written after the mark and at most unmarkLead before since. The user's
// takes the mark off.
func (s *Server) checkUnmark(a herdr.AgentInfo, m ledger.Mark, since time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), s.unmark.wait+30*time.Second)
	defer cancel()
	deadline := time.Now().Add(s.unmark.wait)
	for {
		if !s.markCurrent(m) {
			return
		}
		in := s.inputOf(ctx, a)
		if in != nil {
			at, err := time.Parse(time.RFC3339Nano, in.Time)
			if err == nil && at.After(m.At) && !at.Before(since.Add(-unmarkLead)) {
				who, why := s.inputBy(a, in)
				if who != originUser && who != originApp {
					log.Printf("unmark: %s (%s) went to work on %s: the mark stays", a.DisplayName(), a.ID, why)
					return
				}
				s.autoUnmark(a.ID, a.Name, m, at)
				return
			}
		}
		if time.Now().After(deadline) {
			log.Printf("unmark: %s (%s) went to work with no new input in its session: the mark stays", a.DisplayName(), a.ID)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(s.unmark.poll):
		}
	}
}

// inputBy says who made in, given to agent a: an origin of typed.go, and
// what it was for the log.
func (s *Server) inputBy(a herdr.AgentInfo, in *transcript.Input) (string, string) {
	if in.Source != transcript.InputPrompt {
		return in.Source, "its harness's own input (" + in.Source + ")"
	}
	if in.Origin != "" && in.Origin != originUser {
		// The host that owns the session typed it.
		return in.Origin, "a prompt its host typed (" + in.Origin + ")"
	}
	if r, ok := s.typed.match(a.ID, in.Text, in.Time); ok {
		return r.Origin, "a prompt the hub typed (" + r.Origin + ")"
	}
	return originUser, "the user's prompt"
}

// inputOf reads the newest input of a's session (nil when it cannot be
// read). Tests replace it with s.input.
func (s *Server) inputOf(ctx context.Context, a herdr.AgentInfo) *transcript.Input {
	if s.input != nil {
		return s.input(ctx, a)
	}
	if a.Host == "" || a.Host == s.fleet.LocalName() {
		if s.manager == nil {
			return nil
		}
		local := s.resolveAgent(a.PaneID)
		if local == nil {
			return nil
		}
		path, err := transcript.SessionPath(*local, s.manager.Agents())
		if err != nil {
			return nil
		}
		return s.localInput(*local, path)
	}
	if l := s.fleet.FetchLatest(ctx, a.Host, a.PaneID); l != nil {
		return l.Input
	}
	return nil
}

// localInput reads the newest input of the session at path, its origin
// from this host's typed record.
func (s *Server) localInput(a herdr.AgentInfo, path string) *transcript.Input {
	in, err := transcript.LastInputOf(path)
	if err != nil || in == nil {
		return nil
	}
	if in.Source == transcript.InputPrompt {
		in.Origin = originUser
		if r, ok := s.typed.match(a.ID, in.Text, in.Time); ok {
			in.Origin = r.Origin
		}
	}
	return in
}

// autoUnmark takes off the mark m (only that one: a mark made since stays)
// because the user talked to the agent at at.
func (s *Server) autoUnmark(agentID, name string, m ledger.Mark, at time.Time) bool {
	if s.ledger == nil {
		return false
	}
	reason := "unmarked: you chatted with it at " + at.Local().Format("15:04")
	ok, err := s.ledger.ClearMarkFor(agentID, m.At, ledger.Unmark{Name: name, By: "hub", Reason: reason, At: at.UTC()})
	if err != nil {
		log.Printf("unmark: %s: %v", agentID, err)
		return false
	}
	if ok {
		log.Printf("unmark: %s (%s) %s (it was marked by %s: %s)", orDefault(name, agentID), agentID, reason, orDefault(m.By, "someone"), m.Reason)
		s.Changed(state.ChangedLedger)
	}
	return ok
}

// unmarkOnUserChat takes the mark off the target of a prompt the user sends
// (POST .../agents/{target}/prompt) once it went through: the hub knows the
// user wrote it.
func (s *Server) unmarkOnUserChat(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		if s.ledger == nil || c.agent() || c.tagged {
			next(w, r)
			return
		}
		sw := &statusWriter{ResponseWriter: w}
		next(sw, r)
		if sw.status != 0 && sw.status/100 != 2 {
			return
		}
		now := time.Now()
		for _, a := range s.targetAgents(s.hostOf(r), r.PathValue("target")) {
			if m, ok := s.markOf(a.ID); ok {
				s.autoUnmark(a.ID, a.Name, m, now)
			}
		}
	}
}

// typedForPeer puts an agent's prompt to an agent on another host in the
// hub's typed record, as the pane gets it (after labelAgentPrompt), so the
// check above does not take it for the user's. The host that owns a pane
// records what is typed there itself; this is for one the hub forwards.
func (s *Server) typedForPeer(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		if s.ledger != nil && (c.agent() || c.tagged) && r.PathValue("host") != s.fleet.LocalName() {
			id := state.QualifiedID(s.hostOf(r), r.PathValue("target")) // a pane id the hub does not list yet
			if targets := s.targetAgents(s.hostOf(r), r.PathValue("target")); len(targets) == 1 {
				id = targets[0].ID
			}
			if text := peekPromptText(w, r); text != "" {
				s.typed.record(originAgent, oneLine(s.by(r, ""), 100), id, text)
			}
		}
		next(w, r)
	}
}

// peekPromptText reads a prompt request's text and puts the body back.
func peekPromptText(w http.ResponseWriter, r *http.Request) string {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	var b struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &b)
	return b.Text
}
