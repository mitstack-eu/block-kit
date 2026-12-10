package contract_test

// IncludedResources keeps the entries a request's inputs include and refuses a request it cannot place, and CheckResourceConditions judges each condition by the inputs every declaring type gives.

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
)

func conditionSnapshot() contract.TypeSnapshot {
	location := func(def string, allowed ...string) []contract.SnapshotInput {
		return []contract.SnapshotInput{{Name: "location", Default: def, AllowedValues: allowed}}
	}
	return contract.TypeSnapshot{Version: 1, Types: []contract.SnapshotType{
		{ID: "hetzner.server", Inputs: location("nbg1", "fsn1", "nbg1", "hel1")},
		{ID: "hetzner.volume", Inputs: location("nbg1", "nbg1", "hel1")},
		{ID: "hetzner.primary-ip", Inputs: location("fsn1", "fsn1", "nbg1", "hel1")},
		{ID: "hetzner.network"},
	}}
}

// beside lists first and then an entry named spare of typ, created for the given values of location.
func beside(first contract.ManifestResource, typ string, many bool, values ...string) []contract.ManifestResource {
	spare := contract.ManifestResource{Name: "spare", Type: typ, Types: []string{typ}, Many: many, When: &contract.ResourceCondition{Input: "location", Values: values}}
	return []contract.ManifestResource{first, spare}
}

var (
	plainServer  = contract.ManifestResource{Name: "server", Type: "hetzner.server", Types: []string{"hetzner.server"}}
	plainNetwork = contract.ManifestResource{Name: "network", Type: "hetzner.network", Types: []string{"hetzner.network"}}
)

func TestIncludedResources_KeepsTheEntriesTheInputsInclude(t *testing.T) {
	cases := []struct {
		label     string
		resources []contract.ManifestResource
		params    map[string]string
		want      []string
		refusal   string
	}{
		{"a value the condition lists includes the entry", beside(plainServer, "hetzner.server", false, "hel1"), map[string]string{"location": "hel1"}, []string{"server", "spare"}, ""},
		{"a value it does not list leaves the entry out", beside(plainServer, "hetzner.server", false, "hel1"), map[string]string{"location": "fsn1"}, []string{"server"}, ""},
		{"no value takes the default the declaring types share", beside(plainServer, "hetzner.volume", false, "nbg1"), nil, []string{"server", "spare"}, ""},
		{"an empty value takes that default too", beside(plainServer, "hetzner.volume", false, "nbg1"), map[string]string{"location": ""}, []string{"server", "spare"}, ""},
		{"no value, with declaring types giving two defaults, is refused", beside(plainServer, "hetzner.primary-ip", false, "fsn1"), nil, nil,
			`resource "spare" is created only for some values of input "location", but the request gives it no value and its types give no one default`},
		{"a value the input does not allow is refused", beside(plainServer, "hetzner.server", false, "hel1"), map[string]string{"location": "ams1"}, nil,
			`resource "spare" is created only for some values of input "location", but the request gives it "ams1", which the input does not allow (it allows fsn1, nbg1, hel1)`},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			included, err := contract.IncludedResources(tc.resources, conditionSnapshot(), tc.params)

			if refusal := errText(err); refusal != tc.refusal {
				t.Errorf("IncludedResources(%v) refused %q, want %q", tc.params, refusal, tc.refusal)
			}
			var got []string
			for _, r := range included {
				got = append(got, r.Name)
			}
			if strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Errorf("IncludedResources(%v) = %q, want %q", tc.params, got, tc.want)
			}
		})
	}
}

