package ghapi_test

// A block's Connector turns a request's GitHub connection into a client on a trusted host, refuses a request without one, and shares a rate-limit hold between requests.

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

func connected(endpoint, token string) contract.Desired {
	return contract.Desired{Identity: contract.Identity{Instances: map[string]contract.InstanceConfig{"github": {Name: "GitHub", Endpoint: endpoint}}},
		Secrets: map[string]map[string]string{"github": {"token": token}}}
}

func TestConnector_CallsTheConnectionsHostWithItsTokenAndGitHubItselfWhenItNamesNone(t *testing.T) {
	t.Setenv(ghapi.HostsEnv, "github.example.com")
	for endpoint, want := range map[string]string{"": "https://api.github.com", "https://api.github.com": "https://api.github.com", "https://github.example.com": "https://github.example.com"} {
		c, err := ghapi.Connector{}.Client(context.Background(), connected(endpoint, token))

		if err != nil || c.Base != want || c.Token != token {
			t.Errorf("Client for the endpoint %q = %+v, %v; want one on %s with the connection's token", endpoint, c, err, want)
			continue
		}
		if c.HTTP == nil || c.HTTP.Timeout != 30*time.Second {
			t.Errorf("Client for the endpoint %q calls through %+v; want an HTTP client that gives up after 30 seconds", endpoint, c.HTTP)
		}
	}
}

func TestConnector_RefusesARequestItCannotCallGitHubFor(t *testing.T) {
	for name, tc := range map[string]struct {
		d           contract.Desired
		class, says string
	}{
		"no GitHub connection":   {contract.Desired{}, "missing-github-access", "secrets.github.token is empty"},
		"an empty token":         {connected("https://api.github.com", ""), "missing-github-access", "reconnect GitHub and retry"},
		"a host off the list":    {connected("https://evil.example", token), "untrusted-api-base", "github api base rejected"},
		"a host without its TLS": {connected("http://api.github.com", token), "untrusted-api-base", "github api base rejected"},
	} {
		t.Run(name, func(t *testing.T) {
			made := 0
			connector := ghapi.Connector{NewClient: func(base, token string) *ghapi.Client {
				made++
				return ghapi.NewClient(base, token, http.DefaultClient)
			}}

			c, err := connector.Client(context.Background(), tc.d)

			if refused := (*handler.Refused)(nil); !errors.As(err, &refused) || refused.Class != tc.class || !strings.Contains(refused.Detail, tc.says) {
				t.Errorf("Client = %v; want the refusal %s saying %q", err, tc.class, tc.says)
			}
			if c != nil || made != 0 {
				t.Errorf("Client = %+v after making %d clients; want none made for a refused request", c, made)
			}
		})
	}
}

func TestConnector_ClientsOfOneConnectorShareARateLimitHold(t *testing.T) {
	now := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	f := &fakeGitHub{fallback: &reply{status: http.StatusTooManyRequests}}
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	connector := ghapi.Connector{Holds: ghapi.NewHolds(func() time.Time { return now }),
		NewClient: func(_, token string) *ghapi.Client { return ghapi.NewClient(srv.URL, token, srv.Client()) }}

	for request := range 2 {
		c, err := connector.Client(context.Background(), connected("", token))
		if err != nil {
			t.Fatalf("Client for request %d = %v", request+1, err)
		}
		if _, err := c.ReadRepository(context.Background(), "acme/widget"); !errors.Is(err, ghapi.ErrRateLimited) {
			t.Errorf("the call of request %d = %v; want ErrRateLimited", request+1, err)
		}
	}

	if sent := f.keys(); len(sent) != 1 {
		t.Errorf("GitHub got %q; want one call, since the first refusal holds the next request's client", sent)
	}
}
