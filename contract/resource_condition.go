package contract

import (
	"fmt"
	"slices"
	"strings"
)

// TypeCatalogue is what a manifest's types are judged by: whether a type is served, and the inputs it takes.
type TypeCatalogue interface {
	Holds(typeID string) bool
	Inputs(typeID string) []SnapshotInput
}

// Inputs lists the inputs the type takes, and none for a type the snapshot does not hold.
func (s TypeSnapshot) Inputs(typeID string) []SnapshotInput {
	t, _ := s.Lookup(typeID)
	return t.Inputs
}

// blockInput is one input as the block takes it, merged over the types of its entries not marked many, since an entry marked many is asked for its types' many inputs instead.
type blockInput struct {
	declared bool
	// anyValue holds while no declaring type lists allowed values.
	anyValue bool
	allowed  []string
	// fallback is the default every declaring type gives, and empty when two differ.
	fallback string
}

func mergeInput(resources []ManifestResource, types TypeCatalogue, name string) blockInput {
	in := blockInput{anyValue: true}
	for _, r := range resources {
		if r.Many {
			continue
		}
		for _, id := range r.Types {
			for _, typeInput := range types.Inputs(id) {
				if typeInput.Name != name {
					continue
				}
				switch {
				case !in.declared:
					in.fallback = typeInput.Default
				case in.fallback != typeInput.Default:
					in.fallback = ""
				}
				in.declared = true
				if len(typeInput.AllowedValues) == 0 {
					continue
				}
				if in.anyValue {
					in.allowed, in.anyValue = slices.Clone(typeInput.AllowedValues), false
					continue
				}
				in.allowed = slices.DeleteFunc(in.allowed, func(v string) bool { return !slices.Contains(typeInput.AllowedValues, v) })
			}
		}
	}
	return in
}

// CheckResourceConditions refuses, in a block carrying a condition, an entry not marked many listing a type the catalogue does not hold, a condition naming an input the types of those entries do not declare, or, unless it is set, list allowed values for, and a listed value one of them does not allow.
func CheckResourceConditions(resources []ManifestResource, types TypeCatalogue) error {
	if !slices.ContainsFunc(resources, func(r ManifestResource) bool { return r.When != nil }) {
		return nil
	}
	if err := refuseUnheldTypes(resources, types); err != nil {
		return err
	}
	for i, r := range resources {
		if r.When == nil {
			continue
		}
		if err := judgeCondition(*r.When, resources, types, fmt.Sprintf("spec.resources[%d].when: resource %q", i, r.Name), "is created"); err != nil {
			return err
		}
	}
	return nil
}

// CheckRequirementConditions refuses, in a block with a requirement carrying a condition, a resource entry not marked many listing a type the catalogue does not hold, a requirement's condition the block's resource types cannot judge, as CheckResourceConditions refuses a resource's, and a requirement's condition that is set.
func CheckRequirementConditions(requires []ManifestRequirement, resources []ManifestResource, types TypeCatalogue) error {
	if !slices.ContainsFunc(requires, func(q ManifestRequirement) bool { return q.When != nil }) {
		return nil
	}
	if err := refuseUnheldTypes(resources, types); err != nil {
		return err
	}
	for i, q := range requires {
		if q.When == nil {
			continue
		}
		subject := fmt.Sprintf("spec.requires[%d].when: requirement %q", i, q.Reference())
		if q.When.Set {
			return fmt.Errorf("%s is set on input %q, but set is for a resource entry alone; a requirement's when lists the values it is needed for", subject, q.When.Input)
		}
		if err := judgeCondition(*q.When, resources, types, subject, "is needed"); err != nil {
			return err
		}
	}
	return nil
}

