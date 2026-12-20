// Package housekeeping runs the periodic store maintenance of `angelia
// serve`: it prunes the event history and the ended admin UI sessions with
// [store.Store.PruneHistory] (story #307).
//
// The job runs in the scheduler role, the one role that a single-process
// install always runs and that already writes the event log. Several
// scheduler replicas may each run it: PruneHistory deletes in short batches
// and its deletes are idempotent (a row deleted by one replica is simply not
// found by the other), so no lease is needed.
//
// One run prunes everything that is due, however long the backlog (a first
// run on an old install may delete months of history); there is no cap of
// batches per run. On SQLite, the one engine with a single writer, the store
// pauses between batches for as long as each batch took, so the writers
// (event appends, delivery leases) keep at least half of the time.
package housekeeping

import (
	"context"
	"log/slog"
	"math/rand/v2"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// EventRetention is how long events, and their delivered and dead
// deliveries, are kept by default: the 90 days the OpenAPI specification
// documents for GET /v1/events. The instance configuration's
// history.retention changes it or turns the event pruning off.
const EventRetention = 90 * 24 * time.Hour

// Defaults of the schedule: the first run comes FirstDelay after the start,
// plus up to FirstDelay of jitter (so replicas started together spread),
// then one run every Interval.
const (
	DefaultFirstDelay = time.Minute
	DefaultInterval   = time.Hour
)

// Pruner is the store operation the job calls.
type Pruner interface {
	PruneHistory(ctx context.Context, before, sessionsBefore time.Time, batch int) (store.PruneResult, error)
}

// Metrics observes the rows each run deleted. A nil Metrics in Options
// counts nothing.
type Metrics interface {
	Pruned(store.PruneResult)
}

// Options configure a Job. Zero values take the defaults.
type Options struct {
	Retention        time.Duration // EventRetention when zero
	KeepEvents       bool          // history.retention off: prune no event nor delivery, only UI sessions
	SessionRetention time.Duration // store.UISessionRetention when zero
	FirstDelay       time.Duration // DefaultFirstDelay when zero
	Interval         time.Duration // DefaultInterval when zero
	Batch            int           // events per transaction; <= 0 is store.DefaultPruneBatch
	Logger           *slog.Logger  // slog.Default() when nil
	Metrics          Metrics

	// Tests only: the clock, the timer and the jitter source in [0, 1).
	Now   func() time.Time
	After func(time.Duration) <-chan time.Time
	Rand  func() float64
}

// Job is the housekeeping job, a supervisor role. Use New.
type Job struct {
	store Pruner
	opts  Options
}

// New returns the job pruning st.
func New(st Pruner, opts Options) *Job {
	if opts.Retention <= 0 {
		opts.Retention = EventRetention
	}
	if opts.SessionRetention <= 0 {
		opts.SessionRetention = store.UISessionRetention
	}
	if opts.FirstDelay <= 0 {
		opts.FirstDelay = DefaultFirstDelay
	}
	if opts.Interval <= 0 {
		opts.Interval = DefaultInterval
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.After == nil {
		opts.After = time.After
	}
	if opts.Rand == nil {
		opts.Rand = rand.Float64 //nolint:gosec // G404: jitter needs no cryptographic randomness
	}
	return &Job{store: st, opts: opts}
}

// Name implements supervisor.Role.
func (j *Job) Name() string { return "housekeeping" }

// Run implements supervisor.Role: it runs once after the first delay, then
// every interval, until ctx is cancelled. A failed run is logged and the next
// tick tries again; Run itself never fails.
func (j *Job) Run(ctx context.Context) error {
	wait := j.opts.FirstDelay + time.Duration(j.opts.Rand()*float64(j.opts.FirstDelay))
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-j.opts.After(wait):
		}
		_, _ = j.RunOnce(ctx)
		wait = j.opts.Interval
	}
}

// RunOnce prunes once: events created more than Retention ago (with their
// finished deliveries), unless KeepEvents, and UI sessions that ended more
// than SessionRetention ago. It logs one Info line when it deleted something and a Warn line on
// error (unless ctx was cancelled), and returns what PruneHistory returned.
func (j *Job) RunOnce(ctx context.Context) (store.PruneResult, error) {
	now, started := j.opts.Now(), time.Now()
	var before time.Time // zero: PruneHistory deletes no event
	if !j.opts.KeepEvents {
		before = now.Add(-j.opts.Retention)
	}
	res, err := j.store.PruneHistory(ctx, before, now.Add(-j.opts.SessionRetention), j.opts.Batch)
	// A failed run may still have committed some batches: count them.
	if j.opts.Metrics != nil {
		j.opts.Metrics.Pruned(res)
	}
	if res.Events > 0 || res.Deliveries > 0 || res.UISessions > 0 {
		j.opts.Logger.Info("history pruned",
			"events", res.Events, "deliveries", res.Deliveries, "ui_sessions", res.UISessions,
			"retention", j.retention(), "duration", time.Since(started).Round(time.Millisecond).String())
	}
	if err != nil && ctx.Err() == nil {
		j.opts.Logger.Warn("prune history failed; retrying at the next run", "error", err, "next_in", j.opts.Interval.String())
	}
	return res, err
}

// EventRetention returns the event retention the job applies, 0 when it
// prunes no event (KeepEvents).
func (j *Job) EventRetention() time.Duration {
	if j.opts.KeepEvents {
		return 0
	}
	return j.opts.Retention
}

// retention is the event retention for the log line: "off" with KeepEvents.
func (j *Job) retention() string {
	if j.opts.KeepEvents {
		return "off"
	}
	return j.opts.Retention.String()
}
