package api

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/angelia-dev/angelia/internal/config"
	"github.com/angelia-dev/angelia/internal/store"
	"github.com/angelia-dev/angelia/internal/store/pgtest"
	"github.com/angelia-dev/angelia/internal/store/postgres"
)

// capEnv is an env whose instance caps its watches at n.
func capEnv(t *testing.T, n int, mod ...func(*Options)) *env {
	t.Helper()
	return newEnv(t, append([]func(*Options){func(o *Options) { o.API.MaxWatches = config.WatchLimit(n) }}, mod...)...)
}

func pypiWatch(pkg string) map[string]any {
	return map[string]any{"source": "pypi", "coordinates": map[string]any{"name": pkg}}
}

func (e *env) watchCount() int {
	e.t.Helper()
	return len(e.must(200, e.do("GET", "/v1/watches?limit=500", tokRead, nil)).json(e.t)["items"].([]any))
}

func wantLimit(t *testing.T, r result) {
	t.Helper()
	if r.Status != http.StatusConflict || r.problemType(t) != "watch-limit-reached" {
		t.Fatalf("status %d, want 409 watch-limit-reached: %s", r.Status, r.Body)
	}
	if d, _ := r.json(t)["detail"].(string); !strings.Contains(d, "api.max_watches") {
		t.Errorf("detail %q does not name the setting", d)
	}
}

func TestWatchCapRefusesCreates(t *testing.T) {
	e := capEnv(t, 2)
	e.must(201, e.do("PUT", "/v1/watches/a", tokWrite, pypiWatch("a")))
	// A dry run below the cap creates nothing and takes no place.
	e.must(201, e.do("PUT", "/v1/watches/b?dry_run=true", tokWrite, pypiWatch("b")))
	e.must(201, e.do("PUT", "/v1/watches/b", tokWrite, pypiWatch("b")))

	for _, path := range []string{"/v1/watches/c", "/v1/watches/c?dry_run=true"} {
		wantLimit(t, e.do("PUT", path, tokWrite, pypiWatch("c")))
		wantLimit(t, e.do("PUT", path, tokAdmin, pypiWatch("c"))) // no scope is exempt
		wantLimit(t, e.do("PUT", path, tokWrite, pypiWatch("c"), "If-None-Match", "*"))
		// RFC 9110 §13.2.1: a precondition never replaces another refusal.
		wantLimit(t, e.do("PUT", path, tokWrite, pypiWatch("c"), "If-Match", `"nope"`))
	}
	if n := e.watchCount(); n != 2 {
		t.Fatalf("%d watches, want 2", n)
	}
	// Nothing was written, the target included.
	e.must(404, e.do("GET", "/v1/watches/c", tokRead, nil))
	err := e.st.InAPITx(context.Background(), func(tx store.APITx) error {
		_, err := tx.FindTarget(context.Background(), "pypi", map[string]string{"name": "c"})
		return err
	})
	if !isNotFound(err) {
		t.Errorf("target of the refused watch: %v, want not found", err)
	}
	// A watch on a target that exists adds no fetch but is capped too.
	wantLimit(t, e.do("PUT", "/v1/watches/a2", tokWrite, pypiWatch("a")))

	// Updates, unchanged and retargeting included, are never refused.
	e.must(200, e.do("PUT", "/v1/watches/a", tokWrite, pypiWatch("a")))
	e.must(200, e.do("PUT", "/v1/watches/a", tokWrite, pypiWatch("other")))
	e.must(200, e.do("PUT", "/v1/watches/a?dry_run=true", tokWrite, pypiWatch("a")))
	e.must(412, e.do("PUT", "/v1/watches/a", tokWrite, pypiWatch("a"), "If-None-Match", "*"))

	// A delete frees a place.
	e.must(204, e.do("DELETE", "/v1/watches/a", tokWrite, nil))
	e.must(201, e.do("PUT", "/v1/watches/c", tokWrite, pypiWatch("c")))
}

func TestWatchCapZeroIsNoCap(t *testing.T) {
	e := capEnv(t, 0)
	for i := range 5 {
		name := fmt.Sprintf("w%d", i)
		e.must(201, e.do("PUT", "/v1/watches/"+name, tokWrite, pypiWatch(name)))
	}
}

// Watches of the watch file count but are never refused, and can be adopted
// and updated above the cap.
func TestWatchCapAndWatchFile(t *testing.T) {
	e := capEnv(t, 1)
	const file = `
version: 1
watches:
  - name: f1
    source: pypi
    coordinates: { name: f1 }
  - name: f2
    source: pypi
    coordinates: { name: f2 }
`
	e.applyFile(file) // above the cap
	if n := e.watchCount(); n != 2 {
		t.Fatalf("%d watches, want the 2 of the file", n)
	}
	wantLimit(t, e.do("PUT", "/v1/watches/c", tokWrite, pypiWatch("c")))
	e.must(409, e.do("PUT", "/v1/watches/f1", tokWrite, pypiWatch("f1"))) // managed-by-file, not the cap
	e.must(200, e.do("POST", "/v1/adoptions", tokAdmin, adoptBody(false, "watch/f1", "watch/f2")))
	e.must(200, e.do("PUT", "/v1/watches/f1", tokWrite, pypiWatch("changed")))
	wantLimit(t, e.do("PUT", "/v1/watches/c", tokWrite, pypiWatch("c")))
}

// concurrentCreates creates watches in parallel on an instance with room for
// limit: exactly limit succeed.
func concurrentCreates(t *testing.T, e *env, limit int) {
	t.Helper()
	res := make([]result, 4*limit)
	var wg sync.WaitGroup
	for i := range res {
		name := fmt.Sprintf("w%d", i)
		wg.Go(func() { res[i] = e.do("PUT", "/v1/watches/"+name, tokWrite, pypiWatch(name)) })
	}
	wg.Wait()
	created := 0
	for _, r := range res {
		if r.Status == http.StatusCreated {
			created++
			continue
		}
		wantLimit(t, r)
	}
	if n := e.watchCount(); created != limit || n != limit {
		t.Fatalf("%d created, %d stored, want %d", created, n, limit)
	}
}

func TestWatchCapConcurrentCreates(t *testing.T) {
	t.Run("sqlite", func(t *testing.T) { concurrentCreates(t, capEnv(t, 5), 5) })
	t.Run("postgres", func(t *testing.T) {
		st, err := postgres.Open(t.Context(), pgtest.DSN(t), slog.New(slog.DiscardHandler))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = st.Close() })
		concurrentCreates(t, capEnv(t, 5, func(o *Options) { o.Store = st }), 5)
	})
}
