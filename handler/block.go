package handler

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

const (
	classUndeclaredType   = "undeclared-type"
	classBlockLevelVerb   = "block-level-verb"
	classRepeatedResource = "repeated-resource"
)

// serveBlock serves a request naming one resource for validate alone, and a recorded or requested type reaches the observer even when the entry no longer lists it, since the resource was created as it.
func (r *declaredRun) serveBlock(ctx context.Context, operation string) (int, contract.Response) {
	r.refs = make(map[string]contract.ResourceRef, len(r.resources))
	if r.d.Resource != "" {
		if operation != "validate" {
			return r.h.errorResponse(Refuse(classBlockLevelVerb,
				"resource %q: a request naming one resource is served for validate alone, since the block creates and deletes its resources through its block-level handler", r.d.Resource), r.secrets)
		}
		nr := r.resources[0]
		ref := r.refFor(nr, r.d.ResourceType, r.d.ResourceIdentity)
		ref.Unsubscribing = r.d.ResourceUnsubscribing
		r.refs[nr.name] = ref
		return r.withOwnSecrets(r.validateEach(ctx))
	}

	r.provided = r.h.provided
	var included []namedResource
	if operation != "unsubscribe" {
		var err error
		if included, err = r.h.included(r.d.Params); err != nil {
			return r.h.errorResponse(err, r.secrets)
		}
	}
	switch operation {
	case "subscribe", "upgrade":
		reported, err := r.ensureBlock(ctx, included)
		if w, ok := waiting(err); ok {
			r.ensured(reported)
			resp := contract.Response{Pending: true, Redrive: w.Redrive, StatusDetail: safe.Scrub(w.Detail, r.secrets...), LookAgainAt: w.lookAgainAt()}
			if len(r.outcomes) > 0 {
				resp.Resources = r.outcomes
			}
			return r.withOwnSecrets(http.StatusOK, resp)
		}
		if err != nil {
			status, resp := r.h.errorResponse(err, r.secrets)
			r.ensured(reported)
			if len(r.outcomes) > 0 {
				resp.Resources = r.outcomes
			}
			return status, resp
		}
		r.d.VerbAt = r.h.now()
		r.resources = units(included, reported)
		r.setRefs(reported)
		r.ensured(reported)
		return r.withOwnSecrets(r.ensureEach(ctx))
	case "unsubscribe":
		outputs, err := r.deleteBlock(ctx)
		w, waits := waiting(err)
		switch {
		case waits && !w.Removal:
			absent := false
			return http.StatusOK, contract.Response{Absent: &absent, StatusDetail: safe.Scrub(w.Detail, r.secrets...), LookAgainAt: w.lookAgainAt()}
		case err != nil && !waits:
			return r.h.errorResponse(err, r.secrets)
		}
		r.deleteOutputs = outputs
		r.d.VerbAt = r.h.now()
		// Unsubscribe reaches every declared entry, since one the inputs leave out may still stand.
		r.resources = units(r.h.declared, r.d.RecordedResources)
		r.setRefs(nil)
		for name, ref := range r.refs {
			ref.Unsubscribing = true
			r.refs[name] = ref
		}
		if waits {
			return r.removalAnswer(ctx, w)
		}
		return r.deleteEach(ctx)
	case "validate":
		r.resources = units(included, r.d.RecordedResources)
		r.setRefs(nil)
		replaces, planned, err := r.planReplacements(ctx)
		if w, ok := waiting(err); ok {
			planning := *w
			if planning.Detail == "" {
				planning.Detail = "the block cannot plan yet what the upgrade replaces"
			}
			// held scrubs the detail of request secrets.
			status, resp := r.held(&planning)
			resp.ReplacesUnknown = resp.StatusDetail
			return r.withOwnSecrets(status, resp)
		}
		if err != nil {
			return r.h.errorResponse(err, r.secrets)
		}
		status, resp := r.withOwnSecrets(r.validateEach(ctx))
		if status == http.StatusOK {
			resp.Replaces = replaces
			resp.PlannedReplacements = planned
		}
		return status, resp
	default:
		return http.StatusInternalServerError, contract.Response{Error: "handler: unreachable — unknown operation " + operation}
	}
}

