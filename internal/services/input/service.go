package input

import (
	"context"
	"encoding/json"
	"fmt"

	"log/slog"
	"sync"
	"time"

	"github.com/monitoring-agent/agent/internal/config"
	"github.com/monitoring-agent/agent/internal/database"
	"github.com/monitoring-agent/agent/internal/idleprompt"
	"github.com/monitoring-agent/agent/internal/models"
	"github.com/monitoring-agent/agent/internal/services"
)

type InputService struct {
	mu            sync.RWMutex
	db            *database.DatabaseManager
	cfg           config.InputTrackerConfig
	log           *slog.Logger
	state         string
	cancel        context.CancelFunc

	tracker       *NativeInputTracker
	presence      *presenceTracker
	intervalStart time.Time

	// Current accumulators
	accumKeypresses int64
	accumClicks     int64
	accumDistance   float64
	lastIdleTime    int64

	// Screenshot accumulators (accumulates across flushes until consumed by TakeScreenshot)
	ssKeypresses int64
	ssClicks     int64

	// "Are you still working?" (see presenceTracker). The server's policy says
	// whether and when to ask; it only counts while fresh.
	promptPolicy   promptSettings
	promptPolicyAt time.Time
	showPrompt     func(context.Context, idleprompt.Options) <-chan idleprompt.Event
	promptEvents   chan promptEvent
	promptCancel   context.CancelFunc
	promptSeq      int
	promptFailLog  time.Time

	// The open locked/away period as last saved for a restart ("" = none).
	savedPresence string
}

// promptEvent is something that happened to prompt number seq.
type promptEvent struct {
	seq int
	ev  idleprompt.Event
}

const (
	// promptPolicyMaxAge: without a policy this recent (the server is out of
	// reach) the agent does not ask, since working hours may have ended.
	promptPolicyMaxAge = 2 * time.Minute

	// presenceStateKey keeps the open locked/away period across restarts.
	presenceStateKey = "presence.open"
)

func NewInputService(db *database.DatabaseManager, cfg config.InputTrackerConfig, log *slog.Logger) *InputService {
	tracker := newNativeInputTracker()
	// Trackers that can fail in a way the user should hear about (Linux,
	// without its input counter service) log through the agent's logger.
	if t, ok := any(tracker).(interface{ setLogger(*slog.Logger) }); ok && log != nil {
		t.setLogger(log)
	}
	return &InputService{
		db:           db,
		cfg:          cfg,
		log:          log,
		state:        services.StateStopped,
		tracker:      tracker,
		showPrompt:   idleprompt.Show,
		promptEvents: make(chan promptEvent, 8),
	}
}

// SetPromptPolicy passes on the server's word on "Are you still working?":
// whether to ask now (false outside working hours and in breaks), after how
// long without input, and how long the user has to answer.
func (s *InputService) SetPromptPolicy(enabled bool, after, respond time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if after <= 0 || respond <= 0 {
		enabled = false
	}
	s.promptPolicy = promptSettings{Enabled: enabled, After: after, Respond: respond}
	s.promptPolicyAt = time.Now()
}

// currentPromptLocked is the prompt policy to apply now. How fresh it is goes
// by the wall clock, not by the observation time.
func (s *InputService) currentPromptLocked() promptSettings {
	if s.promptPolicyAt.IsZero() || time.Since(s.promptPolicyAt) > promptPolicyMaxAge {
		return promptSettings{}
	}
	return s.promptPolicy
}

func (s *InputService) Name() string {
	return "input"
}

func (s *InputService) Start(ctx context.Context) error {
	s.mu.Lock()
	if s.state == services.StateRunning {
		s.mu.Unlock()
		return nil
	}
	s.state = services.StateStarting
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.state = services.StateRunning

	s.intervalStart = time.Now()
	s.presence = newPresenceTracker(IdleThreshold, time.Now().Round(0))
	s.resumePresenceLocked(runCtx)
	s.accumKeypresses = 0
	s.accumClicks = 0
	s.accumDistance = 0
	s.lastIdleTime = 0
	s.ssKeypresses = 0
	s.ssClicks = 0

	s.mu.Unlock()

	s.log.Info("InputTracker service starting", "poll_interval_sec", s.cfg.PollIntervalSec)
	go s.runLoop(runCtx)
	return nil
}

func (s *InputService) Stop(ctx context.Context) error {
	s.mu.Lock()
	if s.state == services.StateStopped {
		s.mu.Unlock()
		return nil
	}
	s.state = services.StateStopping
	if s.cancel != nil {
		s.cancel()
		s.cancel = nil
	}

	s.flushIntervalLocked(ctx)
	s.endPromptLocked()
	if s.presence != nil {
		// Saved first: closing reports a locked/away period as still open,
		// and the next start picks it up again.
		s.savePresenceLocked(ctx)
		s.enqueuePeriodsLocked(ctx, s.presence.close(time.Now().Round(0)))
	}

	s.state = services.StateStopped
	s.mu.Unlock()

	s.log.Info("InputTracker service stopped")
	return nil
}

