package supervisor

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func testListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	return ln
}

func status(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url) //nolint:gosec,noctx // test URL
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func TestMetricsServerServesOnlyMetrics(t *testing.T) {
	main, met := testListener(t), testListener(t)
	s := &Supervisor{
		Roles:           []Role{NewStub("worker")},
		Listener:        main,
		MetricsListener: met,
		MetricsHandler:  http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("series")) }),
		DrainTimeout:    time.Second,
		Logger:          slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()

	m, h := "http://"+met.Addr().String(), "http://"+main.Addr().String()
	if code, body := status(t, m+"/metrics"); code != http.StatusOK || body != "series" {
		t.Errorf("metrics address /metrics = %d %q", code, body)
	}
	for _, p := range []string{"/healthz", "/readyz", "/"} {
		if code, _ := status(t, m+p); code != http.StatusNotFound {
			t.Errorf("metrics address %s = %d, want 404", p, code)
		}
	}
	if code, _ := status(t, h+"/metrics"); code != http.StatusNotFound {
		t.Errorf("main address /metrics = %d, want 404", code)
	}
	if code, _ := status(t, h+"/healthz"); code != http.StatusOK {
		t.Errorf("main address /healthz = %d", code)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not stop")
	}
	if _, err := net.DialTimeout("tcp", met.Addr().String(), time.Second); err == nil {
		t.Error("metrics listener still open after shutdown")
	}
}

func TestMetricsBindFailureFailsStartup(t *testing.T) {
	busy, main := testListener(t), testListener(t)
	s := &Supervisor{
		Roles:          []Role{NewStub("worker")},
		Listener:       main,
		MetricsListen:  busy.Addr().String(),
		MetricsHandler: http.NotFoundHandler(),
		Logger:         slog.New(slog.DiscardHandler),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "metrics listen") {
		t.Fatalf("Run = %v", err)
	}
	if _, err := net.DialTimeout("tcp", main.Addr().String(), time.Second); err == nil {
		t.Error("main listener left open")
	}
}