// Waiting holds a call back until something outside the block passes, answered pending, or absent:false on an unsubscribe.
type Waiting struct {
	Detail string
	// Removal, on an unsubscribe, has the absent:false answer carry each standing resource's observe, so the engine reads a removal an observer reports under way.
	Removal bool
	// Redrive answers redrive beside pending, which the engine reads on a subscribe alone and answers by sending the subscribe again on the next signal about the subscription, or after its pause, rather than settling it through validate.
	Redrive bool
	// LookAgainAt, when set, is when the wait ends, which the answer carries as lookAgainAt in UTC.
	LookAgainAt time.Time
}

func (e *Waiting) Error() string { return e.Detail }

func (e *Waiting) lookAgainAt() *time.Time {
	if e.LookAgainAt.IsZero() {
		return nil
	}
	at := e.LookAgainAt.UTC()
	return &at
}

func Wait(format string, args ...any) error {
	return &Waiting{Detail: fmt.Sprintf(format, args...)}
}

// WaitForSignal is Wait for a call that must run again from its start, since it waits on what another subscription reports, such as a host's node report, or another call overtook it, and the next run must carry on from whatever this one wrote.
func WaitForSignal(format string, args ...any) error {
	return &Waiting{Detail: fmt.Sprintf(format, args...), Redrive: true}
}

// WaitOnRemoval is Wait for a Delete whose removal has started and moves outside the block, such as a pull request waiting on its checks.
func WaitOnRemoval(format string, args ...any) error {
	return &Waiting{Detail: fmt.Sprintf(format, args...), Removal: true}
}

// OwnSecretsReporter, when a block-level Resource implements it, replaces EnsureResources with EnsureResourcesOwning, whose own secrets reach every subscribe and upgrade answer that does not fail, a pending one and one beside a Wait error included, and an observer returning the same name later overrides the value the ensure returned.
type OwnSecretsReporter interface {
	EnsureResourcesOwning(ctx context.Context, d contract.Desired) (created []contract.CreatedResource, ownSecrets map[string]string, err error)
}

// waiting finds no wait in a join holding any error that does not wait, so a failure beside a held call is answered rather than hidden, and ends a join of waits at its earliest end, or at none when a member names none, since that member could end at any moment.
func waiting(err error) (*Waiting, bool) {
	switch e := err.(type) {
	case *Waiting:
		return e, true
	case interface{ Unwrap() []error }:
		var joined *Waiting
		for _, member := range e.Unwrap() {
			w, ok := waiting(member)
			if !ok {
				return nil, false
			}
			if joined == nil {
				first := *w
				joined = &first
				continue
			}
			if w.LookAgainAt.IsZero() || w.LookAgainAt.Before(joined.LookAgainAt) {
				joined.LookAgainAt = w.LookAgainAt
			}
		}
		return joined, joined != nil
	case interface{ Unwrap() error }:
		return waiting(e.Unwrap())
	}
	return nil, false
}

// ensureBlock returns what the ensure reported by resource name, beside the ensure's error when it made resources before failing, and none of them when one is refused.
func (r *declaredRun) ensureBlock(ctx context.Context, included []namedResource) (map[string]contract.CreatedResource, error) {
	created, err := r.ensureReporting(ctx)
	reported, refused := r.checkReported(created, included)
	switch {
	case err != nil && refused != nil:
		return nil, err
	case err != nil:
		return reported, err
	}
	return reported, refused
}

func (r *declaredRun) checkReported(created []contract.CreatedResource, included []namedResource) (map[string]contract.CreatedResource, error) {
	reported := make(map[string]contract.CreatedResource, len(created))
	for _, c := range created {
		nr, err := r.h.reportedResource(c.Name)
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(included, func(in namedResource) bool { return in.declaration.Name == nr.declaration.Name }) {
			return nil, Refuse(classUndeclaredResource, "the block reported resource %q, but the request's inputs leave it out, so the block creates no such resource", c.Name)
		}
		if _, repeated := reported[c.Name]; repeated {
			return nil, Refuse(classRepeatedResource, "the block reported resource %q twice, and an ensure reports each resource once", c.Name)
		}
		if !slices.Contains(nr.declaration.Types, c.Type) {
			return nil, typeNotListed(nr, c.Type)
		}
		if err := refuseSecretValues("identity key", c.Identity, r.connectionSecrets); err != nil {
			return nil, err
		}
		reported[c.Name] = c
	}
	return reported, nil
}

