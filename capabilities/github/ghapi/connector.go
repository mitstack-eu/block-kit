package ghapi

import (
	"cmp"
	"context"
	"net/http"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	classMissingAccess = "missing-github-access"
	classUntrustedBase = "untrusted-api-base"

	connectorTimeout = 30 * time.Second
)

// Connector makes the client a request's GitHub connection stands for; a block keeps one for its process, so every client it makes shares its Holds when that is set.
type Connector struct {
	// NewClient, when set, makes the client on a base already trusted, which a test sets to reach its fake; nil makes one that gives up after 30 seconds.
	NewClient func(base, token string) *Client
	Holds     *Holds
}

// Client refuses a request that carries no GitHub token and one whose connection names a host the operator does not trust, and has the form landing.Observer takes its client by.
func (n Connector) Client(_ context.Context, d contract.Desired) (*Client, error) {
	token := d.Secrets["github"]["token"]
	if token == "" {
		return nil, handler.Refuse(classMissingAccess,
			"the GitHub connection is missing: secrets.github.token is empty, so no repository can be read or written; reconnect GitHub and retry")
	}
	base, err := BaseFromEnv(cmp.Or(d.Instances["github"].Endpoint, "https://"+APIGitHubHost))
	if err != nil {
		return nil, handler.Refuse(classUntrustedBase, "github api base rejected: %v", err)
	}
	newClient := n.NewClient
	if newClient == nil {
		newClient = defaultConnectorClient
	}
	c := newClient(base.String(), token)
	if n.Holds != nil {
		c.Holds = n.Holds
	}
	return c, nil
}

func defaultConnectorClient(base, token string) *Client {
	return NewClient(base, token, &http.Client{Timeout: connectorTimeout})
}
