package biz

import (
	"context"
	"log/slog"
	"time"
)

// SessionSweeper marks long-running active sessions as stale (FR-015). It runs
// as a background ticker under the app lifecycle.
type SessionSweeper struct {
	sessions SessionRepo
	machines MachineRepo
	events   *EventRecorder
	timeout  time.Duration
	interval time.Duration
	log      *slog.Logger
	// installTimeout bounds a Flatcar install from its first Ignition fetch
	// (R14); verifyTimeout bounds first-boot verification (R12).
	installTimeout time.Duration
	verifyTimeout  time.Duration
}

// Defaults for the Flatcar clocks, mirroring the config defaults.
const (
	defaultInstallTimeout = 90 * time.Minute
	defaultVerifyTimeout  = 30 * time.Minute
)

func NewSessionSweeper(sessions SessionRepo, machines MachineRepo, events *EventRecorder, timeout time.Duration, log *slog.Logger) *SessionSweeper {
	interval := max(timeout/4, time.Minute)
	return &SessionSweeper{
		sessions: sessions, machines: machines, events: events,
		timeout: timeout, interval: interval, log: log,
		installTimeout: defaultInstallTimeout, verifyTimeout: defaultVerifyTimeout,
	}
}

// WithFlatcarTimeouts sets the install and verify timeouts (zero keeps the
// default) and tightens the sweep interval to match.
func (s *SessionSweeper) WithFlatcarTimeouts(install, verify time.Duration) *SessionSweeper {
	if install > 0 {
		s.installTimeout = install
	}
	if verify > 0 {
		s.verifyTimeout = verify
	}
	s.interval = max(min(s.timeout, s.installTimeout, s.verifyTimeout)/4, time.Minute)
	return s
}

// Run sweeps until ctx is cancelled.
func (s *SessionSweeper) Run(ctx context.Context) error {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			s.sweep(ctx)
		}
	}
}

// SweepOnce runs a single sweep (used by tests and on-demand callers).
func (s *SessionSweeper) SweepOnce(ctx context.Context) { s.sweep(ctx) }

// sweepPass is one timeout rule: which sessions it selects and how they end.
type sweepPass struct {
	list    func(context.Context, time.Time) ([]*Session, error)
	timeout time.Duration
	state   SessionState
	phase   Phase
	reason  string
}

// sweep ends sessions that outlived their clock, failing their machines:
// never-started sessions go stale (001 behaviour); a Flatcar install that
// started but never reported, or a host that never verified, fails (R12, R14).
func (s *SessionSweeper) sweep(ctx context.Context) {
	passes := []sweepPass{
		{s.sessions.ListActiveOlderThan, s.timeout, SessionStale, PhaseSessionStale, "stale timeout"},
		{s.sessions.ListInstallingOlderThan, s.installTimeout, SessionFailed, PhaseSessionFailed, "install_timeout"},
		{s.sessions.ListVerifyingOlderThan, s.verifyTimeout, SessionFailed, PhaseSessionFailed, "verify_timeout"},
	}
	for _, p := range passes {
		sessions, err := p.list(ctx, time.Now().Add(-p.timeout))
		if err != nil {
			s.log.Error("sweep: list sessions failed", "err", err, "reason", p.reason)
			continue
		}
		for _, sess := range sessions {
			s.expire(ctx, sess, p)
		}
	}
}

func (s *SessionSweeper) expire(ctx context.Context, sess *Session, p sweepPass) {
	evidence := map[string]any{"reason": p.reason, "timeout": p.timeout.String()}
	if err := s.sessions.Finish(ctx, sess.ID, p.state, string(p.phase), evidence); err != nil {
		s.log.Error("sweep: finish session failed", "err", err, "session", sess.ID)
		return
	}
	m, err := s.machines.GetByID(ctx, sess.MachineID)
	if err != nil {
		return
	}
	failed := StateFailed
	if _, err := s.machines.Update(ctx, m.ID, MachineUpdate{State: &failed}); err != nil {
		s.log.Error("sweep: mark machine failed", "err", err, "machine", m.ID)
	}
	s.events.Record(ctx, Event{
		SessionID: sess.ID, MachineMAC: m.MAC, Phase: p.phase, Outcome: OutcomeError, Detail: evidence,
	})
	s.log.Warn("session expired", "session", sess.ID, "machine", m.Name, "reason", p.reason)
}
