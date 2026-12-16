// The names an operator copy, its cluster and the egress guard share, and the shape a block id needs to name them.
package egressnames_test

import (
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

func TestNames_ExportNineDistinctNamesNoneEmpty(t *testing.T) {
	names := map[string]bool{}
	for _, name := range []string{egressnames.CopyBlockLabel, egressnames.GuardOnlyNamespaceLabel, egressnames.GuardOnlyNamespaceValue,
		egressnames.GuardAudience, egressnames.GuardAddressSetting, egressnames.TokenFileSetting, egressnames.CopyAccountPrefix,
		egressnames.RefusedTunnelsMetric, egressnames.RefusedTunnelsReasonLabel} {
		names[name] = true
	}

	if len(names) != 9 || names[""] {
		t.Errorf("the shared names are %v; want nine distinct names, none empty", names)
	}
}

func TestGuardAuthorizationPrefix_IsTheBearerSchemeTheGuardAlreadyRunningReads(t *testing.T) {
	if egressnames.GuardAuthorizationPrefix != "Bearer " {
		t.Errorf("GuardAuthorizationPrefix = %q; want %q, which a guard already running cuts from Proxy-Authorization before the token", egressnames.GuardAuthorizationPrefix, "Bearer ")
	}
}

func TestGuardNamespaceLabel_IsEgressGuardTrueAndDistinctFromTheGuardOnlyLabel(t *testing.T) {
	got := [3]string{egressnames.GuardNamespaceLabel, egressnames.GuardNamespaceValue, egressnames.GuardOnlyNamespaceLabel}

	if want := [3]string{"mitstack.dev/egress-guard", "true", "mitstack.dev/egress-guard-only"}; got != want {
		t.Errorf("guard namespace label, its value and the guard-only label = %q; want %q, two labels so a namespace may reach the guard without the guard being its one way out", got, want)
	}
}

func TestCheckBlockID_AcceptsOnlyALowercaseDNSLabelOfAtMost63Characters(t *testing.T) {
	accepted := map[string]bool{"a": true, "0": true, "store-2-eu": true, strings.Repeat("a", 63): true,
		"store_db": false, "store.db": false, "Store-db": false, "-store": false, "store-": false,
		"": false, strings.Repeat("a", 64): false}

	for id, want := range accepted {
		if got := egressnames.CheckBlockID(id) == nil; got != want {
			t.Errorf("CheckBlockID(%q) accepted it = %v; want %v", id, got, want)
		}
	}
}
