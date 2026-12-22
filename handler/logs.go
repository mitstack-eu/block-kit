package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/safe"
	"github.com/mitstack-eu/block-kit/webhook"
)

type readLogs func(ctx context.Context, d contract.Desired) ([]string, error)

// StoreFailure is a logs or log-values error the block's log store caused, whose answer sets failedAt to store; it is exported so a block's tests can find the mark with errors.As.
type StoreFailure struct {
	Err error
}

func (e *StoreFailure) Error() string {
	if e.Err == nil {
		return "the log store failed the read"
	}
	return e.Err.Error()
}
func (e *StoreFailure) Unwrap() error { return e.Err }

// StoreFailed marks err as the log store's failure, so a logs or log-values answer sets failedAt to store, and leaves nil as nil.
func StoreFailed(err error) error {
	if err == nil {
		return nil
	}
	return &StoreFailure{Err: err}
}

// checkSubscriptionLogs refuses a logs or log-values function the platform would never call, and a manifest listing either that the handler could not answer.
func checkSubscriptionLogs(cfg Config, declared manifestDeclarations) error {
	switch {
	case declared.logValues && !declared.logs:
		return errors.New("handler: the manifest lists log-values without logs, so the platform's manifest check refuses it, since the values listed are those of the lines a logs request reads")
	case declared.logs && cfg.SubscriptionLogs == nil:
		return errors.New("handler: the manifest lists the operation logs, so Config.SubscriptionLogs must name the function that reads a subscription's lines")
	case !declared.logs && cfg.SubscriptionLogs != nil:
		return errors.New("handler: Config.SubscriptionLogs is set, but the manifest's spec.lifecycle.operations does not list logs, so the platform never sends a logs request")
	case declared.logValues && cfg.SubscriptionLogValues == nil:
		return errors.New("handler: the manifest lists the operation log-values, so Config.SubscriptionLogValues must name the function that lists a filter's values")
	case !declared.logValues && cfg.SubscriptionLogValues != nil:
		return errors.New("handler: Config.SubscriptionLogValues is set, but the manifest's spec.lifecycle.operations does not list log-values, so the platform never sends a log-values request")
	}
	return nil
}

// serveSubscriptionLogs answers a signed POST /logs, trusted as a hook is, with the lines or the filter values the block's function reads for the request's subscription, every request secret scrubbed from them.
func (h *Handler) serveSubscriptionLogs(w http.ResponseWriter, r *http.Request) {
	req, ok := h.authenticatedRequest(w, r)
	if !ok {
		return
	}
	read, answerKey, ok := h.logsFunctionFor(w, req.Operation)
	if !ok {
		return
	}
	if refusal := h.refusedFilter(req.LogsFilters); refusal != "" {
		h.writeError(w, http.StatusBadRequest, refusal)
		return
	}
	secrets := req.SecretValues().All()
	got, err := callLogsFunction(requestContext(r.Context(), req), read, req, secrets)
	if err != nil {
		h.writeLogsFailure(w, err, secrets)
		return
	}
	scrubbed := make([]string, len(got))
	for i, entry := range got {
		scrubbed[i] = safe.Scrub(entry, secrets...)
	}
	if req.Operation == contract.OperationLogValues {
		scrubbed = distinctValues(scrubbed)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string][]string{answerKey: scrubbed})
}

func (h *Handler) logsFunctionFor(w http.ResponseWriter, operation string) (readLogs, string, bool) {
	switch {
	case operation == contract.OperationLogs:
		return h.subscriptionLogs, "lines", true
	case operation == contract.OperationLogValues && h.logValues != nil:
		return h.logValues, "values", true
	}
	h.writeError(w, http.StatusBadRequest, fmt.Sprintf("/logs serves the operation %s, and %s for a block whose manifest lists it, got %q",
		contract.OperationLogs, contract.OperationLogValues, operation))
	return nil, "", false
}

// refusedFilter holds the filters to their bounds and declarations, and refuses node and service for a block that does not list log-values, which would answer them unfiltered, while a block that declares no filter ignores an unknown one.
func (h *Handler) refusedFilter(f contract.LogsFilters) string {
	if err := f.Check(h.now(), webhook.ReplaySkew); err != nil {
		return err.Error()
	}
	if len(h.logFilters) > 0 {
		if err := f.CheckOwn(h.logFilters); err != nil {
			return err.Error()
		}
	}
	if h.logValues != nil {
		return ""
	}
	if f.Node != "" {
		return unreadFilter("filters.node")
	}
	if f.Service != "" {
		return unreadFilter("filters.service")
	}
	return ""
}

func unreadFilter(field string) string {
	return fmt.Sprintf("contract: envelope field %q is read only by a block whose manifest lists %s", field, contract.OperationLogValues)
}

// writeLogsFailure answers a failed read as a verb's failure is answered, setting failedAt to store when the block's log store failed it.
func (h *Handler) writeLogsFailure(w http.ResponseWriter, err error, secrets []string) {
	status, resp := h.errorResponse(err, secrets)
	var store *StoreFailure
	if errors.As(err, &store) {
		resp.FailedAt = contract.LogsFailedAtStore
	}
	writeResponse(w, status, resp)
}

// callLogsFunction turns a panic in a logs or log-values function into an error carrying nothing from the panic value, and logs the value scrubbed, as a verb's panic is answered and logged.
func callLogsFunction(ctx context.Context, read readLogs, req contract.Request, secrets []string) (got []string, err error) {
	defer func() {
		p := recover()
		if p == nil {
			return
		}
		log.Printf("handler: block %s subscription %s: %s panicked: %s",
			safe.LogSafe(req.BlockID, secrets...),
			safe.LogSafe(req.SubscriptionID, secrets...),
			req.Operation,
			panicValueForLog(p, secrets))
		got, err = nil, fmt.Errorf("handler: the block panicked answering the subscription's %s request", req.Operation)
	}()
	return read(ctx, req.Desired())
}

// distinctValues sorts values, dropping repeats and empty values, since an empty filter sent back reads as no filter and widens the read, and keeps the first MaxLogValues.
func distinctValues(values []string) []string {
	values = slices.DeleteFunc(values, func(v string) bool { return v == "" })
	slices.Sort(values)
	values = slices.Compact(values)
	return values[:min(len(values), contract.MaxLogValues)]
}
