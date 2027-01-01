package handler

import (
	"context"
	"errors"
	"fmt"
	"log"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

const classUndeclaredResource = "undeclared-resource"

// ClassBlocker refuses a validate whose observations carry a blocker finding.
const ClassBlocker = "blocker"

// ClassNeedsApp refuses a validate whose check reads something only a created app has, which the platform counts as checked at create for an app not yet created and as a refusal for one that exists.
const ClassNeedsApp = "needs-app"

// NeedsApp builds the ClassNeedsApp refusal a validate gives when its check cannot run before the app exists, naming why.
func NeedsApp(format string, args ...any) error {
	return Refuse(ClassNeedsApp, format, args...)
}

// ClassUnboundRequirement refuses a validate that cannot run because a requirement the block declares is not bound in the request, which the platform counts as checked at create when a sibling not yet provisioned is to meet it and as a refusal otherwise.
const ClassUnboundRequirement = "unbound-requirement"

// UnboundRequirement builds the ClassUnboundRequirement refusal a validate gives when a requirement it declares is not bound, naming why.
func UnboundRequirement(format string, args ...any) error {
	return Refuse(ClassUnboundRequirement, format, args...)
}

// RequireBound answers UnboundRequirement for a request whose bindings hold nothing for the requirement named by reference, and nil otherwise.
func RequireBound(d contract.Desired, reference string) error {
	if len(d.Bindings[reference]) == 0 && len(d.BindingsAll[reference]) == 0 {
		return UnboundRequirement("the request binds no %q requirement the block declares", reference)
	}
	return nil
}

// ParamAppName is the param the platform fills with the app's name for every block, left out only by a dry run naming neither an app nor its name.
const ParamAppName = "appName"

// NeedsAppName answers NeedsApp for a request naming neither an app nor its name, and nil otherwise.
func NeedsAppName(d contract.Desired) error {
	if d.AppID == "" && d.Params[ParamAppName] == "" {
		return NeedsApp("its check reads the app's name, and the request names no app")
	}
	return nil
}

// dispatchDeclared refuses a name the manifest does not declare with a 400 before any resource is reached, unless a validate names a type Config.TypeObservers holds.
//
// A resource still converging, left standing or failing stops the verb there, and the request context is checked before each resource's first call. Every answer, an error included, carries the resources map of the resources reached.
func (h *Handler) dispatchDeclared(ctx context.Context, req contract.Request, secrets []string) (int, contract.Response) {
	operation, d := req.Operation, req.Desired()
	resources := h.declared
	if d.Resource != "" {
		nr, ok := h.declaredResource(d.Resource)
		if !ok {
			nr, ok = h.typeObserved(operation, d)
		}
		if !ok {
			return h.errorResponse(Refuse(classUndeclaredResource,
				"resource %q (type %q) is not declared under the manifest's spec.resources", d.Resource, d.ResourceType), secrets)
		}
		resources = []namedResource{nr}
	}

	run := &declaredRun{h: h, d: d, operation: operation, secrets: secrets, connectionSecrets: d.SecretValues().Connections,
		resources: resources, outcomes: map[string]contract.ResourceOutcome{}, started: h.now(),
		beforeSubscribe: beforeSubscribe(req), messages: newestMessages(req)}
	status, resp := run.serveBlock(ctx, operation)
	if operation == "validate" && ctx.Err() != nil {
		run.logEnded(req.CheckID)
	}
	return status, resp
}

// beforeSubscribe is true of a whole-block validate that settles nothing and carries neither settlesAt nor a record, as only one sent before a first subscribe does.
func beforeSubscribe(req contract.Request) bool {
	return req.ReadOnly() && req.Resource == "" && req.SettlesAt == nil && len(req.RecordedResources) == 0
}

// newestMessages answers only a validate that probes no teardown, since every other observer reads what a verb just changed.
func newestMessages(req contract.Request) map[string]contract.StateMessage {
	if req.Operation != "validate" || req.ResourceUnsubscribing {
		return nil
	}
	newest := map[string]contract.StateMessage{}
	for _, m := range req.StateMessages {
		if held, ok := newest[m.Resource]; m.Subscription == req.SubscriptionID && (!ok || m.At.After(held.At)) {
			newest[m.Resource] = m
		}
	}
	return newest
}

func (h *Handler) typeObserved(operation string, d contract.Desired) (namedResource, bool) {
	if operation != "validate" {
		return namedResource{}, false
	}
	o, ok := h.typeObservers[d.ResourceType]
	if t, known := h.types.Lookup(d.ResourceType); known && t.KitObserved() && h.kit.Serves(t) == nil {
		o, ok = nil, true
	}
	if !ok {
		return namedResource{}, false
	}
	decl := contract.ManifestResource{Name: d.Resource, Type: d.ResourceType, Types: []string{d.ResourceType}}
	return namedResource{name: d.Resource, observer: o, declaration: decl}, true
}

// kitObservedDeclaration reports whether every type decl lists carries an observe spec, so the block needs no observer of its own for it, and refuses one the KitObserver cannot serve.
func kitObservedDeclaration(cfg Config, decl contract.ManifestResource) (bool, error) {
	types := decl.Types
	if len(types) == 0 {
		types = []string{decl.Type}
	}
	all := true
	for _, typ := range types {
		t, ok := cfg.Types.Lookup(typ)
		if !ok || !t.KitObserved() {
			all = false
			continue
		}
		if err := cfg.KitObserver.Serves(t); err != nil {
			return false, fmt.Errorf("handler: the manifest declares resource %q of type %s, which the kit observer reads: %w", decl.Name, typ, err)
		}
	}
	return all, nil
}

// declaredResource matches an entry by its own name, or an entry marked many by the name of one of its members.
func (h *Handler) declaredResource(name string) (namedResource, bool) {
	for _, nr := range h.declared {
		if nr.name == name || nr.declaration.IsMember(name) {
			return nr.named(name), true
		}
	}
	return namedResource{}, false
}

// declaredRun's refs hold what each observer is handed, provided limits the answer's outputs, and deleteOutputs and deleteKept are what the block-level delete returned.
type declaredRun struct {
	h             *Handler
	d             contract.Desired
	operation     string
	secrets       []string
	resources     []namedResource
	outcomes      map[string]contract.ResourceOutcome
	refs          map[string]contract.ResourceRef
	messages      map[string]contract.StateMessage
	provided      map[string]bool
	deleteOutputs map[string]string
	deleteKept    map[string][]contract.Kept
	// healthCheck is set on a validate, the only verb whose kit observation may be a full read and whose observations answer findings.
	healthCheck bool
	// beforeSubscribe marks a check of a subscription that made nothing yet, whose caller waits a few seconds only.
	beforeSubscribe bool

	// connectionSecrets are the values an output or an identity is refused for, since an app secret such as APP_URL may rightly equal an output.
	connectionSecrets []string

	resourceSecretOutputs map[string]map[string]string
	ownSecrets            map[string]string

	// started and reached are what a validate's log says when its request ends: how long it ran and the resource it had got to.
	started time.Time
	reached string
}

func (r *declaredRun) answers(name string) bool {
	return r.provided == nil || r.provided[name]
}

// withOwnSecrets hands a successful answer the own secrets the ensure and each observation returned, since the platform keeps nothing from a failed one.
func (r *declaredRun) withOwnSecrets(status int, resp contract.Response) (int, contract.Response) {
	if status == http.StatusOK {
		resp.OwnSecrets = r.ownSecrets
	}
	return status, resp
}

// keepSecretOutputs holds a resource's secret outputs apart from outcomes, which the engine records.
func (r *declaredRun) keepSecretOutputs(name string, secretOutputs map[string]string) {
	if len(secretOutputs) == 0 {
		return
	}
	if r.resourceSecretOutputs == nil {
		r.resourceSecretOutputs = map[string]map[string]string{}
	}
	r.resourceSecretOutputs[name] = maps.Clone(secretOutputs)
}

// ensureEach observes each resource once, in a view of its own taken after the block-level handler has ensured the whole block, and answers pending at the first not yet present, since the platform's settle check observes it from there; a later resource wins a key both produce.
func (r *declaredRun) ensureEach(ctx context.Context) (int, contract.Response) {
	ctx = reqcache.Snapshot(ctx)
	var outputs, secretOutputs map[string]string
	for _, nr := range r.resources {
		if ctx.Err() != nil {
			return http.StatusOK, contract.Response{Pending: true, StatusDetail: r.notReached(nr.name), Resources: r.outcomes, SecretOutputs: secretOutputs, ResourceSecretOutputs: r.resourceSecretOutputs}
		}
		entry := r.outcomes[nr.name]
		obs, err := r.observeOnce(ctx, nr, &entry)
		if err != nil {
			return r.fail(nr.name, &entry, &entry.Observe, secretOutputs, err)
		}
		r.outcomes[nr.name] = entry
		if obs.State != contract.Present {
			return http.StatusOK, contract.Response{
				Pending:               true,
				StatusDetail:          safe.Scrub(fmt.Sprintf("resource %q observed %s, not yet present", nr.name, obs.State), r.secrets...),
				Resources:             r.outcomes,
				SecretOutputs:         secretOutputs,
				ResourceSecretOutputs: r.resourceSecretOutputs,
			}
		}
		if r.answers(nr.name) {
			outputs = mergeOutputs(outputs, obs.Outputs)
			secretOutputs = mergeOutputs(secretOutputs, obs.SecretOutputs)
			r.keepSecretOutputs(nr.name, obs.SecretOutputs)
		}
	}

	resp := contract.Observation{State: contract.Present, Outputs: outputs, SecretOutputs: secretOutputs}.Response()
	resp.Resources = r.outcomes
	resp.ResourceSecretOutputs = r.resourceSecretOutputs
	return http.StatusOK, resp
}

// deleteEach observes each resource once in reverse creation order, in a view of its own taken after the block-level handler has deleted the whole block, and answers absent:false at the first not yet absent; it observes none whose type ends with its subscription, skips one the engine recorded absent, merges the delete's outputs over the observed ones on absent:true, and answers each resource's kept files on its delete outcome.
func (r *declaredRun) deleteEach(ctx context.Context) (int, contract.Response) {
	ctx = reqcache.Snapshot(ctx)
	var outputs map[string]string
	for name, kept := range r.deleteKept {
		if len(kept) > 0 {
			r.outcomes[name] = contract.ResourceOutcome{Delete: &contract.CallOutcome{Kept: kept}}
		}
	}
	for i := len(r.resources) - 1; i >= 0; i-- {
		nr := r.resources[i]
		if ctx.Err() != nil {
			absent := false
			return http.StatusOK, contract.Response{Absent: &absent, StatusDetail: r.notReached(nr.name), Resources: r.outcomes}
		}
		// The engine's record already proves it absent, often through a host that is gone, so observing it could only fail.
		if r.d.RecordedResources[nr.name].State == contract.Absent {
			continue
		}
		entry := r.outcomes[nr.name]
		if ended, ok := r.endedWithSubscription(nr); ok {
			if entry.Delete != nil {
				ended.Kept = entry.Delete.Kept
			}
			entry.Delete = ended
			r.outcomes[nr.name] = entry
			continue
		}

		obs, err := r.observeOnce(ctx, nr, &entry)
		if err != nil {
			return r.fail(nr.name, &entry, &entry.Observe, nil, err)
		}
		r.outcomes[nr.name] = entry
		if obs.State != contract.Absent {
			absent := false
			return http.StatusOK, contract.Response{
				Absent:       &absent,
				StatusDetail: safe.Scrub(fmt.Sprintf("resource %q observed %s, not yet absent", nr.name, obs.State), r.secrets...),
				Resources:    r.outcomes,
			}
		}
		if r.answers(nr.name) {
			outputs = mergeOutputs(outputs, obs.Outputs)
		}
	}

	outputs = mergeOutputs(outputs, r.deleteOutputs)
	if err := refuseSecretValues("output", outputs, r.connectionSecrets); err != nil {
		status, resp := r.h.errorResponse(err, r.secrets)
		resp.Resources = r.outcomes
		return status, resp
	}
	return r.absentAnswer(ctx, outputs)
}

// removalAnswer answers absent:false with the removal's wait and each resource deleteEach would observe, in a view of its own, recording a held observe as unknown and a failed one as its error on its resource, since the removal's wait alone decides the answer.
func (r *declaredRun) removalAnswer(ctx context.Context, removal *Waiting) (int, contract.Response) {
	ctx = reqcache.Snapshot(ctx)
	for i := len(r.resources) - 1; i >= 0 && ctx.Err() == nil; i-- {
		nr := r.resources[i]
		if r.d.RecordedResources[nr.name].State == contract.Absent {
			continue
		}
		if _, ends := r.endedWithSubscription(nr); ends {
			continue
		}
		entry := r.outcomes[nr.name]
		_, err := r.observeOnce(ctx, nr, &entry)
		if w, held := waiting(err); held {
			entry.Observe = r.unread(nr.name, w.Detail)
		} else if err != nil {
			_, failed := r.h.errorResponse(err, r.secrets)
			entry.Observe = &contract.CallOutcome{Error: failed.Error, StatusDetail: failed.StatusDetail}
		}
		r.outcomes[nr.name] = entry
	}
	absent := false
	return http.StatusOK, contract.Response{Absent: &absent, StatusDetail: safe.Scrub(removal.Detail, r.secrets...), LookAgainAt: removal.lookAgainAt(), Resources: r.outcomes}
}

// absentAnswer answers absent:true once every resource is proven absent, carrying a TeardownReporter's detail when the run asks for it.
func (r *declaredRun) absentAnswer(ctx context.Context, outputs map[string]string) (int, contract.Response) {
	var detail string
	if reporter, ok := r.h.resource.(TeardownReporter); ok && !r.beforeSubscribe {
		var err error
		if detail, err = reporter.TeardownDetail(ctx, r.d); err != nil {
			status, resp := r.h.errorResponse(err, r.secrets)
			resp.Resources = r.outcomes
			return status, resp
		}
	}
	absent := true
	return http.StatusOK, contract.Response{Absent: &absent, StatusDetail: safe.Scrub(detail, r.secrets...), Outputs: outputs, Resources: r.outcomes}
}

// endedWithSubscription records nr absent by its delete, not by an observe, when Config.Types marks its type EndsWithSubscription.
func (r *declaredRun) endedWithSubscription(nr namedResource) (*contract.CallOutcome, bool) {
	ref := r.refFor(nr, r.refs[nr.name].Type, r.refs[nr.name].Identity)
	t, ok := r.h.types.Lookup(ref.Type)
	if !ok || !t.EndsWithSubscription {
		return nil, false
	}
	return &contract.CallOutcome{
		State:        contract.Absent,
		Type:         ref.Type,
		Identity:     ref.Identity,
		StatusDetail: fmt.Sprintf("type %s ends with its subscription, so the resource is absent once the delete succeeds, unobserved", ref.Type),
	}, true
}

// validateEach answers a validate whose observations carry a blocker finding as a refusal carrying every finding.
func (r *declaredRun) validateEach(ctx context.Context) (int, contract.Response) {
	status, resp := r.validateObserved(ctx)
	blockers := r.blockers()
	if status != http.StatusOK || len(blockers) == 0 {
		return status, resp
	}
	status, resp = r.h.errorResponse(Refuse(ClassBlocker, "%s", strings.Join(blockers, "; ")), r.secrets)
	resp.Resources = r.outcomes
	return status, resp
}

func (r *declaredRun) blockers() []string {
	var out []string
	for _, nr := range r.resources {
		call := r.outcomes[nr.name].Observe
		if call == nil {
			continue
		}
		for _, f := range call.Findings {
			if f.Kind != contract.FindingBlocker {
				continue
			}
			blocker := fmt.Sprintf("resource %q: %s", nr.name, f.Text)
			if f.Fix != "" {
				blocker += " (fix: " + f.Fix + ")"
			}
			out = append(out, blocker)
		}
	}
	return out
}

// nextRead is when the platform should next read the named present resource, nil for a type declaring no freshness limit, whose limit the platform alone keeps.
func (r *declaredRun) nextRead(name string) *time.Time {
	t, _ := r.h.types.Lookup(r.refs[name].Type)
	limit, ok := t.FreshnessLimit()
	if !ok {
		return nil
	}
	at := r.h.now().Add(limit)
	return &at
}

// unsettled is the answer a validate gives because of one resource it could not read.
type unsettled struct {
	status int
	resp   contract.Response
}

// or keeps u when it holds an answer, since a read the ended request cut off says nothing worse of the block.
func (u *unsettled) or(status int, resp contract.Response) *unsettled {
	if u != nil {
		return u
	}
	return &unsettled{status: status, resp: resp}
}

// orWorse keeps the first of two waits or of two failures, and a failure over any wait.
func (u *unsettled) orWorse(status int, resp contract.Response) *unsettled {
	if u != nil && succeeded(u.status) && !succeeded(status) {
		return &unsettled{status: status, resp: resp}
	}
	return u.or(status, resp)
}

// observeRecovering answers a panic of nr's observer as that resource's error, so it hides no other resource's answer.
func (r *declaredRun) observeRecovering(ctx context.Context, nr namedResource, entry *contract.ResourceOutcome) (obs contract.Observation, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = panicked(r.d.BlockID, r.d.SubscriptionID, r.operation, p, r.secrets)
		}
	}()
	return r.observeOnce(ctx, nr, entry)
}

