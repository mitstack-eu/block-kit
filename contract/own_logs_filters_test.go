// A block's own log filters travel by name beside the common ones, in the form an operator on an older kit already reads, and are held to the bounds its manifest declares.
package contract_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
)

const tenantLogFilter = "    logFilters:\n" +
	"      - name: tenant\n" +
	"        description: The tenant whose lines to read.\n" +
	"        pattern: \"[a-z]+(-[a-z]+)*\"\n" +
	"        maxLength: 12\n"

var tenantFilter = contract.ManifestLogFilter{Name: "tenant", Description: "The tenant whose lines to read.", Pattern: "[a-z]+(-[a-z]+)*", MaxLength: 12}

// declaredFilters gives namespace and pod the bounds Kubernetes holds their names to.
func declaredFilters(more ...contract.ManifestLogFilter) []contract.ManifestLogFilter {
	return slices.Concat([]contract.ManifestLogFilter{
		{Name: "namespace", Description: "The Kubernetes namespace whose lines to read.", Pattern: `[a-z0-9]([-a-z0-9]*[a-z0-9])?`, MaxLength: 63},
		{Name: "pod", Description: "The Kubernetes pod whose lines to read.", Pattern: `[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*`, MaxLength: 253},
		tenantFilter,
	}, more)
}

// releasedLogsFilters is the form an operator released before a manifest could declare filters decodes a request's filters into.
type releasedLogsFilters struct {
	Namespace string    `json:"namespace,omitempty"`
	Pod       string    `json:"pod,omitempty"`
	Node      string    `json:"node,omitempty"`
	Service   string    `json:"service,omitempty"`
	Since     time.Time `json:"since,omitzero"`
	Until     time.Time `json:"until,omitzero"`
	Contains  string    `json:"contains,omitempty"`
	Limit     int       `json:"limit,omitempty"`
}

func encodeFilters(t *testing.T, filters any) string {
	t.Helper()
	raw, err := json.Marshal(filters)
	if err != nil {
		t.Fatalf("json.Marshal(%+v): %v", filters, err)
	}
	return string(raw)
}

func withOwn(t *testing.T, f contract.LogsFilters, values map[string]string) contract.LogsFilters {
	t.Helper()
	carrying, err := f.WithOwn(declaredFilters(), values)
	if err != nil {
		t.Fatalf("%+v.WithOwn(%v): %v", f, values, err)
	}
	return carrying
}

func TestLogsFilters_AReleasedOperatorReadsNamespaceAndPodSentAsDeclaredFiltersUnchanged(t *testing.T) {
	common := contract.LogsFilters{Node: "cp-1", Service: "etcd", Since: filtersNow.Add(-time.Hour), Until: filtersNow, Contains: `timeout <"db"> & é`, Limit: 200}
	want := releasedLogsFilters{Namespace: "app-shop", Pod: "web-7d9.local", Node: "cp-1", Service: "etcd", Since: common.Since, Until: common.Until, Contains: common.Contains, Limit: 200}

	sent := encodeFilters(t, withOwn(t, common, map[string]string{"namespace": "app-shop", "pod": "web-7d9.local"}))
	besideTenant := encodeFilters(t, withOwn(t, common, map[string]string{"namespace": "app-shop", "pod": "web-7d9.local", "tenant": "acme"}))

	for _, wire := range []string{sent, besideTenant} {
		var read releasedLogsFilters
		if err := json.Unmarshal([]byte(wire), &read); err != nil || read != want {
			t.Errorf("a released operator reads %s as %+v, %v; want %+v", wire, read, err, want)
		}
	}
}

func TestLogsFilters_ReadsNamespaceAndPodAsAReleasedSenderWritesThem(t *testing.T) {
	released := encodeFilters(t, releasedLogsFilters{Namespace: "app-shop", Pod: "web-7d9.local", Node: "cp-1", Limit: 200})

	var got contract.LogsFilters
	err := json.Unmarshal([]byte(released), &got)

	want := withOwn(t, contract.LogsFilters{Node: "cp-1", Limit: 200}, map[string]string{"namespace": "app-shop", "pod": "web-7d9.local"})
	if err != nil || got != want {
		t.Errorf("%s is read as %+v, %v; want %+v", released, got, err, want)
	}
}

func TestDecodeRequest_ReadsABlocksOwnFiltersByNameBesideTheCommonOnes(t *testing.T) {
	cases := []struct {
		name    string
		common  contract.LogsFilters
		values  map[string]string
		wire    string
		wantOwn map[string]string
	}{
		{"an own filter alone", contract.LogsFilters{}, map[string]string{"tenant": "acme"}, `{"tenant":"acme"}`, map[string]string{"tenant": "acme"}},
		{"own filters beside a common one", contract.LogsFilters{Limit: 5}, map[string]string{"tenant": "acme", "pod": "web-1"}, `{"limit":5,"pod":"web-1","tenant":"acme"}`, map[string]string{"tenant": "acme", "pod": "web-1"}},
		{"an own filter left empty is left out", contract.LogsFilters{Limit: 5}, map[string]string{"tenant": ""}, `{"limit":5}`, map[string]string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sent := withOwn(t, tc.common, tc.values)
			wire := encodeFilters(t, sent)
			raw := mutateSubscribeGolden(t, func(m map[string]any) {
				m["operation"] = "logs"
				m["filters"] = json.RawMessage(wire)
			})

			req, err := contract.DecodeRequest(raw)

			got := req.Desired().LogsFilters
			if wire != tc.wire || err != nil || got != sent {
				t.Errorf("sent %s and read %+v, %v; want %s sent and %+v read", wire, got, err, tc.wire, sent)
			}
			if own := got.Own(); !maps.Equal(own, tc.wantOwn) {
				t.Errorf("Own() = %v, want %v", own, tc.wantOwn)
			}
		})
	}
}

