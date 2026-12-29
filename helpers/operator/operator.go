// Package operator, an optional helper, is the whole main of an operator that serves only the kit's own routes: Main reads the operator's settings, calls out through the egress guard, serves the lifecycle calls and fetches the operator's jobs until SIGTERM.
package operator

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/egressforward"
	"github.com/mitstack-eu/block-kit/helpers/sender"
	"github.com/mitstack-eu/block-kit/webhook"
)

const (
	listenSetting     = "LISTEN_ADDR"
	defaultListen     = ":8080"
	readHeaderTimeout = 10 * time.Second
	// defaultStopLimit stays under the 30 seconds Kubernetes waits after SIGTERM before it kills the pod.
	defaultStopLimit = 25 * time.Second
	workEndsWithin   = time.Second
)

// NewConfig builds the block's handler configuration, given where the platform publishes its signing keys and the buffer GET /logs answers from.
type NewConfig func(jwksURL string, logs *webhook.LogBuffer) (handler.Config, error)

type stopping struct {
	limit     time.Duration
	interrupt func()
	wait      func(context.Context) error
}

type Option func(*stopping)

// WithStopLimit replaces the 25 seconds a stop may take, and the operator's host must wait longer than limit before it kills the process.
func WithStopLimit(limit time.Duration) Option {
	return func(s *stopping) { s.limit = limit }
}

// WithWork has the stop call interrupt as it begins, which must return without waiting, and wait once every call has ended or the limit has passed, with a context that ends at the limit; either may be nil.
func WithWork(interrupt func(), wait func(context.Context) error) Option {
	return func(s *stopping) { s.interrupt, s.wait = interrupt, wait }
}

// Main serves the operator newConfig configures until SIGTERM or an interrupt, lets the calls under way finish, and exits 1 naming whatever keeps it from serving.
func Main(newConfig NewConfig, options ...Option) {
	// GET /logs answers only what passes through the standard logger.
	logs := webhook.NewLogBuffer(webhook.MaxRecentLogLines)
	log.SetOutput(io.MultiWriter(os.Stderr, logs.Writer()))
	if err := run(newConfig, logs, options...); err != nil {
		log.Fatal(err)
	}
}

func run(newConfig NewConfig, logs *webhook.LogBuffer, options ...Option) error {
	atStop := stopping{limit: defaultStopLimit}
	for _, option := range options {
		option(&atStop)
	}
	jwksURL, err := signingKeysAddress(os.Getenv)
	if err != nil {
		return err
	}
	if _, err := egressforward.Start(context.Background(), log.Default()); err != nil {
		return fmt.Errorf("starting the egress forwarder: %w", err)
	}
	cfg, err := newConfig(jwksURL, logs)
	if err != nil {
		return err
	}
	h, err := handler.New(cfg)
	if err != nil {
		return fmt.Errorf("building the lifecycle handler: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	addr := listenAddress(os.Getenv)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", addr, err)
	}
	log.Printf("operator listening on %s", listener.Addr())
	server := &http.Server{Handler: routes(h), ReadHeaderTimeout: readHeaderTimeout}
	begin := sync.OnceValue(atStop.begin)
	server.RegisterOnShutdown(func() { begin() })
	err = sender.Serve(ctx, sender.Serving{
		Server:    server,
		Listener:  listener,
		Config:    sender.ConfigFromEnv(os.Getenv),
		StopLimit: atStop.limit,
		Release:   h,
	})
	if err := errors.Join(err, atStop.awaitWork(begin())); err != nil {
		return fmt.Errorf("serving: %w", err)
	}
	return nil
}

// begin interrupts the work and returns when the stop must have ended.
func (s stopping) begin() time.Time {
	deadline := time.Now().Add(s.limit)
	if s.interrupt != nil {
		s.interrupt()
	}
	return deadline
}

// awaitWork gives a wait that honours its context workEndsWithin past the deadline to name what is left.
func (s stopping) awaitWork(deadline time.Time) error {
	if s.wait == nil {
		return nil
	}
	limit, end := context.WithDeadline(context.Background(), deadline)
	defer end()
	ended := make(chan error, 1)
	go func() { ended <- s.wait(limit) }()
	select {
	case err := <-ended:
		return err
	case <-time.After(time.Until(deadline) + workEndsWithin):
		return fmt.Errorf("the work beside the calls did not end within %s of the stop", s.limit)
	}
}

func signingKeysAddress(getenv func(string) string) (string, error) {
	jwksURL, err := sender.JWKSURLFromEnv(getenv)
	if err != nil {
		return "", fmt.Errorf("reading where the platform publishes its signing keys: %w", err)
	}
	if jwksURL == "" {
		return "", fmt.Errorf("%s or %s is required, since the operator checks each call against the platform's signing keys", sender.JWKSURLSetting, sender.OriginSetting)
	}
	return jwksURL, nil
}

func listenAddress(getenv func(string) string) string {
	return cmp.Or(getenv(listenSetting), defaultListen)
}

func routes(h *handler.Handler) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/hook", h.Serve)
	mux.HandleFunc("/logs", h.Serve)
	mux.HandleFunc("/healthz", healthy)
	// A hosting platform may probe the root before it routes traffic to the operator.
	mux.HandleFunc("GET /{$}", healthy)
	return mux
}

// healthy answers as helpers/healthz does without importing it, since the kit's module requires none nested in it.
func healthy(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") }