// ensureReporting copies the own secrets an ensure returns, even beside an error, so a Wait answer carries them and the block's map stays its own.
func (r *declaredRun) ensureReporting(ctx context.Context) ([]contract.CreatedResource, error) {
	switch res := r.h.resource.(type) {
	case OwnSecretsReporter:
		created, own, err := res.EnsureResourcesOwning(ctx, r.d)
		r.ownSecrets = mergeOutputs(nil, own)
		return created, err
	case ResourceReporter:
		return res.EnsureResources(ctx, r.d)
	default:
		return nil, r.h.resource.Ensure(ctx, r.d)
	}
}

// reportedResource accepts the name of an entry not marked many or of a member of one marked many, and refuses any other, since the engine records each reported name as a resource of its own.
func (h *Handler) reportedResource(name string) (namedResource, error) {
	entry, _, member := strings.Cut(name, "/")
	nr, ok := h.declaredResource(entry)
	switch {
	case !ok:
		return namedResource{}, Refuse(classUndeclaredResource, "the block reported resource %q, which the manifest's spec.resources does not declare", name)
	case !member && nr.declaration.Many:
		return namedResource{}, Refuse(classUndeclaredResource, "the block reported resource %q, which the manifest marks many, so the block reports each of its members as %s/<key>", name, name)
	case member && !nr.declaration.Many:
		return namedResource{}, Refuse(classUndeclaredResource, "the block reported resource %q, a member of %q, which the manifest does not mark many", name, entry)
	case member && !nr.declaration.IsMember(name):
		return namedResource{}, Refuse(classUndeclaredResource, "the block reported resource %q, whose key after %q is not 1 to 40 lowercase letters, digits and hyphens", name, entry+"/")
	}
	return nr.named(name), nil
}

func (r *declaredRun) deleteBlock(ctx context.Context) (map[string]string, error) {
	reporter, ok := r.h.resource.(KeptReporter)
	if !ok {
		return r.h.resource.Delete(ctx, r.d)
	}
	outputs, kept, err := reporter.DeleteKeeping(ctx, r.d)
	if err != nil {
		return nil, err
	}
	for name := range kept {
		if _, ok := r.h.declaredResource(name); !ok {
			return nil, Refuse(classUndeclaredResource,
				"the block kept files of resource %q, which the manifest's spec.resources does not declare", name)
		}
	}
	r.deleteKept = kept
	return outputs, nil
}

func (r *declaredRun) planReplacements(ctx context.Context) (replaces []string, planned bool, err error) {
	planner, ok := r.h.resource.(ReplacementPlanner)
	if !ok {
		return nil, false, nil
	}
	replaces, err = planner.PlanReplacements(ctx, r.d)
	if err != nil {
		return nil, false, err
	}
	for _, name := range replaces {
		if _, ok := r.h.declaredResource(name); !ok {
			return nil, false, Refuse(classUndeclaredResource,
				"the block plans to replace resource %q, which the manifest's spec.resources does not declare", name)
		}
	}
	return replaces, true, nil
}

func (r *declaredRun) setRefs(reported map[string]contract.CreatedResource) {
	for _, nr := range r.resources {
		c := reported[nr.name]
		r.refs[nr.name] = r.refFor(nr, c.Type, c.Identity)
	}
}

// ensured gives each reported resource an ensure outcome carrying its type and identity, so the engine records them even when the answer stops pending before observing it.
func (r *declaredRun) ensured(reported map[string]contract.CreatedResource) {
	for name, c := range reported {
		r.outcomes[name] = contract.ResourceOutcome{Ensure: &contract.CallOutcome{Type: c.Type, Identity: c.Identity}}
	}
}

// refFor falls back to the engine's record, then to the one type nr's
// entry lists.
func (r *declaredRun) refFor(nr namedResource, typ string, identity map[string]string) contract.ResourceRef {
	rec := r.d.RecordedResources[nr.name]
	if typ == "" {
		typ = rec.Type
	}
	if typ == "" {
		typ = nr.declaration.Type
	}
	if identity == nil {
		identity = rec.Identity
	}
	ref := contract.ResourceRef{Name: nr.name, Type: typ, Identity: identity, Desired: r.d}
	if m, ok := r.messages[nr.name]; ok {
		ref.StateMessage = &m
	}
	return ref
}

func typeNotListed(nr namedResource, typ string) error {
	return Refuse(classUndeclaredType, "resource %q is of type %q, which its manifest entry does not list (it lists %s)",
		nr.name, typ, strings.Join(nr.declaration.Types, ", "))
}