// timeRanOut also reads the deadline, since a client's own timeout can end its call just before ctx reports an error.
func timeRanOut(ctx context.Context) bool {
	deadline, bounded := ctx.Deadline()
	return ctx.Err() != nil || bounded && !time.Now().Before(deadline)
}

// validateObserved never polls, and answers redrive when any resource observed Unknown reports its work finished; one resource it could not read decides the whole, a failure before a wait, while the others are still read unless the time ran out or no subscribe came before, and a wait from the convergence read answers every resource unknown.
func (r *declaredRun) validateObserved(ctx context.Context) (int, contract.Response) {
	ctx = reqcache.Snapshot(ctx)
	if c, ok := r.h.resource.(Converger); ok {
		detail, done, err := c.Converging(ctx, r.d)
		if w, ok := waiting(err); ok {
			return r.held(w)
		}
		if err != nil {
			return r.h.errorResponse(err, r.secrets)
		}
		if detail != "" || done {
			return r.converging(detail, done)
		}
	}
	var outputs, secretOutputs map[string]string
	present, absent, finished := 0, 0, false
	r.healthCheck = true
	states := make([]string, 0, len(r.resources))
	var worst *unsettled
	var pause *time.Time
	for _, nr := range r.resources {
		r.reached = nr.name
		if timeRanOut(ctx) {
			worst = worst.or(http.StatusOK, contract.Response{Pending: true, StatusDetail: r.notReached(nr.name), Resources: r.outcomes})
			break
		}
		var entry contract.ResourceOutcome
		obs, err := r.observeRecovering(ctx, nr, &entry)
		if err != nil {
			ended := timeRanOut(ctx)
			status, resp := r.fail(nr.name, &entry, &entry.Observe, nil, err)
			finished = finished || resp.Redrive
			if at := resp.LookAgainAt; at != nil && (pause == nil || pause.Before(*at)) {
				pause = at
			}
			// A panic is the block's own failure even once the time ran out.
			var p panicError
			if ended && !errors.As(err, &p) {
				worst = worst.or(status, resp)
				break
			}
			if !succeeded(status) {
				markFailed(ctx)
			}
			worst = worst.orWorse(status, resp)
			if ended || r.beforeSubscribe {
				break
			}
			continue
		}
		if obs.State == contract.Present {
			entry.NextReadAt = r.nextRead(nr.name)
		}
		r.outcomes[nr.name] = entry

		switch obs.State {
		case contract.Present:
			present++
			if r.answers(nr.name) {
				outputs = mergeOutputs(outputs, obs.Outputs)
				secretOutputs = mergeOutputs(secretOutputs, obs.SecretOutputs)
				r.keepSecretOutputs(nr.name, obs.SecretOutputs)
			}
		case contract.Absent:
			absent++
		case contract.Unknown:
			finished = finished || obs.Redrive
		}
		states = append(states, fmt.Sprintf("%q %s", nr.name, obs.State))
	}

	if worst != nil {
		if worst.resp.Pending {
			worst.resp.SecretOutputs, worst.resp.ResourceSecretOutputs = secretOutputs, r.resourceSecretOutputs
			if finished {
				// The wait may end only through the subscribe another resource asks for, which would meet every pause that still runs.
				worst.resp.Redrive, worst.resp.LookAgainAt = true, pause
			}
		}
		return worst.status, worst.resp
	}

	var resp contract.Response
	switch len(r.resources) {
	case present:
		resp = contract.Observation{State: contract.Present, Outputs: outputs, SecretOutputs: secretOutputs}.Response()
	case absent:
		return r.absentAnswer(ctx, nil)
	default:
		resp = contract.Response{
			Pending:       true,
			Redrive:       finished,
			StatusDetail:  safe.Scrub("resources observed "+strings.Join(states, ", "), r.secrets...),
			SecretOutputs: secretOutputs,
		}
	}
	resp.Resources = r.outcomes
	resp.ResourceSecretOutputs = r.resourceSecretOutputs
	return http.StatusOK, resp
}

