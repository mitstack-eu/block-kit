package sender

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptrace"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/claim"
	"github.com/mitstack-eu/block-kit/helpers/events"
)

// stopBefore is what a stopped job gets to end the call it has open before another copy may start the job.
const stopBefore = 5 * time.Second

// job is one job a fetch hands out, signed by the platform as the webhook delivers it.
type job struct {
	Job            string `json:"job"`
	Claim          int    `json:"claim"`
	Operation      string `json:"operation"`
	Body           []byte `json:"body"`
	KeyID          string `json:"keyId"`
	Signature      string `json:"signature"`
	IdempotencyKey string `json:"idempotencyKey"`
}

// inFlight holds the ids of the jobs a copy started and has not finished, so a stop that ends them can name them; asked closes once the copy asks for no more and has logged a job that arrived too late to start.
type inFlight struct {
	asked chan struct{}
	mu    sync.Mutex
	ids   []string
}

func newInFlight() *inFlight { return &inFlight{asked: make(chan struct{})} }

func (f *inFlight) add(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids = append(f.ids, id)
}

func (f *inFlight) remove(id string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if i := slices.Index(f.ids, id); i >= 0 {
		f.ids = slices.Delete(f.ids, i, i+1)
	}
}

// named answers the ids after a colon, to end an error with, and nothing when no job runs.
func (f *inFlight) named() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.ids) == 0 {
		return ""
	}
	return ": " + strings.Join(f.ids, ", ")
}

// running is a job this copy serves; any message the platform accepts about it renews its claim, and renewed is when the last of those was sent, since only the platform knows when it took one.
type running struct {
	job
	lose context.CancelCauseFunc
	// answered is set once the handler has answered: the platform then refuses a late event of a job whose answer it took, so from there only the answer's own fate tells whether the claim is gone.
	answered atomic.Bool
	mu       sync.Mutex
	renewed  time.Time
}

// renewedAt keeps the latest time, since renewals overlap and an earlier one may be answered last.
func (r *running) renewedAt(sent time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sent.After(r.renewed) {
		r.renewed = sent
	}
}

func (c *copyClient) claimLeft(r *running) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.renewed.Add(ClaimLifetime).Sub(c.cfg.Clock.Now())
}

// cutOff is a job whose answer did not arrive whole, which the platform counts as handed out all the same.
type cutOff struct {
	arrived []byte
	err     error
}

// arrivedID reads the job's id, which the platform writes first, from as much of an answer as arrived.
var arrivedID = regexp.MustCompile(`^\{"job":"([^"\\]+)"`)

func (c cutOff) Error() string {
	named := "a job whose id did not arrive"
	if id := arrivedID.FindSubmatch(c.arrived); id != nil {
		named = "job " + string(id[1])
	}
	return fmt.Sprintf("%s was cut off on its way, so it is not started here and its claim lapses: %v", named, c.err)
}

func (c cutOff) Unwrap() error { return errRetry }

