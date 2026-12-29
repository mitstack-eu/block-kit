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
	// RenewEvery leaves a second renewal to keep a job's claim when the first after an accepted message fails.
	RenewEvery = 20 * time.Second
	// ClaimLifetime is how long the platform holds a claim unrenewed, kept here because no answer of the platform names it, and so also how long a result is worth sending again.
	ClaimLifetime  = 60 * time.Second
	LogsDeadline   = 10 * time.Second
	TokenLifetime  = 10 * time.Minute
	FirstBackOff   = time.Second
	LongestBackOff = time.Minute
	// LongestRetryAfter bounds the wait a 429's Retry-After names, so no answer holds a copy idle for longer.
	LongestRetryAfter = 15 * time.Minute

	fetchHold   = 50 * time.Second
	callTimeout = 20 * time.Second
)

// ErrEnrolmentRefused is the platform refusing the enrolment code, which only a new code from the console answers.
var ErrEnrolmentRefused = errors.New("the platform refused the enrolment code")

// ErrReleaseNotAdmitted is a fetch answered 403: the platform holds no verified record of the copy's release, which no retry changes.
var ErrReleaseNotAdmitted = errors.New("the platform refuses this copy's release, which has no verified release record")

// Clock gives the loop its time and its waits, so a test runs a renewal or a back-off without waiting.
type Clock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// The settings a copy is given, which an operator's deployment sets by these names.
const (
	OriginSetting        = "MITSTACK_API_ORIGIN"
	EnrolmentCodeSetting = "MITSTACK_ENROLMENT_CODE"
	// TokenFileSetting names the file holding the token the copy's cluster issued it, which the cluster renews in place.
	TokenFileSetting = "MITSTACK_PLATFORM_TOKEN_FILE"
	KeyFileSetting   = "MITSTACK_SENDER_KEY_FILE"
	JWKSURLSetting   = "MITSTACK_JWKS_URL"
)

// JWKSPath is where the platform publishes its signing keys beneath its origin.
const JWKSPath = "/.well-known/jwks.json"

// Config is how a copy reaches the platform; a code wins over a token file, a token file must be readable at start even when a stored key fits, and BlockID and Version, when unset, come from a handler that names its release.
type Config struct {
	Origin           string
	EnrolmentCode    string
	TokenFile        string
	KeyFile          string
	BlockID, Version string
	// Client's *http.Transport, or the process's when it names none, is copied without what RegisterProtocol added to it, so the copy opens connections of its own; a transport of any other type is used as it is and keeps its connections.
	Client *http.Client
	Clock  Clock
	Logf   func(format string, args ...any)
}

// ConfigFromEnv reads the settings a copy is given.
func ConfigFromEnv(getenv func(string) string) Config {
	return Config{
		Origin:        getenv(OriginSetting),
		EnrolmentCode: getenv(EnrolmentCodeSetting),
		TokenFile:     getenv(TokenFileSetting),
		KeyFile:       getenv(KeyFileSetting),
	}
}

// JWKSURLFromEnv lets a copy given only MITSTACK_API_ORIGIN still name the platform's signing keys, refusing an origin Run refuses, and answers empty when neither setting names them.
func JWKSURLFromEnv(getenv func(string) string) (string, error) {
	if set := getenv(JWKSURLSetting); strings.TrimSpace(set) != "" {
		return set, nil
	}
	raw := getenv(OriginSetting)
	if raw == "" {
		return "", nil
	}
	origin, err := httpsOrigin(raw)
	if err != nil {
		return "", err
	}
	return origin + JWKSPath, nil
}

// ReleaseNamer names the block and version a copy serves, as *handler.Handler does.
type ReleaseNamer interface {
	Release() (blockID, version string)
}

// Run serves the jobs of the copy's release through h until ctx ends, and returns nil at once when the copy has no enrolment.
func Run(ctx context.Context, h http.Handler, cfg Config) error {
	return run(ctx, ctx, h, cfg, newInFlight())
}

func run(ctx, jobsCtx context.Context, h http.Handler, cfg Config, held *inFlight) error {
	cfg = cfg.withDefaults()
	stored, err := loadKey(cfg.KeyFile)
	if err != nil {
		return err
	}
	byToken := cfg.EnrolmentCode == "" && cfg.TokenFile != ""
	if stored == nil && cfg.EnrolmentCode == "" && !byToken {
		cfg.Logf("sender: no enrolment, since neither %s nor %s is set, so this copy serves the platform's calls alone", EnrolmentCodeSetting, TokenFileSetting)
		return nil
	}
	if cfg.EnrolmentCode != "" && cfg.KeyFile == "" {
		return fmt.Errorf("sender: an enrolment code needs %s to keep the copy's key in", KeyFileSetting)
	}
	origin, err := httpsOrigin(cfg.Origin)
	if err != nil {
		return err
	}
	if byToken {
		if cfg, err = withRelease(cfg, h); err != nil {
			return err
		}
		if _, err := readToken(cfg.TokenFile); err != nil {
			return err
		}
	}
	c := &copyClient{cfg: cfg, origin: origin, byToken: byToken, held: held, connections: ownConnections(cfg.Client, cfg.Clock)}
	defer c.connections.close()
	switch {
	case stored == nil:
	case cfg.EnrolmentCode != "" && stored.CodeHash != codeHash(cfg.EnrolmentCode):
		cfg.Logf("sender: this copy was given a new enrolment code, so it enrols again")
		stored = nil
	case byToken && (stored.BlockID != cfg.BlockID || stored.Version != cfg.Version):
		cfg.Logf("sender: this copy runs %s %s, which its stored key was not enrolled for, so it enrols again with its cluster's token", cfg.BlockID, cfg.Version)
		stored = nil
	}
	if stored == nil {
		if stored, err = c.enrol(ctx); err != nil {
			return err
		}
	}
	c.key = stored
	return c.fetchLoop(ctx, jobsCtx, h)
}

