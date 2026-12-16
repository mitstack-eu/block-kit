// Package egressnames holds the names an operator copy, the cluster that runs it and the egress guard must agree on, and CheckBlockID, which accepts a block id only as a lowercase DNS label that a label value and an account name both carry.
package egressnames

import (
	"fmt"
	"regexp"
	"time"
)

// ReachHoldLimit is the longest the platform's reach route holds a fetch whose after already names the current set.
const ReachHoldLimit = 50 * time.Second

const (
	CopyBlockLabel = "mitstack.dev/copy-of-block"
	// GuardNamespaceLabel set to GuardNamespaceValue marks a namespace whose pods may reach the guard, and a guard-only namespace carries it too.
	GuardNamespaceLabel = "mitstack.dev/egress-guard"
	GuardNamespaceValue = "true"
	// GuardOnlyNamespaceLabel set to GuardOnlyNamespaceValue marks a namespace whose one way out is the guard, which also carries GuardNamespaceLabel.
	GuardOnlyNamespaceLabel  = "mitstack.dev/egress-guard-only"
	GuardOnlyNamespaceValue  = "true"
	GuardAudience            = "mitstack-egress-guard"
	GuardAddressSetting      = "MITSTACK_EGRESS_GUARD"
	TokenFileSetting         = "MITSTACK_EGRESS_TOKEN_FILE"
	CopyAccountPrefix        = "mitstack-copy-"
	GuardAuthorizationPrefix = "Bearer "
)

const (
	RefusedTunnelsMetric      = "egress_guard_refused_tunnels_total"
	RefusedTunnelsReasonLabel = "reason"
)

var blockID = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func CheckBlockID(id string) error {
	if !blockID.MatchString(id) {
		return fmt.Errorf("block id %q is not a lowercase DNS label of at most 63 letters, digits and inner dashes", id)
	}
	return nil
}
