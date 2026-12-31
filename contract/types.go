package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

type State string

// The three states an Observation can carry; Unknown means the question was not settled this call, for example an async delete still converging.
const (
	Present State = "present"
	Absent  State = "absent"
	Unknown State = "unknown"
)

type InstanceConfig struct {
	Name     string            `json:"name"`
	Endpoint string            `json:"endpoint"`
	Config   map[string]string `json:"config"`
}

// CloudIdentity is the federated cloud-account identity, nil when the org has no connected cloud_connection.
type CloudIdentity struct {
	Provider         string `json:"provider"`
	RoleARN          string `json:"roleArn"`
	WebIdentityToken string `json:"webIdentityToken"`
	AccountRef       string `json:"accountRef,omitempty"`
}

// Holder is whom the subscription's stack belongs to, and its Purpose has no fixed list of values, so accept a word you do not know.
type Holder struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Purpose string `json:"purpose"`
}

type EventsCallback struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// Request's JSON tags mirror the engine's request struct field for field, and a request naming no resource leaves Resource, ResourceIdentity and ResourceType empty and runs the verb on every declared resource.
type Request struct {
	Operation        string                         `json:"operation"`
	SubscriptionID   string                         `json:"subscriptionId"`
	IdempotencyKey   string                         `json:"idempotencyKey"`
	BlockID          string                         `json:"blockId"`
	BlockVersion     string                         `json:"blockVersion"`
	OrgID            string                         `json:"orgId"`
	AppID            string                         `json:"appId"`
	Holder           *Holder                        `json:"holder,omitempty"`
	Params           map[string]string              `json:"params"`
	Instances        map[string]InstanceConfig      `json:"instances,omitempty"`
	Secrets          map[string]map[string]string   `json:"secrets,omitempty"`
	OBO              string                         `json:"obo,omitempty"`
	EventsCallback   *EventsCallback                `json:"eventsCallback,omitempty"`
	SecretInputs     map[string]string              `json:"secretInputs,omitempty"`
	AppSecrets       map[string]string              `json:"appSecrets,omitempty"`
	Bindings         map[string]map[string]string   `json:"bindings,omitempty"`
	BindingsAll      map[string][]map[string]string `json:"bindingsAll,omitempty"`
	Absences         map[string]Absence             `json:"absences,omitempty"`
	CloudIdentity    *CloudIdentity                 `json:"cloudIdentity,omitempty"`
	CreatedAt        time.Time                      `json:"createdAt"`
	Nonce            string                         `json:"nonce"`
	AnswerWithin     int                            `json:"answerWithin,omitempty"`
	PriorOutputs     map[string]string              `json:"priorOutputs,omitempty"`
	Resource         string                         `json:"resource,omitempty"`
	ResourceIdentity map[string]string              `json:"resourceIdentity,omitempty"`
	// ResourceUnsubscribing marks a request naming one resource as a teardown's probe, so the resource's observer answers as it does during an unsubscribe.
	ResourceUnsubscribing bool `json:"resourceUnsubscribing,omitempty"`
	AppDeleting           bool `json:"appDeleting,omitempty"`
	// CheckID is the same on every request of one health check and new on the next, and empty outside a check or from an older engine.
	CheckID string `json:"checkId,omitempty"`
	// StateMessages is read on a validate alone, whose handler gives each resource's observer the newest message about it.
	StateMessages StateMessages `json:"stateMessages,omitempty"`

	ResourceType      string                      `json:"resourceType,omitempty"`
	RecordedResources map[string]RecordedResource `json:"recordedResources,omitempty"`
	RequirementTypes  map[string]string           `json:"requirementTypes,omitempty"`
	SettlesAt         *time.Time                  `json:"settlesAt,omitempty"`
	NeverActive       bool                        `json:"neverActive,omitempty"`

	Settling bool `json:"settling,omitempty"`

	IssueAppID string `json:"issueAppId,omitempty"`

	Unit      string   `json:"unit,omitempty"`
	Replacing bool     `json:"replacing,omitempty"`
	Replace   []string `json:"replace,omitempty"`

	// LeaseID, Want, Retire, Caller and Purpose are read on a lease alone, and Resource then names the resource the credential is leased from. The platform alone sets Purpose, outside the Want a caller writes, so a provider can trust it to scope what it grants.
	LeaseID string          `json:"leaseId,omitempty"`
	Want    json.RawMessage `json:"want,omitempty"`
	Retire  []string        `json:"retire,omitempty"`
	Caller  *LeaseCaller    `json:"caller,omitempty"`
	Purpose string          `json:"purpose,omitempty"`

	OwnSecrets map[string]string `json:"ownSecrets,omitempty"`

	CapabilitySlug    string            `json:"capabilitySlug,omitempty"`
	EnteredCredential map[string]string `json:"enteredCredential,omitempty"`

	// LogsFilters is read on a logs or log-values request alone, and Desired carries it on no other operation.
	LogsFilters LogsFilters `json:"filters,omitzero"`
	LogValues   string      `json:"logValues,omitempty"`
}

