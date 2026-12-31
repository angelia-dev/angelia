package storetest

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/angelia-dev/angelia/internal/store"
)

// testCountWatches: CountWatches counts every watch, of either owner, named or
// not; and API transactions that each count and then insert below a limit, as
// the watch cap of the REST API does, never pass the limit between them.
func testCountWatches(t *testing.T, open opener) {
	s := open(t)
	ctx := t.Context()
	must(t, s.CreateTarget(ctx, store.Target{ID: "t1", Kind: "pypi", Coordinates: map[string]string{"name": "requests"}, NextCheckAt: t0, Interval: time.Hour}))
	count := func() (n int64) {
		t.Helper()
		must(t, s.InAPITx(ctx, func(tx store.APITx) (err error) {
			n, err = tx.CountWatches(ctx)
			return err
		}))
		return n
	}
	if n := count(); n != 0 {
		t.Fatalf("empty store: %d watches", n)
	}
	must(t, s.CreateWatch(ctx, store.Watch{ID: "f", TargetID: "t1", Name: "f", ManagedBy: store.ManagedByFile}))
	must(t, s.CreateWatch(ctx, store.Watch{ID: "u", TargetID: "t1"}))
	if n := count(); n != 2 {
		t.Fatalf("%d watches, want 2", n)
	}

	const limit, writers = 5, 8
	full := errors.New("full")
	errs := make([]error, writers)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Go(func() {
			errs[i] = s.InAPITx(ctx, func(tx store.APITx) error {
				n, err := tx.CountWatches(ctx)
				if err != nil {
					return err
				}
				if n >= limit {
					return full
				}
				time.Sleep(window) // every writer would see the same count
				name := fmt.Sprintf("w%d", i)
				return tx.CreateWatch(ctx, store.Watch{ID: name, TargetID: "t1", Name: name, ManagedBy: store.ManagedByAPI})
			})
		})
	}
	wg.Wait()
	refused := 0
	for _, err := range errs {
		switch {
		case errors.Is(err, full):
			refused++
		case err != nil:
			t.Error(err)
		}
	}
	if n := count(); n != limit || refused != writers-(limit-2) {
		t.Fatalf("%d watches and %d refused, want %d and %d", n, refused, limit, writers-(limit-2))
	}
}
