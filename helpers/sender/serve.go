package sender

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// Serving is what Serve runs: Server, whose Handler answers both the platform's calls and the jobs the copy fetches, on Listener; Config to reach the platform; StopLimit, how long a stop waits for what is in flight; and Release, the kit handler that names the release a token enrolment declares, needed unless Server.Handler or Config names it.
type Serving struct {
	Server    *http.Server
	Listener  net.Listener
	Config    Config
	StopLimit time.Duration
	Release   ReleaseNamer
}

// Serve answers calls on s.Listener and fetches the copy's jobs until ctx ends, then ends the open fetch, starts no other and lets the calls and jobs in flight answer and deliver their results for up to s.StopLimit, ending the jobs still running at that limit; a sender that stops leaves the copy answering calls.
func Serve(ctx context.Context, s Serving) error {
	cfg, err := s.check()
	if err != nil {
		return err
	}
	jobs, endJobs := context.WithCancel(context.WithoutCancel(ctx))
	defer endJobs()
	fetching, endFetching := context.WithCancel(ctx)
	defer endFetching()
	held := newInFlight()
	fetched := startSender(fetching, jobs, s.Server.Handler, cfg, held)
	served := make(chan error, 1)
	go func() { served <- s.Server.Serve(s.Listener) }()

	var failed error
	select {
	case err := <-served:
		failed = fmt.Errorf("sender: serving the platform's calls on %s: %w", s.Listener.Addr(), err)
	case <-ctx.Done():
	}
	endFetching()
	limit, end := context.WithTimeout(context.Background(), s.StopLimit)
	defer end()
	if err := s.Server.Shutdown(limit); err != nil {
		failed = errors.Join(failed, fmt.Errorf("sender: the calls in flight did not answer within %s of the stop: %w", s.StopLimit, err))
	}
	late := s.awaitFetched(limit, fetched, held)
	if late != nil {
		endJobs()
		held.awaitLogged(fetched)
	}
	return errors.Join(failed, late)
}

// check refuses a Serving that cannot serve, and returns its Config with the release Release or Server.Handler names.
func (s Serving) check() (Config, error) {
	cfg := s.Config
	switch {
	case s.Server == nil:
		return cfg, errors.New("sender: the Serving has no Server, so nothing answers the platform's calls")
	case s.Server.Handler == nil:
		return cfg, errors.New("sender: the Serving has no Server.Handler, so nothing answers the platform's calls or the fetched jobs")
	case s.Listener == nil:
		return cfg, errors.New("sender: the Serving has no Listener, so nothing receives the platform's calls")
	case s.StopLimit <= 0:
		return cfg, fmt.Errorf("sender: the Serving has no StopLimit, the time above zero a stop waits for what is in flight; it was given %s", s.StopLimit)
	}
	named := s.Release
	if named == nil {
		named, _ = s.Server.Handler.(ReleaseNamer)
	}
	if named == nil && cfg.BlockID == "" && cfg.Version == "" {
		return cfg, errors.New("sender: the Serving has no Release, the kit handler naming the block and version a token enrolment declares, and its Server.Handler names none")
	}
	return releaseNamedBy(cfg, named), nil
}

// startSender runs the sender through the server's own handler, so a fetched job is answered as the same call to /hook is, and the channel closes once it has returned.
func startSender(fetching, jobs context.Context, h http.Handler, cfg Config, held *inFlight) <-chan struct{} {
	logf := cfg.withDefaults().Logf
	fetched := make(chan struct{})
	go func() {
		defer close(fetched)
		err := run(fetching, jobs, h, cfg, held)
		if err != nil && (!errors.Is(err, context.Canceled) || fetching.Err() == nil) {
			logf("sender: stopped, so this copy fetches no job until it restarts and answers only the platform's calls: %v", err)
		}
	}()
	return fetched
}

// awaitFetched looks at fetched again once the limit has passed, since select picks at random between ready cases and jobs that delivered before a passed limit did not fail.
func (s Serving) awaitFetched(limit context.Context, fetched <-chan struct{}, held *inFlight) error {
	select {
	case <-fetched:
	case <-limit.Done():
	}
	select {
	case <-fetched:
		return nil
	default:
		return fmt.Errorf("sender: the jobs this copy fetched did not deliver their results within %s of the stop%s", s.StopLimit, held.named())
	}
}

// loggedWithin bounds the wait for a cut-off job's log line, which needs no call, so a client that ignores its context cannot hold the stop.
const loggedWithin = time.Second

// awaitLogged waits for the line that names a job still arriving as the jobs end, since the process may exit once Serve returns.
func (f *inFlight) awaitLogged(fetched <-chan struct{}) {
	select {
	case <-f.asked:
	case <-fetched:
	case <-time.After(loggedWithin):
	}
}