func TestCheckResourceConditions_JudgesAConditionByTheInputsEveryDeclaringTypeGives(t *testing.T) {
	cases := []struct {
		label     string
		resources []contract.ManifestResource
		want      string
	}{
		{"a value every declaring type allows", beside(plainServer, "hetzner.volume", false, "hel1"), ""},
		{"a value one declaring type does not allow", beside(plainServer, "hetzner.volume", false, "fsn1"),
			`spec.resources[1].when: resource "spare" is created for value "fsn1" of input "location", which allows only nbg1, hel1`},
		{"an input only an entry marked many declares", beside(plainNetwork, "hetzner.server", true, "hel1"),
			`spec.resources[1].when: resource "spare" names input "location", which none of the block's resource types declares`},
		{"a type the snapshot does not hold", beside(plainNetwork, "hetzner.no-such-type", false, "hel1"),
			`spec.resources[1]: resource "spare" lists type "hetzner.no-such-type", which the type snapshot does not hold, so a condition cannot read the inputs it declares`},
		{"a type the snapshot does not hold beside a condition on another entry", beside(contract.ManifestResource{Name: "server", Type: "hetzner.no-such-type", Types: []string{"hetzner.no-such-type"}}, "hetzner.server", false, "hel1"),
			`spec.resources[0]: resource "server" lists type "hetzner.no-such-type", which the type snapshot does not hold, so a condition cannot read the inputs it declares`},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got := errText(contract.CheckResourceConditions(tc.resources, conditionSnapshot()))

			if got != tc.want {
				t.Errorf("CheckResourceConditions refused %q, want %q", got, tc.want)
			}
		})
	}
}

// setSnapshot gives aws.vpc a number input with no allowed values and no default, and aws.security-group one with a default.
func setSnapshot() contract.TypeSnapshot {
	return contract.TypeSnapshot{Version: 1, Types: []contract.SnapshotType{
		{ID: "aws.vpc", Inputs: []contract.SnapshotInput{{Name: "serverNumber"}}},
		{ID: "aws.security-group", Inputs: []contract.SnapshotInput{{Name: "ruleCount", Default: "4"}}},
		{ID: "aws.ec2-instance"},
	}}
}

// whenSet is the beta fixture whose fallback network carries condition, written as YAML.
func whenSet(t *testing.T, condition string) []byte {
	return edit(t, betaManifest, "      type: aws.vpc\n", "      type: aws.vpc\n      when: "+condition+"\n")
}

func TestSetCondition_IncludesTheEntryExactlyWhenTheInputHoldsAValue(t *testing.T) {
	m, err := contract.ParseManifest(whenSet(t, "{ input: serverNumber, set: true }"))
	if err != nil {
		t.Fatalf("ParseManifest refused a when that holds while the input is set: %v", err)
	}
	resources := m.Block.Spec.Resources
	if err := contract.CheckResourceConditions(resources, setSnapshot()); err != nil {
		t.Fatalf("CheckResourceConditions refused set on an input with no allowed values: %v", err)
	}
	for _, tc := range []struct {
		label  string
		params map[string]string
		want   string
	}{
		{"a value includes the entry", map[string]string{"serverNumber": "2345678"}, "fallback-network,app-security-group"},
		{"an empty value leaves it out", map[string]string{"serverNumber": ""}, "app-security-group"},
		{"no value leaves it out", nil, "app-security-group"},
	} {
		t.Run(tc.label, func(t *testing.T) {
			included, err := contract.IncludedResources(resources, setSnapshot(), tc.params)
			if err != nil {
				t.Fatalf("IncludedResources(%v) refused: %v", tc.params, err)
			}
			var got []string
			for _, r := range included {
				got = append(got, r.Name)
			}
			if strings.Join(got, ",") != tc.want {
				t.Errorf("IncludedResources(%v) = %q, want %q", tc.params, got, tc.want)
			}
		})
	}
}

func TestSetCondition_HoldsOnTheDefaultEveryDeclaringTypeGives(t *testing.T) {
	m, err := contract.ParseManifest(edit(t, betaManifest, "      type: aws.vpc\n", "      type: aws.vpc\n      when: { input: ruleCount, set: true }\n"))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}

	included, err := contract.IncludedResources(m.Block.Spec.Resources, setSnapshot(), nil)

	if err != nil || len(included) != 2 {
		t.Errorf("IncludedResources with no value of an input whose types default it = %v, %v; want both entries", included, err)
	}
}

