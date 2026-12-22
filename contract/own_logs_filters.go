package contract

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const (
	maxLogFilters             = 10
	maxLogFilterNameLength    = 40
	maxLogFilterPatternLength = 256
	maxLogFilterValueLength   = 256
)

// commonLogFilters are the filter names whose meaning and bounds the contract sets itself, so no manifest declares one; namespace and pod have a field too, yet are a block's own to declare.
var commonLogFilters = slices.DeleteFunc(logsFilterFields(), func(name string) bool { return name == "namespace" || name == "pod" })

func logsFilterFields() []string {
	var names []string
	for _, f := range manifestFields(reflect.TypeFor[LogsFilters](), "json") {
		// The unexported own has no JSON name.
		if f.name != "" {
			names = append(names, f.name)
		}
	}
	return names
}

func checkLogFilterDeclarations(l ManifestLifecycle) error {
	if len(l.LogFilters) == 0 {
		return nil
	}
	if !slices.Contains(l.Operations, OperationLogs) {
		return fmt.Errorf("spec.lifecycle.logFilters: declaring log filters requires listing %q in spec.lifecycle.operations, since they narrow the lines a logs request reads", OperationLogs)
	}
	if len(l.LogFilters) > maxLogFilters {
		return fmt.Errorf("spec.lifecycle.logFilters must list at most %d filters", maxLogFilters)
	}
	for i, f := range l.LogFilters {
		err := f.check()
		if err == nil && slices.ContainsFunc(l.LogFilters[:i], f.sharesName) {
			err = fmt.Errorf("the name %q is declared twice", f.Name)
		}
		if err != nil {
			return fmt.Errorf("spec.lifecycle.logFilters[%d]: %w", i, err)
		}
	}
	return nil
}

func (f ManifestLogFilter) sharesName(other ManifestLogFilter) bool { return f.Name == other.Name }

func (f ManifestLogFilter) check() error {
	if !isKebab(f.Name) || len(f.Name) > maxLogFilterNameLength {
		return fmt.Errorf("the name %q is not lowercase kebab case of at most %d characters", f.Name, maxLogFilterNameLength)
	}
	if slices.Contains(commonLogFilters, f.Name) {
		return fmt.Errorf("the name %q is one of the common filters %s", f.Name, strings.Join(commonLogFilters, ", "))
	}
	if n := len(strings.TrimSpace(f.Description)); n < descriptionMinLength || n > descriptionMaxLength {
		return fmt.Errorf("the description of %q must be %d-%d characters", f.Name, descriptionMinLength, descriptionMaxLength)
	}
	if f.MaxLength < 1 || f.MaxLength > maxLogFilterValueLength {
		return fmt.Errorf("the maxLength of %q must be 1-%d", f.Name, maxLogFilterValueLength)
	}
	if len(f.Pattern) > maxLogFilterPatternLength {
		return fmt.Errorf("the pattern of %q must be at most %d characters", f.Name, maxLogFilterPatternLength)
	}
	if _, err := regexp.Compile(f.Pattern); err != nil {
		return fmt.Errorf("the pattern of %q does not compile: %w", f.Name, err)
	}
	return nil
}

// CheckLogFilters holds each value to its filter's declaration and refuses a filter no declaration names, naming the filter and never its value; a declared filter with an empty value counts as left out.
func CheckLogFilters(declared []ManifestLogFilter, values map[string]string) error {
	for _, name := range slices.Sorted(maps.Keys(values)) {
		i := slices.IndexFunc(declared, ManifestLogFilter{Name: name}.sharesName)
		if i < 0 {
			return fmt.Errorf("contract: envelope field %q must be a filter the block's manifest declares", "filters."+name)
		}
		if err := declared[i].checkValue(values[name]); err != nil {
			return err
		}
	}
	return nil
}