func TestDecodeRequest_StillAcceptsAFilterItDoesNotKnowOfAnyType(t *testing.T) {
	raw := mutateSubscribeGolden(t, func(m map[string]any) {
		m["operation"] = "logs"
		m["filters"] = map[string]any{"pod": "web-1", "level": 3}
	})

	req, err := contract.DecodeRequest(raw)

	if got := req.LogsFilters.Own(); err != nil || !maps.Equal(got, map[string]string{"pod": "web-1"}) {
		t.Errorf("DecodeRequest beside an unknown filter read %v, %v; want the pod alone and no refusal", got, err)
	}
}

func TestLogsFilters_WithOwnReplacesACarriedValueAndKeepsTheOthers(t *testing.T) {
	carrying := withOwn(t, contract.LogsFilters{}, map[string]string{"tenant": "acme", "pod": "web-1"})

	changed := withOwn(t, carrying, map[string]string{"tenant": "globex"})

	if got, want := changed.Own(), map[string]string{"tenant": "globex", "pod": "web-1"}; !maps.Equal(got, want) {
		t.Errorf("Own() after a second WithOwn = %v, want %v", got, want)
	}
}

func TestCheckLogFilters_HoldsEachValueToItsDeclarationNamingTheFilterAndNeverTheValue(t *testing.T) {
	declared := declaredFilters(
		contract.ManifestLogFilter{Name: "tier", Pattern: "a|ab", MaxLength: 5},
		contract.ManifestLogFilter{Name: "path", Pattern: "(?s).*", MaxLength: 12},
		contract.ManifestLogFilter{Name: "broken", Pattern: "a)|(b", MaxLength: 12},
	)
	cases := []struct {
		name    string
		filter  string
		value   string
		refused bool
	}{
		{"a value the pattern matches", "tenant", "acme-shop", false},
		{"a value of the longest length", "tenant", strings.Repeat("a", 12), false},
		{"the longer of two alternatives", "tier", "ab", false},
		{"characters counted rather than bytes", "path", strings.Repeat("é", 12), false},
		{"a value left empty", "tenant", "", false},
		{"a namespace of 63 characters", "namespace", strings.Repeat("a", 63), false},
		{"a pod name holding dots", "pod", "web-7d9.node-1.local", false},
		{"a value one character too long", "tenant", strings.Repeat("z", 13), true},
		{"a value matching only up to its middle", "tenant", "acme INJECT", true},
		{"a value matching only at its end", "tenant", "INJECT acme", true},
		{"a newline the pattern allows", "path", "a\nINJECT", true},
		{"a right-to-left override the pattern allows", "path", "\U0000202eINJECT", true},
		{"text that is not UTF-8", "path", "\xffINJECT", true},
		{"a filter the manifest does not declare", "region", "INJECT", true},
		{"a common filter carried as the block's own", "contains", "INJECT", true},
		{"a declared pattern that does not compile", "broken", "INJECT", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			values := map[string]string{tc.filter: tc.value}

			err := contract.CheckLogFilters(declared, values)
			carrying, carryErr := contract.LogsFilters{}.WithOwn(declared, values)

			if (err != nil) != tc.refused || (carryErr != nil) != tc.refused {
				t.Fatalf("CheckLogFilters(%q) = %v and WithOwn = %v, want refused = %t", values, err, carryErr, tc.refused)
			}
			if !tc.refused {
				return
			}
			if naming := fmt.Sprintf("%q", "filters."+tc.filter); !strings.Contains(err.Error(), naming) || strings.Contains(err.Error(), tc.value) {
				t.Errorf("CheckLogFilters refused with %q, want %s named and the value never repeated", err, naming)
			}
			if carrying != (contract.LogsFilters{}) {
				t.Errorf("WithOwn answered %+v beside its refusal, want no filters", carrying)
			}
		})
	}
}

func TestLogsFilters_CheckOwnRefusesAFilterTheManifestDoesNotDeclareOrTheRequestMistypes(t *testing.T) {
	cases := []struct {
		name    string
		filters string
		naming  string
	}{
		{"a declared filter beside common ones", `{"tenant":"acme","node":"cp-1","limit":5}`, ""},
		{"a declared filter sent as null", `{"tenant":null}`, ""},
		{"a declared filter outside its pattern", `{"tenant":"INJECT"}`, `"filters.tenant"`},
		{"a declared filter sent as an object", `{"tenant":{"INJECT":true}}`, `"filters.tenant"`},
		{"an undeclared filter", `{"region":"INJECT"}`, `"filters.region"`},
		{"an undeclared namespace", `{"namespace":"app-shop"}`, `"filters.namespace"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var f contract.LogsFilters
			if err := json.Unmarshal([]byte(tc.filters), &f); err != nil {
				t.Fatalf("json.Unmarshal(%s): %v", tc.filters, err)
			}

			err := f.CheckOwn([]contract.ManifestLogFilter{tenantFilter})

			if tc.naming == "" && err != nil {
				t.Errorf("CheckOwn of %s = %v, want nil", tc.filters, err)
			}
			if tc.naming != "" && (err == nil || !strings.Contains(err.Error(), tc.naming) || strings.Contains(err.Error(), "INJECT")) {
				t.Errorf("CheckOwn of %s = %v, want a refusal naming %s and never the value", tc.filters, err, tc.naming)
			}
		})
	}
}
