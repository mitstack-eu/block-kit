package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// dispatchRequest runs the verb through the idempotency cache, storing only a settled answer.
//
// A pending:true answer, or an unsubscribe answered absent:false, is never replayed so the engine's re-drive observes the resource again. The cache key carries the named resource and unit, and an empty idempotencyKey or a validate skips the cache because a replayed probe would report a state the resource may have left; an issue or a lease skips it because a replayed credential may have expired.
func (h *Handler) dispatchRequest(w http.ResponseWriter, r *http.Request, req contract.Request) {
	secrets := req.SecretValues().All()
	ctx := calllog.Counting(requestContext(r.Context(), req))

	run := func() (int, []byte, bool) {
		status, resp := h.dispatchVerbRecovering(ctx, req, secrets)
		if line, ok := calllog.Counted(ctx, req.Operation, secrets...); ok {
			log.Print(line)
		}
		settled := answerSettled(req.Operation, resp)
		h.emitVerbEvent(ctx, req.Operation, status, resp, settled)

		raw, err := json.Marshal(resp)
		if err != nil {
			raw, _ = json.Marshal(contract.Response{Error: "handler: encoding response failed: " + err.Error()})
			return http.StatusInternalServerError, raw, true
		}
		return status, raw, settled
	}

	var status int
	var raw []byte
	if req.IdempotencyKey != "" && !answersFresh(req.Operation) {
		key := idempotencyKey{subscriptionID: req.SubscriptionID, idempotencyKey: req.IdempotencyKey, resource: req.Resource, unit: req.Unit}
		status, raw = h.idempotency.do(h.now(), key, run)
	} else {
		status, raw, _ = run()
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(raw)
}

// answersFresh is true of the verbs whose answer is never replayed from the idempotency cache and which emit no event: a validate probes what the resource is now, an issue, a verify-connection and a lease answer a credential or verdict that may have lapsed.
func answersFresh(operation string) bool {
	switch operation {
	case "validate", contract.OperationIssue, contract.OperationVerifyConnection, contract.OperationLease:
		return true
	}
	return false
}

func requestContext(ctx context.Context, req contract.Request) context.Context {
	var callback *events.Callback
	if req.EventsCallback != nil {
		callback = &events.Callback{URL: req.EventsCallback.URL, Token: req.EventsCallback.Token}
	}
	if req.ReadOnly() {
		ctx = contract.WithReadOnly(ctx)
	}
	if req.AppDeleting {
		ctx = contract.WithAppDeleting(ctx)
	}
	return events.WithEnvelope(reqcache.With(ctx), events.Envelope{
		SubscriptionID: req.SubscriptionID,
		Resource:       req.Resource,
		CheckID:        req.CheckID,
		Operation:      req.Operation,
		IdempotencyKey: req.IdempotencyKey,
		Callback:       callback,
		Secrets:        req.SecretValues().All(),
	})
}

// answerSettled is the one verdict the idempotency cache and the verb's event both read: an answer is settled unless it is pending or an unsubscribe still observed present.
func answerSettled(operation string, resp contract.Response) bool {
	notYetAbsent := operation == "unsubscribe" && resp.Absent != nil && !*resp.Absent
	return !resp.Pending && !notYetAbsent
}

// dispatchVerbRecovering recovers inside the single-flight call because a recover further out would leave a waiter on the same key holding a zero status, and its fixed error carries nothing from the panic value since the platform stores the response body.
func (h *Handler) dispatchVerbRecovering(ctx context.Context, req contract.Request, secrets []string) (status int, resp contract.Response) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		status = http.StatusInternalServerError
		resp = contract.Response{Error: panicked(req.BlockID, req.SubscriptionID, req.Operation, p, secrets).Error()}
	}()
	return h.dispatchVerbWithinLimit(ctx, req, secrets)
}

// panicked logs p, the value a block panicked with, and answers an error that carries nothing from it.
func panicked(blockID, subscriptionID, operation string, p any, secrets []string) error {
	log.Printf("handler: block %s subscription %s: %s panicked: %s",
		safe.LogSafe(blockID, secrets...),
		safe.LogSafe(subscriptionID, secrets...),
		operation,
		panicValueForLog(p, secrets))
	return panicError("handler: the block panicked during " + operation)
}

// panicError tells a block's panic, which no lack of time caused, from an error its call returned.
type panicError string

func (e panicError) Error() string { return string(e) }

// stillWorkingDetail opens the detail of an answer given because the verb's time ran out before the call's limit.
const stillWorkingDetail = "still working: the call's time ran out before the verb finished, so the next call carries on"