// fetch carries nothing but the copy's token, so the platform alone decides which line the copy reaches; it answers nil when the hold ends empty, and reads an answer that began before ctx ended until jobsCtx ends, since the platform counts its job as handed out.
func (c *copyClient) fetch(ctx, jobsCtx context.Context) (*job, error) {
	token, err := c.copyToken()
	if err != nil {
		return nil, fmt.Errorf("sender: signing the copy token: %w", err)
	}
	asking, cancel := context.WithCancel(jobsCtx)
	defer cancel()
	letFinish := context.AfterFunc(ctx, cancel)
	defer letFinish()
	asking = httptrace.WithClientTrace(asking, &httptrace.ClientTrace{GotFirstResponseByte: func() { letFinish() }})
	a, err := c.post(asking, "/v1/agent/fetch", token, nil, fetchHold+callTimeout)
	switch {
	case err != nil && a.status == http.StatusOK:
		return nil, cutOff{arrived: a.raw, err: err}
	case err != nil:
		return nil, fmt.Errorf("%w: %v", errRetry, err)
	case a.status == http.StatusNoContent:
		return nil, nil
	case a.status == http.StatusOK:
	case a.status == http.StatusUnauthorized && c.byToken:
		c.cfg.Logf("sender: the platform refused this copy's token, so its enrolment is gone and it enrols again with its cluster's token: %s", describe(a.status, a.raw, nil))
		return nil, fmt.Errorf("sender: fetching: %w: %s", errEnrolmentGone, describe(a.status, a.raw, nil))
	case a.status == http.StatusUnauthorized:
		c.cfg.Logf("sender: the platform refused this copy's token; its enrolment is gone, so it needs a new enrolment code and its key file removed")
		return nil, fmt.Errorf("sender: fetching: %w: %s", errEnrolmentGone, describe(a.status, a.raw, nil))
	case a.status == http.StatusForbidden:
		c.cfg.Logf("sender: the platform refuses this copy's release, since it holds no verified record of it; only a copy of a verified release fetches jobs")
		return nil, fmt.Errorf("sender: fetching: %w: %s", ErrReleaseNotAdmitted, describe(a.status, a.raw, nil))
	case a.status == http.StatusTooManyRequests:
		return nil, busy{retryAfter: a.retryAfter, detail: fmt.Sprintf("%v: %s", errRetry, describe(a.status, a.raw, nil))}
	case a.status >= 500:
		return nil, fmt.Errorf("%w: %s", errRetry, describe(a.status, a.raw, nil))
	default:
		return nil, fmt.Errorf("sender: fetching: %s", describe(a.status, a.raw, nil))
	}
	var j job
	if err := json.Unmarshal(a.raw, &j); err != nil || j.Job == "" {
		if err == nil {
			err = errors.New("it names no job")
		}
		return nil, fmt.Errorf("%w: a job answer that does not decode: %v", errRetry, err)
	}
	return &j, nil
}

// serve runs j through the operator's handler, renewing its claim until it answers; a copy stopping lets the claim lapse, which returns j to its line.
func (c *copyClient) serve(runCtx context.Context, h http.Handler, j job) {
	// Taking the job's answer ends ctx but not held, since no other copy gets that job, so work the handler left running may still clean up.
	held, lose := context.WithCancelCause(context.WithoutCancel(runCtx))
	defer context.AfterFunc(runCtx, func() { lose(context.Cause(runCtx)) })()
	ctx, cancel := context.WithCancelCause(claim.With(held))
	defer cancel(nil)
	r := &running{job: j, lose: lose, renewed: c.cfg.Clock.Now()}
	req, err := contract.DecodeRequest(j.Body)
	var secrets []string
	cut := func(msg *contract.Message) { events.CutWhole(msg) }
	limit := contract.VerbTimeout
	if err == nil {
		secrets = req.SecretValues().All()
		cut = func(msg *contract.Message) { events.CutMessage(msg, secrets...) }
		limit = req.CallLimit()
	} else {
		c.cfg.Logf("sender: job %s: its body does not decode, so its events carry no text: %v", j.Job, err)
	}
	if readsLogs(j.Operation) {
		limit = LogsDeadline
	}
	var renewing sync.WaitGroup
	renewing.Add(1)
	go func() {
		defer renewing.Done()
		c.renew(ctx, r)
	}()

	status, body := c.call(events.WithSink(ctx, c.sink(r, cut)), h, r, handlerCall{limit: limit, secrets: secrets})
	r.answered.Store(true)
	cancel(nil)
	renewing.Wait()
	if errors.Is(context.Cause(ctx), errOutOfTime) {
		return
	}
	c.sendResult(runCtx, r, status, cutResult(body, secrets))
}

func readsLogs(operation string) bool { return operation == "logs" || operation == "log-values" }

// handlerCall is how long a job's handler has to answer, the platform's wait for its call, and the secrets cut from what it logs.
type handlerCall struct {
	limit   time.Duration
	secrets []string
}