// The platform waits VerbTimeout for one call of any verb but unsubscribe, and the longer UnsubscribeTimeout for an unsubscribe, which may destroy its resources inside the call, and the handler answers a verb still running AnswerMargin before that limit.
const (
	VerbTimeout        = 2 * time.Minute
	UnsubscribeTimeout = 10 * time.Minute
	AnswerMargin       = 15 * time.Second
)

// CallLimit is how long the platform waits for this call, AnswerWithin when the request carries it, or the contract's limit for its operation when an older platform leaves the field out.
func (r Request) CallLimit() time.Duration {
	switch {
	case r.AnswerWithin > 0:
		return time.Duration(r.AnswerWithin) * time.Second
	case r.Operation == "unsubscribe":
		return UnsubscribeTimeout
	default:
		return VerbTimeout
	}
}

// HandoverOutputKey is the output a snapshot publishes the handover of unit under, and the key of the prior output a restore reads it from.
func HandoverOutputKey(unit string) string { return "handover." + unit }

// OperationIssue asks a capability for one app's credential, OperationLogs asks a block for one subscription's recent lines on /logs, never on /hook, OperationLogValues asks it there for the values the node or service filter takes in those lines, OperationVerifyConnection asks a capability's operator whether the credential an org entered works, before any subscription exists, OperationLease asks a block for a short-lived credential of a resource it provides, or to retire the ones it minted, OperationSnapshot asks a block to snapshot one declared state and publish its handover only once a scratch restore of the snapshot passes, and OperationRestore asks it to put that state back from the handover.
const (
	OperationIssue            = "issue"
	OperationLogs             = "logs"
	OperationLogValues        = "log-values"
	OperationVerifyConnection = "verify-connection"
	OperationLease            = "lease"
	OperationSnapshot         = "snapshot"
	OperationRestore          = "restore"
)

// MaxLeaseLife is the longest a leased credential may live, since a credential that lives longer is no lease.
const MaxLeaseLife = 24 * time.Hour

// LeaseCaller is the subscription that asked for a lease and the blocks the platform records as placed on it, which bound what a provider may mint for it.
type LeaseCaller struct {
	SubscriptionID string   `json:"subscriptionId"`
	Placed         []Placed `json:"placed,omitempty"`
}

type Placed struct {
	App            string `json:"app"`
	BlockID        string `json:"blockId"`
	SubscriptionID string `json:"subscriptionId"`
}

// LeaseRequest is what a lease asks of a provider: with ID set, a credential of Resource shaped by Want for Caller, and Retire the credential ids to delete; with ID empty, only to delete Retire.
type LeaseRequest struct {
	ID       string
	Resource string
	Want     json.RawMessage
	Retire   []string
	Caller   LeaseCaller
	Purpose  string
}

// LeasePurposeLogs marks a lease the platform asks for to read a subscription's logs for one request.
const LeasePurposeLogs = "logs"