// withRelease fills the release a token enrolment names from h when the config names none, since the platform admits a token only for a release.
func withRelease(cfg Config, h http.Handler) (Config, error) {
	named, _ := h.(ReleaseNamer)
	if cfg = releaseNamedBy(cfg, named); cfg.BlockID == "" || cfg.Version == "" {
		return cfg, fmt.Errorf("sender: a copy enrolling by %s needs Config.BlockID and Config.Version, or a handler that names its release", TokenFileSetting)
	}
	return cfg, nil
}

func releaseNamedBy(cfg Config, named ReleaseNamer) Config {
	if cfg.BlockID == "" && cfg.Version == "" && named != nil {
		cfg.BlockID, cfg.Version = named.Release()
	}
	return cfg
}

func (cfg Config) withDefaults() Config {
	client := http.Client{}
	if cfg.Client != nil {
		client = *cfg.Client
	}
	// A redirect would carry the enrolment code or the copy's token to an address the platform never named.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	cfg.Client = &client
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
		return "", fmt.Errorf("sender: %s must be an https origin with no user, path or query", OriginSetting)
	}
	return "https://" + u.Host, nil
}

type copyClient struct {
	cfg         Config
	origin      string
	byToken     bool
	held        *inFlight
	connections *connections

	// tokenMu guards key too, since a token copy enrols again while its jobs sign with the key.
	tokenMu sync.Mutex
	key     *storedKey
	token   string
	expires time.Time
}

// fetchLoop asks for a job whenever the copy holds fewer than MaxJobs; between answers it waits only on the platform's held fetch, on the wait a 429 names, or on a back-off after another answer it could not use; it looks at ctx again after the select, which picks at random when a slot is free as ctx ends.
func (c *copyClient) fetchLoop(ctx, jobsCtx context.Context, h http.Handler) error {
	slots := make(chan struct{}, MaxJobs)
	var jobs sync.WaitGroup
	defer jobs.Wait()
	defer close(c.held.asked)
	backOff := backOff{clock: c.cfg.Clock}
	for {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil
		}
		if ctx.Err() != nil {
			return nil
		}
		asked := c.cfg.Clock.Now()
		j, err := c.fetch(ctx, jobsCtx)
		switch {
		case j != nil && jobsCtx.Err() != nil:
			c.cfg.Logf("sender: fetch: job %s arrived as this copy ended its jobs, so it is not started here and its claim lapses", j.Job)
			return nil
		case j != nil:
		case ctx.Err() != nil:
			if cut := (cutOff{}); errors.As(err, &cut) {
				c.cfg.Logf("sender: fetch: %v", cut)
			}
			return nil
		case errors.Is(err, errRetry):
			<-slots
			c.cfg.Logf("sender: fetch: %v", err)
			var refusal busy
			errors.As(err, &refusal)
			if !backOff.wait(ctx, refusal.retryAfter) {
				return nil
			}
			continue
		case errors.Is(err, errEnrolmentGone) && c.byToken:
			<-slots
			if !backOff.wait(ctx, 0) {
				return nil
			}
			k, err := c.enrol(ctx)
			if ctx.Err() != nil {
				return nil
			}
			if err != nil {
				return err
			}
			c.replaceKey(k)
			continue
		case err != nil:
			return err
		}
		backOff.reset()
		if j == nil {
			<-slots
			if c.cfg.Clock.Now().Sub(asked) < FirstBackOff && !backOff.wait(ctx, 0) {
				return nil
			}
			continue
		}
		jobs.Add(1)
		c.held.add(j.Job)
		go func() {
			defer jobs.Done()
			defer func() { <-slots }()
			defer c.held.remove(j.Job)
			c.serve(jobsCtx, h, *j)
		}()
	}
}

var errRetry = errors.New("the platform could not answer")

type busy struct {
	retryAfter time.Duration
	detail     string
}

func (b busy) Error() string { return b.detail }
func (b busy) Unwrap() error { return errRetry }

type backOff struct {
	clock Clock
	next  time.Duration
}

func (b *backOff) reset() { b.next = 0 }

// wait waits the time the platform asked for, or, when it asked none, a back-off doubling from FirstBackOff to LongestBackOff.
func (b *backOff) wait(ctx context.Context, asked time.Duration) bool {
	d := asked
	if d <= 0 {
		b.next = min(max(b.next*2, FirstBackOff), LongestBackOff)
		d = b.next
	}
	select {
	case <-b.clock.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}