// answersStillWorking is true of the lifecycle verbs, whose wait the platform reads as pending or absent:false and sends again.
func answersStillWorking(operation string) bool {
	switch operation {
	case "subscribe", "upgrade", "validate", "unsubscribe":
		return true
	}
	return false
}

// dispatchVerbWithinLimit gives a lifecycle verb until AnswerMargin before the call's limit and answers it still working, after it returns so no next call overlaps it, when that time ran out before it settled.
func (h *Handler) dispatchVerbWithinLimit(ctx context.Context, req contract.Request, secrets []string) (int, contract.Response) {
	budget := req.CallLimit() - contract.AnswerMargin
	// A limit no longer than the margin leaves no time to answer early, so it sets no deadline.
	if !answersStillWorking(req.Operation) || budget <= 0 {
		return h.dispatchVerb(ctx, req, secrets)
	}
	var failed bool
	verbCtx, cancel := context.WithTimeout(context.WithValue(ctx, failedKey{}, &failed), budget)
	defer cancel()

	status, resp := h.dispatchVerb(verbCtx, req, secrets)

	ranOut := errors.Is(verbCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil
	if !ranOut || failed || succeeded(status) && answerSettled(req.Operation, resp) {
		return status, resp
	}
	if !succeeded(status) {
		log.Printf("handler: block %s subscription %s: %s ran out of time and answers still working in place of %d: %s",
			safe.LogSafe(req.BlockID, secrets...),
			safe.LogSafe(req.SubscriptionID, secrets...),
			req.Operation, status, safe.LogSafe(resp.Error, secrets...))
	}
	return http.StatusOK, stillWorking(req.Operation, status, resp)
}

type failedKey struct{}

// markFailed records a failure that no lack of time caused, so dispatchVerbWithinLimit answers it and not still working once the time runs out.
func markFailed(ctx context.Context) {
	if failed, ok := ctx.Value(failedKey{}).(*bool); ok {
		*failed = true
	}
}

func succeeded(status int) bool { return status >= 200 && status < 300 }

// stillWorking keeps an answer's secrets and resource outcomes, and an unsettled answer's detail too, but drops a failed answer's error, since a step fails once its context ends.
func stillWorking(operation string, status int, resp contract.Response) contract.Response {
	detail := stillWorkingDetail
	if !succeeded(status) {
		resp = contract.Response{
			SecretOutputs:         resp.SecretOutputs,
			Resources:             resp.Resources,
			ResourceSecretOutputs: resp.ResourceSecretOutputs,
			OwnSecrets:            resp.OwnSecrets,
		}
	} else if resp.StatusDetail != "" {
		detail += ": " + resp.StatusDetail
	}
	resp.StatusDetail = detail
	switch operation {
	case "unsubscribe":
		absent := false
		resp.Absent = &absent
	case "validate":
		// A validate's redrive would send the subscribe again, which a check that only ran out of time has no cause for.
		resp.Pending = true
	default:
		resp.Pending, resp.Redrive = true, true
	}
	return resp
}

// panicValueForLog renders any value but a string or an error only as its type, because formatting it could print a secret a literal scrub cannot find, such as a []byte printed as decimal bytes.
func panicValueForLog(p any, secrets []string) string {
	switch v := p.(type) {
	case string:
		return safe.LogSafe(v, secrets...)
	case error:
		return safe.LogSafe(v.Error(), secrets...)
	default:
		return fmt.Sprintf("value of type %T", p)
	}
}

// emitVerbEvent emits none for validate, since ProbeHealth dispatches validate in answer to a terminal event and a completed one would loop, nor for an issue, a verify-connection or a lease, which change nothing the subscription's events record.
//
// It emits no start event because the event log's partial unique index on (subscriptionId, idempotencyKey) would drop the terminal event under a start event that took its slot, and cuts no secret value from resp again, since resp is already scrubbed and a second cut would mask a refusal's class.
func (h *Handler) emitVerbEvent(ctx context.Context, operation string, status int, resp contract.Response, settled bool) {
	if answersFresh(operation) {
		return
	}
	if env, ok := events.EnvelopeFrom(ctx); ok {
		env.Secrets = nil
		ctx = events.WithEnvelope(ctx, env)
	}
	if status >= 200 && status < 300 {
		if !settled {
			_ = events.EmitProgress(ctx, resp.StatusDetail)
		} else {
			_ = events.EmitCompleted(ctx)
		}
		return
	}
	detail := resp.Error
	if detail == "" {
		detail = resp.StatusDetail
	}
	_ = events.EmitFailed(ctx, detail)
}

func (h *Handler) dispatchVerb(ctx context.Context, req contract.Request, secrets []string) (int, contract.Response) {
	switch {
	case req.Operation == contract.OperationVerifyConnection:
		return h.verifyConnection(ctx, req, secrets)
	case h.resource == nil:
		return h.errorResponse(Refuse(classUndeclaredVerb, "this operator answers %s alone, not %s", contract.OperationVerifyConnection, req.Operation), secrets)
	case req.Operation == contract.OperationIssue:
		return h.issue(ctx, req, secrets)
	case req.Operation == contract.OperationLease:
		return h.lease(ctx, req, secrets)
	case req.Operation == contract.OperationSnapshot:
		return h.snapshot(ctx, req, secrets)
	case req.Operation == contract.OperationRestore:
		return h.restore(ctx, req, secrets)
	}
	return h.dispatchDeclared(ctx, req, secrets)
}

// refuseSecretValues is never handed SecretOutputs, where a secret is returned on purpose, and matches exact values so a value merely containing a secret is left alone.
func refuseSecretValues(field string, values map[string]string, secrets []string) error {
	for key, value := range values {
		if slices.Contains(secrets, value) {
			return Refuse("secret-in-output", "%s %q carries a secret value", field, key)
		}
	}
	return nil
}

func mergeOutputs(base, overlay map[string]string) map[string]string {
	if len(overlay) == 0 {
		return base
	}
	merged := make(map[string]string, len(base)+len(overlay))
	for k, v := range base {
		merged[k] = v
	}
	for k, v := range overlay {
		merged[k] = v
	}
	return merged
}

// errorResponse answers a *Refused with 400 and statusDetail "refused:<class>: <msg>" and anything else with 500, and logs a refusal with no class since the wire would otherwise be the only trace.
func (h *Handler) errorResponse(err error, secrets []string) (int, contract.Response) {
	var refused *Refused
	if errors.As(err, &refused) {
		if refused.Class == "" {
			log.Printf("handler: block returned a refusal with no class: %s", safe.LogSafe(refused.Detail, secrets...))
		}
		return http.StatusBadRequest, contract.Response{
			Error:        scrubAroundClass(err.Error(), refused, secrets),
			StatusDetail: scrubAroundClass(refused.Error(), refused, secrets),
		}
	}

	log.Printf("handler: %s", safe.LogSafe(err.Error(), secrets...))
	return http.StatusInternalServerError, contract.Response{Error: safe.Scrub(err.Error(), secrets...)}
}

// scrubAroundClass scrubs the text before refused, its detail and the text after it apart, so the class reads as the block's own code named it and the platform reads it back, and scrubs all of text when it does not hold refused as written or a secret stands anywhere but wholly inside one of those pieces or the class.
func scrubAroundClass(text string, refused *Refused, secrets []string) string {
	before, after, found := strings.Cut(text, refused.Error())
	if !found {
		return safe.Scrub(text, secrets...)
	}
	classStart := len(before) + len(refusedPrefix)
	classEnd := classStart + len(refused.wireClass())
	refusalEnd := len(text) - len(after)
	detailStart := refusalEnd - len(refused.Detail)
	overPrefix := secretOverlaps(text, len(before), classStart, secrets)
	overSeparator := secretOverlaps(text, classEnd, detailStart, secrets)
	acrossRefusalEnd := secretOverlaps(text, refusalEnd, refusalEnd, secrets)
	if overPrefix || overSeparator || acrossRefusalEnd {
		log.Printf("handler: a secret reads across the edge of refusal class %s, so the refusal is masked whole", safe.LogSafe(refused.wireClass(), secrets...))
		return safe.Scrub(text, secrets...)
	}
	maskedRefusal := &Refused{Class: refused.Class, Detail: safe.Scrub(refused.Detail, secrets...)}
	return safe.Scrub(before, secrets...) + maskedRefusal.Error() + safe.Scrub(after, secrets...)
}

// secretOverlaps reports whether a secret Scrub would mask occurs in text over any byte of text[start:end], or across start when that span is empty; it reads text unmasked, since a marker over part of an occurrence hides the rest of it from a search.
func secretOverlaps(text string, start, end int, secrets []string) bool {
	for _, secret := range secrets {
		if secret == "" {
			continue
		}
		// An occurrence over the span starts after start-len and ends before end+len.
		window := text[max(0, start-len(secret)+1):min(len(text), end+len(secret)-1)]
		if safe.Scrub(window, secret) != window {
			return true
		}
	}
	return false
}
