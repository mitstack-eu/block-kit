package observe

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/bounded"
	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

// FactAsk names one fact of the subscription Source, and refuses one read before NotBefore, where the zero time takes one of any age.
type FactAsk struct {
	Source    string
	Name      string
	NotBefore time.Time
}

// FactsAPI reads the newest value of one fact, and answers a *FactNotReadError when mitstack holds none that fits the ask.
type FactsAPI interface {
	Fact(ctx context.Context, ask FactAsk) (contract.Fact, error)
}

// FactReason is why a fact says nothing about the thing it is named for.
type FactReason string

const (
	FactNeverStated FactReason = "never stated"
	// FactAwaited is a fact never stated of a thing that its index names, so it is on its way.
	FactAwaited    FactReason = "awaited"
	FactTooOld     FactReason = "too old"
	FactUnreadable FactReason = "unreadable"
)

// FactNotReadError is a fact that is missing, too old or unreadable, so its reader does not know the state of the thing and must never take it for gone.
type FactNotReadError struct {
	Source string
	Name   string
	Reason FactReason
	// At is when the fact that does not fit was read, the zero time for one never stated.
	At time.Time
	// Err is why the value cannot be read.
	Err error
}

func (e *FactNotReadError) Error() string {
	switch e.Reason {
	case FactNeverStated:
		return fmt.Sprintf("%s has never stated the fact %q", e.Source, e.Name)
	case FactAwaited:
		return fmt.Sprintf("the fact %q of %s is named by its index but not stated yet", e.Name, e.Source)
	case FactTooOld:
		return fmt.Sprintf("the newest fact %q of %s is from %s, which is older than the one asked for", e.Name, e.Source, e.At.UTC().Format(time.RFC3339))
	}
	return fmt.Sprintf("the fact %q of %s cannot be read: %v", e.Name, e.Source, e.Err)
}

func (e *FactNotReadError) Unwrap() error { return e.Err }

// ReadFact reads a fact's value as T with the time it was read at, and answers a *FactNotReadError for one that is missing, too old, null, the output of a failed command or in another shape.
func ReadFact[T any](ctx context.Context, api FactsAPI, ask FactAsk) (T, time.Time, error) {
	var value, none T
	fact, err := api.Fact(ctx, ask)
	if err != nil {
		return none, time.Time{}, err
	}
	err = failedReading(fact.Value)
	if err == nil {
		err = json.Unmarshal(fact.Value, &value)
	}
	if err != nil {
		return none, time.Time{}, &FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: FactUnreadable, At: fact.At, Err: err}
	}
	return value, fact.At, nil
}

// failedReading is why value says nothing, since a sender that could not read a thing states null or what its command gave: an exitStatus and its output alone.
func failedReading(value json.RawMessage) error {
	if bytes.Equal(bytes.TrimSpace(value), []byte("null")) {
		return errors.New("its value is null")
	}
	var members map[string]json.RawMessage
	if json.Unmarshal(value, &members) != nil {
		return nil
	}
	if _, failed := members["exitStatus"]; !failed {
		return nil
	}
	for _, output := range []string{"exitStatus", "stderr", "stdout"} {
		delete(members, output)
	}
	if len(members) > 0 {
		return nil
	}
	return errors.New("the command that reads it failed on the machine")
}

// IndexedAsk names one thing of a list that Source states thing by thing under an index, and refuses a reading before NotBefore as FactAsk does.
type IndexedAsk struct {
	Source string
	// Index is the name of the index, such as contract.FactDatabases, and Name the thing asked about, such as a namespace.
	Index string
	Name  string
	// Kind is the object kind asked about, for which an index that read only some kinds whole can still prove the thing gone.
	Kind      string
	NotBefore time.Time
}

// IndexedFact is a thing's value, or Gone when a newer index no longer names it, with the time of the reading that says so.
type IndexedFact[T any] struct {
	Value T
	Gone  bool
	At    time.Time
}

