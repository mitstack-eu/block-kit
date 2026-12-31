// Package cicheck is the JSON a github.workflow-file carries in its ciCheckContribution output, the checks it offers an app's CI pipeline.
package cicheck

const (
	OnPullRequest = "pull_request"
	OnDelivery    = "delivery"
)

const (
	RuntimeBash = "bash"
	RuntimeNode = "node"
)

type Contribution struct {
	Checks []Check `json:"checks"`
}

type Check struct {
	Name         string            `json:"name"`
	Uses         string            `json:"uses,omitempty"`
	When         string            `json:"when"`
	With         map[string]string `json:"with,omitempty"`
	Secrets      []string          `json:"secrets,omitempty"`
	NeedsAppRepo bool              `json:"needsAppRepo,omitempty"`
	Script       string            `json:"script,omitempty"`
	Runtime      string            `json:"runtime,omitempty"`
	MustPass     bool              `json:"mustPass,omitempty"`
}
