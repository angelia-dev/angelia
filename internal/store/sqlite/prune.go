package sqlite

import (
	"context"
	"errors"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// PruneHistory implements [store.Store]. It walks the event log in seq order,
// batch events at a time (see [pruneBatchSize] for the bounds). Each batch is
// one transaction that deletes the terminal deliveries of its events, then the
// events that have no deliveries left. Events and deliveries that are still
// pending or in flight are kept, so the write lock is held only for one batch.
//
// Age is the event's created_at. The delivery table has no timestamp of when a
// delivery reached its terminal state (next_attempt_at is the next schedule,
// not that moment), so a delivered or dead delivery is pruned together with its
// event, even if it finished more recently than the cutoff. For example, a
// delivery that died yesterday on an event older than the cutoff is deleted in
// this run. Keeping a longer dead-letter window needs a delivery timestamp,
// which is a migration and not part of this function.
func (s *Store) PruneHistory(ctx context.Context, before, sessionsBefore time.Time, batch int) (store.PruneResult, error) {
	return s.pruneHistory(ctx, before, sessionsBefore, batch, pruneMinYield, nil)
}

// pruneMinYield is the shortest pause between two prune batches. SQLite has
// one writer: a first prune of a large history runs many batches in a row,
// and without a pause the writers queued behind each batch (an event append,
// a delivery lease) would race the next batch for the lock, and could wait for
// many batches before they get it. After each batch the prune sleeps for as
// long as the batch took, at least pruneMinYield, so it holds the write lock
// at most half the time and a waiting writer runs before the next batch.
const pruneMinYield = 20 * time.Millisecond

// pruneHistory is PruneHistory with test knobs. minYield is the shortest pause
// between batches (see pruneMinYield). afterBatch, when not nil, runs after
// each batch has committed and before the pause and the next batch, so tests
// can run writers between batches. No transaction is open while it runs.
//
// The prune runs to the end in one call; it has no cap on the batches of one
// call. The pause bounds what it costs the writers, and a cap would leave the
// rest of a large first prune for the next hourly run for no gain.
//
// The UI sessions are pruned even when the event part fails, and the errors
// of both parts are joined.
func (s *Store) pruneHistory(ctx context.Context, before, sessionsBefore time.Time, batch int, minYield time.Duration, afterBatch func()) (store.PruneResult, error) {
	batch = pruneBatchSize(batch)
	res, err := s.pruneEvents(ctx, before, batch, minYield, afterBatch)
	n, serr := s.pruneUISessions(ctx, sessionsBefore, batch)
	res.UISessions = n
	return res, errors.Join(err, serr)
}

// pruneEvents is the event part of pruneHistory.
func (s *Store) pruneEvents(ctx context.Context, before time.Time, batch int, minYield time.Duration, afterBatch func()) (store.PruneResult, error) {
	if before.IsZero() { // history.retention: 0, the event history is kept
		return store.PruneResult{}, nil
	}
	cutoff := millis(before)
	var res store.PruneResult
	var after int64 // seq of the last event examined; 0 starts from the beginning
	for {
		started := time.Now()
		var upTo int64 // seq of the last event of this batch; 0: no candidates left
		var full bool  // the batch had batch candidates: more may follow
		var deliveries, events int64
		err := s.withTx(ctx, func(q *Queries) error {
			seqs, err := q.PruneBatchEnd(ctx, PruneBatchEndParams{AfterSeq: after, Before: cutoff, Batch: int64(batch)})
			if err != nil {
				return wrap(err, "select prune batch", "")
			}
			if len(seqs) == 0 {
				return nil
			}
			upTo, full = seqs[len(seqs)-1], len(seqs) == batch
			deliveries, err = q.PruneDeliveries(ctx, PruneDeliveriesParams{AfterSeq: after, UpToSeq: upTo, Before: cutoff})
			if err != nil {
				return wrap(err, "prune deliveries", "")
			}
			events, err = q.PruneEvents(ctx, PruneEventsParams{AfterSeq: after, UpToSeq: upTo, Before: cutoff})
			return wrap(err, "prune events", "")
		})
		if err != nil {
			return res, err
		}
		if upTo == 0 {
			return res, nil
		}
		res.Deliveries += deliveries
		res.Events += events
		after = upTo
		if afterBatch != nil {
			afterBatch()
		}
		if !full {
			// Fewer candidates than a batch: none is left after upTo.
			return res, nil
		}
		if err := sleepCtx(ctx, max(time.Since(started), minYield)); err != nil {
			return res, err
		}
	}
}

// sleepCtx waits for d, or returns ctx's error when ctx ends first.
func sleepCtx(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// pruneUISessions deletes the UI sessions that expired or were revoked before
// the cutoff, batch rows per statement, until a statement deletes fewer. Each
// statement is its own transaction. A zero before deletes nothing.
func (s *Store) pruneUISessions(ctx context.Context, before time.Time, batch int) (int64, error) {
	if before.IsZero() {
		return 0, nil
	}
	var total int64
	for {
		n, err := s.q.PruneUISessions(ctx, PruneUISessionsParams{Before: millis(before), Batch: int64(batch)})
		if err != nil {
			return total, wrap(err, "prune ui sessions", "")
		}
		total += n
		if n < int64(batch) {
			return total, nil
		}
	}
}

// pruneBatchSize returns the events per prune transaction: DefaultPruneBatch
// for n <= 0, MaxPruneBatch for n above it, and n otherwise.
func pruneBatchSize(n int) int {
	switch {
	case n <= 0:
		return store.DefaultPruneBatch
	case n > store.MaxPruneBatch:
		return store.MaxPruneBatch
	}
	return n
}

// HighestPrunedSeq implements [store.Store]. The event_prune_seq trigger
// (migration 00013) records it on every event delete, in the deleting
// transaction.
func (s *Store) HighestPrunedSeq(ctx context.Context) (int64, error) {
	seq, err := s.q.HighestPrunedSeq(ctx)
	if err != nil {
		return 0, wrap(err, "highest pruned seq", "")
	}
	return seq, nil
}
