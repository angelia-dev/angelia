package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("fakeidp", "err", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("fakeidp", flag.ContinueOnError)
	listen := fs.String("listen", "127.0.0.1:18081", "loopback host:port to listen on")
	clientID := fs.String("client-id", "angelia-e2e", "the OAuth client id")
	redirectURI := fs.String("redirect-uri", "http://127.0.0.1:18080/ui/auth/callback/e2e", "the client's registered redirect URI")
	secretEnv := fs.String("client-secret-env", "E2E_OIDC_CLIENT_SECRET", "environment variable holding the client secret")
	u := User{}
	fs.StringVar(&u.Subject, "subject", "e2e-admin", "the sub claim of the signed-in user")
	fs.StringVar(&u.Email, "email", "e2e-admin@example.com", "the email claim")
	fs.StringVar(&u.Name, "name", "E2E Admin", "the name claim")
	fs.StringVar(&u.Username, "username", "e2e-admin", "the preferred_username claim")
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("flags: %w", err)
	}
	host, _, err := net.SplitHostPort(*listen)
	if ip := net.ParseIP(host); err != nil || ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("-listen %q: a loopback IP address and port only", *listen)
	}
	secret := os.Getenv(*secretEnv)
	if secret == "" {
		return fmt.Errorf("%s is not set", *secretEnv)
	}
	prov, err := New("http://"+*listen, *clientID, secret, *redirectURI, u)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: *listen, Handler: prov.Handler(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()
	slog.Info("fakeidp listening", "issuer", prov.Issuer)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("listen: %w", err)
	}
	return nil
}
