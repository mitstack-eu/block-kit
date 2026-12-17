package contract

import (
	"fmt"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

var blockManifestType = reflect.TypeOf(BlockManifest{})

// requirementType and resourceType are read as a type id or a mapping, not as a struct of fields.
var (
	requirementType = reflect.TypeOf(ManifestRequirement{})
	resourceType    = reflect.TypeOf(ManifestResource{})
	cisRulingType   = reflect.TypeOf(ManifestCISRuling{})
)

// v1betaDecoder refuses every null, and every plain scalar YAML reads as a number or a boolean where a string is declared.
var v1betaDecoder = manifestDecoder{version: ManifestAPIVersion, tag: "json"}

// decodeBlockManifest also holds what the types cannot say: type is block or capability, names and references are unique, no resource name holds a slash, every provides entry names a resource not marked many, and every reaches entry names one exact host.
func decodeBlockManifest(root *yamlNode) (*BlockManifest, error) {
	b := &BlockManifest{}
	if err := v1betaDecoder.decode(root, reflect.ValueOf(b).Elem(), ""); err != nil {
		return nil, err
	}
	if b.Type != ManifestTypeBlock && b.Type != ManifestTypeCapability {
		return nil, fmt.Errorf("type is %q, but the type of a %s manifest must be %q or %q",
			b.Type, ManifestAPIVersion, ManifestTypeBlock, ManifestTypeCapability)
	}
	if b.Type == ManifestTypeBlock && len(b.Spec.Resources) == 0 {
		return nil, fmt.Errorf("spec.resources is required and must not be empty")
	}
	if err := checkMarkShapes(b.Spec.Presentation); err != nil {
		return nil, err
	}
	markedMany := make(map[string]bool, len(b.Spec.Resources))
	for i, r := range b.Spec.Resources {
		if strings.Contains(r.Name, "/") && r.Name == r.Type {
			return nil, fmt.Errorf("spec.resources[%d].name: %q is the id of a private type, which holds a slash, so name the resource without a slash", i, r.Name)
		}
		if strings.Contains(r.Name, "/") {
			return nil, fmt.Errorf("spec.resources[%d].name: %q holds a slash, which is kept for the members of an entry marked many, named <entry>/<key>", i, r.Name)
		}
		if _, ok := markedMany[r.Name]; ok {
			return nil, fmt.Errorf("spec.resources[%d].name: %q names an earlier resource too, and a resource name appears once in a block", i, r.Name)
		}
		markedMany[r.Name] = r.Many
	}
	refs := make(map[string]int, len(b.Spec.Requires))
	for i, q := range b.Spec.Requires {
		ref := q.Reference()
		if j, ok := refs[ref]; ok {
			return nil, fmt.Errorf("spec.requires[%d]: %q is the reference of spec.requires[%d] too, and a requirement's reference appears once in a block", i, ref, j)
		}
		refs[ref] = i
	}
	for i, p := range b.Spec.Provides {
		marked, ok := markedMany[p]
		if !ok {
			return nil, fmt.Errorf("spec.provides[%d]: %q names no resource in spec.resources", i, p)
		}
		if marked {
			return nil, fmt.Errorf("spec.provides[%d]: %q is marked many, and an entry marked many is never provided, since a binding names one resource", i, p)
		}
	}
	if err := checkContinuity(b.Spec.Continuity); err != nil {
		return nil, err
	}
	if err := checkReaches(b.Spec.Reaches); err != nil {
		return nil, err
	}
	if err := CheckScanRules(b.Spec.ScanRules); err != nil {
		return nil, err
	}
	return b, nil
}

const cisRulingsPath = "spec.scanRules.cisInapplicable"

var (
	cisCheckIDPattern   = regexp.MustCompile(`^[0-9]+(\.[0-9]+)+$`)
	cisBenchmarkPattern = regexp.MustCompile(`^[a-z0-9]+([.-][a-z0-9]+)*$`)
	cisDocumentPattern  = regexp.MustCompile(`^https://[^\s/?#@]+([/?#]\S*)?$`)
)

// CheckScanRules holds rulings no parser read, such as rulings rebuilt from storage, to the rules the parser applies.
func CheckScanRules(rules *ManifestScanRules) error {
	if rules == nil {
		return nil
	}
	seen := make(map[[2]string]int, len(rules.CISInapplicable))
	for i, r := range rules.CISInapplicable {
		path := fmt.Sprintf("%s[%d]", cisRulingsPath, i)
		if err := checkCISRuling(r, path); err != nil {
			return err
		}
		key := [2]string{r.Benchmark, r.Check}
		if j, ok := seen[key]; ok {
			return fmt.Errorf("%s: the ruling on CIS check %s of %s repeats %s[%d], and a check is ruled once per benchmark",
				path, r.Check, r.Benchmark, cisRulingsPath, j)
		}
		seen[key] = i
	}
	return nil
}

func checkCISRuling(r ManifestCISRuling, path string) error {
	if !cisCheckIDPattern.MatchString(r.Check) {
		return fmt.Errorf("%s: %q is not a CIS check id such as 1.1.16, and no ruling lowers the scan's own freshness, "+
			"completeness or tool checks", fieldPath(path, "check"), r.Check)
	}
	switch {
	case r.Benchmark == "":
		return fmt.Errorf("%s: the ruling on CIS check %s names no benchmark; give the kube-bench benchmark id, such as cis-1.10",
			fieldPath(path, "benchmark"), r.Check)
	case !cisBenchmarkPattern.MatchString(r.Benchmark):
		return fmt.Errorf("%s: %q is not shaped like a kube-bench benchmark id such as cis-1.10, in the ruling on CIS check %s",
			fieldPath(path, "benchmark"), r.Benchmark, r.Check)
	case strings.TrimSpace(r.Reason) == "":
		return fmt.Errorf("%s: the ruling on CIS check %s of %s gives no reason the cluster cannot meet the check",
			fieldPath(path, "reason"), r.Check, r.Benchmark)
	case r.Document == "":
		return fmt.Errorf("%s: the ruling on CIS check %s of %s names no source document; give the https address "+
			"of the document that says the cluster cannot meet the check", fieldPath(path, "document"), r.Check, r.Benchmark)
	case carriesCredentials(r.Document):
		return fmt.Errorf("%s: the source document of the ruling on CIS check %s of %s carries credentials; name it "+
			"by an https address anyone may read", fieldPath(path, "document"), r.Check, r.Benchmark)
	case !isHTTPSAddress(r.Document):
		return fmt.Errorf("%s: %q is not an https address, and the ruling on CIS check %s of %s names its source "+
			"document by one", fieldPath(path, "document"), r.Document, r.Check, r.Benchmark)
	case r.RestsOn != "" && strings.TrimSpace(r.RestsOn) == "":
		return blankRestsOn(r, path)
	}
	return nil
}

func blankRestsOn(r ManifestCISRuling, path string) error {
	return fmt.Errorf("%s: the ruling on CIS check %s of %s names a blank release fact; leave restsOn out, or say the fact "+
		"the ruling rests on", fieldPath(path, "restsOn"), r.Check, r.Benchmark)
}

// carriesCredentials reads the host part by hand rather than through url.Parse, so an address that fails to parse is
// still caught here and never repeated in the https refusal.
func carriesCredentials(address string) bool {
	_, rest, ok := strings.Cut(address, "://")
	if !ok {
		rest = address
	}
	if end := strings.IndexAny(rest, "/?#"); end >= 0 {
		rest = rest[:end]
	}
	return strings.Contains(rest, "@")
}

func isHTTPSAddress(s string) bool {
	if !cisDocumentPattern.MatchString(s) {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Hostname() != ""
}

// cisRuling names the check a ruling covers in a refusal when the entry gives one, since the entry's path alone says
// only where it sits, and refuses a restsOn written empty, which would otherwise read as none.
func (d manifestDecoder) cisRuling(n *yamlNode, path string) (ManifestCISRuling, error) {
	var r ManifestCISRuling
	err := d.structure(n, reflect.ValueOf(&r).Elem(), path)
	if err == nil && n.get("restsOn") != nil && r.RestsOn == "" {
		err = blankRestsOn(r, path)
	}
	if err == nil {
		return r, nil
	}
	if check := n.get("check"); check != nil && check.kind == yamlScalar && check.value != "" {
		return r, fmt.Errorf("the ruling on CIS check %s: %w", check.value, err)
	}
	return r, err
}

// checkContinuity refuses a handover the kit does not carry, and a name used twice or outside kebab case, since a snapshot names its unit and its output key by it.
func checkContinuity(units []ManifestContinuity) error {
	seen := make(map[string]int, len(units))
	for i, u := range units {
		if !isKebab(u.Name) {
			return fmt.Errorf("spec.continuity[%d].name: %q is not a state name in lowercase kebab case", i, u.Name)
		}
		if !slices.Contains(Handovers, u.Handover) {
			return fmt.Errorf("spec.continuity[%d].handover: %q is not one of %s", i, u.Handover, strings.Join(Handovers, ", "))
		}
		if j, ok := seen[u.Name]; ok {
			return fmt.Errorf("spec.continuity[%d].name: %q names spec.continuity[%d] too, and a state's name appears once in a block", i, u.Name, j)
		}
		seen[u.Name] = i
	}
	return nil
}

type manifestEntry struct {
	name     string
	types    []string
	many     bool
	optional bool
	when     *ResourceCondition
}

// requirement refuses optional beside many, since many already accepts no offer and also accepts two, and optional beside when, since when already says for which values the requirement is needed.
func (d manifestDecoder) requirement(n *yamlNode, path string) (ManifestRequirement, error) {
	e, err := d.entry(n, path, true)
	if err != nil {
		return ManifestRequirement{}, err
	}
	if e.optional && e.many {
		return ManifestRequirement{}, fmt.Errorf("%s is marked both optional and many; optional accepts one offer or none and many collects every offer, so mark it one or the other", path)
	}
	if e.optional && e.when != nil {
		return ManifestRequirement{}, fmt.Errorf("%s is marked optional and carries when; when makes it needed for the values it lists and absent for the rest, so give it when alone", path)
	}
	if e.when != nil && e.when.Set {
		return ManifestRequirement{}, fmt.Errorf("%s is for a resource entry alone; a requirement's when lists the values it is needed for", fieldPath(fieldPath(path, "when"), "set"))
	}
	return ManifestRequirement{Name: e.name, Types: e.types, Many: e.many, Optional: e.optional, When: e.when}, nil
}

// resource names an entry without a name by the one type id it lists.
func (d manifestDecoder) resource(n *yamlNode, path string) (ManifestResource, error) {
	e, err := d.entry(n, path, false)
	if err != nil {
		return ManifestResource{}, err
	}
	r := ManifestResource{Name: e.name, Types: e.types, Many: e.many, When: e.when}
	if len(e.types) == 1 {
		r.Type = e.types[0]
		if r.Name == "" {
			r.Name = r.Type
		}
	}
	return r, nil
}

// entry refuses a key that is not a field of an entry, optional on an entry that is no requirement, and an entry listing several types without a name.
func (d manifestDecoder) entry(n *yamlNode, path string, requirement bool) (manifestEntry, error) {
	if n.kind == yamlScalar {
		id, err := typeID(n, path)
		return manifestEntry{types: []string{id}}, err
	}
	if n.kind != yamlMap {
		return manifestEntry{}, fmt.Errorf("%s must be a type id or a mapping of type and name", path)
	}
	if err := mapEntries(n, path); err != nil {
		return manifestEntry{}, err
	}
	var e manifestEntry
	hasType := false
	for i, key := range n.keys {
		keyPath := fieldPath(path, key)
		val := n.vals[i]
		var err error
		switch {
		case key == "type":
			hasType = true
			e.types, err = typeList(val, keyPath)
		case key == "name":
			err = d.decode(val, reflect.ValueOf(&e.name).Elem(), keyPath)
			if err == nil && e.name == "" {
				err = fmt.Errorf("%s must not be empty; leave it out to name the entry by its type", keyPath)
			}
		case key == "many":
			err = d.decode(val, reflect.ValueOf(&e.many).Elem(), keyPath)
		case key == "optional" && requirement:
			err = d.decode(val, reflect.ValueOf(&e.optional).Elem(), keyPath)
		case key == "when":
			e.when, err = d.condition(val, keyPath)
		default:
			err = fmt.Errorf("%s is not a field of a %s manifest", keyPath, d.version)
		}
		if err != nil {
			return manifestEntry{}, err
		}
	}
	if !hasType {
		return manifestEntry{}, fmt.Errorf("%s is required", fieldPath(path, "type"))
	}
	if len(e.types) > 1 && e.name == "" {
		return manifestEntry{}, fmt.Errorf("%s lists types %s but has no name; an entry listing more than one type needs a name to be told apart by",
			path, strings.Join(e.types, ", "))
	}
	return e, nil
}

// condition refuses one naming no input or neither set nor values, which would never create its entry, and set beside values.
func (d manifestDecoder) condition(n *yamlNode, path string) (*ResourceCondition, error) {
	c := &ResourceCondition{}
	if err := d.decode(n, reflect.ValueOf(c).Elem(), path); err != nil {
		return nil, err
	}
	if c.Input == "" {
		return nil, fmt.Errorf("%s is required and must not be empty", fieldPath(path, "input"))
	}
	switch {
	case !c.Set && n.kind == yamlMap && slices.Contains(n.keys, "set"):
		return nil, fmt.Errorf("%s is false, which conditions nothing; leave it out and list values instead", fieldPath(path, "set"))
	case c.Set && n.kind == yamlMap && slices.Contains(n.keys, "values"):
		return nil, fmt.Errorf("%s carries both set and values; set creates the entry for any value of the input, so give it set or values alone", path)
	case c.Set:
		return c, nil
	}
	if len(c.Values) == 0 {
		return nil, fmt.Errorf("%s is required and must not be empty", fieldPath(path, "values"))
	}
	return c, nil
}

func typeList(n *yamlNode, path string) ([]string, error) {
	if err := readable(n, path); err != nil {
		return nil, err
	}
	switch {
	case isNull(n):
		return nil, noValue(path)
	case n.kind == yamlScalar:
		id, err := typeID(n, path)
		return []string{id}, err
	case n.kind != yamlSeq:
		return nil, fmt.Errorf("%s must be a type id or a list of type ids", path)
	case len(n.items) == 0:
		return nil, fmt.Errorf("%s is required and must not be empty", path)
	}
	ids := make([]string, 0, len(n.items))
	for i, item := range n.items {
		itemPath := fmt.Sprintf("%s[%d]", path, i)
		if err := readable(item, itemPath); err != nil {
			return nil, err
		}
		if item.kind != yamlScalar || isNull(item) {
			return nil, fmt.Errorf("%s must be a type id", itemPath)
		}
		id, err := typeID(item, itemPath)
		if err != nil {
			return nil, err
		}
		if slices.Contains(ids, id) {
			return nil, fmt.Errorf("%s: type %s is listed twice", path, id)
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func typeID(n *yamlNode, path string) (string, error) {
	if _, _, _, err := ParseResourceTypeID(n.value); err != nil {
		return "", fmt.Errorf("%s: %w", path, err)
	}
	return n.value, nil
}

func checkMarkShapes(p *ManifestPresentation) error {
	if p == nil {
		return nil
	}
	for i, shape := range p.Mark {
		held := 0
		for _, set := range []bool{shape.Path != nil, shape.Circle != nil, shape.Rect != nil, shape.Line != nil,
			shape.Polyline != nil, shape.Polygon != nil, shape.Ellipse != nil} {
			if set {
				held++
			}
		}
		if held != 1 {
			return fmt.Errorf("spec.presentation.mark[%d] must hold exactly one shape, a path, circle, rect, line, polyline, polygon or ellipse, and holds %d", i, held)
		}
	}
	return nil
}
