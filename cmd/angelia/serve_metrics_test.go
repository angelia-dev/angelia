package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// serveAndGet runs `serve` with args and returns the status and body of GET path.
func serveAndGet(t *testing.T, path string, args ...string) (int, string) {
	t.Helper()
	return serveAndGetCfg(t, "", path, args...)
}

// serveAndGetCfg is serveAndGet with extra lines in the instance config.
func serveAndGetCfg(t *testing.T, extra, path string, args ...string) (int, string) {
	t.Helper()
	t.Setenv("ANGELIA_CONFIG", "")
	addr := freeAddr(t)
	cfg := writeCfg(t, fmt.Sprintf("listen: %q\n", addr)+extra)
	root := newRootCmd()
	root.SetOut(&syncBuf{})
	root.SetErr(&syncBuf{})
	root.SetArgs(append([]string{"serve", "--config", cfg, "--roles=worker", "--drain-timeout=2s"}, args...))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	defer func() {
		cancel()
		select {
		case err := <-done:
			_ = err
		case <-time.After(5 * time.Second):
			t.Error("serve did not exit")
		}
	}()
	for range startPolls {
		resp, err := http.Get("http://" + addr + path)
		if err == nil {
			defer func() { _ = resp.Body.Close() }()
			b, _ := io.ReadAll(resp.Body)
			return resp.StatusCode, string(b)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server did not start")
	return 0, ""
}

// /metrics is served on the listen address by default.
func TestServeMetrics(t *testing.T) {
	code, body := serveAndGet(t, "/metrics")
	if code != http.StatusOK || !strings.Contains(body, "angelia_build_info{") {
		t.Fatalf("GET /metrics = %d\n%s", code, body)
	}
}

func TestServeMetricsDisabled(t *testing.T) {
	if code, _ := serveAndGet(t, "/metrics", "--metrics=false"); code != http.StatusNotFound {
		t.Fatalf("GET /metrics with --metrics=false = %d, want 404", code)
	}
}

// With metrics.listen set, /metrics moves to that address: the main address
// answers 404 and keeps the health endpoints (#325), in every role.
func TestServeMetricsSeparateListen(t *testing.T) {
	for _, role := range []string{"worker", "api", "scheduler", "dispatcher"} {
		t.Run(role, func(t *testing.T) {
			metricsAddr := freeAddr(t)
			extra := fmt.Sprintf("metrics:\n  listen: %q\ndatabase:\n  dsn: %q\n",
				metricsAddr, "sqlite://"+filepath.ToSlash(filepath.Join(t.TempDir(), "a.db")))
			main, other := serveTwo(t, extra, metricsAddr, "--roles="+role)
			if code, body := other("/metrics"); code != http.StatusOK || !strings.Contains(body, "angelia_build_info{") {
				t.Errorf("metrics address /metrics = %d\n%s", code, body)
			}
			if code, _ := other("/healthz"); code != http.StatusNotFound {
				t.Errorf("metrics address /healthz = %d, want 404", code)
			}
			if code, _ := main("/metrics"); code != http.StatusNotFound {
				t.Errorf("main address /metrics = %d, want 404", code)
			}
			for _, p := range []string{"/healthz", "/readyz"} {
				if code, _ := main(p); code != http.StatusOK {
					t.Errorf("main address %s = %d", p, code)
				}
			}
		})
	}
}

// --metrics=false turns the endpoint off: metrics.listen is not opened.
func TestServeMetricsDisabledSeparateListen(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = busy.Close() }()
	extra := fmt.Sprintf("metrics:\n  listen: %q\n", busy.Addr().String())
	if code, _ := serveAndGetCfg(t, extra, "/metrics", "--metrics=false"); code != http.StatusNotFound {
		t.Fatalf("GET /metrics = %d, want 404", code)
	}
}

// serveTwo runs serve until the test ends and returns a GET for the listen
// address and one for metricsAddr.
func serveTwo(t *testing.T, extra, metricsAddr string, args ...string) (main, other func(string) (int, string)) {
	t.Helper()
	t.Setenv("ANGELIA_CONFIG", "")
	addr := freeAddr(t)
	cfg := writeCfg(t, fmt.Sprintf("listen: %q\n", addr)+extra)
	root := newRootCmd()
	root.SetOut(&syncBuf{})
	root.SetErr(&syncBuf{})
	root.SetArgs(append([]string{"serve", "--config", cfg, "--drain-timeout=2s"}, args...))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- root.ExecuteContext(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("serve: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("serve did not exit")
		}
	})
	get := func(base string) func(string) (int, string) {
		return func(path string) (int, string) {
			t.Helper()
			for range startPolls {
				resp, err := http.Get("http://" + base + path)
				if err == nil {
					defer func() { _ = resp.Body.Close() }()
					b, _ := io.ReadAll(resp.Body)
					return resp.StatusCode, string(b)
				}
				time.Sleep(20 * time.Millisecond)
			}
			t.Fatalf("GET %s%s: server did not answer", base, path)
			return 0, ""
		}
	}
	return get(addr), get(metricsAddr)
}

// With every role and the admin UI mounted on the main address, no route
// there catches /metrics once it moved.
func TestServeMetricsSeparateListenWithUI(t *testing.T) {
	t.Setenv("AGL_TEST_UI_SECRET", "test-client-secret-0001")
	metricsAddr := freeAddr(t)
	extra := fmt.Sprintf("metrics:\n  listen: %q\ndatabase:\n  dsn: %q\n",
		metricsAddr, "sqlite://"+filepath.ToSlash(filepath.Join(t.TempDir(), "a.db"))) +
		uiYAML("client_secret_env: AGL_TEST_UI_SECRET")
	main, other := serveTwo(t, extra, metricsAddr, "--roles=all")
	if code, _ := main("/ui/"); code != http.StatusOK {
		t.Fatalf("GET /ui/ = %d: the UI is not mounted", code)
	}
	if code, _ := main("/metrics"); code != http.StatusNotFound {
		t.Errorf("main address /metrics = %d, want 404", code)
	}
	if code, _ := other("/metrics"); code != http.StatusOK {
		t.Errorf("metrics address /metrics = %d", code)
	}
}