var leasePurposes = []string{LeasePurposeLogs}

// Lease is the credential a provider minted, which the platform passes on unread and never stores. ID is the provider's handle for deleting it and is left out for one that expires on its own.
type Lease struct {
	Credential json.RawMessage `json:"credential"`
	ExpiresAt  time.Time       `json:"expiresAt"`
	ID         string          `json:"id,omitempty"`
}

// The three answers to a verify-connection: the vendor accepted the credential, refused it, or said nothing about it.
const (
	VerdictVerified    = "verified"
	VerdictRejected    = "rejected"
	VerdictUnreachable = "unreachable"
)

// Credential is what a capability issues one app: values that are secret, and when they stop working.
type Credential struct {
	Values    map[string]string `json:"values"`
	ExpiresAt time.Time         `json:"expiresAt"`
}

// Absence is the platform's attestation, keyed by requirement reference like Bindings, that its own observer read the bound provider's resource absent, whose ProvesAbsence takes the meaning of reportSignature.provesAbsence.
type Absence struct {
	Observer      string    `json:"observer"`
	Resource      string    `json:"resource"`
	ReadAbsentAt  time.Time `json:"readAbsentAt"`
	ProvesAbsence bool      `json:"provesAbsence"`
}

// AttestedAbsent is the attestation that the resource bound with subscriptionID, through Bindings or BindingsAll, is absent, false for any other binding and for an attestation that proves nothing.
func (d Desired) AttestedAbsent(subscriptionID string) (Absence, bool) {
	if subscriptionID == "" {
		return Absence{}, false
	}
	for ref, a := range d.Absences {
		bound := slices.ContainsFunc(append([]map[string]string{d.Bindings[ref]}, d.BindingsAll[ref]...), func(b map[string]string) bool { return b["subscriptionId"] == subscriptionID })
		if bound && a.ProvesAbsence && a.Observer != "" && a.Resource != "" && !a.ReadAbsentAt.IsZero() {
			return a, true
		}
	}
	return Absence{}, false
}

type RecordedResource struct {
	Type     string            `json:"type"`
	Identity map[string]string `json:"identity,omitempty"`
	State    State             `json:"state,omitempty"`
}

type ResourceRef struct {
	Name          string
	Type          string
	Identity      map[string]string
	Desired       Desired
	Unsubscribing bool
	// StateMessage is a hint, nil when the check carries none, and NewerMessage reads it without letting an old one overrule a newer read.
	StateMessage *StateMessage
}

type CreatedResource struct {
	Name     string
	Type     string
	Identity map[string]string
}

// Response's Outputs has no omitempty because a nil map must still encode as JSON null, the shape the engine tolerates from a verb with nothing to return.
type Response struct {
	Outputs       map[string]string `json:"outputs"`
	SecretOutputs map[string]string `json:"secretOutputs,omitempty"`
	Error         string            `json:"error,omitempty"`
	Pending       bool              `json:"pending,omitempty"`
	StatusDetail  string            `json:"statusDetail,omitempty"`
	LastError     string            `json:"lastError,omitempty"`
	Absent        *bool             `json:"absent,omitempty"`
	Redrive       bool              `json:"redrive,omitempty"`
	// LookAgainAt is the earliest time the answer can change, offered so an engine may wait until then before asking again.
	LookAgainAt *time.Time `json:"lookAgainAt,omitempty"`
	// Resources has no entry for a resource the verb never reached.
	Resources map[string]ResourceOutcome `json:"resources,omitempty"`
	// Replaces names, on a validate, the resources an upgrade would replace rather than change in place.
	Replaces            []string `json:"replaces,omitempty"`
	PlannedReplacements bool     `json:"plannedReplacements,omitempty"`
	ReplacesUnknown     string   `json:"replacesUnknown,omitempty"`
	// ResourceSecretOutputs keeps each provided resource's secret outputs apart, since the merged SecretOutputs keeps one value of a key two resources share.
	ResourceSecretOutputs map[string]map[string]string `json:"resourceSecretOutputs,omitempty"`
	// Credential answers an issue alone.
	Credential *Credential       `json:"credential,omitempty"`
	OwnSecrets map[string]string `json:"ownSecrets,omitempty"`
	Lease      *Lease            `json:"lease,omitempty"`
	Verdict    string            `json:"verdict,omitempty"`
	// FailedAt is LogsFailedAtStore on a failed logs or log-values answer whose log store failed it, and empty on any other answer.
	FailedAt string `json:"failedAt,omitempty"`
}

