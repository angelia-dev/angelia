package sqlite

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// Retention test times: old events are 10 days old, new ones are current, and
// the cutoff is one day before t0.
var (
	pruneOld    = t0.Add(-10 * 24 * time.Hour)
	pruneBefore = t0.Add(-24 * time.Hour)
)

func eventAt(id string, at time.Time) store.Event {
	return store.Event{ID: id, WatchID: "w1", Type: "release.published", Payload: json.RawMessage(`{"v":1}`), CreatedAt: at}
}

func deliveryWith(id, eventID, subID, status string) store.Delivery {
	return store.Delivery{ID: id, EventID: eventID, SubscriptionID: subID, Status: status}
}

// listEventIDs returns the IDs of every retained event, in commit order.
func listEventIDs(t *testing.T, s *Store) []string {
	t.Helper()
	evs, err := s.ListEventsAfter(t.Context(), 0, 1000)
	must(t, err)
	ids := make([]string, len(evs))
	for i, e := range evs {
		ids[i] = e.ID
	}
	return ids
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// TestPruneHistoryWritersBetweenBatches: between batches the prune holds no
// transaction, so a writer runs at once and its event is kept. The hook makes
// this deterministic: it runs after each committed batch.
func TestPruneHistoryWritersBetweenBatches(t *testing.T) {
	s, _ := openTest(t)
	seed(t, s)
	ctx := t.Context()
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("e%d", i)
		must(t, s.AppendEvent(ctx, eventAt(id, pruneOld), []store.Delivery{
			deliveryWith("d-"+id, id, "s1", store.DeliveryDelivered),
		}))
	}

	batches := 0
	res, err := s.pruneHistory(ctx, pruneBefore, time.Time{}, 2, time.Millisecond, func() {
		batches++
		// A writer runs now. If the prune still held the write lock, this
		// insert would fail with a busy error after the busy timeout.
		id := fmt.Sprintf("late%d", batches)
		must(t, s.AppendEvent(ctx, eventAt(id, t0), []store.Delivery{
			deliveryWith("d-"+id, id, "s1", store.DeliveryPending),
		}))
	})
	must(t, err)
	// Six old events in batches of 2: three batches, and the hook runs after each.
	if batches != 3 {
		t.Fatalf("hook ran %d times, want 3", batches)
	}
	if res.Events != 6 || res.Deliveries != 6 {
		t.Fatalf("prune = %+v, want 6 events and 6 deliveries", res)
	}
	want := []string{"late1", "late2", "late3"}
	if got := listEventIDs(t, s); !equalStrings(got, want) {
		t.Fatalf("retained events = %v, want the writers' events %v", got, want)
	}
}

// TestPruneBatchSize: batch <= 0 means the default, and anything above the
// cap is cut to it.
func TestPruneBatchSize(t *testing.T) {
	for in, want := range map[int]int{
		-3:                      store.DefaultPruneBatch,
		0:                       store.DefaultPruneBatch,
		1:                       1,
		7:                       7,
		store.MaxPruneBatch:     store.MaxPruneBatch,
		store.MaxPruneBatch + 1: store.MaxPruneBatch,
		1 << 30:                 store.MaxPruneBatch,
	} {
		if got := pruneBatchSize(in); got != want {
			t.Errorf("pruneBatchSize(%d) = %d, want %d", in, got, want)
		}
	}
}

// TestPruneHistoryYieldsBetweenBatches: after each full batch the prune pauses
// for at least minYield, so writers queued on SQLite's lock run between
// batches. A batch with fewer candidates ends the prune without a pause, and a
// cancelled context ends the pause at once.
func TestPruneHistoryYieldsBetweenBatches(t *testing.T) {
	s, _ := openTest(t)
	seed(t, s)
	ctx := t.Context()
	for i := range 5 {
		id := fmt.Sprintf("e%d", i)
		must(t, s.AppendEvent(ctx, eventAt(id, pruneOld), []store.Delivery{
			deliveryWith("d-"+id, id, "s1", store.DeliveryDelivered),
		}))
	}
	const yield = 40 * time.Millisecond
	start := time.Now()
	res, err := s.pruneHistory(ctx, pruneBefore, time.Time{}, 2, yield, nil)
	must(t, err)
	// Batches of 2, 2 and 1: two full batches, two pauses.
	if took := time.Since(start); res.Events != 5 || took < 2*yield {
		t.Fatalf("prune = %+v in %v, want 5 events in at least %v", res, took, 2*yield)
	}

	for i := range 4 {
		id := fmt.Sprintf("f%d", i)
		must(t, s.AppendEvent(ctx, eventAt(id, pruneOld), []store.Delivery{
			deliveryWith("d-"+id, id, "s1", store.DeliveryDelivered),
		}))
	}
	cctx, cancel := context.WithCancel(ctx)
	start = time.Now()
	res, err = s.pruneHistory(cctx, pruneBefore, time.Time{}, 2, time.Hour, cancel)
	if !errors.Is(err, context.Canceled) || res.Events != 2 || time.Since(start) > 10*time.Second {
		t.Fatalf("cancelled during the pause: prune = %+v, %v", res, err)
	}
}

// TestPruneHistorySessionsAfterEventFailure: a failing event part does not
// stop the UI session prune, and the prune returns the event error.
func TestPruneHistorySessionsAfterEventFailure(t *testing.T) {
	s, _ := openTest(t)
	seed(t, s)
	ctx := t.Context()
	must(t, s.AppendEvent(ctx, eventAt("e1", pruneOld), []store.Delivery{deliveryWith("d-e1", "e1", "s1", store.DeliveryDelivered)}))
	_, err := s.db.ExecContext(ctx, `CREATE TRIGGER test_no_event_delete BEFORE DELETE ON event BEGIN SELECT RAISE(ABORT, 'event delete refused'); END`)
	must(t, err)
	created := t0.Add(-30 * 24 * time.Hour)
	must(t, s.CreateUISession(ctx, store.UISession{
		ID: "01OLDSESSION", Hash: make([]byte, 32), Provider: "github", Subject: "1", Login: "someone",
		CreatedAt: created, LastSeenAt: created, ExpiresAt: created.Add(24 * time.Hour),
	}))
	res, err := s.PruneHistory(ctx, pruneBefore, t0.Add(-store.UISessionRetention), 0)
	if err == nil || !strings.Contains(err.Error(), "event delete refused") {
		t.Fatalf("err = %v, want the event delete error", err)
	}
	if res.UISessions != 1 || res.Events != 0 {
		t.Fatalf("prune = %+v, want 1 UI session and no event", res)
	}
}