// converging answers every resource unknown with the detail the block's convergence read or a held call gave, and redrive once its work finished, keeping the identity each was handed.
func (r *declaredRun) converging(detail string, done bool) (int, contract.Response) {
	if detail == "" {
		detail = "the work the last subscribe left running has finished, so the next subscribe reports what it made"
	}
	detail = safe.Scrub(detail, r.secrets...)
	for _, nr := range r.resources {
		ref := r.refs[nr.name]
		r.outcomes[nr.name] = contract.ResourceOutcome{Observe: &contract.CallOutcome{State: contract.Unknown, StatusDetail: detail, Identity: ref.Identity, Type: ref.Type}}
	}
	return http.StatusOK, contract.Response{Pending: true, Redrive: done, StatusDetail: detail, Resources: r.outcomes}
}

// held answers as converging for a call a wait held, naming when the wait ends.
func (r *declaredRun) held(w *Waiting) (int, contract.Response) {
	status, resp := r.converging(w.Detail, false)
	resp.LookAgainAt = w.lookAgainAt()
	return status, resp
}

// logEnded writes one line for a validate whose request ended, naming no output or identity value, since the caller reads only that its deadline passed.
func (r *declaredRun) logEnded(checkID string) {
	ended := calllog.Ended{
		Subscription: r.d.SubscriptionID,
		Reached:      r.reached,
		Resource:     r.d.Resource,
		CheckID:      checkID,
		Took:         r.h.now().Sub(r.started),
	}
	log.Print(ended.Format(r.secrets...))
}