// ResourceOutcome is what a verb's calls did to one declared resource, and on a validate when to read a present one next; a nil call did not run.
type ResourceOutcome struct {
	Ensure     *CallOutcome `json:"ensure,omitempty"`
	Observe    *CallOutcome `json:"observe,omitempty"`
	Delete     *CallOutcome `json:"delete,omitempty"`
	NextReadAt *time.Time   `json:"nextReadAt,omitempty"`
}

// CallOutcome is the result of one ensure, observe or delete call; the zero value is a call that ran and succeeded with nothing to report.
type CallOutcome struct {
	Error           string            `json:"error,omitempty"`
	State           State             `json:"state,omitempty"`
	Outputs         map[string]string `json:"outputs,omitempty"`
	StatusDetail    string            `json:"statusDetail,omitempty"`
	Identity        map[string]string `json:"identity,omitempty"`
	Type            string            `json:"type,omitempty"`
	Kept            []Kept            `json:"kept,omitempty"`
	Unhealthy       *Unhealthy        `json:"unhealthy,omitempty"`
	Degraded        *Degraded         `json:"degraded,omitempty"`
	Removing        *Removing         `json:"removing,omitempty"`
	WaitingOnPerson *WaitingOnPerson  `json:"waitingOnPerson,omitempty"`
	CatchingUp      *CatchingUp       `json:"catchingUp,omitempty"`
	Findings        []Finding         `json:"findings,omitempty"`
	Settings        *Settings         `json:"settings,omitempty"`
}

type FindingKind string

const (
	FindingPlan    FindingKind = "plan"
	FindingBlocker FindingKind = "blocker"
)

// Finding is one thing a validate alone answers before the block writes anything, a plan it will carry out or a blocker that refuses the validate, with Text in plain words and, for a blocker, the Fix to make.
type Finding struct {
	Kind FindingKind `json:"kind"`
	Text string      `json:"text"`
	Fix  string      `json:"fix,omitempty"`
}

type SettingSource string

const (
	SettingFromSecret     SettingSource = "secret"
	SettingFromBlock      SettingSource = "block"
	SettingFromRepository SettingSource = "repository"
	SettingRunWithout     SettingSource = "run-without"
	SettingMissing        SettingSource = "missing"
)

// Setting is one variable an app reads, by name and never by value. Source says what fills it: an app secret, a block, the repository itself, nothing as the app runs without it, or nothing yet. Secret names the app secret that fills it, or would fill it when Source is missing, and Block names the block that gives it.
type Setting struct {
	Name   string        `json:"name"`
	Source SettingSource `json:"source"`
	Secret string        `json:"secret,omitempty"`
	Block  string        `json:"block,omitempty"`
}

// Settings, answered on a validate alone, names the file in an app's repository a validate read the app's settings from, at which branch and commit, whether it was there, and each variable it names.
type Settings struct {
	File      string    `json:"file"`
	Branch    string    `json:"branch"`
	Commit    string    `json:"commit,omitempty"`
	Found     bool      `json:"found"`
	Variables []Setting `json:"variables,omitempty"`
}

// Kept is a file an unsubscribe left in an app's repository, naming no content, and Reason is "changed" when the app changed it after the landing.
type Kept struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Reason     string `json:"reason"`
}

