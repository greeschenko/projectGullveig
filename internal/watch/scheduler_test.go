package watch

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
)

func reviewPrompt(fn func(ctx context.Context, prompt string) (string, error)) ReviewPromptFunc {
	return func(ctx context.Context, req ReviewRequest) (ReviewResponse, error) {
		if req.OnStart != nil {
			req.OnStart(ReviewRunInfo{
				RunID: "cr-test", Model: "test-model", ModelID: "m1", ProviderID: "p1",
				SessionID: "s1", StartedAt: time.Now(),
			})
		}
		txt, err := fn(ctx, req.Prompt)
		return ReviewResponse{
			Text: txt, Model: "test-model", ModelID: "m1", ProviderID: "p1",
			SessionID: "s1", RunID: "cr-test",
		}, err
	}
}

func TestSchedulerDefaultsAndSettings(t *testing.T) {
	s := NewScheduler(nil, nil)
	if got := s.Settings(); !got.Enabled || got.IntervalSeconds != 900 || got.MaxPerDay != 96 {
		t.Fatalf("defaults = %+v", got)
	}
	got := s.SetSettings(ReviewSettings{Enabled: true, IntervalSeconds: 5, MaxPerDay: 0})
	if got.IntervalSeconds != int(MinReviewInterval/time.Second) {
		t.Fatalf("interval not clamped to minimum: %+v", got)
	}
	if got.MaxPerDay != DefaultReviewMaxDay {
		t.Fatalf("max/day default = %d", got.MaxPerDay)
	}
	got = s.SetSettings(ReviewSettings{Enabled: false, IntervalSeconds: 100000, MaxPerDay: 10})
	if got.IntervalSeconds != int(MaxReviewInterval/time.Second) || got.Enabled || got.MaxPerDay != 10 {
		t.Fatalf("clamped settings = %+v", got)
	}
}

func TestSchedulerPeriodicReviewAndPrompt(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var prompts []string
	s := NewScheduler(reviewPrompt(func(_ context.Context, prompt string) (string, error) {
		prompts = append(prompts, prompt)
		return "Decision: wait", nil
	}), func() []string { return []string{"wp-1 ETHUSDT grid status=watching"} })
	s.SetNow(func() time.Time { return now })
	s.SetContext(func() string { return "mode=testnet halted=false" })
	s.SetEventMinGap(0)

	// Initial schedule is 15 minutes out; no immediate LLM call.
	if rec, ran := s.Step(context.Background()); ran {
		t.Fatalf("unexpected early review: %+v", rec)
	}
	st := s.Status(context.Background())
	if st.IntervalSeconds != 900 || !st.NextReviewAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("initial status = %+v", st)
	}

	now = now.Add(14 * time.Minute)
	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("review ran before interval")
	}
	now = now.Add(time.Minute)
	rec, ran := s.Step(context.Background())
	if !ran || rec.Status != "done" || rec.Trigger != "schedule" {
		t.Fatalf("scheduled review = %+v ran=%v", rec, ran)
	}
	if len(prompts) != 1 {
		t.Fatalf("prompt calls = %d", len(prompts))
	}
	for _, want := range []string{"SCHEDULED AGENT REVIEW", "report_decision", "action=\"wait\"", "create_watch_plan", "wp-1 ETHUSDT grid", "mode=testnet", "Ready watch plans: none"} {
		if !strings.Contains(prompts[0], want) {
			t.Fatalf("prompt missing %q:\n%s", want, prompts[0])
		}
	}
	st = s.Status(context.Background())
	if st.LastStatus != "done" || st.CountToday != 1 || !st.NextReviewAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("status after review = %+v", st)
	}
	if len(st.History) != 1 || st.History[0].ID != rec.ID || st.History[0].Response != "Decision: wait" {
		t.Fatalf("history = %+v", st.History)
	}
	// Next tick doesn't call the LLM again.
	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("review re-ran without advancing clock")
	}
	if len(prompts) != 1 {
		t.Fatalf("unexpected extra prompt call: %d", len(prompts))
	}
}

