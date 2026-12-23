// Package cicheck is the JSON a github.workflow-file carries in its ciCheckContribution output, the checks it offers an app's CI pipeline.
package cicheck

const (
	OnPullRequest = "pull_request"
	OnDelivery    = "delivery"
)

type Contribution struct {
	Checks []Check `json:"checks"`
}

type Check struct {
	Name         string            `json:"name"`
	Uses         string            `json:"uses"`
	When         string            `json:"when"`
	With         map[string]string `json:"with,omitempty"`
	Secrets      []string          `json:"secrets,omitempty"`
	NeedsAppRepo bool              `json:"needsAppRepo,omitempty"`
}
