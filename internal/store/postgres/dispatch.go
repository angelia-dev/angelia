package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// LeaseDueDeliveries implements [store.Store]. It locks the due deliveries
// it selects with FOR UPDATE SKIP LOCKED and takes their leases in the same
// transaction, without an advisory lock, so concurrent callers in any process
// get disjoint sets (ADR 0031 §1). A delivery whose lease was taken by another
// holder between the select and the upsert is skipped, never an error.
// StartDeliveryAttempt re-checks the due predicate as a second guard; a row
// that no longer matches is skipped and its new lease dropped.
func (s *Store) LeaseDueDeliveries(ctx context.Context, holder string, now, until time.Time, limit int) ([]store.LeasedDelivery, error) {
	if limit <= 0 {
		return nil, nil
	}
	if holder == "" || !until.After(now) {
		return nil, fmt.Errorf("store: lease due deliveries: empty holder or until not after now: %w", store.ErrInvalid)
	}
	var out []store.LeasedDelivery
	err := s.withTx(ctx, lockNone, func(q *Queries) error {
		ids, err := q.ListLeasableDueDeliveries(ctx, ListLeasableDueDeliveriesParams{Now: millis(now), MaxRows: maxRows(limit)})
		if err != nil {
			return wrap(err, "list due deliveries", holder)
		}
		s.leaseSelected()
		out = make([]store.LeasedDelivery, 0, len(ids))
		for _, id := range ids {
			name := store.DeliveryLeaseName(id)
			ok, err := acquire(ctx, q, name, holder, now, until)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			ld, ok, err := startAttempt(ctx, q, id, holder, now)
			if err != nil {
				return err
			}
			// Defensive only: the row lock taken by the select keeps the row
			// due until this transaction ends, so StartDeliveryAttempt's
			// re-check always matches and this branch is not reached.
			if !ok {
				if err := q.ReleaseLease(ctx, ReleaseLeaseParams{Name: name, Holder: holder}); err != nil {
					return wrap(err, "release lease", name)
				}
				continue
			}
			out = append(out, ld)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// startAttempt sets a leased delivery in flight and loads its event,
// subscription and sink. It reports false when the delivery is no longer due.
func startAttempt(ctx context.Context, q *Queries, id, holder string, now time.Time) (store.LeasedDelivery, bool, error) {
	var ld store.LeasedDelivery
	row, err := q.StartDeliveryAttempt(ctx, StartDeliveryAttemptParams{ID: id, Now: millis(now), Holder: holder})
	if errors.Is(err, sql.ErrNoRows) {
		return ld, false, nil
	}
	if err != nil {
		return ld, false, wrap(err, "start delivery attempt", id)
	}
	ld.Delivery = deliveryFromRow(row)
	ev, err := q.GetEvent(ctx, row.EventID)
	if err != nil { // delivery.event_id has a foreign key
		return ld, false, wrap(err, "get event", row.EventID)
	}
	ld.Event = eventFromRow(ev)
	sub, err := q.GetSubscription(ctx, row.SubscriptionID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ld, true, nil
	case err != nil:
		return ld, false, wrap(err, "get subscription", row.SubscriptionID)
	}
	s, err := subscriptionFromRow(sub)
	if err != nil {
		return ld, false, err
	}
	ld.Subscription = &s
	k, err := q.GetSink(ctx, sub.SinkID)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ld, true, nil
	case err != nil:
		return ld, false, wrap(err, "get sink", sub.SinkID)
	}
	sk, err := sinkFromRow(k)
	if err != nil {
		return ld, false, err
	}
	ld.Sink = &sk
	return ld, true, nil
}

// HasDueDeliveries implements [store.Store] with a read only.
func (s *Store) HasDueDeliveries(ctx context.Context, now time.Time) (bool, error) {
	ok, err := s.q.HasLeasableDueDeliveries(ctx, millis(now))
	return ok, wrap(err, "check due deliveries", "")
}

// CountDeliveriesByStatus implements [store.Store].
func (s *Store) CountDeliveriesByStatus(ctx context.Context) (map[string]int64, error) {
	rows, err := s.q.CountDeliveriesByStatus(ctx)
	if err != nil {
		return nil, wrap(err, "count deliveries by status", "")
	}
	out := make(map[string]int64, len(rows))
	for _, r := range rows {
		out[r.Status] = r.N
	}
	return out, nil
}

// FinishDelivery implements [store.Store]. It locks the delivery, then its
// lease row, in the order of LeaseDueDeliveries, so a takeover commits either
// before the fence check, and the finish writes nothing, or after it (ADR
// 0031 §3).
func (s *Store) FinishDelivery(ctx context.Context, f store.DeliveryFinish, holder string) (bool, error) {
	p := FinishLeasedDeliveryParams{
		Status: f.Status, ID: f.ID, Attempt: f.Attempt, LeaseName: store.DeliveryLeaseName(f.ID), Holder: holder,
		LastError: nullString(cleanText(f.LastError)),
	}
	switch f.Status {
	case store.DeliveryPending:
		if f.NextAttemptAt.IsZero() {
			return false, fmt.Errorf("store: finish delivery %s: pending without next attempt: %w", f.ID, store.ErrInvalid)
		}
		p.NextAttemptAt = nullMillis(f.NextAttemptAt)
	case store.DeliveryDelivered, store.DeliveryDead:
	default:
		return false, fmt.Errorf("store: finish delivery %s: status %q: %w", f.ID, f.Status, store.ErrInvalid)
	}
	var held bool
	err := s.withTx(ctx, lockNone, func(q *Queries) error {
		_, err := q.LockDelivery(ctx, f.ID)
		if errors.Is(err, sql.ErrNoRows) {
			return nil // deleted: nothing to finish, as on SQLite
		}
		if err != nil {
			return wrap(err, "finish delivery", f.ID)
		}
		ok, err := holdsLease(ctx, q, p.LeaseName, holder, time.Time{})
		if err != nil || !ok {
			return err
		}
		n, err := q.FinishLeasedDelivery(ctx, p)
		if err != nil {
			return wrap(err, "finish delivery", f.ID)
		}
		if n != 1 {
			return nil
		}
		held = true
		return wrap(q.ReleaseLease(ctx, ReleaseLeaseParams{Name: p.LeaseName, Holder: holder}), "release lease", p.LeaseName)
	})
	return held, err
}

// PruneHistory implements [store.Store] like the SQLite engine: batches of
// events in seq order, each one transaction that deletes the terminal
// deliveries of its events, then the events left without deliveries. It
// takes no advisory lock; the event_prune_seq trigger updates one row, so two
// prunes queue on it (ADR 0028 §2).
//
// The UI sessions are pruned even when the event part fails, and the errors of
// both parts are joined. Unlike SQLite it does not pause between batches:
// Postgres writers wait only on the rows a batch locks, not on the database.
func (s *Store) PruneHistory(ctx context.Context, before, sessionsBefore time.Time, batch int) (store.PruneResult, error) {
	batch = pruneBatchSize(batch)
	res, err := s.pruneEvents(ctx, before, batch)
	n, serr := s.pruneUISessions(ctx, sessionsBefore, batch)
	res.UISessions = n
	return res, errors.Join(err, serr)
}

// pruneEvents is the event part of PruneHistory.
func (s *Store) pruneEvents(ctx context.Context, before time.Time, batch int) (store.PruneResult, error) {
	if before.IsZero() { // history.retention: 0, the event history is kept
		return store.PruneResult{}, nil
	}
	cutoff := millis(before)
	var res store.PruneResult
	var after int64 // seq of the last event examined; 0 starts from the beginning
	for {
		var upTo int64 // seq of the last event of this batch; 0: no candidates left
		var deliveries, events int64
		err := s.withTx(ctx, lockNone, func(q *Queries) error {
			seqs, err := q.PruneBatchEnd(ctx, PruneBatchEndParams{AfterSeq: after, Before: cutoff, Batch: maxRows(batch)})
			if err != nil {
				return wrap(err, "select prune batch", "")
			}
			if len(seqs) == 0 {
				return nil
			}
			upTo = seqs[len(seqs)-1]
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
		n, err := s.q.PruneUISessions(ctx, PruneUISessionsParams{Before: millis(before), Batch: maxRows(batch)})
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

// HighestPrunedSeq implements [store.Store].
func (s *Store) HighestPrunedSeq(ctx context.Context) (int64, error) {
	return s.stmt().HighestPrunedSeq(ctx)
}

// cleanText replaces invalid UTF-8 and NUL with U+FFFD, so that an error
// text is stored the same on every engine (Postgres TEXT holds neither).
func cleanText(s string) string {
	return strings.ReplaceAll(strings.ToValidUTF8(s, "\uFFFD"), "\x00", "\uFFFD")
}