func TestSchedulerWatchReadyEventAndGap(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	var calls int
	s := NewScheduler(reviewPrompt(func(_ context.Context, prompt string) (string, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		if !strings.Contains(prompt, "trigger=watch_ready") ||
			(!strings.Contains(prompt, "wp-ready") && !strings.Contains(prompt, "wp-next")) {
			t.Errorf("watch-ready prompt missing plan/trigger:\n%s", prompt)
		}
		return "started", nil
	}), nil)
	s.SetNow(func() time.Time { return now })
	s.SetEventMinGap(2 * time.Minute)

	// Event triggers soon after start when last review finished long ago.
	s.NotifyReady(Plan{ID: "wp-ready", Symbol: "ETHUSDT", Strategy: "grid"})
	if rec, ran := s.Step(context.Background()); !ran || rec.Trigger != "watch_ready" {
		t.Fatalf("watch-ready did not trigger: %+v ran=%v", rec, ran)
	}
	st := s.Status(context.Background())
	if len(st.PendingReady) != 0 {
		t.Fatalf("pending ready not cleared: %+v", st.PendingReady)
	}

	// A second ready event inside the minimum gap waits, then fires.
	now = now.Add(30 * time.Second)
	s.NotifyReady(Plan{ID: "wp-next", Symbol: "BTCUSDT", Strategy: "dca"})
	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("event review ignored min gap")
	}
	now = now.Add(2 * time.Minute)
	if rec, ran := s.Step(context.Background()); !ran || rec.Trigger != "watch_ready" {
		t.Fatalf("deferred event did not trigger: %+v ran=%v", rec, ran)
	}
	mu.Lock()
	defer mu.Unlock()
	if calls != 2 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestSchedulerSingleFlightAndManualBypassCap(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	release := make(chan struct{})
	started := make(chan struct{}, 1)
	s := NewScheduler(reviewPrompt(func(ctx context.Context, _ string) (string, error) {
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			return "ok", nil
		case <-ctx.Done():
			return "", ctx.Err()
		}
	}), nil)
	s.SetNow(func() time.Time { return now })
	s.SetSettings(ReviewSettings{Enabled: true, IntervalSeconds: 300, MaxPerDay: 1})
	// Consume the daily cap and move the next scheduled review out of the way.
	s.mu.Lock()
	s.state.CountToday = 1
	s.state.Day = now.Format("2006-01-02")
	s.state.LastFinishedAt = now.Add(-2 * MinReviewInterval)
	s.state.NextReviewAt = now.Add(time.Hour)
	s.mu.Unlock()

	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("scheduled review should respect max/day cap")
	}

	// Manual review bypasses the cap, and a concurrent one gets ErrReviewBusy.
	done := make(chan error, 1)
	go func() {
		rec, err := s.RunNow(context.Background())
		if err != nil {
			done <- err
			return
		}
		if rec.Status != "done" {
			t.Errorf("manual record = %+v", rec)
		}
		done <- nil
	}()
	<-started
	if _, err := s.RunNow(context.Background()); !errors.Is(err, ErrReviewBusy) {
		t.Fatalf("concurrent RunNow err = %v, want ErrReviewBusy", err)
	}
	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("Step ran while another review was in flight")
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatalf("manual RunNow: %v", err)
	}
	if s.Status(context.Background()).CountToday != 2 {
		t.Fatalf("manual review count = %d", s.Status(context.Background()).CountToday)
	}
}

