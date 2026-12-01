package server

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jhjaggars/comebye/internal/goose"
	"github.com/jhjaggars/comebye/internal/herdr"
	"github.com/jhjaggars/comebye/internal/opencode"
)

// goose agents. herdr 0.9.5 neither starts goose (agent.start refuses the
// kind) nor recognises it in a pane, so comebye does both: startGoose types
// goose's command into the pane's shell and reports the pane as a goose
// agent (pane.report_agent), and the watch (RunGooseWatch) reads each goose
// pane's screen about once a second and reports its state as it changes.
// herdr then lists, names, reads and waits on it like any agent; prompts and
// keys go through the pane (herdr.Client's reported-agent fallback).

const (
	// gooseWatchEvery is how often goose panes' screens are read.
	gooseWatchEvery = time.Second
	// gooseFindEvery is how often panes with no agent are looked at for a
	// goose started by hand.
	gooseFindEvery = 5 * time.Second
	// gooseGrace is how long a goose that was just sent a prompt counts as
	// working although its screen still looks idle: right after Enter the
	// echoed prompt sits in the box until goose draws its spinner.
	gooseGrace = 3 * time.Second
	// gooseIdleReads is how many reads in a row must look idle before a
	// working goose is reported idle (a tool's output can briefly end
	// just under the box).
	gooseIdleReads = 2
)

// gooseTrack is what the watch knows of one goose pane.
type gooseTrack struct {
	name     string // the agent's name, given again if herdr drops it
	reported herdr.AgentStatus
	idleRun  int       // consecutive idle reads
	grace    time.Time // working until then, whatever the screen says
	resume   []string  // the command that resumes its session
	session  string    // its goose session id, once found
	looked   time.Time // when the session was last looked for
	synced   time.Time // when its mirror was last refreshed by the watch
	meter    goose.Meter
}

type gooseWatch struct {
	mu     sync.Mutex
	seq    uint64
	panes  map[string]*gooseTrack
	lastFF time.Time // last look for goose started by hand
}

// nextSeq orders comebye's reports: herdr drops one older than the last it
// took, so it starts from the clock and only grows, across restarts too.
func (g *gooseWatch) nextSeq() uint64 {
	g.mu.Lock()
	defer g.mu.Unlock()
	if now := uint64(time.Now().UnixMilli()); now > g.seq {
		g.seq = now
	} else {
		g.seq++
	}
	return g.seq
}

func (g *gooseWatch) track(pane string) *gooseTrack {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.panes == nil {
		g.panes = map[string]*gooseTrack{}
	}
	t := g.panes[pane]
	if t == nil {
		t = &gooseTrack{}
		g.panes[pane] = t
	}
	return t
}

// noteInput marks a goose pane as working for a moment: a prompt was just
// typed into it (herdr.Client.OnReportedInput).
func (s *Server) noteGooseInput(pane string) {
	t := s.goose.track(pane)
	s.goose.mu.Lock()
	t.grace = time.Now().Add(gooseGrace)
	t.idleRun = 0
	changed := t.reported != herdr.StatusWorking
	name := t.name
	s.goose.mu.Unlock()
	if changed {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.reportGoose(ctx, pane, name, herdr.StatusWorking)
	}
}

// reportGoose tells herdr the goose in pane is in state st.
func (s *Server) reportGoose(ctx context.Context, pane, name string, st herdr.AgentStatus) error {
	t := s.goose.track(pane)
	s.goose.mu.Lock()
	resume := t.resume
	s.goose.mu.Unlock()
	if err := s.client.ReportAgent(ctx, pane, goose.Kind, st, s.goose.nextSeq(), resume); err != nil {
		return err
	}
	s.goose.mu.Lock()
	t.reported = st
	if name != "" {
		t.name = name
	}
	s.goose.mu.Unlock()
	return nil
}

// gooseNext decides the state to report from a screen's: a fresh prompt's
// grace and a run of idle reads hold a working goose working. It updates t
// (under the watch's lock) and returns "" when nothing is to be reported.
func gooseNext(t *gooseTrack, screen goose.Status, now time.Time) herdr.AgentStatus {
	var st herdr.AgentStatus
	switch screen {
	case goose.Blocked:
		st = herdr.StatusBlocked
	case goose.Working:
		st = herdr.StatusWorking
	case goose.Idle:
		st = herdr.StatusIdle
	default:
		// goose runs in the pane (herdr lists it) and the screen is neither
		// its box nor a dialog: it is working, though a long tool output
		// can scroll the meter and every other mark off the screen.
		st = herdr.StatusWorking
	}
	if st == herdr.StatusIdle {
		t.idleRun++
		if now.Before(t.grace) || (t.reported == herdr.StatusWorking && t.idleRun < gooseIdleReads) {
			st = herdr.StatusWorking
		}
	} else {
		t.idleRun = 0
	}
	if st == t.reported {
		return ""
	}
	return st
}