// Identity names which subscription an operation targets and where its resource lives, and carries Instances because a region-scoped block reads its region here.
type Identity struct {
	SubscriptionID string
	BlockID        string
	BlockVersion   string
	OrgID          string
	AppID          string
	Instances      map[string]InstanceConfig
	PriorOutputs   map[string]string
	CloudIdentity  *CloudIdentity
}

// Desired's Instances reach a block through the embedded Identity, so d.Instances in Ensure is the same map Delete and each observer's ResourceRef are handed. VerbAt is the request's settlesAt when set, else its createdAt. ReadOnly is true on a validate that settles no verb, which must write nothing.
type Desired struct {
	Identity
	Holder *Holder

	Params       map[string]string
	SecretInputs map[string]string
	AppSecrets   map[string]string
	Secrets      map[string]map[string]string
	Bindings     map[string]map[string]string
	BindingsAll  map[string][]map[string]string
	Absences     map[string]Absence

	Resource              string
	ResourceIdentity      map[string]string
	ResourceType          string
	ResourceUnsubscribing bool
	AppDeleting           bool

	RecordedResources map[string]RecordedResource
	RequirementTypes  map[string]string
	VerbAt            time.Time
	NeverActive       bool
	ReadOnly          bool

	Replacing bool
	Replace   []string

	OwnSecrets map[string]string

	LogsFilters LogsFilters
	// LogValues is the filter a log-values request lists the values of, and empty on any other operation.
	LogValues string
}

type Observation struct {
	State         State
	Outputs       map[string]string
	SecretOutputs map[string]string
	StatusDetail  string
	Identity      map[string]string
	// Redrive, read beside State Unknown alone, asks the engine to re-drive subscribe from what the provider holds, never a clock: the work the last Ensure left in flight has finished, or, on a type the catalogue marks followsUpstream, a newer version waits, which StatusDetail names.
	Redrive         bool
	Unhealthy       *Unhealthy
	Degraded        *Degraded
	Removing        *Removing
	WaitingOnPerson *WaitingOnPerson
	CatchingUp      *CatchingUp
	Findings        []Finding
	Settings        *Settings
	// OwnSecrets are the block's own secrets, which the handler returns beside the answer's outputs whatever State reads.
	OwnSecrets map[string]string
}

// Unhealthy, read beside State Present alone, names one failure a resource meets while the engine still reads it present: Cause is a cause its catalogue type lists under failures, word for word, and Detail says what was seen.
type Unhealthy struct {
	Cause  string `json:"cause"`
	Detail string `json:"detail"`
}

// Degraded, read beside State Present alone, names what needs attention on a resource that works, Cause saying what is wrong and Detail what was seen, neither blank, and beside an Unhealthy the platform reads the resource down.
type Degraded struct {
	Cause  string `json:"cause"`
	Detail string `json:"detail"`
}

// Removing, read beside State Present alone, says the resource's removal is under way and moving: WaitsOn says in plain words what it waits on, and is never blank.
type Removing struct {
	WaitsOn string `json:"waitsOn"`
}

// WaitingOnPerson, read beside State Unknown alone, says only a person can move the resource on, so the engine runs no settle budget: Action says in plain words what they do and where, and is never blank.
type WaitingOnPerson struct {
	Action string `json:"action"`
}

// CatchingUp, read beside State Unknown alone, says the resource is moving to a change made at Since and should have caught up by By, so the engine reads it deploying until By and stalled after.
type CatchingUp struct {
	Since time.Time `json:"since"`
	By    time.Time `json:"by"`
}

type requiredField struct {
	name    string
	present bool
}

