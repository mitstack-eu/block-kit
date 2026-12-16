package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/events"
)

const (
	handoverAttempts      = 5
	handoverDefaultWait   = time.Second
	handoverLongestWait   = 5 * time.Second
	handoverAnswerLimit   = 4 << 10
	handoverRequestBudget = 10 * time.Second
)

var handoverClient = &http.Client{Timeout: handoverRequestBudget, Transport: calllog.Transport(nil)}

// HandOver stores each of h's values as the running subscription's output at once and admits h's host, so the operation may call a host built from a value its provider has only just made; the operation must also return each value among its final outputs, which replace the stored ones.
func HandOver(ctx context.Context, h contract.Handover) error {
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return fmt.Errorf("handing over for %s: %w", h.Host, err)
	}
	if len(h.Outputs) == 0 {
		return fmt.Errorf("handing over for %s: the hand-over names no output", h.Host)
	}
	for name, value := range h.Outputs {
		if !contract.IsReachLabel(value) {
			return fmt.Errorf("handing over output %s for %s: %q is not one lowercase DNS label", name, h.Host, value)
		}
	}
	base, token, err := events.PlatformFrom(ctx)
	if err != nil {
		return fmt.Errorf("handing over for %s: %w", h.Host, err)
	}
	env, _ := events.EnvelopeFrom(ctx)
	if env.SubscriptionID == "" {
		return fmt.Errorf("handing over for %s: the request names no subscription to hand the value to", h.Host)
	}
	route := base + "/v1/subscriptions/" + url.PathEscape(env.SubscriptionID) + "/reach-admissions"
	body, err := json.Marshal(h)
	if err != nil {
		return fmt.Errorf("handing over for %s: %w", h.Host, err)
	}
	for attempt := 1; ; attempt++ {
		wait, err := admit(ctx, route, token, body, h.Host)
		if err == nil || wait == 0 || attempt == handoverAttempts {
			return err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("handing over for %s: %w", h.Host, ctx.Err())
		case <-time.After(wait):
		}
	}
}

// admit sends one admission and returns how long to wait before sending it again, zero when it must not be sent again.
func admit(ctx context.Context, route, token string, body []byte, host string) (time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, route, bytes.NewReader(body))
	if err != nil {
		return 0, fmt.Errorf("handing over for %s: %w", host, err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := handoverClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("handing over for %s: %w", host, err)
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, handoverAnswerLimit))
	switch resp.StatusCode {
	case http.StatusOK:
		return 0, nil
	case http.StatusServiceUnavailable:
		return retryAfter(resp.Header.Get("Retry-After")), fmt.Errorf("handing over for %s: the platform answered 503: %s", host, oneLine(answer))
	case http.StatusForbidden:
		var refusal struct {
			Error string `json:"error"`
			Code  string `json:"code"`
		}
		if json.Unmarshal(answer, &refusal) == nil && refusal.Code != "" {
			return 0, Refuse(refusal.Code, "the platform refused handing over for %s: %s", host, refusal.Error)
		}
	}
	return 0, fmt.Errorf("handing over for %s: the platform answered %d: %s", host, resp.StatusCode, oneLine(answer))
}

// retryAfter caps a long Retry-After, so a slow platform cannot stall the operation.
func retryAfter(header string) time.Duration {
	seconds, err := strconv.Atoi(strings.TrimSpace(header))
	switch {
	case err != nil || seconds < 0:
		return handoverDefaultWait
	case time.Duration(seconds)*time.Second > handoverLongestWait:
		return handoverLongestWait
	case seconds == 0:
		return time.Millisecond
	}
	return time.Duration(seconds) * time.Second
}

func oneLine(answer []byte) string {
	return strings.Join(strings.Fields(string(answer)), " ")
}