// call answers what the handler answers within its limit, 504 once the limit passes, since the platform stops waiting then, and 500 for a handler that panics, as net/http's server answers one.
func (c *copyClient) call(ctx context.Context, h http.Handler, j *running, opts handlerCall) (int, []byte) {
	ctx, cancel := context.WithTimeoutCause(ctx, opts.limit, errPastLimit)
	defer cancel()
	path := "/hook"
	if readsLogs(j.Operation) {
		path = "/logs"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, path, bytes.NewReader(j.Body))
	if err != nil {
		c.cfg.Logf("sender: job %s: building its request: %v", j.Job, err)
		return http.StatusInternalServerError, nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Mitstack-Key-Id", j.KeyID)
	req.Header.Set("X-Mitstack-Signature-Ed25519", j.Signature)
	if j.IdempotencyKey != "" {
		req.Header.Set("X-Mitstack-Idempotency-Key", j.IdempotencyKey)
	}
	answered, late := make(chan *recorder, 1), make(chan struct{})
	go func() {
		rec := c.serveRecovering(h, req, j.Job, opts.secrets)
		answered <- rec
		select {
		case <-late:
			c.cfg.Logf("sender: job %s: its handler answered %d after its %v limit, which the platform no longer reads", j.Job, rec.status, opts.limit)
		default:
		}
	}()
	select {
	case rec := <-answered:
		if errors.Is(context.Cause(ctx), errPastLimit) {
			return j.pastLimit(opts.limit)
		}
		return rec.status, rec.body.Bytes()
	case <-c.cfg.Clock.After(opts.limit):
		close(late)
		c.cfg.Logf("sender: job %s: its handler did not answer within %v, so this copy answers 504 and leaves it running", j.Job, opts.limit)
		return j.pastLimit(opts.limit)
	}
}

// errPastLimit ends a handler's context at its call limit, so an answer it gives as that context ends is still answered 504.
var errPastLimit = errors.New("the call limit passed")

// pastLimit gives up the claim too, since the platform may send the same call again.
func (r *running) pastLimit(limit time.Duration) (int, []byte) {
	r.lose(errPastLimit)
	body, _ := json.Marshal(contract.Response{Error: fmt.Sprintf("the operator did not answer within %v", limit)})
	return http.StatusGatewayTimeout, body
}

func (c *copyClient) serveRecovering(h http.Handler, req *http.Request, jobID string, secrets []string) (rec *recorder) {
	rec = &recorder{header: http.Header{}}
	defer func() {
		if p := recover(); p != nil {
			detail, _ := events.CutSecrets(fmt.Sprint(p), secrets...)
			c.cfg.Logf("sender: job %s: the handler panicked: %s", jobID, detail)
			rec = &recorder{status: http.StatusInternalServerError}
		}
	}()
	h.ServeHTTP(rec, req)
	if rec.status == 0 {
		rec.status = http.StatusOK
	}
	return rec
}

// recorder keeps the status and body a handler writes.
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

// sink sends each event the job emits as a message, once cut has taken out every secret, and logs one the platform does not take, since an emitter drops the error.
func (c *copyClient) sink(r *running, cut func(*contract.Message)) events.Sink {
	return func(ctx context.Context, e events.Event) error {
		msg := contract.Message{Kind: e.Status, Job: r.Job, Claim: r.Claim, Sequence: e.Sequence, At: c.cfg.Clock.Now().UTC(), Text: e.Detail}
		cut(&msg)
		body, err := json.Marshal(msg)
		if err == nil {
			err = c.send(ctx, r, body)
		}
		if err != nil && !errors.Is(err, errClaimGone) {
			c.cfg.Logf("sender: job %s: its %s event was not sent: %v", r.Job, msg.Kind, err)
		}
		return err
	}
}

// renew starts a renewal of r's claim every RenewEvery until ctx ends, each on its own, so a renewal the platform is slow to take never delays the next past RenewEvery, and stops r before its claim ends, whether or not a renewal has been answered.
func (c *copyClient) renew(ctx context.Context, r *running) {
	body, _ := json.Marshal(map[string]any{"job": r.Job, "claim": r.Claim, "kind": "renew"})
	var sending sync.WaitGroup
	defer sending.Wait()
	c.stopInTime(ctx, r, c.cfg.Clock.After(RenewEvery), func() <-chan time.Time {
		sending.Go(func() { c.renewOnce(ctx, r, body) })
		return c.cfg.Clock.After(RenewEvery)
	})
}

// stopInTime takes r's claim from this copy stopBefore it lapses, unless ctx ends first, and calls renew each time next fires, for the next one.
func (c *copyClient) stopInTime(ctx context.Context, r *running, next <-chan time.Time, renew func() <-chan time.Time) {
	for {
		left := c.claimLeft(r) - stopBefore
		if left <= 0 {
			c.cfg.Logf("sender: job %s: no message renewed its claim for %v, so this copy stops it before the platform hands it to another", r.Job, ClaimLifetime-stopBefore)
			r.lose(errOutOfTime)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-next:
			next = renew()
		case <-c.cfg.Clock.After(left):
		}
	}
}

// errOutOfTime ends a job stopBefore its claim does, so what its cut-off handler answers is no result; an answer serve took first has ended the job's context already, and its result is sent.
var errOutOfTime = errors.New("no message renewed the job's claim in time")

func (c *copyClient) renewOnce(ctx context.Context, r *running, body []byte) {
	if err := c.send(ctx, r, body); err != nil && ctx.Err() == nil {
		c.cfg.Logf("sender: renewing job %s: %v", r.Job, err)
	}
}

// errClaimGone is the platform's 409: the claim this copy sent under is no longer current, so this copy stops the job.
var errClaimGone = errors.New("the job's claim has lapsed")

// send posts one message about r, marks its claim renewed when the platform takes it, and stops r when its claim is gone.
func (c *copyClient) send(ctx context.Context, r *running, body []byte) error {
	token, err := c.copyToken()
	if err != nil {
		return err
	}
	sent := c.cfg.Clock.Now()
	a, err := c.post(ctx, "/v1/agent/send", token, body, callTimeout)
	switch {
	case err != nil:
		return fmt.Errorf("%w: %v", errRetry, err)
	case a.status == http.StatusNoContent:
		r.renewedAt(sent)
		return nil
	case a.status == http.StatusConflict && !r.answered.Load():
		c.cfg.Logf("sender: job %s: %v, so this copy stops it", r.Job, errClaimGone)
		r.lose(errClaimGone)
		return errClaimGone
	case a.status == http.StatusTooManyRequests:
		return busy{retryAfter: a.retryAfter, detail: fmt.Sprintf("%v: %s", errRetry, describe(a.status, a.raw, nil))}
	case a.status >= 500:
		return fmt.Errorf("%w: %s", errRetry, describe(a.status, a.raw, nil))
	default:
		return fmt.Errorf("sender: sending: %s", describe(a.status, a.raw, nil))
	}
}

type resultMessage struct {
	Job    string `json:"job"`
	Claim  int    `json:"claim"`
	Kind   string `json:"kind"`
	Status int    `json:"status"`
	Body   []byte `json:"body"`
}

// sendResult tries again while the claim may still hold, after which the platform hands the job to another copy, and until then stops what the handler left running as renew does.
func (c *copyClient) sendResult(ctx context.Context, r *running, status int, body []byte) {
	raw, err := json.Marshal(resultMessage{Job: r.Job, Claim: r.Claim, Kind: "result", Status: status, Body: body})
	if err != nil {
		c.cfg.Logf("sender: job %s: encoding its result: %v", r.Job, err)
		return
	}
	sending, sent := context.WithCancel(ctx)
	var watching sync.WaitGroup
	defer watching.Wait()
	defer sent()
	watching.Go(func() { c.stopInTime(sending, r, nil, nil) })
	backOff := backOff{clock: c.cfg.Clock}
	for {
		err := c.send(ctx, r, raw)
		if err == nil {
			return
		}
		if !errors.Is(err, errRetry) || c.claimLeft(r) <= 0 {
			c.cfg.Logf("sender: job %s: its result was not sent: %v", r.Job, err)
			r.lose(err)
			return
		}
		c.cfg.Logf("sender: job %s: sending its result: %v", r.Job, err)
		var refusal busy
		errors.As(err, &refusal)
		if !backOff.wait(ctx, refusal.retryAfter) {
			c.cfg.Logf("sender: job %s: the copy stopped before its result was sent", r.Job)
			return
		}
	}
}