// ReadIndexed reads one thing from its own fact and from the index, of which the newer reading decides, and answers a *FactNotReadError whenever neither tells.
func ReadIndexed[T any](ctx context.Context, api FactsAPI, ask IndexedAsk) (IndexedFact[T], error) {
	index, indexAt, indexErr := ReadFact[contract.FactIndex](ctx, api, FactAsk{Source: ask.Source, Name: ask.Index, NotBefore: ask.NotBefore})
	value, at, err := ReadFact[T](ctx, api, FactAsk{Source: ask.Source, Name: ask.Index + "/" + ask.Name, NotBefore: ask.NotBefore})
	var noIndex, notRead *FactNotReadError
	if indexErr != nil && !errors.As(indexErr, &noIndex) {
		return IndexedFact[T]{}, indexErr
	}
	if err != nil && !errors.As(err, &notRead) {
		return IndexedFact[T]{}, err
	}
	if notRead != nil {
		at = notRead.At
	}
	unproven := unprovenGone(index, ask)
	switch {
	case noIndex == nil && unproven == nil && indexAt.After(at):
		return IndexedFact[T]{Gone: true, At: indexAt}, nil
	case notRead == nil:
		return IndexedFact[T]{Value: value, At: at}, nil
	case notRead.Reason != FactNeverStated:
		return IndexedFact[T]{}, notRead
	case noIndex != nil:
		return IndexedFact[T]{}, noIndex
	case slices.Contains(index.Names, ask.Name):
		return IndexedFact[T]{}, &FactNotReadError{Source: ask.Source, Name: notRead.Name, Reason: FactAwaited}
	}
	return IndexedFact[T]{}, &FactNotReadError{Source: ask.Source, Name: ask.Index, Reason: FactUnreadable, At: indexAt, Err: unproven}
}

// unprovenGone is why index does not prove that the thing asked about has no entry in the list, nil when it does.
func unprovenGone(index contract.FactIndex, ask IndexedAsk) error {
	switch {
	case index.Names == nil:
		return errors.New("it carries no names")
	case slices.Contains(index.Names, ask.Name):
		return fmt.Errorf("it names %q", ask.Name)
	case index.Complete || ask.Kind != "" && slices.Contains(index.Kinds, ask.Kind):
		return nil
	}
	return fmt.Errorf("it does not name %q, but neither is it complete nor was the kind %q read whole", ask.Name, ask.Kind)
}

const (
	factNotFound = "fact_not_found"
	factTooOld   = "fact_too_old"
	// maxFactBody fits an answer of one value of up to 64 KiB with the room its escapes take.
	maxFactBody = 1 << 20
)

// FactsClient reads a subscription's facts from the platform the request's events callback names, with the callback's token; a nil HTTPClient waits ten seconds at most, and within one reqcache.Snapshot a Value is shared between callers, so do not modify it.
type FactsClient struct {
	HTTPClient *http.Client
}

type factRead struct {
	base string
	ask  FactAsk
}

func (c FactsClient) Fact(ctx context.Context, ask FactAsk) (contract.Fact, error) {
	base, token, err := events.PlatformFrom(ctx)
	if err != nil {
		return contract.Fact{}, fmt.Errorf("observe: reading the fact %q of %s: %w", ask.Name, ask.Source, err)
	}
	return reqcache.Viewed(ctx, factRead{base, ask}, func() (contract.Fact, error) {
		return c.read(ctx, base, token, ask)
	})
}