func requiredRequestFields(r Request) []requiredField {
	fields := []requiredField{
		{"operation", r.Operation != ""},
		{"nonce", r.Nonce != ""},
		{"createdAt", !r.CreatedAt.IsZero()},
	}
	if r.Operation == OperationVerifyConnection {
		fields = append(fields,
			requiredField{"orgId", r.OrgID != ""},
			requiredField{"capabilitySlug", r.CapabilitySlug != ""},
			requiredField{"enteredCredential", len(r.EnteredCredential) > 0},
		)
	} else {
		fields = append(fields,
			requiredField{"subscriptionId", r.SubscriptionID != ""},
			requiredField{"blockId", r.BlockID != ""},
			requiredField{"orgId", r.OrgID != ""},
		)
	}

	if ci := r.CloudIdentity; ci != nil {
		fields = append(fields,
			requiredField{"cloudIdentity.provider", ci.Provider != ""},
			requiredField{"cloudIdentity.roleArn", ci.RoleARN != ""},
			requiredField{"cloudIdentity.webIdentityToken", ci.WebIdentityToken != ""},
		)
	}

	if h := r.Holder; h != nil {
		fields = append(fields,
			requiredField{"holder.id", h.ID != ""},
			requiredField{"holder.name", h.Name != ""},
			requiredField{"holder.purpose", h.Purpose != ""},
		)
	}

	if r.Operation == OperationIssue {
		fields = append(fields, requiredField{"issueAppId", r.IssueAppID != ""})
	}

	return fields
}

// envelopeTimes lets a value that is not an RFC 3339 string be reported by field name, which time.Time.UnmarshalJSON's error lacks.
type envelopeTimes struct {
	CreatedAt json.RawMessage `json:"createdAt"`
	SettlesAt json.RawMessage `json:"settlesAt"`
	Filters   json.RawMessage `json:"filters"`
}

// checkFilterShape names a filter of the wrong JSON type, or a zero sent where only leaving the filter out means none, without the decode error, which would repeat the value.
func checkFilterShape(raw json.RawMessage) error {
	if !sent(raw) {
		return nil
	}
	// A struct, not a map, so a key matches its filter in any letter case, as it does when the request itself is decoded.
	var fields struct {
		Node, Service, Contains, Since, Until, Limit json.RawMessage
	}
	if raw[0] != '{' || json.Unmarshal(raw, &fields) != nil {
		return fmt.Errorf("contract: envelope field %q must be a JSON object", "filters")
	}
	for _, f := range []namedFilter{{"node", fields.Node}, {"service", fields.Service}, {"contains", fields.Contains}} {
		var text string
		if sent(f.value) && json.Unmarshal(f.value, &text) != nil {
			return fmt.Errorf("contract: envelope field %q must be a string", "filters."+f.name)
		}
	}
	for _, f := range []namedFilter{{"since", fields.Since}, {"until", fields.Until}} {
		var at time.Time
		if sent(f.value) && (json.Unmarshal(f.value, &at) != nil || at.IsZero()) {
			return fmt.Errorf("contract: envelope field %q must be an RFC 3339 string naming a time after the year 1", "filters."+f.name)
		}
	}
	var limit int
	if sent(fields.Limit) && (json.Unmarshal(fields.Limit, &limit) != nil || limit == 0) {
		return fmt.Errorf("contract: envelope field %q must be a whole number from 1 to %d", "filters.limit", MaxLogsLines)
	}
	return nil
}

type namedFilter struct {
	name  string
	value json.RawMessage
}

func sent(value json.RawMessage) bool {
	return len(value) > 0 && !bytes.Equal(value, []byte("null"))
}

var validOperations = map[string]bool{
	"subscribe":    true,
	"unsubscribe":  true,
	"upgrade":      true,
	"validate":     true,
	OperationIssue: true,
	OperationLogs:  true,

	OperationLogValues:        true,
	OperationVerifyConnection: true,
	OperationLease:            true,
	OperationSnapshot:         true,
	OperationRestore:          true,
}

