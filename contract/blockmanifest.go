package contract

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"
)

const ManifestAPIVersion = "mitstack/v1beta"

// ParseManifest reads raw strictly by its apiVersion, refusing an unknown key or an alias or merge key, which bring in text from elsewhere, and naming the path in each error.
func ParseManifest(raw []byte) (Manifest, error) {
	root, err := parseYAML(string(raw))
	if err != nil {
		return Manifest{}, err
	}
	switch root.kind {
	case yamlNull:
		return Manifest{}, apiVersionError("")
	case yamlMap:
	default:
		if err := readable(root, ""); err != nil {
			return Manifest{}, err
		}
		return Manifest{}, mapEntries(root, "")
	}
	apiVersion, err := apiVersionOf(root)
	if err != nil {
		return Manifest{}, err
	}
	if apiVersion != ManifestAPIVersion {
		return Manifest{}, apiVersionError(apiVersion)
	}
	b, err := decodeBlockManifest(root)
	if err != nil {
		return Manifest{}, err
	}
	return Manifest{APIVersion: apiVersion, Block: b}, nil
}

func apiVersionOf(root *yamlNode) (string, error) {
	n := root.get("apiVersion")
	if n == nil || isNull(n) {
		return "", nil
	}
	if err := readable(n, "apiVersion"); err != nil {
		return "", err
	}
	if n.kind != yamlScalar {
		return "", fmt.Errorf("apiVersion must be one value, not a mapping or a list")
	}
	return n.value, nil
}

func apiVersionError(got string) error {
	if got == "" {
		return fmt.Errorf("apiVersion is missing, so the manifest's shape is unknown; it must be %s", ManifestAPIVersion)
	}
	return fmt.Errorf("apiVersion %q is not a manifest version the kit knows; it must be %s", got, ManifestAPIVersion)
}

// Manifest is a parsed block manifest, whose Block ParseManifest always sets.
type Manifest struct {
	APIVersion string
	Block      *BlockManifest
}

// ID returns metadata.id untrimmed, since every character of an id is judged.
func (m Manifest) ID() string {
	if m.Block == nil {
		return ""
	}
	return m.Block.Metadata.ID
}

func (m Manifest) Version() string {
	if m.Block == nil {
		return ""
	}
	return strings.TrimSpace(m.Block.Spec.Version)
}

func (m Manifest) ReleaseClass() string {
	if m.Block == nil {
		return ""
	}
	return strings.TrimSpace(m.Block.Spec.ReleaseClass)
}

func (m Manifest) ReleaseNote() string {
	if m.Block == nil {
		return ""
	}
	return strings.TrimSpace(m.Block.Spec.ReleaseNote)
}

// The two types a ManifestAPIVersion manifest may declare: a capability serves more than one app and may issue each a credential, and a block serves one.
const (
	ManifestTypeBlock      = "block"
	ManifestTypeCapability = "capability"
)

// BlockManifest is a block manifest under ManifestAPIVersion; a field without omitempty is required.
type BlockManifest struct {
	APIVersion string `json:"apiVersion"`
	// Type is ManifestTypeBlock or ManifestTypeCapability.
	Type     string           `json:"type"`
	Metadata ManifestMetadata `json:"metadata"`
	Spec     ManifestSpec     `json:"spec"`
}

type ManifestMetadata struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Owner string `json:"owner,omitempty"`
}

type ManifestSpec struct {
	Version      string                `json:"version"`
	ReleaseClass string                `json:"releaseClass,omitempty"`
	ReleaseNote  string                `json:"releaseNote,omitempty"`
	Description  string                `json:"description,omitempty"`
	Requires     []ManifestRequirement `json:"requires,omitempty"`
	Resources    []ManifestResource    `json:"resources,omitempty"`
	// Provides names entries of Resources.
	Provides           []string               `json:"provides,omitempty"`
	Lifecycle          ManifestLifecycle      `json:"lifecycle"`
	Continuity         []ManifestContinuity   `json:"continuity,omitempty"`
	Observability      *ManifestObservability `json:"observability,omitempty"`
	ReceivesAppSecrets bool                   `json:"receivesAppSecrets,omitempty"`
	Reaches            []string               `json:"reaches,omitempty"`
	ScanRules          *ManifestScanRules     `json:"scanRules,omitempty"`

	// Presentation, Connection, Kinds and Reach are sections of a capability manifest alone.
	Presentation *ManifestPresentation `json:"presentation,omitempty"`
	Connection   *ManifestConnection   `json:"connection,omitempty"`
	Kinds        []string              `json:"kinds,omitempty"`
	Reach        *ManifestReach        `json:"reach,omitempty"`
	Docs         *ManifestDocs         `json:"docs,omitempty"`
}

// ManifestScanRules is what a release rules on the security scans of the cluster it makes.
type ManifestScanRules struct {
	CISInapplicable []ManifestCISRuling `json:"cisInapplicable,omitempty"`
}

// ManifestCISRuling marks one check of one kube-bench benchmark inapplicable to the release's cluster, giving the reason,
// the https address of the document that says so, and the fact of the release the ruling rests on.
type ManifestCISRuling struct {
	Benchmark string `json:"benchmark"`
	Check     string `json:"check"`
	Reason    string `json:"reason"`
	Document  string `json:"document"`
	RestsOn   string `json:"restsOn,omitempty"`
}

const (
	HandoverNone     = "none"
	HandoverSnapshot = "snapshot"
)

