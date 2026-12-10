// A logs or log-values request's filters reach a block on those operations alone, are checked against their bounds, and fill what was left out with the read path's defaults.
package contract_test

import (
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
)

var filtersNow = time.Date(2026, 7, 15, 21, 15, 0, 0, time.UTC)

const filtersSkew = 5 * time.Minute

func TestRequestDesired_CarriesLogsFiltersOnALogsOrLogValuesRequestAlone(t *testing.T) {
	filters := contract.LogsFilters{Pod: "web-7d9", Limit: 200}
	cases := []struct {
		operation string
		want      contract.LogsFilters
	}{
		{"logs", filters},
		{"subscribe", contract.LogsFilters{}},
		{"validate", contract.LogsFilters{}},
	}
	for _, tc := range cases {
		t.Run(tc.operation, func(t *testing.T) {
			req := contract.Request{Operation: tc.operation, SubscriptionID: "sub-1", LogsFilters: filters}

			got := req.Desired().LogsFilters

			if got != tc.want {
				t.Errorf("a %s request's Desired().LogsFilters = %+v, want %+v", tc.operation, got, tc.want)
			}
		})
	}
}

func TestRequestDesired_CarriesTheFiltersAndTheValuesFilterOfALogValuesRequest(t *testing.T) {
	filters := contract.LogsFilters{Since: filtersNow.Add(-time.Hour), Until: filtersNow}
	req := contract.Request{Operation: contract.OperationLogValues, SubscriptionID: "sub-1", LogsFilters: filters, LogValues: contract.LogValuesNode}

	got := req.Desired()

	if got.LogsFilters != filters || got.LogValues != contract.LogValuesNode {
		t.Errorf("a log-values request's Desired() carries filters %+v and values of %q, want %+v and %q", got.LogsFilters, got.LogValues, filters, contract.LogValuesNode)
	}
}