func (r *declaredRun) notReached(name string) string {
	return safe.Scrub(fmt.Sprintf("resource %q not reached: the request ended before the verb got to it", name), r.secrets...)
}

// observeOnce records what one observation of nr reports as its observe outcome.
func (r *declaredRun) observeOnce(ctx context.Context, nr namedResource, entry *contract.ResourceOutcome) (contract.Observation, error) {
	obs, err := r.observe(ctx, nr)
	if err != nil {
		return obs, err
	}
	call, err := r.observed(nr, obs)
	if err != nil {
		return obs, err
	}
	entry.Observe = call
	r.ownSecrets = mergeOutputs(r.ownSecrets, obs.OwnSecrets)
	return obs, nil
}

// observe hands a resource whose type carries an observe spec to the kit observer, and any other to the block's own observer.
func (r *declaredRun) observe(ctx context.Context, nr namedResource) (contract.Observation, error) {
	ref := r.refs[nr.name]
	t, ok := r.h.types.Lookup(ref.Type)
	if !ok || !t.KitObserved() {
		if nr.observer == nil {
			return contract.Observation{}, Refuse(classUndeclaredType,
				"resource %q is of type %q, which carries no observe spec, and the block registers no observer for it", nr.name, ref.Type)
		}
		return nr.observer.ObserveResource(ctx, ref)
	}
	key := fullReadKey{subscriptionID: r.d.SubscriptionID, resource: nr.name}
	now := r.h.now()
	if !r.healthCheck || !r.h.fullReads.due(key, now) {
		obs, err := r.h.kit.Probe(ctx, t, ref)
		r.logRead(nr.name, ref.Type, "probe", obs.State, err)
		return r.amendKitRead(ctx, nr.name, t, ref, obs, err)
	}
	obs, err := r.fullRead(ctx, nr.name, t, ref, key, now)
	r.logRead(nr.name, ref.Type, "full read", obs.State, err)
	return r.amendKitRead(ctx, nr.name, t, ref, obs, err)
}