var Handovers = []string{HandoverNone, HandoverSnapshot}

// ManifestContinuity is one piece of state a block keeps, whose Handover is none when nothing carries it across a replacement and snapshot when the snapshot and restore operations do.
type ManifestContinuity struct {
	Name     string `json:"name"`
	Kind     string `json:"kind"`
	Stateful bool   `json:"stateful"`
	Handover string `json:"handover"`
}

type ManifestRequirement struct {
	// Name is unique in the block and set when the requirement lists more than one type or the block needs two resources of one type.
	Name string `json:"name,omitempty"`
	// Many collects every offer of the types and accepts none; Optional accepts one offer or none, and with none a request binds nothing under the reference; When needs it only for the values it lists, never beside Optional.
	Many     bool               `json:"many,omitempty"`
	Optional bool               `json:"optional,omitempty"`
	Types    []string           `json:"types,omitempty"`
	When     *ResourceCondition `json:"when,omitempty"`
}

func (q ManifestRequirement) Reference() string {
	if q.Name != "" {
		return q.Name
	}
	if len(q.Types) == 1 {
		return q.Types[0]
	}
	return ""
}

type ManifestResource struct {
	// Name is unique in the block and stable across versions.
	Name string `json:"name"`
	// Type is empty for an entry listing more than one type.
	Type  string   `json:"type"`
	Types []string `json:"types,omitempty"`
	// Many makes the entry stand for zero or more members, which the block reports under the names IsMember accepts.
	Many bool               `json:"many,omitempty"`
	When *ResourceCondition `json:"when,omitempty"`
}

// ResourceCondition makes an entry depend on one input of the block's resource types: on the listed Values, or for a resource entry with Set, on the input holding any value.
type ResourceCondition struct {
	Input  string   `json:"input"`
	Values []string `json:"values,omitempty"`
	Set    bool     `json:"set,omitempty"`
}

var memberKeyPattern = regexp.MustCompile(`^[a-z0-9-]{1,40}$`)

// IsMember reports whether name is <entry>/<key> for this entry marked many, with a key of 1 to 40 lowercase letters, digits and hyphens.
func (r ManifestResource) IsMember(name string) bool {
	entry, key, ok := strings.Cut(name, "/")
	return r.Many && ok && entry == r.Name && memberKeyPattern.MatchString(key)
}

// Names lists the resource names this entry stands for among held: its own name when it is not marked many, and otherwise each member held names, in name order.
func (r ManifestResource) Names(held []string) []string {
	if !r.Many {
		return []string{r.Name}
	}
	var members []string
	for _, name := range held {
		if r.IsMember(name) {
			members = append(members, name)
		}
	}
	slices.Sort(members)
	return members
}

type ManifestLifecycle struct {
	Endpoint               string        `json:"endpoint"`
	Operations             []string      `json:"operations"`
	Contract               string        `json:"contract"`
	NeedsCredentialRefresh bool          `json:"needsCredentialRefresh,omitempty"`
	SettleBudget           time.Duration `json:"settleBudget,omitempty"`
	// VerbConnections is nil when the manifest declares none.
	VerbConnections *ManifestVerbConnections `json:"verbConnections,omitempty"`
}

// ManifestVerbConnections names, per verb, the connections whose secrets a request of that verb carries, by the names Secrets groups them under.
type ManifestVerbConnections struct {
	Validate    []string `json:"validate,omitempty"`
	Unsubscribe []string `json:"unsubscribe,omitempty"`
}

type plainLifecycle ManifestLifecycle

// lifecycleJSON writes SettleBudget in the form ParseManifest reads, since encoding/json writes a time.Duration as nanoseconds.
type lifecycleJSON struct {
	plainLifecycle
	SettleBudget string `json:"settleBudget,omitempty"`
}

func (l ManifestLifecycle) MarshalJSON() ([]byte, error) {
	out := lifecycleJSON{plainLifecycle: plainLifecycle(l)}
	if l.SettleBudget != 0 {
		out.SettleBudget = l.SettleBudget.String()
	}
	return json.Marshal(out)
}

func (l *ManifestLifecycle) UnmarshalJSON(raw []byte) error {
	var in lifecycleJSON
	if err := json.Unmarshal(raw, &in); err != nil {
		return err
	}
	*l = ManifestLifecycle(in.plainLifecycle)
	if in.SettleBudget == "" {
		return nil
	}
	budget, err := time.ParseDuration(in.SettleBudget)
	if err != nil {
		return fmt.Errorf("lifecycle settleBudget %q: %w", in.SettleBudget, err)
	}
	l.SettleBudget = budget
	return nil
}

type ManifestObservability struct {
	Metrics []ManifestMetricGroup `json:"metrics,omitempty"`
	Cost    *ManifestCost         `json:"cost,omitempty"`
}

type ManifestMetricGroup struct {
	Resource   string                 `json:"resource"`
	Namespace  string                 `json:"namespace"`
	Region     string                 `json:"region,omitempty"`
	Dimensions map[string]string      `json:"dimensions,omitempty"`
	Series     []ManifestMetricSeries `json:"series"`
}

type ManifestMetricSeries struct {
	Name   string `json:"name"`
	Metric string `json:"metric"`
	Stat   string `json:"stat"`
	Unit   string `json:"unit,omitempty"`
}

type ManifestCost struct {
	GroupBy []string `json:"groupBy,omitempty"`
}