func TestDecodeRequest_ReadsALogValuesRequestOnlyForTheNodeOrServiceFilter(t *testing.T) {
	cases := []struct {
		name      string
		logValues any
		refusal   string
	}{
		{"the node filter is read", "node", ""},
		{"the service filter is read", "service", ""},
		{"no filter named is refused", nil, `"logValues"`},
		{"the pod filter is refused", "pod", `"logValues"`},
		{"a filter written as a number is refused", 7, `"logValues"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := mutateSubscribeGolden(t, func(m map[string]any) {
				m["operation"] = "log-values"
				if tc.logValues != nil {
					m["logValues"] = tc.logValues
				}
			})

			req, err := contract.DecodeRequest(raw)

			if tc.refusal == "" && (err != nil || req.LogValues != tc.logValues) {
				t.Errorf("DecodeRequest of a log-values request for %v = %+v, %v; want it read", tc.logValues, req.LogValues, err)
			}
			if tc.refusal != "" && (err == nil || !strings.Contains(err.Error(), tc.refusal)) {
				t.Errorf("DecodeRequest of a log-values request for %v = %v, want a refusal naming %s", tc.logValues, err, tc.refusal)
			}
		})
	}
}

func TestLogsFilters_WindowFillsWhatTheRequestLeavesOut(t *testing.T) {
	since := filtersNow.Add(-2 * time.Hour)
	until := filtersNow.Add(-time.Hour)
	cases := []struct {
		name                 string
		filters              contract.LogsFilters
		wantSince, wantUntil time.Time
	}{
		{"neither set reads the last fifteen minutes", contract.LogsFilters{}, filtersNow.Add(-15 * time.Minute), filtersNow},
		{"until alone reads the fifteen minutes before it", contract.LogsFilters{Until: until}, until.Add(-15 * time.Minute), until},
		{"since alone reads from it until now", contract.LogsFilters{Since: since}, since, filtersNow},
		{"both set read exactly that window", contract.LogsFilters{Since: since, Until: until}, since, until},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotSince, gotUntil := tc.filters.Window(filtersNow)

			if !gotSince.Equal(tc.wantSince) || !gotUntil.Equal(tc.wantUntil) {
				t.Errorf("%+v.Window(%v) = %v to %v, want %v to %v", tc.filters, filtersNow, gotSince, gotUntil, tc.wantSince, tc.wantUntil)
			}
		})
	}
}

func TestLogsFilters_LinesIsTheLimitOrAThousandWhenLeftOut(t *testing.T) {
	cases := map[int]int{0: 1000, 1: 1, 200: 200, 1000: 1000}
	for limit, want := range cases {
		got := contract.LogsFilters{Limit: limit}.Lines()

		if got != want {
			t.Errorf("LogsFilters{Limit: %d}.Lines() = %d, want %d", limit, got, want)
		}
	}
}

func TestLogsFilters_CheckAcceptsEachFilterAtItsBound(t *testing.T) {
	cases := []struct {
		name    string
		filters contract.LogsFilters
	}{
		{"no filter at all", contract.LogsFilters{}},
		{"a namespace of 63 characters", contract.LogsFilters{Namespace: strings.Repeat("a", 63)}},
		{"a namespace with hyphens and digits", contract.LogsFilters{Namespace: "app-shop-2"}},
		{"a pod of 253 characters", contract.LogsFilters{Pod: strings.Repeat("p", 253)}},
		{"a pod name holding dots", contract.LogsFilters{Pod: "web-7d9.node-1.local"}},
		{"a node of 253 characters", contract.LogsFilters{Node: strings.Repeat("n", 253)}},
		{"a node name holding dots", contract.LogsFilters{Node: "cp-1.fsn1.internal"}},
		{"a service of 63 characters", contract.LogsFilters{Service: strings.Repeat("s", 63)}},
		{"a service with hyphens and digits", contract.LogsFilters{Service: "kube-apiserver-2"}},
		{"a text of 256 two-byte characters", contract.LogsFilters{Contains: strings.Repeat("é", 256)}},
		{"a text holding quotes, a backslash and a pipe", contract.LogsFilters{Contains: `timeout "db" \ |= x`}},
		{"a window of exactly 24 hours", contract.LogsFilters{Since: filtersNow.Add(-24 * time.Hour), Until: filtersNow}},
		{"a since exactly 24 hours ago with no until", contract.LogsFilters{Since: filtersNow.Add(-24 * time.Hour)}},
		{"a since 24 hours before a sender's clock the skew behind, with no until", contract.LogsFilters{Since: filtersNow.Add(-24*time.Hour - filtersSkew)}},
		{"an until as far ahead as the clock skew allows", contract.LogsFilters{Until: filtersNow.Add(filtersSkew)}},
		{"a limit of one line", contract.LogsFilters{Limit: 1}},
		{"a limit of 1,000 lines", contract.LogsFilters{Limit: 1000}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.filters.Check(filtersNow, filtersSkew)

			if err != nil {
				t.Errorf("%+v.Check(%v, %v) = %v, want nil", tc.filters, filtersNow, filtersSkew, err)
			}
		})
	}
}

func TestLogsFilters_CheckRefusesEachFilterJustPastItsBoundNamingIt(t *testing.T) {
	cases := []struct {
		name    string
		filters contract.LogsFilters
		naming  string
	}{
		{"a namespace of 64 characters", contract.LogsFilters{Namespace: strings.Repeat("a", 64)}, `"filters.namespace"`},
		{"a pod of 254 characters", contract.LogsFilters{Pod: strings.Repeat("p", 254)}, `"filters.pod"`},
		{"a node of 254 characters", contract.LogsFilters{Node: strings.Repeat("n", 254)}, `"filters.node"`},
		{"a service of 64 characters", contract.LogsFilters{Service: strings.Repeat("s", 64)}, `"filters.service"`},
		{"a text of 257 characters", contract.LogsFilters{Contains: strings.Repeat("é", 257)}, `"filters.contains"`},
		{"a window of 24 hours and one second", contract.LogsFilters{Since: filtersNow.Add(-24*time.Hour - time.Second), Until: filtersNow}, `"filters.since"`},
		{"a since with no until one second past 24 hours and the clock skew", contract.LogsFilters{Since: filtersNow.Add(-24*time.Hour - filtersSkew - time.Second)}, `"filters.since"`},
		{"an until one second past the clock skew", contract.LogsFilters{Until: filtersNow.Add(filtersSkew + time.Second)}, `"filters.until"`},
		{"a limit of 1,001 lines", contract.LogsFilters{Limit: 1001}, `"filters.limit"`},
		{"a negative limit", contract.LogsFilters{Limit: -1}, `"filters.limit"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.filters.Check(filtersNow, filtersSkew)

			if err == nil || !strings.Contains(err.Error(), tc.naming) {
				t.Errorf("Check of %s = %v, want a refusal naming %s", tc.name, err, tc.naming)
			}
		})
	}
}

func TestDecodeRequest_RefusesAFilterOfTheWrongShapeNamingItAndNeverItsValue(t *testing.T) {
	cases := []struct {
		name   string
		value  any
		naming string
		echo   string
	}{
		{"a limit with a fraction", map[string]any{"limit": 1.5}, `"filters.limit"`, "1.5"},
		{"a limit past any whole number", map[string]any{"limit": 1e30}, `"filters.limit"`, "1e+30"},
		{"a limit written as text", map[string]any{"limit": "200 INJECT"}, `"filters.limit"`, "INJECT"},
		{"a limit of zero sent rather than left out", map[string]any{"limit": 0}, `"filters.limit"`, "INJECT"},
		{"a namespace written as a number", map[string]any{"namespace": 1234567}, `"filters.namespace"`, "1234567"},
		{"a pod written as an object", map[string]any{"pod": map[string]any{"INJECT": true}}, `"filters.pod"`, "INJECT"},
		{"a text written as a number", map[string]any{"contains": 98765}, `"filters.contains"`, "98765"},
		{"a node written as a number", map[string]any{"node": 4242424}, `"filters.node"`, "4242424"},
		{"a service written as an object", map[string]any{"service": map[string]any{"INJECT": true}}, `"filters.service"`, "INJECT"},
		{"a since that is no time", map[string]any{"since": "yesterday INJECT"}, `"filters.since"`, "INJECT"},
		{"an until of the zero time", map[string]any{"until": "0001-01-01T00:00:00Z"}, `"filters.until"`, "0001"},
		{"filters written as text", "pod=INJECT", `"filters"`, "INJECT"},
		{"a since under a key in capitals", map[string]any{"Since": "yesterday INJECT"}, `"filters.since"`, "INJECT"},
		{"a limit with a fraction under a key in capitals", map[string]any{"LIMIT": 1.5}, `"filters.limit"`, "1.5"},
		{"a limit of zero under a key in capitals", map[string]any{"Limit": 0}, `"filters.limit"`, "INJECT"},
		{"an until of the zero time under a key in capitals", map[string]any{"Until": "0001-01-01T00:00:00Z"}, `"filters.until"`, "0001"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := mutateSubscribeGolden(t, func(m map[string]any) { m["filters"] = tc.value })

			_, err := contract.DecodeRequest(raw)

			if err == nil || !strings.Contains(err.Error(), tc.naming) || strings.Contains(err.Error(), tc.echo) {
				t.Errorf("DecodeRequest with %s = %v, want a refusal naming %s that never repeats %q", tc.name, err, tc.naming, tc.echo)
			}
		})
	}
}