func (s *InputService) Restart(ctx context.Context) error {
	if err := s.Stop(ctx); err != nil {
		return err
	}
	return s.Start(ctx)
}

func (s *InputService) GetCurrentInputMetrics() models.InputActivity {
	s.mu.RLock()
	defer s.mu.RUnlock()

	now := time.Now()
	return models.InputActivity{
		KeyboardCount: s.accumKeypresses,
		MouseClicks:   s.accumClicks,
		MouseMoveDist: s.accumDistance,
		IdleTimeSec:   s.lastIdleTime,
		IntervalStart: s.intervalStart,
		IntervalEnd:   now,
	}
}

func (s *InputService) GetAndResetScreenshotMetrics() (int64, int64) {
	s.mu.Lock()
	defer s.mu.Unlock()

	keys := s.ssKeypresses
	clicks := s.ssClicks
	s.ssKeypresses = 0
	s.ssClicks = 0
	return keys, clicks
}

func (s *InputService) Status() models.ServiceStatus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return models.ServiceStatus{
		Name:      s.Name(),
		State:     s.state,
		Message:   fmt.Sprintf("Input tracker running: %d keys, %d clicks, %ds idle", s.accumKeypresses, s.accumClicks, s.lastIdleTime),
		LastCheck: time.Now(),
	}
}

func (s *InputService) Health() models.HealthReport {
	s.mu.RLock()
	defer s.mu.RUnlock()
	isHealthy := s.state == services.StateRunning || s.state == services.StateStopped
	return models.HealthReport{
		IsHealthy: isHealthy,
		Details: map[string]string{
			"state":         s.state,
			"idle_time_sec": fmt.Sprintf("%d", s.lastIdleTime),
		},
	}
}

func (s *InputService) runLoop(ctx context.Context) {
	sampleTicker := time.NewTicker(100 * time.Millisecond)
	defer sampleTicker.Stop()

	flushIntervalSec := s.cfg.PollIntervalSec
	if flushIntervalSec <= 0 {
		flushIntervalSec = 10
	}
	flushTicker := time.NewTicker(time.Duration(flushIntervalSec) * time.Second)
	defer flushTicker.Stop()

	presenceTicker := time.NewTicker(presenceTick)
	defer presenceTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-sampleTicker.C:
			s.sampleInput()
		case <-flushTicker.C:
			s.mu.Lock()
			s.flushIntervalLocked(ctx)
			s.mu.Unlock()
		case <-presenceTicker.C:
			// Asked before taking the lock: on Linux/macOS this may spawn a process.
			locked := isScreenLocked()
			s.mu.Lock()
			s.observePresenceLocked(ctx, time.Now().Round(0), locked)
			s.syncPromptLocked(ctx)
			s.mu.Unlock()
		case pe := <-s.promptEvents:
			s.mu.Lock()
			s.handlePromptEventLocked(ctx, pe)
			s.syncPromptLocked(ctx)
			s.mu.Unlock()
		}
	}
}

// observePresenceLocked feeds the idle/locked tracker and queues whatever
// periods it reports for sync to the cloud.
func (s *InputService) observePresenceLocked(ctx context.Context, now time.Time, locked bool) {
	if s.state != services.StateRunning || s.presence == nil {
		return
	}
	s.presence.setPrompt(s.currentPromptLocked())
	s.enqueuePeriodsLocked(ctx, s.presence.observe(now, locked))
	if at, away, ok := s.presence.tookReturn(); ok {
		s.log.Info("User is back", "at", at.Format(time.RFC3339), "away_for", away.Round(time.Second).String())
	}
	s.savePresenceLocked(ctx)
}

// syncPromptLocked puts the "Are you still working?" prompt on screen, or
// takes it away, as the tracker wants.
func (s *InputService) syncPromptLocked(ctx context.Context) {
	if s.presence == nil || s.state != services.StateRunning {
		s.endPromptLocked()
		return
	}
	want, since := s.presence.wantsPrompt()
	switch {
	case want && s.promptCancel == nil:
		s.promptSeq++
		seq := s.promptSeq
		promptCtx, cancel := context.WithCancel(ctx)
		s.promptCancel = cancel
		events := s.showPrompt(promptCtx, idleprompt.Options{Since: since, Respond: s.presence.prompt.Respond})
		s.log.Info("Asking whether the user is still working", "no_input_since", since.Format(time.RFC3339))
		go func() {
			for ev := range events {
				select {
				case s.promptEvents <- promptEvent{seq: seq, ev: ev}:
				case <-ctx.Done():
					return
				}
			}
		}()
	case !want && s.promptCancel != nil:
		s.endPromptLocked()
	}
}