// logRead writes one line per kit observer read, naming no output or identity value.
func (r *declaredRun) logRead(name, typ, kind string, state contract.State, err error) {
	read := string(state)
	if err != nil {
		read = "failed"
	}
	log.Printf("observe: subscription %s resource %q %s %s: %s",
		safe.LogSafe(r.d.SubscriptionID, r.secrets...), safe.LogSafe(name, r.secrets...), safe.LogSafe(typ, r.secrets...), kind, read)
}

func (r *declaredRun) fullRead(ctx context.Context, name string, t contract.SnapshotType, ref contract.ResourceRef, key fullReadKey, now time.Time) (contract.Observation, error) {
	obs, read, err := r.h.kit.FullRead(ctx, t, ref)
	if err != nil {
		return obs, err
	}
	r.h.fullReads.record(key, now)
	if read == nil || obs.State != contract.Present || r.h.fullReadChecker == nil {
		return obs, nil
	}
	problem, err := r.h.fullReadChecker.CheckFullRead(ctx, ref, *read)
	if err != nil {
		return contract.Observation{}, err
	}
	if problem != "" {
		return contract.Observation{State: contract.Unknown, Identity: ref.Identity,
			StatusDetail: fmt.Sprintf("resource %q: unhealthy: the full read found %s", name, problem)}, nil
	}
	return obs, nil
}