// DecodeRequest decodes raw into a Request validated against envelope.schema.json, naming the JSON field in every error.
func DecodeRequest(raw []byte) (Request, error) {
	var probe envelopeTimes
	if err := json.Unmarshal(raw, &probe); err != nil {
		return Request{}, wrapDecodeError("envelope", err)
	}
	if len(probe.CreatedAt) > 0 && !bytes.Equal(probe.CreatedAt, []byte("null")) && probe.CreatedAt[0] != '"' {
		return Request{}, fmt.Errorf("contract: envelope field %q must be an RFC 3339 string", "createdAt")
	}
	if len(probe.SettlesAt) > 0 && !bytes.Equal(probe.SettlesAt, []byte("null")) {
		var t time.Time
		if err := json.Unmarshal(probe.SettlesAt, &t); err != nil {
			return Request{}, fmt.Errorf("contract: envelope field %q must be an RFC 3339 string: %w", "settlesAt", err)
		}
	}
	if err := checkFilterShape(probe.Filters); err != nil {
		return Request{}, err
	}

	var req Request
	if err := json.Unmarshal(raw, &req); err != nil {
		return Request{}, wrapDecodeError("envelope", err)
	}

	for _, f := range requiredRequestFields(req) {
		if !f.present {
			return Request{}, fmt.Errorf("contract: envelope field %q is required", f.name)
		}
	}

	if !validOperations[req.Operation] {
		return Request{}, fmt.Errorf(
			"contract: envelope field %q must be one of subscribe, unsubscribe, upgrade, validate, issue, logs, log-values, verify-connection, lease, snapshot, restore, got %q",
			"operation", req.Operation)
	}

	if req.Operation == OperationLease {
		if err := checkLease(req); err != nil {
			return Request{}, err
		}
	}
	if req.Operation == OperationLogValues && req.LogValues != LogValuesNode && req.LogValues != LogValuesService {
		return Request{}, fmt.Errorf("contract: envelope field %q must be %s or %s on a %s", "logValues", LogValuesNode, LogValuesService, OperationLogValues)
	}
	if (req.Operation == OperationSnapshot || req.Operation == OperationRestore) && req.Unit == "" {
		return Request{}, fmt.Errorf("contract: envelope field %q is required on a %s", "unit", req.Operation)
	}

	if len(req.ResourceIdentity) > 0 && req.Resource == "" {
		return Request{}, fmt.Errorf("contract: envelope field %q needs a non-empty %q naming the resource the identity is for",
			"resourceIdentity", "resource")
	}
	if req.ResourceType != "" && req.Resource == "" {
		return Request{}, fmt.Errorf("contract: envelope field %q needs a non-empty %q naming the resource the type is for",
			"resourceType", "resource")
	}
	if req.AnswerWithin < 0 {
		return Request{}, fmt.Errorf("contract: envelope field %q must be a positive number of seconds, got %d", "answerWithin", req.AnswerWithin)
	}

	return req, nil
}

// checkLease enforces the rules for a lease that envelope.schema.json documents, since DecodeRequest never validates a request against the schema, so a change to either needs the other.
func checkLease(req Request) error {
	if slices.Contains(req.Retire, "") {
		return fmt.Errorf("contract: envelope field %q must not hold an empty handle", "retire")
	}
	if req.Resource == "" {
		return fmt.Errorf("contract: envelope field %q is required on a lease", "resource")
	}
	if req.LeaseID == "" && len(req.Retire) == 0 {
		return fmt.Errorf("contract: a lease needs envelope field %q to mint a credential or %q to retire some", "leaseId", "retire")
	}
	if req.LeaseID != "" && (req.Caller == nil || req.Caller.SubscriptionID == "") {
		return fmt.Errorf("contract: envelope field %q is required on a lease that mints", "caller.subscriptionId")
	}
	if want := bytes.TrimSpace(req.Want); len(want) > 0 && !bytes.Equal(want, []byte("null")) && want[0] != '{' {
		return fmt.Errorf("contract: envelope field %q must be a JSON object", "want")
	}
	if req.Purpose != "" && !slices.Contains(leasePurposes, req.Purpose) {
		return fmt.Errorf("contract: envelope field %q must be one of %v or absent, got %q", "purpose", leasePurposes, req.Purpose)
	}
	return nil
}