func TestSchedulerErrorRetriesAndKeepsPending(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	fail := true
	s := NewScheduler(reviewPrompt(func(context.Context, string) (string, error) {
		if fail {
			return "", errors.New("a reply is already in progress")
		}
		return "waited again", nil
	}), nil)
	s.SetNow(func() time.Time { return now })
	s.SetRetryCooldown(3 * time.Minute)
	s.SetEventMinGap(0)

	s.NotifyReady(Plan{ID: "wp-err", Symbol: "ETHUSDT", Strategy: "grid"})
	rec, ran := s.Step(context.Background())
	if !ran || rec.Status != "error" || !strings.Contains(rec.Error, "already in progress") {
		t.Fatalf("failed review = %+v ran=%v", rec, ran)
	}
	st := s.Status(context.Background())
	if st.LastStatus != "error" || len(st.PendingReady) != 1 || !st.NextReviewAt.Equal(now.Add(3*time.Minute)) {
		t.Fatalf("status after error = %+v", st)
	}
	// Inside retry cooldown nothing runs, even for a pending ready plan.
	now = now.Add(time.Minute)
	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("review retried inside cooldown")
	}
	// After cooldown the pending event is retried and cleared on success.
	fail = false
	now = now.Add(2 * time.Minute)
	rec, ran = s.Step(context.Background())
	if !ran || rec.Status != "done" || rec.Trigger != "watch_ready" {
		t.Fatalf("retry review = %+v ran=%v", rec, ran)
	}
	if len(s.Status(context.Background()).PendingReady) != 0 {
		t.Fatal("pending ready not cleared after successful retry")
	}
}

func TestSchedulerPersistenceRoundTripAndDisabled(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var saved ReviewSnapshot
	s := NewScheduler(reviewPrompt(func(context.Context, string) (string, error) { return "ok", nil }), nil)
	s.SetNow(func() time.Time { return now })
	s.SetSaver(func(snap ReviewSnapshot) error {
		saved = snap
		return nil
	})
	s.SetSettings(ReviewSettings{Enabled: true, IntervalSeconds: 600, MaxPerDay: 12})
	s.NotifyReady(Plan{ID: "wp-persist", Symbol: "ETHUSDT", Strategy: "grid"})
	if _, ran := s.Step(context.Background()); !ran {
		t.Fatal("settings update should schedule next review in 10m; event should run")
	}
	raw, err := json.Marshal(saved)
	if err != nil {
		t.Fatal(err)
	}

	load := NewScheduler(reviewPrompt(func(context.Context, string) (string, error) { return "ok", nil }), nil)
	load.SetNow(func() time.Time { return now.Add(time.Minute) })
	if err := load.LoadJSON(string(raw)); err != nil {
		t.Fatalf("LoadJSON: %v", err)
	}
	st := load.Status(context.Background())
	if st.Settings.IntervalSeconds != 600 || st.Settings.MaxPerDay != 12 || st.CountToday != 1 || len(st.History) != 1 {
		t.Fatalf("loaded status = %+v", st)
	}
	if st.NextReviewAt.IsZero() || st.NextReviewAt.Before(now) {
		t.Fatalf("loaded next review = %v", st.NextReviewAt)
	}

	// Disabled scheduler never triggers scheduled reviews.
	load.SetSettings(ReviewSettings{Enabled: false, IntervalSeconds: 300, MaxPerDay: 10})
	future := now.Add(2 * time.Hour)
	load.SetNow(func() time.Time { return future })
	if _, ran := load.Step(context.Background()); ran {
		t.Fatal("disabled scheduler ran a review")
	}
	// Manual RunNow still works when disabled (explicit user action).
	if rec, err := load.RunNow(context.Background()); err != nil || rec.Status != "done" {
		t.Fatalf("manual review while disabled: rec=%+v err=%v", rec, err)
	}
}

