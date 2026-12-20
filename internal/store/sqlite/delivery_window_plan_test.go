package sqlite

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// A delivery list with since/until reads the window from event_created_at_seq
// (migration 00024) and drives the join from event, instead of reading every
// delivery of the listed statuses (story #307).
func TestListDeliveriesPageWindowUsesTheCreatedAtIndex(t *testing.T) {
	s, _ := openTest(t)
	args := []any{
		`["pending","in_flight","delivered","dead"]`, "null", "", int64(1<<63 - 1), "",
		millis(t0.Add(-time.Hour)), millis(t0), 50, // since_ms, until_ms, max_rows
	}
	plan := explain(t, s, listDeliveriesPageWindow, args...)
	t.Logf("plan:\n%s", strings.Join(plan, "\n"))
	joined := strings.Join(plan, "\n")
	if !strings.Contains(joined, "SEARCH e USING INDEX event_created_at_seq (created_at>? AND created_at<?)") {
		t.Errorf("the window query does not range-scan event_created_at_seq:\n%s", joined)
	}
	if !strings.Contains(joined, "SEARCH d USING INDEX sqlite_autoindex_delivery_") || !strings.Contains(joined, "(event_id=?)") {
		t.Errorf("the window query does not look deliveries up by event:\n%s", joined)
	}
	for _, line := range plan {
		if strings.HasPrefix(line, "SCAN e") || strings.HasPrefix(line, "SCAN d") || strings.Contains(line, "delivery_status_next_attempt_at") {
			t.Errorf("the window query reads a whole table or the status index: %s", line)
		}
	}
}

// With a window, ListDeliveryPage runs ListDeliveriesPageWindow. It returns
// the rows that ListDeliveriesPage returns for every filter and cursor.
func TestListDeliveriesPageWindowMatchesListDeliveriesPage(t *testing.T) {
	s, _ := openTest(t)
	seed(t, s)
	ctx := t.Context()
	statuses := []string{store.DeliveryPending, store.DeliveryDelivered, store.DeliveryDead}
	for i := range 12 {
		id := fmt.Sprintf("e%02d", i)
		ds := []store.Delivery{deliveryWith("d"+id+"a", id, "s1", statuses[i%3])}
		if i%2 == 0 {
			ds = append(ds, deliveryWith("d"+id+"b", id, "s2", statuses[(i+1)%3]))
		}
		must(t, s.AppendEvent(ctx, eventAt(id, t0.Add(time.Duration(i)*time.Minute)), ds))
	}
	page := func(windowed bool, p ListDeliveriesPageParams) []ListDeliveriesPageRow {
		t.Helper()
		if !windowed {
			rows, err := s.q.ListDeliveriesPage(ctx, p)
			must(t, err)
			return rows
		}
		wrows, err := s.q.ListDeliveriesPageWindow(ctx, ListDeliveriesPageWindowParams(p))
		must(t, err)
		rows := make([]ListDeliveriesPageRow, len(wrows))
		for i, r := range wrows {
			rows[i] = ListDeliveriesPageRow(r)
		}
		return rows
	}
	key := func(rows []ListDeliveriesPageRow) string {
		out := make([]string, len(rows))
		for i, r := range rows {
			out[i] = fmt.Sprintf("%d/%s", r.EventSeq, r.Delivery.ID)
		}
		return fmt.Sprint(out)
	}
	windows := [][2]int64{{0, 1<<63 - 1}, {millis(t0.Add(3 * time.Minute)), millis(t0.Add(9 * time.Minute))}, {millis(t0.Add(time.Hour)), 1<<63 - 1}}
	for _, w := range windows {
		for _, st := range []string{`["pending","in_flight","delivered","dead"]`, `["dead"]`} {
			for _, subs := range []string{"null", `["s2"]`} {
				for _, before := range []struct {
					seq int64
					id  string
				}{{1<<63 - 1, ""}, {7, ""}, {7, "de06a"}} {
					p := ListDeliveriesPageParams{
						StatusesJson: st, SubscriptionIdsJson: subs, BeforeSeq: before.seq, BeforeID: before.id,
						SinceMs: w[0], UntilMs: w[1], MaxRows: 4,
					}
					want, got := key(page(false, p)), key(page(true, p))
					if got != want {
						t.Errorf("%+v: window query = %s, page query = %s", p, got, want)
					}
				}
			}
		}
	}
}
