package contract_test

// IncludedRequirements keeps the requirements a request's inputs include, and CheckRequirementConditions judges each requirement's condition by the block's resource types, as a resource's is.

import (
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
)

// neededAt is a requirement named backup of typ, needed only for the given values of location.
func neededAt(typ string, values ...string) contract.ManifestRequirement {
	return contract.ManifestRequirement{Name: "backup", Types: []string{typ}, When: &contract.ResourceCondition{Input: "location", Values: values}}
}

var plainHost = contract.ManifestRequirement{Name: "host", Types: []string{"hetzner.server"}}

func TestIncludedRequirements_KeepsTheRequirementsTheInputsInclude(t *testing.T) {
	cases := []struct {
		label     string
		resources []contract.ManifestResource
		params    map[string]string
		want      []string
		refusal   string
	}{
		{"a value the condition lists includes the requirement", []contract.ManifestResource{plainServer}, map[string]string{"location": "hel1"}, []string{"host", "backup"}, ""},
		{"a value it does not list leaves the requirement absent", []contract.ManifestResource{plainServer}, map[string]string{"location": "fsn1"}, []string{"host"}, ""},
		{"no value takes the default the resource types share", []contract.ManifestResource{plainServer}, nil, []string{"host"}, ""},
		{"no value, with resource types giving two defaults, is refused", beside(plainServer, "hetzner.primary-ip", false, "fsn1"), nil, nil,
			`requirement "backup" is needed only for some values of input "location", but the request gives it no value and its types give no one default`},
		{"a value the input does not allow is refused", []contract.ManifestResource{plainServer}, map[string]string{"location": "ams1"}, nil,
			`requirement "backup" is needed only for some values of input "location", but the request gives it "ams1", which the input does not allow (it allows fsn1, nbg1, hel1)`},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			requires := []contract.ManifestRequirement{plainHost, neededAt("hetzner.volume", "hel1")}

			included, err := contract.IncludedRequirements(requires, tc.resources, conditionSnapshot(), tc.params)

			if refusal := errText(err); refusal != tc.refusal {
				t.Errorf("IncludedRequirements(%v) refused %q, want %q", tc.params, refusal, tc.refusal)
			}
			var got []string
			for _, q := range included {
				got = append(got, q.Reference())
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("IncludedRequirements(%v) = %q, want %q", tc.params, got, tc.want)
			}
		})
	}
}

func TestIncludedRequirements_KeepsEveryRequirementOfABlockWithNoCondition(t *testing.T) {
	requires := []contract.ManifestRequirement{plainHost}

	included, err := contract.IncludedRequirements(requires, []contract.ManifestResource{plainNetwork}, contract.TypeSnapshot{}, nil)

	if err != nil || len(included) != 1 || included[0].Reference() != "host" {
		t.Errorf("IncludedRequirements = %+v, %v, want host alone and no refusal, since a requirement with no when is always needed", included, err)
	}
}

func TestCheckRequirementConditions_JudgesAConditionByTheBlocksResourceTypes(t *testing.T) {
	cases := []struct {
		label     string
		requires  []contract.ManifestRequirement
		resources []contract.ManifestResource
		want      string
	}{
		{"a value the resource types allow", []contract.ManifestRequirement{plainHost, neededAt("hetzner.volume", "hel1")}, []contract.ManifestResource{plainServer}, ""},
		{"no condition, beside a type the snapshot does not hold", []contract.ManifestRequirement{plainHost},
			[]contract.ManifestResource{{Name: "odd", Type: "hetzner.no-such-type", Types: []string{"hetzner.no-such-type"}}}, ""},
		{"a value a resource type does not allow", []contract.ManifestRequirement{plainHost, neededAt("hetzner.volume", "ams1")}, []contract.ManifestResource{plainServer},
			`spec.requires[1].when: requirement "backup" is needed for value "ams1" of input "location", which allows only fsn1, nbg1, hel1`},
		{"an input only the requirement's own type declares", []contract.ManifestRequirement{neededAt("hetzner.volume", "hel1")}, []contract.ManifestResource{plainNetwork},
			`spec.requires[0].when: requirement "backup" names input "location", which none of the block's resource types declares`},
		{"a resource type the snapshot does not hold", []contract.ManifestRequirement{neededAt("hetzner.volume", "hel1")},
			[]contract.ManifestResource{plainServer, {Name: "odd", Type: "hetzner.no-such-type", Types: []string{"hetzner.no-such-type"}}},
			`spec.resources[1]: resource "odd" lists type "hetzner.no-such-type", which the type snapshot does not hold, so a condition cannot read the inputs it declares`},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got := errText(contract.CheckRequirementConditions(tc.requires, tc.resources, conditionSnapshot()))

			if got != tc.want {
				t.Errorf("CheckRequirementConditions refused %q, want %q", got, tc.want)
			}
		})
	}
}

func TestCheckRequirementConditions_NamesAnInputWithoutAllowedValues(t *testing.T) {
	snap := contract.TypeSnapshot{Version: 1, Types: []contract.SnapshotType{{ID: "hetzner.volume", Inputs: []contract.SnapshotInput{{Name: "volumeSize", Default: "10"}}}}}
	requires := []contract.ManifestRequirement{{Name: "spare", Types: []string{"hetzner.volume"}, When: &contract.ResourceCondition{Input: "volumeSize", Values: []string{"20"}}}}

	got := errText(contract.CheckRequirementConditions(requires, []contract.ManifestResource{{Name: "data", Type: "hetzner.volume", Types: []string{"hetzner.volume"}}}, snap))

	want := `spec.requires[0].when: requirement "spare" names input "volumeSize", which declares no allowed values to check the listed ones against`
	if got != want {
		t.Errorf("CheckRequirementConditions refused %q, want %q", got, want)
	}
}
