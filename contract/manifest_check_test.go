package contract_test

// CheckManifest gives each row of the shared verdict table its verdict, and accepts an http:// endpoint only when the options allow one.

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
)

func checkRow(t *testing.T, row contract.ManifestVerdict, opts contract.CheckOptions) string {
	t.Helper()
	m, err := contract.ParseManifest(row.Manifest)
	if err != nil {
		t.Fatalf("ParseManifest(%s): %v", row.Name, err)
	}
	if err := contract.CheckManifest(m.Block, platformSnapshot(t), opts); err != nil {
		return err.Error()
	}
	return ""
}

func verdictRows(t *testing.T) []contract.ManifestVerdict {
	t.Helper()
	rows, err := contract.ManifestVerdicts()
	if err != nil {
		t.Fatalf("ManifestVerdicts: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("the verdict table holds no row, so running it proves nothing")
	}
	return rows
}

func TestCheckManifest_GivesEachRowOfTheSharedTableItsVerdict(t *testing.T) {
	for _, row := range verdictRows(t) {
		t.Run(row.Name, func(t *testing.T) {
			if got := checkRow(t, row, contract.CheckOptions{}); got != row.Refusal {
				t.Errorf("CheckManifest(%s) refused %q; want %q", row.Name, got, row.Refusal)
			}
		})
	}
}

func TestCheckManifest_RefusesABlockWhoseManifestListsRunNamingRun(t *testing.T) {
	var listsRun contract.ManifestVerdict
	for _, row := range verdictRows(t) {
		if row.Name == "operation-run.yaml" {
			listsRun = row
		}
	}
	if listsRun.Manifest == nil {
		t.Fatal("the verdict table has no operation-run.yaml row")
	}

	got := checkRow(t, listsRun, contract.CheckOptions{})

	if !strings.Contains(got, `"run"`) {
		t.Errorf("CheckManifest(operation-run.yaml) refused %q; want a refusal naming \"run\"", got)
	}
}

func TestCheckManifest_HoldsSnapshotAndRestoreToTheStateTheManifestDeclares(t *testing.T) {
	var accepted contract.ManifestVerdict
	for _, row := range verdictRows(t) {
		if row.Name == "accepted.yaml" {
			accepted = row
		}
	}
	if accepted.Manifest == nil {
		t.Fatal("the verdict table has no accepted.yaml row")
	}
	const ops = "operations: [subscribe, unsubscribe, upgrade, validate]"
	const unit = "  continuity:\n    - name: app-data\n      kind: postgres\n      stateful: true\n      handover: snapshot\n"
	manifest := func(operations string, withState bool) []byte {
		raw := strings.Replace(string(accepted.Manifest), ops, "operations: ["+operations+"]", 1)
		if withState {
			raw = strings.Replace(raw, "  lifecycle:\n", unit+"  lifecycle:\n", 1)
		}
		return []byte(raw)
	}
	cases := []struct {
		label      string
		operations string
		unit       bool
		want       string
	}{
		{"a snapshot handover with both operations listed", "subscribe, unsubscribe, snapshot, restore", true, ""},
		{"a snapshot handover with restore unlisted", "subscribe, unsubscribe, snapshot", true, "to list restore"},
		{"a snapshot handover with snapshot unlisted", "subscribe, unsubscribe, restore", true, "to list snapshot"},
		{"snapshot and restore listed with no state declared", "subscribe, unsubscribe, snapshot, restore", false, "spec.continuity"},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			row := contract.ManifestVerdict{Name: tc.label, Manifest: manifest(tc.operations, tc.unit)}

			got := checkRow(t, row, contract.CheckOptions{})

			if (tc.want == "") != (got == "") || !strings.Contains(got, tc.want) {
				t.Errorf("CheckManifest(%s) refused %q; want a refusal naming %q (empty for accepted)", tc.label, got, tc.want)
			}
		})
	}
}