func TestSchedulerCapturesModelAndHandlesStop(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	var activeSeen *ReviewRunInfo
	s := NewScheduler(func(ctx context.Context, req ReviewRequest) (ReviewResponse, error) {
		if req.OnStart != nil {
			req.OnStart(ReviewRunInfo{
				RunID: "cr-42", Model: "GPT Test", ModelID: "gpt-test", ProviderID: "openai",
				Variant: "high", SessionID: "sess-shared", StartedAt: now,
			})
		}
		if req.Trigger == "manual" {
			return ReviewResponse{RunID: "cr-42", Model: "GPT Test", SessionID: "sess-shared", Stopped: true}, ErrReviewStopped
		}
		return ReviewResponse{
			Text: "Decision: wait", Model: "GPT Test", ModelID: "gpt-test", ProviderID: "openai",
			Variant: "high", SessionID: "sess-shared", RunID: "cr-42",
		}, nil
	}, func() []string { return []string{"wp-1"} })
	s.SetNow(func() time.Time { return now })
	s.SetEventMinGap(0)

	s.NotifyReady(Plan{ID: "wp-1"})
	rec, ran := s.Step(context.Background())
	if !ran || rec.Status != "done" || rec.Model != "GPT Test" || rec.SessionID != "sess-shared" || rec.RunID != "cr-42" {
		t.Fatalf("review record = %+v ran=%v", rec, ran)
	}
	st := s.Status(context.Background())
	if st.LastModel != "GPT Test" || len(st.History) != 1 || st.History[0].Model != "GPT Test" || st.History[0].ProviderID != "openai" {
		t.Fatalf("status model/history = %+v", st)
	}

	// A stopped manual review is recorded as stopped, clears pending ready
	// plans and schedules only the next regular review (no immediate retry).
	s.NotifyReady(Plan{ID: "wp-2"})
	now = now.Add(2 * time.Minute)
	rec, err := s.RunNow(context.Background())
	if !errors.Is(err, ErrReviewStopped) || rec.Status != "stopped" || rec.Model != "GPT Test" {
		t.Fatalf("stopped record=%+v err=%v", rec, err)
	}
	st = s.Status(context.Background())
	if st.LastStatus != "stopped" || len(st.PendingReady) != 0 || !st.NextReviewAt.Equal(now.Add(15*time.Minute)) {
		t.Fatalf("status after stop = %+v", st)
	}
	if _, ran := s.Step(context.Background()); ran {
		t.Fatal("stopped review should not immediately retry")
	}
	_ = activeSeen
}

func TestSchedulerActiveRunVisibleDuringReview(t *testing.T) {
	now := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	started := make(chan struct{})
	release := make(chan struct{})
	s := NewScheduler(func(_ context.Context, req ReviewRequest) (ReviewResponse, error) {
		req.OnStart(ReviewRunInfo{RunID: "cr-active", Model: "Claude Test", SessionID: "s1", StartedAt: now})
		close(started)
		<-release
		return ReviewResponse{Text: "ok", Model: "Claude Test", SessionID: "s1", RunID: "cr-active"}, nil
	}, nil)
	s.SetNow(func() time.Time { return now })
	s.SetEventMinGap(0)
	s.NotifyReady(Plan{ID: "wp-active"})
	done := make(chan ReviewRecord, 1)
	go func() {
		rec, _ := s.Step(context.Background())
		done <- rec
	}()
	<-started
	st := s.Status(context.Background())
	if !st.Running || st.ActiveRun == nil || st.ActiveRun.RunID != "cr-active" || st.ActiveRun.Model != "Claude Test" || st.ActiveRun.SessionID != "s1" {
		t.Fatalf("active run status = %+v", st)
	}
	close(release)
	rec := <-done
	if rec.RunID != "cr-active" || s.Status(context.Background()).ActiveRun != nil {
		t.Fatalf("final record=%+v active=%+v", rec, s.Status(context.Background()).ActiveRun)
	}
}

func TestSchedulerLogsLifecycle(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	log := NewLog(50)
	log.SetNow(func() time.Time { return now })
	s := NewScheduler(reviewPrompt(func(context.Context, string) (string, error) { return "wait", nil }), nil)
	s.SetNow(func() time.Time { return now })
	s.SetLog(log)
	s.SetEventMinGap(0)
	s.NotifyReady(Plan{ID: "wp-log", Symbol: "ETHUSDT"})
	if rec, ran := s.Step(context.Background()); !ran || rec.Status != "done" {
		t.Fatalf("review = %+v ran=%v", rec, ran)
	}
	entries := log.Entries(20, "", "")
	events := map[string]bool{}
	for _, e := range entries {
		events[e.Event] = true
	}
	for _, want := range []string{"review.queued", "review.started", "review.run_started", "review.done"} {
		if !events[want] {
			t.Fatalf("scheduler log missing %q: %+v", want, entries)
		}
	}
	foundModel := false
	for _, e := range entries {
		if e.Event == "review.done" && e.Data["model"] == "test-model" && e.Data["sessionId"] == "s1" {
			foundModel = true
		}
	}
	if !foundModel {
		t.Fatalf("review.done log missing model/session: %+v", entries)
	}
}