// gooseScreen reads a goose pane's visible screen, and keeps its context
// meter for the context chip.
func (s *Server) gooseScreen(ctx context.Context, pane string) (goose.Status, error) {
	r, err := s.client.ReadPane(ctx, pane, "visible", 0)
	if err != nil {
		return goose.Unknown, err
	}
	if m, ok := goose.ReadMeter(r.Text); ok {
		t := s.goose.track(pane)
		s.goose.mu.Lock()
		t.meter = m
		s.goose.mu.Unlock()
	}
	return goose.Classify(r.Text), nil
}

// gooseCommand is the shell line that runs argv: each word quoted for a
// POSIX shell or fish.
func gooseCommand(argv []string) string {
	q := make([]string, len(argv))
	for i, a := range argv {
		if a != "" && strings.Trim(a, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-+=:@") == "" {
			q[i] = a
		} else {
			q[i] = "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
		}
	}
	return strings.Join(q, " ")
}

// startGoose starts goose in pane (at its shell prompt) as agent name: args
// are launch flags (--model ...) or a resume (-r --session-id ID ...). It
// returns once goose is at its input box or at a dialog, as startAgent does
// for herdr's kinds.
func (s *Server) startGoose(ctx context.Context, name, pane string, args ...string) (herdr.AgentInfo, error) {
	bin := lookExec(goose.Kind)
	if bin == "" {
		return herdr.AgentInfo{}, &herdr.Error{Code: "agent_not_installed", Message: "goose is not installed on this host"}
	}
	argv := goose.Argv(goose.SessionName(name, time.Now()), args)
	resume := []string{"goose", "session", "-r"}
	if i := indexOf(argv, "--session-id"); i > 0 {
		resume = append(resume, "--session-id", argv[i+1])
	} else if i := indexOf(argv, "-n"); i > 0 {
		resume = append(resume, "-n", argv[i+1])
	}
	argv[0] = bin

	// The pane must be at its shell prompt: a new workspace's shell may
	// still be starting, and typing over a running program would feed it
	// the command.
	deadline := time.Now().Add(10 * time.Second)
	for {
		pi, err := s.client.ProcessInfo(ctx, pane)
		if err == nil && atShell(pi) {
			break
		}
		if time.Now().After(deadline) {
			if err == nil {
				err = &herdr.Error{Code: "agent_pane_busy", Message: "pane " + pane + " is not at a shell prompt"}
			}
			return herdr.AgentInfo{}, err
		}
		if err := sleepCtx(ctx, 300*time.Millisecond); err != nil {
			return herdr.AgentInfo{}, err
		}
	}
	if err := s.client.SendText(ctx, pane, gooseCommand(argv)); err != nil {
		return herdr.AgentInfo{}, err
	}
	if err := s.client.PaneKeys(ctx, pane, []string{"enter"}); err != nil {
		return herdr.AgentInfo{}, err
	}
	if ps := s.parkStore(); ps != nil {
		ps.NoteLaunch(name, goose.Kind, args, time.Now()) // so a park can resume it the same way
	}
	// Wait for goose to be the pane's program, then claim the pane for it.
	for {
		pi, err := s.client.ProcessInfo(ctx, pane)
		if err == nil {
			if _, ok := pi.Find(goose.Kind); ok {
				break
			}
		}
		if time.Now().After(deadline.Add(10 * time.Second)) {
			return herdr.AgentInfo{}, fmt.Errorf("goose did not start in pane %s", pane)
		}
		if err := sleepCtx(ctx, 300*time.Millisecond); err != nil {
			return herdr.AgentInfo{}, err
		}
	}
	t := s.goose.track(pane)
	s.goose.mu.Lock()
	t.resume, t.name, t.reported, t.idleRun = resume, name, "", 0
	s.goose.mu.Unlock()
	if err := s.reportGoose(ctx, pane, name, herdr.StatusWorking); err != nil {
		return herdr.AgentInfo{}, err
	}
	if err := s.client.RenameAgent(ctx, pane, name); err != nil {
		return herdr.AgentInfo{}, err
	}
	// Ready: the input box, or a dialog (goose's first-run question) that
	// the user answers in the app while the brief waits in the queue.
	waitCtx, cancel := context.WithTimeout(ctx, s.agentReadyWait)
	defer cancel()
	for {
		st, err := s.gooseScreen(waitCtx, pane)
		if err == nil && (st == goose.Idle || st == goose.Blocked) {
			hs := herdr.StatusIdle
			if st == goose.Blocked {
				hs = herdr.StatusBlocked
			}
			if err := s.reportGoose(ctx, pane, name, hs); err != nil {
				return herdr.AgentInfo{}, err
			}
			return s.client.GetAgent(ctx, name)
		}
		if err := sleepCtx(waitCtx, s.agentReadyPoll); err != nil {
			return herdr.AgentInfo{}, fmt.Errorf("goose %s did not reach its input box within %s", name, s.agentReadyWait)
		}
	}
}