func TestLogsFilters_CheckRefusesAHostileFilterTheBlockMustNeverReadNamingTheFilterAndNeverItsValue(t *testing.T) {
	cases := []struct {
		name    string
		filters contract.LogsFilters
		naming  string
	}{
		{"an uppercase namespace", contract.LogsFilters{Namespace: "App-Shop"}, `"filters.namespace"`},
		{"a namespace holding a label matcher", contract.LogsFilters{Namespace: `app"} |~ ".*INJECT`}, `"filters.namespace"`},
		{"a namespace holding a dot", contract.LogsFilters{Namespace: "app.shop"}, `"filters.namespace"`},
		{"a namespace starting with a hyphen", contract.LogsFilters{Namespace: "-app"}, `"filters.namespace"`},
		{"a namespace holding a newline", contract.LogsFilters{Namespace: "app\nINJECT"}, `"filters.namespace"`},
		{"a pod holding a pattern", contract.LogsFilters{Pod: "web.*"}, `"filters.pod"`},
		{"a pod holding a path", contract.LogsFilters{Pod: "../INJECT"}, `"filters.pod"`},
		{"a pod with an empty part between dots", contract.LogsFilters{Pod: "web..1"}, `"filters.pod"`},
		{"an uppercase pod", contract.LogsFilters{Pod: "Web-1"}, `"filters.pod"`},
		{"a node holding a label matcher", contract.LogsFilters{Node: `cp-1"} |~ ".*INJECT`}, `"filters.node"`},
		{"a node holding a pattern", contract.LogsFilters{Node: "cp-.*INJECT"}, `"filters.node"`},
		{"an uppercase node", contract.LogsFilters{Node: "CP-1INJECT"}, `"filters.node"`},
		{"a service holding a dot", contract.LogsFilters{Service: "etcd.INJECT"}, `"filters.service"`},
		{"a service holding a pattern", contract.LogsFilters{Service: "etcd|INJECT"}, `"filters.service"`},
		{"a text holding a newline", contract.LogsFilters{Contains: "timeout\nINJECT"}, `"filters.contains"`},
		{"a text holding a carriage return", contract.LogsFilters{Contains: "timeout\rINJECT"}, `"filters.contains"`},
		{"a text holding a NUL", contract.LogsFilters{Contains: "timeout\x00INJECT"}, `"filters.contains"`},
		{"a text holding a terminal escape", contract.LogsFilters{Contains: "\x1b[31mINJECT"}, `"filters.contains"`},
		{"a text that is not UTF-8", contract.LogsFilters{Contains: "\xffINJECT"}, `"filters.contains"`},
		{"a text holding a line separator", contract.LogsFilters{Contains: "timeout\U00002028INJECT"}, `"filters.contains"`},
		{"a text holding a paragraph separator", contract.LogsFilters{Contains: "timeout\U00002029INJECT"}, `"filters.contains"`},
		{"a text holding a right-to-left override", contract.LogsFilters{Contains: "\U0000202eINJECT"}, `"filters.contains"`},
		{"a since 25 hours ago with no until", contract.LogsFilters{Since: filtersNow.Add(-25 * time.Hour)}, `"filters.since"`},
		{"a since after its until", contract.LogsFilters{Since: filtersNow.Add(-time.Minute), Until: filtersNow.Add(-2 * time.Minute)}, `"filters.since"`},
		{"a since equal to its until", contract.LogsFilters{Since: filtersNow.Add(-time.Minute), Until: filtersNow.Add(-time.Minute)}, `"filters.since"`},
		{"an until an hour ahead of the reader's clock", contract.LogsFilters{Until: filtersNow.Add(time.Hour)}, `"filters.until"`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.filters.Check(filtersNow, filtersSkew)

			if err == nil || !strings.Contains(err.Error(), tc.naming) || strings.Contains(err.Error(), "INJECT") {
				t.Errorf("Check of %s = %v, want a refusal naming %s and never the value", tc.name, err, tc.naming)
			}
		})
	}
}