func TestSetCondition_RefusesAValueTheInputDoesNotAllow(t *testing.T) {
	m, err := contract.ParseManifest(edit(t, betaManifest, "      type: aws.vpc\n", "      type: aws.vpc\n      when: { input: mode, set: true }\n"))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	types := contract.TypeSnapshot{Version: 1, Types: []contract.SnapshotType{
		{ID: "aws.vpc", Inputs: []contract.SnapshotInput{{Name: "mode", AllowedValues: []string{"a", "b"}}}},
		{ID: "aws.security-group"},
		{ID: "aws.ec2-instance"},
	}}

	_, err = contract.IncludedResources(m.Block.Spec.Resources, types, map[string]string{"mode": "bogus"})

	if want := `resource "fallback-network" is created only while input "mode" holds a value, but the request gives it "bogus", which the input does not allow (it allows a, b)`; errText(err) != want {
		t.Errorf("IncludedResources with a value the input does not allow refused %q, want %q", errText(err), want)
	}
}

func TestSetCondition_BesideValuesIsRefusedOnAResourceThatSkippedTheParser(t *testing.T) {
	var when contract.ResourceCondition
	if err := json.Unmarshal([]byte(`{"input": "serverNumber", "set": true, "values": ["1"]}`), &when); err != nil {
		t.Fatalf("decoding the condition: %v", err)
	}
	resources := []contract.ManifestResource{{Name: "vpc", Type: "aws.vpc", Types: []string{"aws.vpc"}, When: &when}}

	got := errText(contract.CheckResourceConditions(resources, setSnapshot()))

	if want := `spec.resources[0].when: resource "vpc" carries both set and values on input "serverNumber"; set creates the entry for any value of the input, so give it set or values alone`; got != want {
		t.Errorf("CheckResourceConditions refused %q, want %q", got, want)
	}
}

func TestSetCondition_RefusesAnInputNoResourceTypeDeclares(t *testing.T) {
	m, err := contract.ParseManifest(whenSet(t, "{ input: noSuchInput, set: true }"))
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}

	got := errText(contract.CheckResourceConditions(m.Block.Spec.Resources, setSnapshot()))

	if want := `spec.resources[0].when: resource "fallback-network" names input "noSuchInput", which none of the block's resource types declares`; got != want {
		t.Errorf("CheckResourceConditions refused %q, want %q", got, want)
	}
}

func TestSetCondition_IsRefusedWhereItWouldSayNothingOrTwoThings(t *testing.T) {
	for _, tc := range []struct {
		label string
		raw   []byte
		wants []string
	}{
		{"set: false", whenSet(t, "{ input: serverNumber, set: false }"), []string{"spec.resources[0].when.set", "leave"}},
		{"set beside values", whenSet(t, "{ input: serverNumber, set: true, values: [\"1\"] }"), []string{"spec.resources[0].when", "set", "values"}},
		{"set beside an empty values", whenSet(t, "{ input: serverNumber, set: true, values: [] }"), []string{"spec.resources[0].when", "set", "values"}},
		{"set on a requirement", edit(t, betaManifest, "    - type: aws.ec2-instance\n", "    - type: aws.ec2-instance\n      when: { input: serverNumber, set: true }\n"),
			[]string{"spec.requires[0].when.set", "requirement"}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			requireRefusedNaming(t, tc.raw, tc.wants...)
		})
	}
}

// A requirement built in Go rather than parsed is judged too, since a requirement set on its input would be needed for values no run can name.
func TestSetCondition_IsRefusedOnARequirementThatSkippedTheParser(t *testing.T) {
	var when contract.ResourceCondition
	if err := json.Unmarshal([]byte(`{"input": "serverNumber", "set": true}`), &when); err != nil {
		t.Fatalf("decoding the condition: %v", err)
	}
	requires := []contract.ManifestRequirement{{Types: []string{"aws.ec2-instance"}, When: &when}}
	resources := []contract.ManifestResource{{Name: "vpc", Type: "aws.vpc", Types: []string{"aws.vpc"}}}

	got := errText(contract.CheckRequirementConditions(requires, resources, setSnapshot()))

	if want := `spec.requires[0].when: requirement "aws.ec2-instance" is set on input "serverNumber", but set is for a resource entry alone; a requirement's when lists the values it is needed for`; got != want {
		t.Errorf("CheckRequirementConditions refused %q, want %q", got, want)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