// observed refuses outputs or an identity carrying a connection secret rather than reporting them, and keeps the identity the observer was handed when it reports none.
func (r *declaredRun) observed(nr namedResource, obs contract.Observation) (*contract.CallOutcome, error) {
	if err := refuseSecretValues("output", obs.Outputs, r.connectionSecrets); err != nil {
		return nil, err
	}
	if err := refuseSecretValues("identity key", obs.Identity, r.connectionSecrets); err != nil {
		return nil, err
	}
	ref := r.refs[nr.name]
	identity := ref.Identity
	if len(obs.Identity) > 0 {
		identity = obs.Identity
	}
	secrets := slices.Concat(r.secrets, slices.Collect(maps.Values(obs.SecretOutputs)), slices.Collect(maps.Values(obs.OwnSecrets)))
	var unhealthy *contract.Unhealthy
	if u := obs.Unhealthy; u != nil {
		unhealthy = &contract.Unhealthy{Cause: r.answeredCause(ref.Type, u.Cause, secrets), Detail: safe.Scrub(u.Detail, secrets...)}
	}
	var degraded *contract.Degraded
	if g := obs.Degraded; g != nil {
		degraded = &contract.Degraded{Cause: r.answeredCause(ref.Type, g.Cause, secrets), Detail: safe.Scrub(g.Detail, secrets...)}
	}
	var removing *contract.Removing
	if m := obs.Removing; m != nil {
		removing = &contract.Removing{WaitsOn: safe.Scrub(m.WaitsOn, r.secrets...)}
	}
	var waiting *contract.WaitingOnPerson
	if w := obs.WaitingOnPerson; w != nil {
		waiting = &contract.WaitingOnPerson{Action: safe.Scrub(w.Action, r.secrets...)}
	}
	var catchingUp *contract.CatchingUp
	if c := obs.CatchingUp; c != nil {
		catchingUp = &contract.CatchingUp{Since: c.Since, By: c.By}
	}
	message, err := answeredMessage(nr.name, obs.State, obs.OperatorMessage, secrets)
	if err != nil {
		return nil, err
	}
	var findings []contract.Finding
	if r.healthCheck {
		for _, f := range obs.Findings {
			if f.Kind != contract.FindingPlan && f.Kind != contract.FindingBlocker {
				return nil, fmt.Errorf("resource %q answered a finding of kind %q, which is neither %q nor %q", nr.name, f.Kind, contract.FindingPlan, contract.FindingBlocker)
			}
			findings = append(findings, contract.Finding{Kind: f.Kind, Text: safe.Scrub(f.Text, r.secrets...), Fix: safe.Scrub(f.Fix, r.secrets...)})
		}
	}
	var settings *contract.Settings
	if r.healthCheck && obs.Settings != nil {
		if settings, err = r.answeredSettings(nr.name, *obs.Settings); err != nil {
			return nil, err
		}
	}
	return &contract.CallOutcome{
		State:           obs.State,
		Outputs:         obs.Outputs,
		StatusDetail:    safe.Scrub(obs.StatusDetail, r.secrets...),
		Identity:        identity,
		Type:            ref.Type,
		Unhealthy:       unhealthy,
		Degraded:        degraded,
		Removing:        removing,
		WaitingOnPerson: waiting,
		CatchingUp:      catchingUp,
		OperatorMessage: message,
		Findings:        findings,
		Settings:        settings,
	}, nil
}