func (c FactsClient) read(ctx context.Context, base, token string, ask FactAsk) (contract.Fact, error) {
	query := url.Values{"name": {ask.Name}}
	if !ask.NotBefore.IsZero() {
		query.Set("notBefore", ask.NotBefore.UTC().Format(time.RFC3339Nano))
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/v1/subscriptions/"+url.PathEscape(ask.Source)+"/source-facts?"+query.Encode(), nil)
	if err != nil {
		return contract.Fact{}, fmt.Errorf("observe: building the request for the fact %q of %s: %w", ask.Name, ask.Source, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	client := c.HTTPClient
	if client == nil {
		client = nodeReportsHTTP
	}
	resp, err := client.Do(req)
	if err != nil {
		return contract.Fact{}, fmt.Errorf("observe: reading the fact %q of %s: %w", ask.Name, ask.Source, err)
	}
	defer resp.Body.Close()
	raw, err := bounded.Read(resp, "the fact "+ask.Name+" of "+ask.Source, maxFactBody)
	if err != nil {
		return contract.Fact{}, fmt.Errorf("observe: %w", err)
	}
	return answeredFact(resp.StatusCode, raw, ask)
}

// answeredFact reads an answer as the platform gives it, and takes only a refusal with the platform's own code for a fact it does not hold.
func answeredFact(status int, raw []byte, ask FactAsk) (contract.Fact, error) {
	var said struct {
		contract.Fact
		Code string `json:"code"`
	}
	err := json.Unmarshal(raw, &said)
	switch {
	case status == http.StatusNotFound && said.Code == factNotFound:
		return contract.Fact{}, &FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: FactNeverStated}
	case status == http.StatusConflict && said.Code == factTooOld:
		return contract.Fact{}, &FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: FactTooOld, At: said.At}
	case status != http.StatusOK:
		return contract.Fact{}, fmt.Errorf("observe: the platform answered %d for the fact %q of %s", status, ask.Name, ask.Source)
	case err != nil:
		return contract.Fact{}, fmt.Errorf("observe: decoding the fact %q of %s: %w", ask.Name, ask.Source, err)
	case said.Value == nil:
		return contract.Fact{}, fmt.Errorf("observe: the platform's answer for the fact %q of %s holds no value", ask.Name, ask.Source)
	}
	return said.Fact, nil
}

// FactReported answers what NodeReported answers, from the facts subscription-objects/<the asking subscription> with its index and applied-objects/<application> of the identity's cluster, each read after the verb; an object whose facts are missing, too old or unreadable is unknown and never absent.
type FactReported struct {
	API FactsAPI
	// Fallback is asked instead about a cluster that never stated the facts, as one that still sends node reports alone, and its zero value asks nobody.
	Fallback NodeReported
}

func (o FactReported) ObserveResource(ctx context.Context, r contract.ResourceRef) (contract.Observation, error) {
	obs, _, err := o.ObserveHealth(ctx, r)
	return obs, err
}

// ObserveHealth observes r as ObserveResource does and also returns Argo CD's health of it, as NodeReported's ObserveHealth does.
func (o FactReported) ObserveHealth(ctx context.Context, r contract.ResourceRef) (contract.Observation, Health, error) {
	ids, obs, ok := identityKeys(r, "kind", "name")
	if !ok {
		return obs, unreadHealth, nil
	}
	app, cluster := r.Identity["argocdApplication"], clusterOf(r)
	var body reportBody
	var err error
	if app == "" {
		body, err = o.subscriptionObjects(ctx, r.Desired, cluster, ids[0])
	} else {
		body, err = o.appliedObjects(ctx, r.Desired, cluster, app)
	}
	if o.fallsBack(err) {
		return o.Fallback.ObserveHealth(ctx, r)
	}
	var notRead *FactNotReadError
	switch {
	case errors.As(err, &notRead):
		return unknown("resource %q: %s", r.Name, notRead), unreadHealth, nil
	case err != nil:
		return contract.Observation{}, unreadHealth, err
	case app != "":
		obs, health := appliedBy(r, body, app, ids[0], ids[1])
		return obs, health, nil
	}
	return labelled(r, body, ids[0], ids[1]), unreadHealth, nil
}

// ArgoCDApplication reads the Argo CD Application app from cluster's fact of it read since d's verb, and says why it cannot when there is none.
func (o FactReported) ArgoCDApplication(ctx context.Context, d contract.Desired, cluster, app string) (Application, string, error) {
	body, err := o.appliedObjects(ctx, d, cluster, app)
	if o.fallsBack(err) {
		return o.Fallback.ArgoCDApplication(ctx, d, cluster, app)
	}
	var notRead *FactNotReadError
	if errors.As(err, &notRead) {
		return Application{}, notRead.Error(), nil
	}
	if err != nil {
		return Application{}, "", err
	}
	read, why := body.application(app)
	return read, why, nil
}

func (o FactReported) fallsBack(err error) bool {
	var notRead *FactNotReadError
	return o.Fallback.API != nil && errors.As(err, &notRead) && notRead.Reason == FactNeverStated
}

func (o FactReported) subscriptionObjects(ctx context.Context, d contract.Desired, cluster, kind string) (reportBody, error) {
	read, err := ReadIndexed[reportBody](ctx, o.API, IndexedAsk{
		Source: cluster, Index: contract.FactSubscriptionObjects, Name: d.SubscriptionID, Kind: kind, NotBefore: afterVerb(d),
	})
	if read.Gone {
		return reportBody{MadeAt: &read.At, SubscriptionResources: json.RawMessage(`[]`), SubscriptionResourcesComplete: true}, nil
	}
	body := read.Value
	body.MadeAt, body.source = &read.At, factSource(contract.SubscriptionObjectsFact(d.SubscriptionID))
	if failedReading(body.SubscriptionResources) != nil {
		// A null list would otherwise read as an empty one, and every object as gone.
		body.SubscriptionResources = nil
	}
	return body, err
}

func (o FactReported) appliedObjects(ctx context.Context, d contract.Desired, cluster, app string) (reportBody, error) {
	name := contract.AppliedObjectsFact(app)
	applied, at, err := ReadFact[json.RawMessage](ctx, o.API, FactAsk{Source: cluster, Name: name, NotBefore: afterVerb(d)})
	list := append(append([]byte(`{"applications":[`), applied...), "]}"...)
	return reportBody{MadeAt: &at, ArgoCD: list, source: factSource(name)}, err
}

func factSource(name string) string { return fmt.Sprintf("the cluster's fact %q", name) }

// afterVerb is the first moment after d's verb that a fact's time can name, since mitstack keeps those times to the microsecond.
func afterVerb(d contract.Desired) time.Time {
	if d.VerbAt.IsZero() {
		return time.Time{}
	}
	return d.VerbAt.Truncate(time.Microsecond).Add(time.Microsecond)
}