// handlePromptEventLocked applies what the user did with the prompt.
func (s *InputService) handlePromptEventLocked(ctx context.Context, pe promptEvent) {
	if s.presence == nil || pe.seq != s.promptSeq || s.promptCancel == nil {
		return // a prompt already taken away
	}
	at := pe.ev.At
	if at.IsZero() {
		at = time.Now().Round(0)
	}

	switch pe.ev.Kind {
	case idleprompt.Shown:
		s.presence.promptShown(at)
		return
	case idleprompt.Working, idleprompt.Dismissed:
		s.presence.answerWorking(at)
	case idleprompt.Away:
		s.enqueuePeriodsLocked(ctx, s.presence.answerAway(at))
	case idleprompt.Failed:
		s.presence.promptFailed()
		// Once an hour is enough to say why (zenity missing, say).
		if time.Since(s.promptFailLog) > time.Hour {
			s.promptFailLog = time.Now()
			s.log.Warn("Could not show the activity check; idle time is counted as idle", "error", pe.ev.Err)
		}
	}
	if pe.ev.Kind != idleprompt.Failed {
		s.log.Info("Activity check answered", "answer", pe.ev.Kind.String())
	}
	s.endPromptLocked()
	s.savePresenceLocked(ctx)
}

// endPromptLocked takes the prompt off screen, if it is there.
func (s *InputService) endPromptLocked() {
	if s.promptCancel != nil {
		s.promptCancel()
		s.promptCancel = nil
	}
}

// resumePresenceLocked picks up the locked/away period the agent was in when
// it last stopped, so the user's return closes it (see presenceTracker.resume).
func (s *InputService) resumePresenceLocked(ctx context.Context) {
	s.savedPresence = ""
	if s.db == nil {
		return
	}
	raw, err := s.db.GetState(ctx, presenceStateKey)
	if err != nil || raw == "" {
		return
	}
	var st openPresence
	if json.Unmarshal([]byte(raw), &st) == nil && s.presence.resume(st, time.Now().Round(0)) {
		s.savedPresence = raw
		s.log.Info("Resumed an open period from before the restart", "name", st.Name, "since", st.Start.Format(time.RFC3339))
		return
	}
	_ = s.db.SetState(ctx, presenceStateKey, "")
}

// savePresenceLocked keeps the open locked/away period for a restart.
func (s *InputService) savePresenceLocked(ctx context.Context) {
	if s.db == nil || s.presence == nil {
		return
	}
	value := ""
	if open := s.presence.openPeriod(); open != nil {
		if b, err := json.Marshal(open); err == nil {
			value = string(b)
		}
	}
	if value == s.savedPresence {
		return
	}
	if err := s.db.SetState(ctx, presenceStateKey, value); err != nil {
		s.log.Warn("Failed to save the open away/locked period", "error", err)
		return
	}
	s.savedPresence = value
}

func (s *InputService) enqueuePeriodsLocked(ctx context.Context, periods []models.IdlePeriod) {
	if s.db == nil {
		return
	}
	for _, period := range periods {
		payload, err := json.Marshal(period)
		if err != nil {
			continue
		}
		_, err = s.db.InsertQueue(ctx, &models.SyncQueueItem{
			PayloadType: "idle",
			PayloadJSON: string(payload),
			Status:      "pending",
		})
		if err != nil {
			s.log.Error("Failed to queue idle period", "name", period.Name, "error", err)
		}
	}
}

func (s *InputService) sampleInput() {
	if s.tracker == nil {
		return
	}
	snap := s.tracker.Sample()

	s.mu.Lock()
	defer s.mu.Unlock()

	s.accumKeypresses += snap.Keypresses
	s.accumClicks += snap.MouseClicks
	s.accumDistance += snap.MouseMoveDist
	s.lastIdleTime = snap.IdleTimeSec
	if s.presence != nil && !snap.LastInput.IsZero() {
		s.presence.noteInput(snap.LastInput)
	}

	s.ssKeypresses += snap.Keypresses
	s.ssClicks += snap.MouseClicks
}

func (s *InputService) flushIntervalLocked(ctx context.Context) {
	now := time.Now()
	if (s.accumKeypresses > 0 || s.accumClicks > 0 || s.accumDistance > 0) && s.db != nil {
		act := &models.InputActivity{
			KeyboardCount: s.accumKeypresses,
			MouseClicks:   s.accumClicks,
			MouseMoveDist: s.accumDistance,
			ScrollCount:   0,
			IdleTimeSec:   s.lastIdleTime,
			IntervalStart: s.intervalStart,
			IntervalEnd:   now,
		}
		if _, err := s.db.InsertInput(ctx, act); err != nil {
			s.log.Error("Failed to record input activity", "error", err)
		} else {
			s.log.Debug("Flushed input activity to database", "keypresses", act.KeyboardCount, "clicks", act.MouseClicks)
			payload, err := json.Marshal(act)
			if err == nil {
				_, _ = s.db.InsertQueue(ctx, &models.SyncQueueItem{
					PayloadType: "input",
					PayloadJSON: string(payload),
					Status:      "pending",
				})
			}
		}

	}

	// Reset accumulators for next interval
	s.intervalStart = now
	s.accumKeypresses = 0
	s.accumClicks = 0
	s.accumDistance = 0
}
