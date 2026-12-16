// Package sender, an optional helper, runs a copy's side of ADR 0150: once it holds an enrolment, it fetches its release's jobs, serves each through the operator's own handler and sends back each result and event.
package sender

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	// MaxJobs is how many jobs one copy holds at once; it asks for no other until it answers one.
	MaxJobs = 8
	// RenewEvery keeps a job's 60-second claim alive with two renewals to spare.
	RenewEvery = 20 * time.Second
	// ClaimLifetime is how long a claim lasts unrenewed, so how long a result is worth sending again.
	ClaimLifetime = 60 * time.Second
	// LogsDeadline is the time a logs read has, today and over the fetch loop alike.
	LogsDeadline = 10 * time.Second
	// TokenLifetime is the longest copy token the platform admits.
	TokenLifetime = 10 * time.Minute
	// FirstBackOff is the first wait after the platform could not answer, doubled on each failure up to LongestBackOff.
	FirstBackOff   = time.Second
	LongestBackOff = time.Minute

	// fetchHold is how long the platform holds a fetch open while no job waits.
	fetchHold = 50 * time.Second
	// callTimeout bounds every request but a fetch, whose hold sets its own bound.
	callTimeout = 20 * time.Second
)

// ErrEnrolmentRefused is the platform refusing the enrolment code, which only a new code from the console answers.
var ErrEnrolmentRefused = errors.New("the platform refused the enrolment code")

// Clock gives the loop its time and its waits, so a test runs a renewal or a back-off without waiting.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// Config is how a copy reaches the platform; with no code and no stored key, Run does nothing.
type Config struct {
	// Origin is the platform's https origin.
	Origin string
	// EnrolmentCode is the one-hour code the console issues, read only when no key is stored.
	EnrolmentCode string
	// KeyFile holds the copy's private key and enrolment, written once with mode 0600.
	KeyFile string
	// BlockID and Version name the release the copy runs, which the platform checks at enrolment when set.
	BlockID, Version string
	Client           *http.Client
	Clock            Clock
	Logf             func(format string, args ...any)
}

// ConfigFromEnv reads the three settings a copy is given; it reads no service-account token, since none may enrol a copy.
func ConfigFromEnv(getenv func(string) string) Config {
	return Config{
		Origin:        getenv("MITSTACK_API_ORIGIN"),
		EnrolmentCode: getenv("MITSTACK_ENROLMENT_CODE"),
		KeyFile:       getenv("MITSTACK_SENDER_KEY_FILE"),
	}
}

// Run serves the jobs of the copy's release through h until ctx ends, and returns nil at once when the copy has no enrolment.
func Run(ctx context.Context, h http.Handler, cfg Config) error {
	cfg = cfg.withDefaults()
	stored, err := loadKey(cfg.KeyFile)
	if err != nil {
		return err
	}
	if stored == nil && cfg.EnrolmentCode == "" {
		cfg.Logf("sender: no enrolment, so this copy serves the platform's calls alone")
		return nil
	}
	if cfg.KeyFile == "" {
		return errors.New("sender: an enrolment code needs MITSTACK_SENDER_KEY_FILE to keep the copy's key in")
	}
	origin, err := httpsOrigin(cfg.Origin)
	if err != nil {
		return err
	}
	c := &copyClient{cfg: cfg, origin: origin}
	if stored == nil {
		if stored, err = c.enrol(ctx); err != nil {
			return err
		}
	}
	c.key = stored
	return c.fetchLoop(ctx, h)
}

func (cfg Config) withDefaults() Config {
	if cfg.Client == nil {
		cfg.Client = &http.Client{}
	}
	if cfg.Clock == nil {
		cfg.Clock = realClock{}
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	return cfg
}

func httpsOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Host == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.User != nil {
		return "", fmt.Errorf("sender: MITSTACK_API_ORIGIN %q must be an https origin with no path", raw)
	}
	return "https://" + u.Host, nil
}

// copyClient is one enrolled copy talking to the platform.
type copyClient struct {
	cfg    Config
	origin string
	key    *storedKey

	tokenMu sync.Mutex
	token   string
	expires time.Time
}

// fetchLoop asks for a job whenever the copy holds fewer than MaxJobs, and the platform's held answer is its only wait.
func (c *copyClient) fetchLoop(ctx context.Context, h http.Handler) error {
	slots := make(chan struct{}, MaxJobs)
	var jobs sync.WaitGroup
	defer jobs.Wait()
	backOff := backOff{clock: c.cfg.Clock}
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		j, err := c.fetch(ctx)
		switch {
		case ctx.Err() != nil:
			return nil
		case errors.Is(err, errRetry):
			<-slots
			c.cfg.Logf("sender: fetch: %v", err)
			if !backOff.wait(ctx) {
				return nil
			}
			continue
		case err != nil:
			return err
		}
		backOff.reset()
		if j == nil {
			<-slots
			continue
		}
		jobs.Add(1)
		go func() {
			defer jobs.Done()
			defer func() { <-slots }()
			c.serve(ctx, h, *j)
		}()
	}
}

// errRetry marks a failure the platform or the network may recover from, which the loop waits out.
var errRetry = errors.New("the platform could not answer")

type backOff struct {
	clock Clock
	next  time.Duration
}

func (b *backOff) reset() { b.next = 0 }

// wait answers false when ctx ends first.
func (b *backOff) wait(ctx context.Context) bool {
	b.next = min(max(b.next*2, FirstBackOff), LongestBackOff)
	select {
	case <-b.clock.After(b.next):
		return true
	case <-ctx.Done():
		return false
	}
}
