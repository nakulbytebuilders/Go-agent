package input

import (
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/monitoring-agent/agent/internal/config"
	"github.com/monitoring-agent/agent/internal/database"
	"github.com/monitoring-agent/agent/internal/idleprompt"
	"github.com/monitoring-agent/agent/internal/models"
	"github.com/monitoring-agent/agent/internal/services"
)

type fakePrompt struct {
	shown []idleprompt.Options
	ctxs  []context.Context
}

func (f *fakePrompt) show(ctx context.Context, opts idleprompt.Options) <-chan idleprompt.Event {
	f.shown = append(f.shown, opts)
	f.ctxs = append(f.ctxs, ctx)
	return make(chan idleprompt.Event) // events are fed by hand
}

func promptService(t *testing.T) (*InputService, *database.DatabaseManager, *fakePrompt) {
	t.Helper()
	db, err := database.NewDatabaseManager(config.DatabaseConfig{Path: filepath.Join(t.TempDir(), "test.db"), MaxOpenConns: 1, MaxIdleConns: 1})
	if err != nil {
		t.Fatalf("database: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	svc := NewInputService(db, config.InputTrackerConfig{PollIntervalSec: 1}, slog.New(slog.NewTextHandler(os.Stdout, nil)))
	fake := &fakePrompt{}
	svc.showPrompt = fake.show
	svc.state = services.StateRunning
	svc.presence = newPresenceTracker(IdleThreshold, t0)
	return svc, db, fake
}

// tick drives the service by hand, one observation per second, as runLoop does.
func tick(ctx context.Context, svc *InputService, from, to time.Time) {
	for now := from.Add(time.Second); !now.After(to); now = now.Add(time.Second) {
		svc.observePresenceLocked(ctx, now, false)
		svc.syncPromptLocked(ctx)
	}
}

func queuedPeriods(t *testing.T, db *database.DatabaseManager) []models.IdlePeriod {
	t.Helper()
	items, err := db.FetchPendingQueue(context.Background(), 1000)
	if err != nil {
		t.Fatalf("queue: %v", err)
	}
	var out []models.IdlePeriod
	for _, item := range items {
		var period models.IdlePeriod
		if json.Unmarshal([]byte(item.PayloadJSON), &period) == nil {
			out = append(out, period)
		}
	}
	return out
}

func TestServiceAsksAndQueuesTheAnswer(t *testing.T) {
	svc, db, fake := promptService(t)
	ctx := context.Background()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.promptPolicy, svc.promptPolicyAt = testPrompt, time.Now()

	asked := t0.Add(testPrompt.After)
	tick(ctx, svc, t0, asked)
	if len(fake.shown) != 1 || !fake.shown[0].Since.Equal(t0) || fake.shown[0].Respond != testPrompt.Respond {
		t.Fatalf("one prompt about the input at t0 expected, got %+v", fake.shown)
	}

	svc.handlePromptEventLocked(ctx, promptEvent{seq: svc.promptSeq, ev: idleprompt.Event{Kind: idleprompt.Shown, At: asked}})
	click := asked.Add(30 * time.Second)
	tick(ctx, svc, asked, click)
	svc.handlePromptEventLocked(ctx, promptEvent{seq: svc.promptSeq, ev: idleprompt.Event{Kind: idleprompt.Away, At: click}})

	if fake.ctxs[0].Err() == nil {
		t.Fatal("the prompt must be taken away once answered")
	}
	away := findPeriods(queuedPeriods(t, db), PeriodAway)
	if len(away) != 1 || !away[0].StartTime.Equal(click) || !away[0].Open || away[0].Reason != AwayReasonBreak {
		t.Fatalf("an open break from the click must be queued, got %+v", away)
	}

	saved, _ := db.GetState(ctx, presenceStateKey)
	var st openPresence
	if json.Unmarshal([]byte(saved), &st) != nil || st.Name != PeriodAway || !st.Start.Equal(click) {
		t.Fatalf("the open break must be saved for a restart, got %q", saved)
	}

	// A late event of that prompt is ignored.
	svc.handlePromptEventLocked(ctx, promptEvent{seq: svc.promptSeq, ev: idleprompt.Event{Kind: idleprompt.Working, At: click.Add(time.Second)}})
	if !svc.presence.away {
		t.Fatal("a stale answer must not end the break")
	}
}

func TestServiceDoesNotAskWithoutAFreshPolicy(t *testing.T) {
	svc, _, fake := promptService(t)
	ctx := context.Background()
	svc.mu.Lock()
	defer svc.mu.Unlock()

	tick(ctx, svc, t0, t0.Add(10*time.Minute))
	if len(fake.shown) != 0 {
		t.Fatal("no policy: no prompt")
	}

	// A policy from before the server went out of reach is not enough either.
	svc.promptPolicy, svc.promptPolicyAt = testPrompt, time.Now().Add(-time.Hour)
	tick(ctx, svc, t0.Add(10*time.Minute), t0.Add(20*time.Minute))
	if len(fake.shown) != 0 {
		t.Fatal("a stale policy must not ask")
	}
}

func TestServiceTakesThePromptAwayOnInput(t *testing.T) {
	svc, _, fake := promptService(t)
	ctx := context.Background()
	svc.mu.Lock()
	defer svc.mu.Unlock()
	svc.promptPolicy, svc.promptPolicyAt = testPrompt, time.Now()

	asked := t0.Add(testPrompt.After)
	tick(ctx, svc, t0, asked)
	svc.handlePromptEventLocked(ctx, promptEvent{seq: svc.promptSeq, ev: idleprompt.Event{Kind: idleprompt.Shown, At: asked}})

	typed := asked.Add(20 * time.Second)
	tick(ctx, svc, asked, typed)
	svc.presence.noteInput(typed)
	tick(ctx, svc, typed, typed.Add(time.Second))

	if fake.ctxs[0].Err() == nil {
		t.Fatal("input must take the prompt away")
	}
}

func TestServiceResumesTheSavedPeriodAfterARestart(t *testing.T) {
	svc, db, _ := promptService(t)
	ctx := context.Background()
	start := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	raw, _ := json.Marshal(openPresence{Name: PeriodAway, Start: start, Reason: AwayReasonNoResponse})
	if err := db.SetState(ctx, presenceStateKey, string(raw)); err != nil {
		t.Fatal(err)
	}

	svc.mu.Lock()
	svc.presence = newPresenceTracker(IdleThreshold, time.Now())
	svc.resumePresenceLocked(ctx)
	svc.mu.Unlock()

	if !svc.presence.away || !svc.presence.awayStart.Equal(start) || svc.presence.awayReason != AwayReasonNoResponse {
		t.Fatalf("the saved away period must be resumed, got away=%v start=%s", svc.presence.away, svc.presence.awayStart)
	}
}