func (f ManifestLogFilter) checkValue(value string) error {
	if value == "" {
		return nil
	}
	field := "filters." + f.Name
	if err := checkText(field, value, f.MaxLength); err != nil {
		return err
	}
	shape, err := regexp.Compile(f.Pattern)
	if err != nil {
		return fmt.Errorf("contract: envelope field %q must match the pattern the block's manifest declares, which does not compile: %w", field, err)
	}
	// By default a|ab matches only the a of ab, so ab would be refused although the pattern allows it.
	shape.Longest()
	if at := shape.FindStringIndex(value); at == nil || at[0] != 0 || at[1] != len(value) {
		return fmt.Errorf("contract: envelope field %q must match the pattern %s from its first character to its last", field, f.Pattern)
	}
	return nil
}

// WithOwn returns f carrying values, the block's own filters by name, once CheckLogFilters accepts them; a value replaces the one f carries under its name, and an empty value takes that one out.
func (f LogsFilters) WithOwn(declared []ManifestLogFilter, values map[string]string) (LogsFilters, error) {
	if err := CheckLogFilters(declared, values); err != nil {
		return LogsFilters{}, err
	}
	raw, err := json.Marshal(values)
	if err == nil {
		err = json.Unmarshal(raw, &f)
	}
	if err != nil {
		return LogsFilters{}, fmt.Errorf("contract: carrying the block's own log filters: %w", err)
	}
	return f, nil
}

// Own answers each filter f carries that is not a common one, by name and declared or not, Namespace and Pod included; it leaves out one the request sent as anything but text, which CheckOwn refuses.
func (f LogsFilters) Own() map[string]string {
	own, _ := f.readOwn()
	return own
}

// CheckOwn holds the block's own filters f carries, Namespace and Pod included, to the manifest's declarations as CheckLogFilters does, and refuses one sent as anything but text.
func (f LogsFilters) CheckOwn(declared []ManifestLogFilter) error {
	own, mistyped := f.readOwn()
	if len(mistyped) > 0 {
		return fmt.Errorf("contract: envelope field %q must be a string", "filters."+slices.Min(mistyped))
	}
	return CheckLogFilters(declared, own)
}

func (f LogsFilters) readOwn() (own map[string]string, mistyped []string) {
	own = map[string]string{"namespace": f.Namespace, "pod": f.Pod}
	var entries map[string]json.RawMessage
	// f.own is empty or an object UnmarshalJSON wrote, so the only error is that of the empty text.
	_ = json.Unmarshal([]byte(f.own), &entries)
	for name, raw := range entries {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			mistyped = append(mistyped, name)
			continue
		}
		own[name] = text
	}
	maps.DeleteFunc(own, func(_, text string) bool { return text == "" })
	return own, mistyped
}

// plainLogsFilters drops the JSON methods, so encoding/json reads and writes the named fields without recursing and leaves own alone.
type plainLogsFilters LogsFilters

// MarshalJSON writes the block's own filters beside the common ones, so an operator on a kit that knows no declared filter still reads every filter it knows.
func (f LogsFilters) MarshalJSON() ([]byte, error) {
	plain, err := json.Marshal(plainLogsFilters(f))
	if err != nil || f.own == "" {
		return plain, err
	}
	if string(plain) == "{}" {
		return []byte(f.own), nil
	}
	return slices.Concat(plain[:len(plain)-1], []byte(","), []byte(f.own[1:])), nil
}

// UnmarshalJSON keeps, beside the filters LogsFilters names, each filter it does not know, for CheckOwn to hold to the manifest.
func (f *LogsFilters) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, (*plainLogsFilters)(f)); err != nil {
		return err
	}
	entries := map[string]json.RawMessage{}
	for _, object := range [][]byte{[]byte(f.own), raw} {
		if !sent(object) {
			continue
		}
		if err := json.Unmarshal(object, &entries); err != nil {
			return err
		}
	}
	maps.DeleteFunc(entries, func(name string, value json.RawMessage) bool {
		return hasNamedField(name) || !sent(value) || string(value) == `""`
	})
	f.own = ""
	if len(entries) == 0 {
		return nil
	}
	own, err := json.Marshal(entries)
	f.own = string(own)
	return err
}

// hasNamedField matches in any letter case, as encoding/json matches a key to its field.
func hasNamedField(name string) bool {
	return slices.ContainsFunc(logsFilterFields(), func(field string) bool { return strings.EqualFold(field, name) })
}