func indexOf(xs []string, x string) int {
	for i, v := range xs {
		if v == x && i+1 < len(xs) {
			return i
		}
	}
	return -1
}

// atShell reports whether a pane's foreground is its own shell.
func atShell(pi herdr.ProcessInfo) bool {
	if pi.ShellPID == 0 {
		return false
	}
	for _, p := range pi.Processes {
		if p.PID != pi.ShellPID {
			return false
		}
	}
	return true
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// RunGooseWatch keeps herdr's view of every goose on this host current
// until ctx ends: it reads each goose pane's screen and reports its state
// when it changes, and now and then claims a goose started by hand.
func (s *Server) RunGooseWatch(ctx context.Context) {
	for {
		if err := sleepCtx(ctx, gooseWatchEvery); err != nil {
			return
		}
		s.gooseWatchOnce(ctx)
	}
}

var gooseLogged sync.Map

func logGooseOnce(key string, err error) {
	if _, dup := gooseLogged.LoadOrStore(key+err.Error(), true); !dup {
		log.Printf("goose watch %s: %v", key, err)
	}
}

func (s *Server) gooseWatchOnce(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	agents, err := s.client.ListAgents(ctx)
	if err != nil {
		return
	}
	live := map[string]bool{}
	for _, a := range agents {
		if a.Agent != goose.Kind {
			continue
		}
		live[a.PaneID] = true
		screen, err := s.gooseScreen(ctx, a.PaneID)
		if err != nil {
			logGooseOnce(a.PaneID, err)
			continue
		}
		t := s.goose.track(a.PaneID)
		s.goose.mu.Lock()
		if t.reported == "" {
			t.reported = a.Status // after a restart of comebye: herdr's is the last report
		}
		st := gooseNext(t, screen, time.Now())
		name := t.name
		s.goose.mu.Unlock()
		if st != "" {
			if err := s.reportGoose(ctx, a.PaneID, a.Name, st); err != nil {
				logGooseOnce(a.PaneID, err)
			}
		}
		s.gooseKeepSession(ctx, a, t)
		if a.Name == "" && name != "" {
			// herdr drops a reported agent's name with its report (goose
			// restarted in the pane): give it back.
			_ = s.client.RenameAgent(ctx, a.PaneID, name)
		}
	}
	s.goose.mu.Lock()
	for p := range s.goose.panes {
		if !live[p] && s.goose.panes[p].reported != "" {
			delete(s.goose.panes, p) // goose exited: herdr dropped it
		}
	}
	find := time.Since(s.goose.lastFF) >= gooseFindEvery
	if find {
		s.goose.lastFF = time.Now()
	}
	s.goose.mu.Unlock()
	if find {
		s.findGoose(ctx, live)
	}
}

// findGoose claims a goose the user started by hand in a pane herdr sees no
// agent in.
func (s *Server) findGoose(ctx context.Context, live map[string]bool) {
	panes, err := s.client.ListPanes(ctx, "")
	if err != nil {
		return
	}
	for _, p := range panes {
		if p.Agent != "" || live[p.PaneID] {
			continue
		}
		pi, err := s.client.ProcessInfo(ctx, p.PaneID)
		if err != nil {
			continue
		}
		pr, ok := pi.Find(goose.Kind)
		if !ok {
			continue
		}
		name, id, _, ok := goose.FromArgv(pr.Argv)
		if !ok {
			continue // goose run, goose configure, ...: not an agent session
		}
		t := s.goose.track(p.PaneID)
		s.goose.mu.Lock()
		t.reported, t.idleRun = "", 0
		switch {
		case id != "":
			t.resume = []string{"goose", "session", "-r", "--session-id", id}
		case name != "":
			t.resume = []string{"goose", "session", "-r", "-n", name}
		}
		s.goose.mu.Unlock()
		if err := s.reportGoose(ctx, p.PaneID, "", herdr.StatusWorking); err != nil && !errors.Is(err, context.Canceled) {
			logGooseOnce(p.PaneID, err)
		}
	}
}

// gooseSession is the goose session of agent a, read from its command line:
// the id it resumes, or the newest session of the name it was started with
// in its directory.
func (s *Server) gooseSession(ctx context.Context, a herdr.AgentInfo) (goose.Session, error) {
	pi, err := s.client.ProcessInfo(ctx, a.PaneID)
	if err != nil {
		return goose.Session{}, fmt.Errorf("goose's command line could not be read: %v", err)
	}
	pr, ok := pi.Find(goose.Kind)
	if !ok {
		return goose.Session{}, errors.New("goose is not running in the agent's pane")
	}
	name, id, _, ok := goose.FromArgv(pr.Argv)
	if !ok || (name == "" && id == "") {
		return goose.Session{}, errors.New("goose was started without a session name, so its session cannot be told apart")
	}
	lctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	rows, err := goose.ListSessions(lctx, lookExec(goose.Kind))
	if err != nil {
		return goose.Session{}, err
	}
	dir := pr.CWD
	if dir == "" {
		dir = a.CWD
	}
	if sess, ok := goose.FindSession(rows, name, id, dir); ok {
		return sess, nil
	}
	if sess, ok := goose.FindSession(rows, name, id, ""); ok {
		return sess, nil
	}
	return goose.Session{}, errors.New("goose lists no session " + name + id)
}

const (
	// gooseLookEvery paces looking up the session of a goose whose session
	// is not known yet (it costs a goose process).
	gooseLookEvery = 15 * time.Second
	// gooseSyncEvery is how often the watch refreshes a goose's mirror.
	gooseSyncEvery = time.Minute
)

// gooseKeepSession finds the session of the goose agent a once, and keeps its
// mirror fresh.
func (s *Server) gooseKeepSession(ctx context.Context, a herdr.AgentInfo, t *gooseTrack) {
	s.goose.mu.Lock()
	id, look := t.session, t.session == "" && time.Since(t.looked) >= gooseLookEvery
	sync := id != "" && time.Since(t.synced) >= gooseSyncEvery
	if look {
		t.looked = time.Now()
	}
	if sync {
		t.synced = time.Now()
	}
	s.goose.mu.Unlock()
	if look {
		sess, err := s.gooseSession(ctx, a)
		if err != nil {
			logGooseOnce(a.PaneID+" session", err)
			return
		}
		s.goose.mu.Lock()
		t.session, t.synced = sess.ID, time.Now()
		s.goose.mu.Unlock()
		id, sync = sess.ID, true
		if s.manager != nil {
			s.manager.Refresh() // stamp the session on the agent
		}
	}
	if sync {
		a.AgentSession = gooseSessionInfo(id)
		s.syncGoose(ctx, a, false)
	}
}

func gooseSessionInfo(id string) *herdr.AgentSessionInfo {
	return &herdr.AgentSessionInfo{Source: herdr.ReportSource, Agent: goose.Kind, Kind: "id", Value: id}
}

// annotateGoose stamps their session on goose agents: herdr knows none for an
// agent it did not start, and the transcript, archive and park read it there.
func (s *Server) annotateGoose(agents []herdr.AgentInfo) {
	s.goose.mu.Lock()
	defer s.goose.mu.Unlock()
	for i := range agents {
		a := &agents[i]
		if a.Agent != goose.Kind || a.AgentSession != nil {
			continue
		}
		if t := s.goose.panes[a.PaneID]; t != nil && t.session != "" {
			a.AgentSession = gooseSessionInfo(t.session)
		}
	}
}

// gooseWindow is the context window goose's own meter shows for the agent in
// pane, 0 when unknown.
func (s *Server) gooseWindow(pane string) int {
	s.goose.mu.Lock()
	defer s.goose.mu.Unlock()
	if t := s.goose.panes[pane]; t != nil {
		return t.meter.Window
	}
	return 0
}

var (
	gooseMirrorOnce sync.Once
	gooseMirrorM    *opencode.Mirror
)

// gooseMirror is this host's mirror of goose sessions (opencode.Mirror with
// goose's export and converter).
func (s *Server) gooseMirror() *opencode.Mirror {
	gooseMirrorOnce.Do(func() {
		dir := s.cfg.GooseDir
		if dir == "" {
			dir = goose.DefaultDir()
		}
		gooseMirrorM = &opencode.Mirror{Dir: dir, Convert: goose.Convert, Valid: goose.ValidID,
			Export: func(ctx context.Context, id string) ([]byte, error) {
				return goose.Export(ctx, lookExec(goose.Kind), id)
			}}
	})
	return gooseMirrorM
}

// syncGoose refreshes the mirror of a's session (a goose agent on this host
// whose session is known), at once when force is set.
func (s *Server) syncGoose(ctx context.Context, a herdr.AgentInfo, force bool) {
	if a.Agent != goose.Kind || a.AgentSession == nil || !goose.ValidID(a.AgentSession.Value) {
		return
	}
	id := a.AgentSession.Value
	m := s.gooseMirror()
	if force {
		m.Forget(id)
	}
	ctx, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	if _, err := m.Sync(ctx, id); err != nil {
		logGooseOnce(id+" mirror", err)
	}
}