// answeredMessage cuts secrets from every field the user reads, and refuses a message that cannot be shown beside a present resource, the one state it is read beside.
func answeredMessage(name string, state contract.State, m *contract.OperatorMessage, secrets []string) (*contract.OperatorMessage, error) {
	if m == nil {
		return nil, nil
	}
	if err := m.Check(); err != nil {
		if state != contract.Present {
			return nil, nil
		}
		return nil, fmt.Errorf("resource %q answered a message for the user that cannot be shown: %w", name, err)
	}
	secrets = withEscapedForms(secrets)
	answered := *m
	answered.Title, answered.Text = safe.Scrub(m.Title, secrets...), safe.Scrub(m.Text, secrets...)
	if m.Link != nil {
		answered.Link = &contract.MessageLink{URL: safe.Scrub(m.Link.URL, secrets...), Label: safe.Scrub(m.Link.Label, secrets...)}
	}
	if answered.Check() != nil {
		// A cut can break only the address, as in its host, and the words still hold without it.
		answered.Link = nil
		log.Printf("observe: resource %q: its message goes without the link, whose address holds a secret", safe.LogSafe(name, secrets...))
	}
	return &answered, nil
}

var escapedByte = regexp.MustCompile(`%[0-9A-F]{2}`)

// withEscapedForms adds each way an address writes a secret, in both letter cases.
func withEscapedForms(secrets []string) []string {
	forms := slices.Clone(secrets)
	for _, secret := range secrets {
		for _, escaped := range []string{url.PathEscape(secret), url.QueryEscape(secret), (&url.URL{Path: secret}).EscapedPath()} {
			forms = append(forms, escaped, escapedByte.ReplaceAllStringFunc(escaped, strings.ToLower))
		}
	}
	return forms
}