// judgeCondition refuses an input the block's resource types do not declare, and, unless the condition is Set, one they list
// no allowed values for and a listed value one of them does not allow; subject names the entry and verb says what the condition decides.
func judgeCondition(c ResourceCondition, resources []ManifestResource, types TypeCatalogue, subject, verb string) error {
	in := mergeInput(resources, types, c.Input)
	switch {
	case !in.declared:
		return fmt.Errorf("%s names input %q, which none of the block's resource types declares", subject, c.Input)
	case c.Set:
		return nil
	case in.anyValue:
		return fmt.Errorf("%s names input %q, which declares no allowed values to check the listed ones against", subject, c.Input)
	}
	for _, v := range c.Values {
		if !slices.Contains(in.allowed, v) {
			return fmt.Errorf("%s %s for value %q of input %q, which allows only %s", subject, verb, v, c.Input, strings.Join(in.allowed, ", "))
		}
	}
	return nil
}

// refuseUnheldTypes refuses a type the catalogue does not hold, since a condition would read none of its inputs and so judge the block's inputs without it.
func refuseUnheldTypes(resources []ManifestResource, types TypeCatalogue) error {
	for i, r := range resources {
		if r.Many {
			continue
		}
		for _, id := range r.Types {
			if !types.Holds(id) {
				return fmt.Errorf("spec.resources[%d]: resource %q lists type %q, which the type snapshot does not hold, so a condition cannot read the inputs it declares", i, r.Name, id)
			}
		}
	}
	return nil
}

// IncludedResources keeps each entry with no condition, each whose condition lists the request's value of its input, read from params or else from the default every declaring type gives, and each whose Set condition finds such a value. It refuses a request giving no value where the types give no one default, and a value the input does not allow, since either leaves unknown which entries the block holds.
func IncludedResources(resources []ManifestResource, types TypeCatalogue, params map[string]string) ([]ManifestResource, error) {
	var out []ManifestResource
	for _, r := range resources {
		holds, err := conditionHolds(r.When, resources, types, params, fmt.Sprintf("resource %q is created", r.Name))
		if err != nil {
			return nil, err
		}
		if holds {
			out = append(out, r)
		}
	}
	return out, nil
}

// IncludedRequirements keeps each requirement with no condition, and each whose condition lists the request's value of its input, read as IncludedResources reads it from the block's resource types; a requirement it leaves out is absent, so a request binds nothing under it.
func IncludedRequirements(requires []ManifestRequirement, resources []ManifestResource, types TypeCatalogue, params map[string]string) ([]ManifestRequirement, error) {
	var out []ManifestRequirement
	for _, q := range requires {
		holds, err := conditionHolds(q.When, resources, types, params, fmt.Sprintf("requirement %q is needed", q.Reference()))
		if err != nil {
			return nil, err
		}
		if holds {
			out = append(out, q)
		}
	}
	return out, nil
}

// conditionHolds reports whether the request's value of c's input is one c lists, or with Set whether there is one, taking the default every declaring type gives for no value; a nil c always holds, and subject names the entry and what the condition decides.
func conditionHolds(c *ResourceCondition, resources []ManifestResource, types TypeCatalogue, params map[string]string, subject string) (bool, error) {
	if c == nil {
		return true, nil
	}
	in := mergeInput(resources, types, c.Input)
	value := params[c.Input]
	if c.Set {
		if value != "" && !in.anyValue && !slices.Contains(in.allowed, value) {
			return false, fmt.Errorf("%s only while input %q holds a value, but the request gives it %q, which the input does not allow (it allows %s)", subject, c.Input, value, strings.Join(in.allowed, ", "))
		}
		return value != "" || in.fallback != "", nil
	}
	switch {
	case value == "" && in.fallback == "":
		return false, fmt.Errorf("%s only for some values of input %q, but the request gives it no value and its types give no one default", subject, c.Input)
	case value == "":
		value = in.fallback
	case !in.anyValue && !slices.Contains(in.allowed, value):
		return false, fmt.Errorf("%s only for some values of input %q, but the request gives it %q, which the input does not allow (it allows %s)", subject, c.Input, value, strings.Join(in.allowed, ", "))
	}
	return slices.Contains(c.Values, value), nil
}
