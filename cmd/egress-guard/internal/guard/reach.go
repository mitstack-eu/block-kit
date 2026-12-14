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

// Follow fetches the route's set, applies each version it has not applied yet, and fetches again, until ctx ends.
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
		job, retryAfter, err := route.fetch(ctx, client, endpoint, after)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			wait := backoff
			if retryAfter > 0 {
				wait = retryAfter
			}
			g.log.WithFields(logrus.Fields{"after": after, "retry_in": wait.String(), "error": err.Error()}).Error("egress guard could not fetch its set")
			if err := waitFor(ctx, wait); err != nil {
				return err
			}
			backoff = min(2*backoff, lastBackoff)
			continue
		}
		backoff = firstBackoff
		if job.Version != after {
			g.Apply(job)
			after = job.Version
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
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" {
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
		seconds, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
		return Job{}, time.Duration(max(seconds, 0)) * time.Second, fmt.Errorf("the reach route answered %s", resp.Status)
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