// answeredSettings refuses a setting whose source is outside the set, and any name equal to a request secret's value, since a setting carries names and never a value.
func (r *declaredRun) answeredSettings(name string, s contract.Settings) (*contract.Settings, error) {
	answered := s
	answered.Variables = nil
	names := []string{s.File, s.Branch, s.Commit}
	for _, v := range s.Variables {
		names = append(names, v.Name, v.Secret, v.Block)
	}
	for _, n := range names {
		if n != "" && slices.Contains(r.secrets, n) {
			return nil, fmt.Errorf("resource %q answered a setting carrying a secret value", name)
		}
	}
	for _, v := range s.Variables {
		switch v.Source {
		case contract.SettingFromSecret, contract.SettingFromBlock, contract.SettingFromRepository, contract.SettingRunWithout, contract.SettingMissing:
		default:
			return nil, fmt.Errorf("resource %q answered setting %q from source %q, which is none of %q, %q, %q, %q and %q", name, v.Name, v.Source,
				contract.SettingFromSecret, contract.SettingFromBlock, contract.SettingFromRepository, contract.SettingRunWithout, contract.SettingMissing)
		}
		answered.Variables = append(answered.Variables, v)
	}
	return &answered, nil
}

// answeredCause leaves a cause whole when the type snapshot lists it under typ's failures, the one source naming it a cause word rather than a secret, and scrubs any other cause of secrets.
func (r *declaredRun) answeredCause(typ, cause string, secrets []string) string {
	t, _ := r.h.types.Lookup(typ)
	if slices.ContainsFunc(t.Failures, func(f contract.SnapshotFailure) bool { return f.Cause == cause }) {
		return cause
	}
	return safe.Scrub(cause, secrets...)
}

// fail answers as errorResponse classifies err, carrying every resource outcome recorded so far, and answers a Waiting err with the resource unknown, pending with the secret outputs gathered so far or absent:false on an unsubscribe, since what stands is unread rather than failed.
func (r *declaredRun) fail(name string, entry *contract.ResourceOutcome, call **contract.CallOutcome, secretOutputs map[string]string, err error) (int, contract.Response) {
	if w, ok := waiting(err); ok {
		*call = r.unread(name, w.Detail)
		r.outcomes[name] = *entry
		detail := (*call).StatusDetail
		if r.operation == "unsubscribe" {
			absent := false
			return http.StatusOK, contract.Response{Absent: &absent, StatusDetail: detail, LookAgainAt: w.lookAgainAt(), Resources: r.outcomes}
		}
		return http.StatusOK, contract.Response{Pending: true, Redrive: w.Redrive, StatusDetail: detail, LookAgainAt: w.lookAgainAt(), Resources: r.outcomes, SecretOutputs: secretOutputs, ResourceSecretOutputs: r.resourceSecretOutputs}
	}
	status, resp := r.h.errorResponse(err, r.secrets)
	*call = &contract.CallOutcome{Error: resp.Error, StatusDetail: resp.StatusDetail}
	r.outcomes[name] = *entry
	resp.Resources = r.outcomes
	return status, resp
}

// unread is the outcome of a call on resource name that a wait answered, which leaves the resource unknown rather than failed.
func (r *declaredRun) unread(name, detail string) *contract.CallOutcome {
	ref := r.refs[name]
	return &contract.CallOutcome{State: contract.Unknown, StatusDetail: safe.Scrub(detail, r.secrets...), Identity: ref.Identity, Type: ref.Type}
}
