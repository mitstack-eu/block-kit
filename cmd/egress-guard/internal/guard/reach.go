package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/sirupsen/logrus"
)

// ReachRoute names the platform's reach route for one subscription, which answers each fetch with the current set and holds a fetch whose after already names it.
type ReachRoute struct {
	Origin       string
	Subscription string
	Caller       string
	// TokenFile holds the guard's bearer token, read afresh for each fetch, since its holder renews it in place.
	TokenFile string
	Client    *http.Client
}

const (
	maxJob       = 8 << 20
	firstBackoff = time.Second
	lastBackoff  = 30 * time.Second
)

// fetchLimit bounds one fetch, header and set alike: the route holds it for its hold limit at most, and the margin carries the answer back.
var fetchLimit = egressnames.ReachHoldLimit + 15*time.Second

// errEnds marks a refused token or a subscription gone: Follow ends on it so the restarted guard reads its token afresh and refuses every call until its first set lands, while any other failure may pass and is retried with the set held until its maximum age.
var errEnds = errors.New("so the guard ends and its restart reads its token afresh")

// Follow fetches the route's set, applies each version it has not applied yet, and fetches again, until ctx ends or the route refuses the guard for good.
func (g *Guard) Follow(ctx context.Context, route ReachRoute) error {
	endpoint, err := route.endpoint()
	if err != nil {
		return err
	}
	client := route.Client
	if client == nil {
		client = &http.Client{}
	}
	after, backoff := "", firstBackoff
	for {
		asked := time.Now()
		job, retryAfter, err := route.fetch(ctx, client, endpoint, after)
		message := "egress guard could not fetch its set"
		if err == nil && job.Version != after {
			message = "egress guard refused the set it fetched"
			if err = g.Apply(job); err != nil {
				// The held set is narrowed now, so it no longer is the version after names, and the route must answer its current set at once.
				after = ""
			}
		}
		switch {
		case ctx.Err() != nil:
			return ctx.Err()
		case errors.Is(err, errEnds):
			return err
		case err != nil:
			wait := backoff
			if retryAfter > 0 {
				wait = retryAfter
			}
			g.log.WithFields(logrus.Fields{"after": after, "version": job.Version, "retry_in": wait.String(), "error": err.Error()}).Error(message)
			if err := waitFor(ctx, wait); err != nil {
				return err
			}
			backoff = min(2*backoff, lastBackoff)
			continue
		}
		backoff = firstBackoff
		if job.Version != after {
			after = job.Version
			continue
		}
		g.confirm()
		// An unchanged answer sooner than the first backoff waits out the rest, so a route that stops holding is not asked in a tight loop.
		if err := waitFor(ctx, firstBackoff-time.Since(asked)); err != nil {
			return err
		}
	}
}

func (route ReachRoute) endpoint() (*url.URL, error) {
	origin, err := url.Parse(route.Origin)
	if err != nil || origin.Scheme != "https" || origin.Host == "" {
		return nil, fmt.Errorf("the reach route's origin %q is no https origin", route.Origin)
	}
	if route.Subscription == "" || strings.Contains(route.Subscription, "/") {
		return nil, fmt.Errorf("the subscription %q names no single path segment", route.Subscription)
	}
	return origin.JoinPath("v1", "reach", route.Subscription), nil
}

func (route ReachRoute) fetch(ctx context.Context, client *http.Client, endpoint *url.URL, after string) (Job, time.Duration, error) {
	raw, err := os.ReadFile(route.TokenFile)
	if err != nil {
		return Job{}, 0, fmt.Errorf("reading the guard's token: %w", err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return Job{}, 0, fmt.Errorf("the token file %s holds no token", route.TokenFile)
	}
	query := url.Values{}
	if after != "" {
		query.Set("after", after)
	}
	if route.Caller != "" {
		query.Set("caller", route.Caller)
	}
	target := *endpoint
	target.RawQuery = query.Encode()
	ctx, cancel := context.WithTimeout(ctx, fetchLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return Job{}, 0, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return Job{}, 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, maxJob))
		wait, err := retryAfter(resp)
		return Job{}, wait, err
	}
	var job Job
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxJob)).Decode(&job); err != nil {
		return Job{}, 0, fmt.Errorf("the reach route's answer cannot be read: %w", err)
	}
	if job.Version == "" {
		return Job{}, 0, errors.New("the reach route's answer names no version")
	}
	return job, 0, nil
}

// retryAfter returns the error a refusal is, and the wait its Retry-After asks for, capped at the longest backoff.
func retryAfter(resp *http.Response) (time.Duration, error) {
	answered := fmt.Errorf("the reach route answered %s", resp.Status)
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return 0, fmt.Errorf("%w, %w", answered, errEnds)
	}
	header := resp.Header.Get("Retry-After")
	if header == "" {
		return 0, answered
	}
	seconds, err := strconv.Atoi(header)
	if err != nil || seconds < 0 {
		return 0, fmt.Errorf("%w with a Retry-After %q that names no number of seconds", answered, header)
	}
	return time.Duration(min(seconds, int(lastBackoff/time.Second))) * time.Second, answered
}

func waitFor(ctx context.Context, wait time.Duration) error {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
