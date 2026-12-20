package housekeeping

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

type call struct {
	before, sessionsBefore time.Time
	batch                  int
}

type fakeStore struct {
	mu    sync.Mutex
	calls []call
	res   store.PruneResult
	err   error
	done  chan struct{} // one send per call, when not nil
}

func (f *fakeStore) PruneHistory(_ context.Context, before, sessionsBefore time.Time, batch int) (store.PruneResult, error) {
	f.mu.Lock()
	f.calls = append(f.calls, call{before, sessionsBefore, batch})
	res, err := f.res, f.err
	f.mu.Unlock()
	if f.done != nil {
		f.done <- struct{}{}
	}
	return res, err
}

type fakeMetrics struct{ got []store.PruneResult }

func (m *fakeMetrics) Pruned(r store.PruneResult) { m.got = append(m.got, r) }

var t0 = time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

func TestRunOnceCutoffs(t *testing.T) {
	st := &fakeStore{res: store.PruneResult{Events: 3, Deliveries: 5, UISessions: 2}}
	var logs bytes.Buffer
	m := &fakeMetrics{}
	j := New(st, Options{Now: func() time.Time { return t0 }, Logger: slog.New(slog.NewTextHandler(&logs, nil)), Metrics: m})
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := call{before: t0.Add(-90 * 24 * time.Hour), sessionsBefore: t0.Add(-store.UISessionRetention), batch: 0}
	if len(st.calls) != 1 || st.calls[0] != want {
		t.Fatalf("calls = %+v, want [%+v]", st.calls, want)
	}
	out := logs.String()
	for _, s := range []string{"level=INFO", "history pruned", "events=3", "deliveries=5", "ui_sessions=2"} {
		if !strings.Contains(out, s) {
			t.Errorf("log %q lacks %q", out, s)
		}
	}
	if len(m.got) != 1 || m.got[0] != st.res {
		t.Errorf("metrics = %+v", m.got)
	}
}

// A custom retention moves the event cutoff; KeepEvents (history.retention
// off) passes a zero cutoff, so no event is pruned, and UI sessions are still
// pruned.
func TestRunOnceRetentionOption(t *testing.T) {
	now := func() time.Time { return t0 }
	st := &fakeStore{}
	if _, err := New(st, Options{Now: now, Retention: 30 * 24 * time.Hour}).RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := call{before: t0.Add(-30 * 24 * time.Hour), sessionsBefore: t0.Add(-store.UISessionRetention)}
	if len(st.calls) != 1 || st.calls[0] != want {
		t.Fatalf("custom: calls = %+v, want [%+v]", st.calls, want)
	}

	st = &fakeStore{res: store.PruneResult{UISessions: 4}}
	var logs bytes.Buffer
	j := New(st, Options{Now: now, Retention: 30 * 24 * time.Hour, KeepEvents: true, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	want = call{before: time.Time{}, sessionsBefore: t0.Add(-store.UISessionRetention)}
	if len(st.calls) != 1 || st.calls[0] != want {
		t.Fatalf("off: calls = %+v, want [%+v]", st.calls, want)
	}
	if out := logs.String(); !strings.Contains(out, "ui_sessions=4") || !strings.Contains(out, "retention=off") {
		t.Errorf("log %q", out)
	}
}

func TestRunOnceQuietWhenNothingDeleted(t *testing.T) {
	var logs bytes.Buffer
	j := New(&fakeStore{}, Options{Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	if _, err := j.RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	if logs.Len() != 0 {
		t.Errorf("logged %q", logs.String())
	}
}

func TestRunOnceWarnsOnError(t *testing.T) {
	var logs bytes.Buffer
	st := &fakeStore{err: errors.New("database is locked"), res: store.PruneResult{Events: 1}}
	m := &fakeMetrics{}
	j := New(st, Options{Logger: slog.New(slog.NewTextHandler(&logs, nil)), Metrics: m})
	if _, err := j.RunOnce(t.Context()); err == nil {
		t.Fatal("no error")
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "database is locked") {
		t.Errorf("log %q", logs.String())
	}
	if len(m.got) != 1 || m.got[0].Events != 1 {
		t.Errorf("rows deleted before the error not counted: %+v", m.got)
	}
}

// The schedule: a jittered first delay, then the interval; an error does not
// stop the job; cancelling the context stops it.
func TestRunSchedule(t *testing.T) {
	st := &fakeStore{err: errors.New("boom"), done: make(chan struct{})}
	waits := make(chan time.Duration, 10)
	fire := make(chan time.Time)
	j := New(st, Options{
		Retention: 24 * time.Hour, Interval: time.Hour, FirstDelay: time.Minute, Batch: 7,
		Logger: slog.New(slog.DiscardHandler),
		Now:    func() time.Time { return t0 },
		Rand:   func() float64 { return 0.5 },
		After: func(d time.Duration) <-chan time.Time {
			waits <- d
			return fire
		},
	})
	ctx, cancel := context.WithCancel(t.Context())
	errc := make(chan error, 1)
	go func() { errc <- j.Run(ctx) }()

	if d := <-waits; d != 90*time.Second {
		t.Fatalf("first wait %v, want 1m30s", d)
	}
	fire <- t0
	<-st.done
	if d := <-waits; d != time.Hour {
		t.Fatalf("second wait %v, want 1h", d)
	}
	fire <- t0
	<-st.done
	<-waits
	cancel()
	if err := <-errc; err != nil {
		t.Fatalf("Run = %v", err)
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if len(st.calls) != 2 {
		t.Fatalf("%d calls, want 2", len(st.calls))
	}
	if c := st.calls[0]; !c.before.Equal(t0.Add(-24*time.Hour)) || c.batch != 7 {
		t.Errorf("call %+v", c)
	}
}

func TestRunStopsBeforeFirstRun(t *testing.T) {
	st := &fakeStore{}
	j := New(st, Options{FirstDelay: time.Hour})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := j.Run(ctx); err != nil {
		t.Fatal(err)
	}
	if len(st.calls) != 0 {
		t.Errorf("pruned after cancel: %+v", st.calls)
	}
	if j.Name() != "housekeeping" {
		t.Errorf("Name = %q", j.Name())
	}
}