func TestCheckManifest_HoldsEachDeclaredLogFilterToItsShapeNamingWhatIsWrong(t *testing.T) {
	filters := func(n int) []contract.ManifestLogFilter {
		list := slices.Repeat([]contract.ManifestLogFilter{tenantFilter}, n)
		for i := range list {
			list[i].Name = fmt.Sprintf("tenant-%d", i)
		}
		return list
	}
	edited := func(edit func(f *contract.ManifestLogFilter)) []contract.ManifestLogFilter {
		f := tenantFilter
		edit(&f)
		return []contract.ManifestLogFilter{f}
	}
	named := func(name string) []contract.ManifestLogFilter {
		return edited(func(f *contract.ManifestLogFilter) { f.Name = name })
	}
	cases := []struct {
		name    string
		filters []contract.ManifestLogFilter
		naming  string
	}{
		{"a filter at each upper bound", []contract.ManifestLogFilter{{Name: strings.Repeat("t", 40), Description: strings.Repeat("d", 240), Pattern: strings.Repeat("a", 256), MaxLength: 256}}, ""},
		{"ten filters", filters(10), ""},
		{"eleven filters", filters(11), "at most 10"},
		{"a name in capitals", named("Tenant"), `"Tenant"`},
		{"a name holding an underscore", named("tenant_id"), `"tenant_id"`},
		{"a name of 41 characters", named(strings.Repeat("t", 41)), "40 characters"},
		{"the common name since", named("since"), `"since"`},
		{"the common name until", named("until"), `"until"`},
		{"the common name contains", named("contains"), `"contains"`},
		{"the common name limit", named("limit"), `"limit"`},
		{"the common name service", named("service"), `"service"`},
		{"a blank description", edited(func(f *contract.ManifestLogFilter) { f.Description = strings.Repeat(" ", 20) }), "description"},
		{"a description of 241 characters", edited(func(f *contract.ManifestLogFilter) { f.Description = strings.Repeat("d", 241) }), "description"},
		{"a pattern that does not compile", edited(func(f *contract.ManifestLogFilter) { f.Pattern = "a)|(b" }), "does not compile"},
		{"a pattern of 257 characters", edited(func(f *contract.ManifestLogFilter) { f.Pattern = strings.Repeat("a", 257) }), "pattern"},
		{"a longest length of zero", edited(func(f *contract.ManifestLogFilter) { f.MaxLength = 0 }), "maxLength"},
		{"a longest length of 257", edited(func(f *contract.ManifestLogFilter) { f.MaxLength = 257 }), "maxLength"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := parseBeta(t, []byte(betaManifest))
			b.Metadata.Owner, b.Spec.Description = "acme", "Keeps a fixture block's network."
			b.Spec.Lifecycle.Operations = []string{"subscribe", "unsubscribe", "logs"}
			b.Spec.Lifecycle.LogFilters = tc.filters

			err := contract.CheckManifest(b, platformSnapshot(t), contract.CheckOptions{})

			if tc.naming == "" && err != nil {
				t.Errorf("CheckManifest = %v, want the log filters accepted", err)
			}
			if tc.naming != "" && (err == nil || !strings.Contains(err.Error(), "spec.lifecycle.logFilters") || !strings.Contains(err.Error(), tc.naming)) {
				t.Errorf("CheckManifest = %v, want a refusal of spec.lifecycle.logFilters naming %s", err, tc.naming)
			}
		})
	}
}

func TestCheckManifest_AcceptsAnHTTPEndpointOnlyWhenAllowed(t *testing.T) {
	var insecure contract.ManifestVerdict
	for _, row := range verdictRows(t) {
		if row.Name == "endpoint-not-https.yaml" {
			insecure = row
		}
	}
	if insecure.Manifest == nil {
		t.Fatal("the verdict table has no endpoint-not-https.yaml row")
	}
	allow := contract.CheckOptions{AllowInsecureEndpoint: true}

	if got := checkRow(t, insecure, allow); got != "" {
		t.Errorf("CheckManifest with AllowInsecureEndpoint refused the http:// endpoint: %s", got)
	}
	ftp := insecure
	ftp.Manifest = []byte(strings.Replace(string(insecure.Manifest), "http://", "ftp://", 1))
	if got, want := checkRow(t, ftp, allow), "spec.lifecycle.endpoint must be an http:// or https:// URL"; got != want {
		t.Errorf("CheckManifest with AllowInsecureEndpoint refused an ftp:// endpoint with %q; want %q", got, want)
	}
}

func TestCheckManifest_AcceptsALifecycleNamingNoEndpointWhenHTTPIsAllowed(t *testing.T) {
	var fetchOnly contract.ManifestVerdict
	for _, row := range verdictRows(t) {
		if row.Name == "lifecycle-without-endpoint.yaml" {
			fetchOnly = row
		}
	}
	if fetchOnly.Manifest == nil {
		t.Fatal("the verdict table has no lifecycle-without-endpoint.yaml row")
	}

	got := checkRow(t, fetchOnly, contract.CheckOptions{AllowInsecureEndpoint: true})

	if got != "" {
		t.Errorf("CheckManifest(lifecycle-without-endpoint.yaml) with AllowInsecureEndpoint refused %q; want it accepted", got)
	}
}