func (r Request) Lease() LeaseRequest {
	l := LeaseRequest{ID: r.LeaseID, Resource: r.Resource, Retire: r.Retire, Purpose: r.Purpose}
	if want := bytes.TrimSpace(r.Want); len(want) > 0 && !bytes.Equal(want, []byte("null")) {
		l.Want = r.Want
	}
	if r.Caller != nil {
		l.Caller = *r.Caller
	}
	return l
}

// DecodeResponse decodes raw into a Response, naming the JSON field of any type mismatch.
func DecodeResponse(raw []byte) (Response, error) {
	var resp Response
	if err := json.Unmarshal(raw, &resp); err != nil {
		return Response{}, wrapDecodeError("response", err)
	}
	return resp, nil
}

// wrapDecodeError names createdAt for a *time.ParseError because DecodeRequest checks settlesAt before the full decode.
func wrapDecodeError(kind string, err error) error {
	var ute *json.UnmarshalTypeError
	if errors.As(err, &ute) {
		return fmt.Errorf("contract: %s field %q has the wrong type: %w", kind, ute.Field, err)
	}

	var perr *time.ParseError
	if kind == "envelope" && errors.As(err, &perr) {
		return fmt.Errorf("contract: %s field %q is not RFC 3339: %w", kind, "createdAt", err)
	}

	return fmt.Errorf("contract: invalid %s JSON: %w", kind, err)
}

func (r Request) Identity() Identity {
	return Identity{
		SubscriptionID: r.SubscriptionID,
		BlockID:        r.BlockID,
		BlockVersion:   r.BlockVersion,
		OrgID:          r.OrgID,
		AppID:          r.AppID,
		Instances:      r.Instances,
		PriorOutputs:   r.PriorOutputs,
		CloudIdentity:  r.CloudIdentity,
	}
}

func (r Request) Desired() Desired {
	return Desired{
		Identity:              r.Identity(),
		Holder:                r.Holder,
		Params:                r.Params,
		SecretInputs:          r.SecretInputs,
		AppSecrets:            r.AppSecrets,
		Secrets:               r.Secrets,
		Bindings:              r.Bindings,
		BindingsAll:           r.BindingsAll,
		Absences:              r.Absences,
		Resource:              r.Resource,
		ResourceIdentity:      r.ResourceIdentity,
		ResourceType:          r.ResourceType,
		ResourceUnsubscribing: r.ResourceUnsubscribing,
		AppDeleting:           r.AppDeleting,
		RecordedResources:     r.RecordedResources,
		RequirementTypes:      r.RequirementTypes,
		VerbAt:                r.verbAt(),
		NeverActive:           r.NeverActive,
		ReadOnly:              r.ReadOnly(),
		Replacing:             r.Replacing,
		Replace:               r.Replace,
		OwnSecrets:            r.OwnSecrets,
		LogsFilters:           r.logsFilters(),
		LogValues:             r.logValues(),
	}
}

func (r Request) logsFilters() LogsFilters {
	if r.Operation != OperationLogs && r.Operation != OperationLogValues {
		return LogsFilters{}
	}
	return r.LogsFilters
}

func (r Request) logValues() string {
	if r.Operation != OperationLogValues {
		return ""
	}
	return r.LogValues
}

func (r Request) verbAt() time.Time {
	if r.SettlesAt != nil {
		return *r.SettlesAt
	}
	return r.CreatedAt
}

// Response turns an Observation into a Response whose Absent stays nil for Unknown, so the engine fails open as for an operator without the marker.
func (o Observation) Response() Response {
	resp := Response{
		Outputs:       o.Outputs,
		SecretOutputs: o.SecretOutputs,
		StatusDetail:  o.StatusDetail,
		OwnSecrets:    o.OwnSecrets,
	}

	switch o.State {
	case Present:
		f := false
		resp.Absent = &f
	case Absent:
		t := true
		resp.Absent = &t
	case Unknown:
	}

	return resp
}
