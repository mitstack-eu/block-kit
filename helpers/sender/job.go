package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/events"
)

// job is one job a fetch hands out, as the platform signed it for today's call.
type job struct {
	Job            string `json:"job"`
	Claim          int    `json:"claim"`
	Operation      string `json:"operation"`
	Body           []byte `json:"body"`
	KeyID          string `json:"keyId"`
	Signature      string `json:"signature"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// fetch carries nothing but the copy's token, so the platform alone decides which line the copy reaches; it answers nil when the hold ends empty.
func (c *copyClient) fetch(ctx context.Context) (*job, error) {
	token, err := c.copyToken()
	if err != nil {
		return nil, fmt.Errorf("sender: signing the copy token: %w", err)
	}
	status, raw, err := c.post(ctx, "/v1/agent/fetch", token, nil, fetchHold+callTimeout)
	switch {
	case err != nil:
		return nil, fmt.Errorf("%w: %v", errRetry, err)
	case status == http.StatusNoContent:
		return nil, nil
	case status == http.StatusOK:
	case status == http.StatusUnauthorized:
		c.cfg.Logf("sender: the platform refused this copy's token; its enrolment is gone, so it needs a new enrolment code and its key file removed")
		return nil, fmt.Errorf("sender: fetching: %s", describe(status, raw, nil))
	case status >= 500 || status == http.StatusForbidden || status == http.StatusTooManyRequests:
		return nil, fmt.Errorf("%w: %s", errRetry, describe(status, raw, nil))
	default:
		return nil, fmt.Errorf("sender: fetching: %s", describe(status, raw, nil))
	}
	var j job
	if err := json.Unmarshal(raw, &j); err != nil || j.Job == "" {
		return nil, fmt.Errorf("%w: a job answer that does not decode: %v", errRetry, err)
	}
	return &j, nil
}

// serve runs j through the operator's handler as today's call would reach it, renewing its claim until it answers; a copy stopping lets the claim lapse, which returns j to its line.
func (c *copyClient) serve(runCtx context.Context, h http.Handler, j job) {
	fetched := c.cfg.Clock.Now()
	ctx, cancel := context.WithCancel(runCtx)
	defer cancel()
	var secrets []string
	if req, err := contract.DecodeRequest(j.Body); err == nil {
		secrets = req.SecretValues().All()
	}
	var renewing sync.WaitGroup
	renewing.Add(1)
	go func() {
		defer renewing.Done()
		c.renew(ctx, j, cancel)
	}()

	status, body := c.call(events.WithSink(ctx, c.sink(j, secrets, cancel)), h, j)
	cancel()
	renewing.Wait()
	c.sendResult(runCtx, j, status, body, fetched)
}

// call answers what the handler answers, a logs read within LogsDeadline as today.
func (c *copyClient) call(ctx context.Context, h http.Handler, j job) (int, []byte) {
	path := "/hook"
	if j.Operation == "logs" || j.Operation == "log-values" {
		path = "/logs"
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, LogsDeadline)
		defer cancel()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(j.Body))
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mitstack-Key-Id", j.KeyID)
	req.Header.Set("X-Mitstack-Signature-Ed25519", j.Signature)
	if j.IdempotencyKey != "" {
		req.Header.Set("X-Mitstack-Idempotency-Key", j.IdempotencyKey)
	}
	rec := &recorder{header: http.Header{}}
	h.ServeHTTP(rec, req)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return rec.status, rec.body.Bytes()
}

// recorder keeps what a handler writes, as today's caller reads it off the wire.
type recorder struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (r *recorder) Header() http.Header { return r.header }

func (r *recorder) WriteHeader(status int) {
	if r.status == 0 {
		r.status = status
	}
}

func (r *recorder) Write(p []byte) (int, error) {
	r.WriteHeader(http.StatusOK)
	return r.body.Write(p)
}

// sink sends each event the job emits as a message, cut of every secret the job carries first.
func (c *copyClient) sink(j job, secrets []string, cancel context.CancelFunc) events.Sink {
	return func(ctx context.Context, e events.Event) error {
		msg := contract.Message{Kind: e.Status, Job: j.Job, Claim: j.Claim, Sequence: e.Sequence, At: c.cfg.Clock.Now().UTC(), Text: e.Detail}
		events.CutMessage(&msg, secrets...)
		body, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		return c.send(ctx, j, body, cancel)
	}
}

// renew keeps j's claim alive every RenewEvery until ctx ends, and cancels the job once the platform says the claim is gone.
func (c *copyClient) renew(ctx context.Context, j job, cancel context.CancelFunc) {
	body, err := json.Marshal(map[string]any{"job": j.Job, "claim": j.Claim, "kind": "renew"})
	if err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-c.cfg.Clock.After(RenewEvery):
		}
		if err := c.send(ctx, j, body, cancel); err != nil && ctx.Err() == nil {
			c.cfg.Logf("sender: renewing job %s: %v", j.Job, err)
		}
	}
}

// errClaimGone is the platform's 409: another copy holds the job now, so this one stops it.
var errClaimGone = errors.New("the job's claim has lapsed")

// send posts one message about j, and cancels j when its claim is gone.
func (c *copyClient) send(ctx context.Context, j job, body []byte, cancel context.CancelFunc) error {
	token, err := c.copyToken()
	if err != nil {
		return err
	}
	status, raw, err := c.post(ctx, "/v1/agent/send", token, body, callTimeout)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %v", errRetry, err)
	case status == http.StatusNoContent:
		return nil
	case status == http.StatusConflict:
		c.cfg.Logf("sender: job %s: %v, so this copy stops it", j.Job, errClaimGone)
		cancel()
		return errClaimGone
	case status >= 500:
		return fmt.Errorf("%w: %s", errRetry, describe(status, raw, nil))
	default:
		return fmt.Errorf("sender: sending: %s", describe(status, raw, nil))
	}
}

type resultMessage struct {
	Job    string `json:"job"`
	Claim  int    `json:"claim"`
	Kind   string `json:"kind"`
	Status int    `json:"status"`
	Body   []byte `json:"body"`
}

// sendResult tries again while the claim may still hold, after which the platform hands the job to another copy.
func (c *copyClient) sendResult(ctx context.Context, j job, status int, body []byte, fetched time.Time) {
	raw, err := json.Marshal(resultMessage{Job: j.Job, Claim: j.Claim, Kind: "result", Status: status, Body: body})
	if err != nil {
		c.cfg.Logf("sender: job %s: encoding its result: %v", j.Job, err)
		return
	}
	backOff := backOff{clock: c.cfg.Clock}
	for {
		err := c.send(ctx, j, raw, func() {})
		if err == nil {
			return
		}
		if !errors.Is(err, errRetry) || !c.cfg.Clock.Now().Before(fetched.Add(ClaimLifetime)) {
			c.cfg.Logf("sender: job %s: its result was not sent: %v", j.Job, err)
			return
		}
		c.cfg.Logf("sender: job %s: sending its result: %v", j.Job, err)
		if !backOff.wait(ctx) {
			return
		}
	}
}
