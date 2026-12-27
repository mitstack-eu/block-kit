package sender_test

// Serve answers the platform's calls as the handler does whether or not its sender runs, enrols by token for the release the kit handler names, lets a job that the fetch open at a stop still brings deliver its result up to the stop limit, and starts no other fetch.

import (
	"cmp"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/sender"
)

func serve(ctx context.Context, t *testing.T, s sender.Serving) (net.Listener, <-chan error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, "listening on a loopback port: %v", err)
	t.Cleanup(func() { _ = ln.Close() })
	s.Listener = ln
	served := make(chan error, 1)
	go func() { served <- sender.Serve(ctx, s) }()
	return ln, served
}

func server(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: time.Second}
}

// hookOnly routes /hook to h, as an operator's own routes do, so the handler Serve is given names no release itself.
func hookOnly(h http.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.Handle("/hook", h)
	return mux
}

func TestServe_ACopyWhoseSenderDoesNotRunAnswersTodaysCallOnItsListenerAndMakesNoAgentRequest(t *testing.T) {
	cases := []struct{ name, code, logged string }{
		{"a copy with no enrolment logs that its sender stands down", "", "sender: no enrolment"},
		{"a copy whose code has no key file logs that its sender stopped", "code-1", sender.KeyFileSetting},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
			cfg := platform.config(tc.code, "")
			logged := captureLog(&cfg)
			ctx, stop := context.WithCancel(context.Background())
			ln, served := serve(ctx, t, sender.Serving{Server: server(hookOnly(op.h)), Release: op.h, Config: cfg, StopLimit: 5 * time.Second})
			req := op.signer.HookRequest(t, "/hook", op.body(nil))
			req.RequestURI, req.URL.Scheme, req.URL.Host = "", "http", ln.Addr().String()

			res, err := http.DefaultClient.Do(req)
			require(t, err == nil, "calling /hook on %s: %v", ln.Addr(), err)
			raw, _ := io.ReadAll(res.Body)
			_ = res.Body.Close()
			stop()

			resp, err := contract.DecodeResponse(raw)
			require(t, res.StatusCode == http.StatusOK && err == nil && !resp.Pending, "today's subscribe over the listener answered %d %s; want 200 with a settled answer", res.StatusCode, raw)
			require(t, <-served == nil, "Serve did not return nil once its context ended")
			require(t, logged.has(tc.logged), "the copy logged %q; want a line naming %q", logged.all(), tc.logged)
			require(t, platform.agentRequests() == 0, "the copy made %d requests to /v1/agent/*; want 0", platform.agentRequests())
		})
	}
}

func TestServe_ACopyWithATokenFileAndNoStoredKeyEnrolsWithTheTokenForTheReleaseItsKitHandlerNamesStoresItsKeySendsNoCodeAndAnswersAJobThroughItsRoutes(t *testing.T) {
	platform, op, path := newFakePlatform(t, clusterToken), newPlainOperator(t), keyFile(t)
	cfg := sender.ConfigFromEnv(env(map[string]string{sender.OriginSetting: platform.srv.URL, sender.TokenFileSetting: tokenFile(t, clusterToken), sender.KeyFileSetting: path}))
	cfg.Client = platform.srv.Client()
	platform.place(op.job("job_1", op.body(nil)))

	serve(t.Context(), t, sender.Serving{Server: server(hookOnly(op.h)), Release: op.h, Config: cfg, StopLimit: time.Second})
	result := platform.nextMessage("result")

	e := platform.requests("/v1/agent/enrol")[0]
	_, sentCode := e.body["code"]
	require(t, e.body["serviceAccountToken"] == clusterToken && e.body["blockId"] == "test-block" && e.body["version"] == "1.0.0" && !sentCode && e.auth == "",
		"the enrol request carried %s under Authorization %q; want the cluster token and release test-block 1.0.0, no code and no header", e.raw, e.auth)
	status, _ := resultOf(t, result)
	stored, readErr := os.ReadFile(path)
	info, statErr := os.Stat(path)
	require(t, result["job"] == "job_1" && status == http.StatusOK && readErr == nil && statErr == nil && info.Mode().Perm() == 0o600 && strings.Contains(string(stored), "enr_1"),
		"the copy answered %v through /hook and stored %q with mode %v (%v, %v); want job_1 answered 200 and enrolment enr_1 stored under mode 0600", result, stored, info, readErr, statErr)
}

func TestServe_AJobFetchedBeforeAStopDeliversItsResultBeforeServeReturns(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	started, release := make(chan struct{}, 1), make(chan struct{})
	job := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { started <- struct{}{}; <-release })
	ctx, stop := context.WithCancel(context.Background())
	_, served := serve(ctx, t, sender.Serving{Server: server(job), Release: op.h, Config: platform.config("code-1", keyFile(t)), StopLimit: 5 * time.Second})
	platform.place(op.job("job_1", op.body(nil)))
	<-started

	stop()
	select {
	case err := <-served:
		t.Fatalf("Serve returned %v on the stop while the job it fetched still ran", err)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	result := platform.nextMessage("result")
	status, _ := resultOf(t, result)
	require(t, result["job"] == "job_1" && status == http.StatusOK && <-served == nil, "the platform received %v after the stop; want job_1's 200 result, then Serve returning nil", result)
}

func TestServe_AStopEndsTheOpenFetchAndStartsNoOtherSoAJobPlacedOnceItIsGoneStaysUntouched(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	ctx, stop := context.WithCancel(context.Background())
	_, served := serve(ctx, t, sender.Serving{Server: server(op.h), Release: op.h, Config: platform.config("code-1", keyFile(t)), StopLimit: 500 * time.Millisecond})
	await(t, platform.fetches, 1, "fetches reached the platform")

	stop()
	platform.placeAfterStop(op.job("job_1", op.body(nil)))
	err := <-served

	fetches, sent, left := len(platform.requests("/v1/agent/fetch")), len(platform.requests("/v1/agent/send")), len(platform.jobs)
	require(t, err == nil && fetches == 1 && sent == 0 && left == 1, "after the stop Serve returned %v with %d fetches, %d messages sent and %d jobs left; want nil within the 500ms stop limit, only the fetch held before the stop, and job_1 left untouched", err, fetches, sent, left)
}

// endingLate keeps a request open past the end of its context, as one is until the stop reaches it.
type endingLate struct{ http.RoundTripper }

func (e endingLate) RoundTrip(r *http.Request) (*http.Response, error) {
	return e.RoundTripper.RoundTrip(r.WithContext(context.WithoutCancel(r.Context())))
}

func TestServe_AJobPlacedAfterAStopThatTheOpenFetchStillBringsIsServedAndIsTheLastFetched(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	ctx, stop := context.WithCancel(context.Background())
	cfg := platform.config("code-1", keyFile(t))
	cfg.Client = &http.Client{Transport: endingLate{platform.srv.Client().Transport}}
	_, served := serve(ctx, t, sender.Serving{Server: server(op.h), Release: op.h, Config: cfg, StopLimit: 5 * time.Second})
	await(t, platform.fetches, 1, "fetches reached the platform")

	stop()
	platform.place(op.job("job_1", op.body(nil)))
	status, _ := resultOf(t, platform.nextMessage("result"))
	err, fetches := <-served, len(platform.requests("/v1/agent/fetch"))
	require(t, status == http.StatusOK && err == nil && fetches == 1, "job_1 on the fetch open at the stop: result %d, Serve returned %v, %d fetches; want its 200, nil and one fetch", status, err, fetches)
}

// stopping ends the copy once it has read the first `after` bytes of a job's answer, or the whole of a shorter one, and then fails the read when that ended the request, as net/http's transport may; with stall set, the rest never comes.
type stopping struct {
	http.RoundTripper
	stop  context.CancelFunc
	after int64
	stall bool
}

type readFunc func([]byte) (int, error)

func (f readFunc) Read(b []byte) (int, error) { return f(b) }

type closeFunc func() error

func (f closeFunc) Close() error { return f() }

func (s stopping) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.RoundTripper.RoundTrip(r)
	if err == nil && r.URL.Path == "/v1/agent/fetch" {
		answer, first := resp.Body, &io.LimitedReader{R: resp.Body, N: s.after}
		stop := readFunc(func([]byte) (int, error) {
			if first.N > 0 {
				return 0, io.EOF
			}
			s.stop()
			if s.stall {
				<-r.Context().Done()
			}
			return 0, cmp.Or(r.Context().Err(), io.EOF)
		})
		resp.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(first, stop, answer), closeFunc(func() error { s.stop(); return answer.Close() })}
	}
	return resp, err
}

func TestServe_AJobWhoseAnswerStallsPastTheStopLimitIsLoggedByItsIDBeforeServeReturns(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	ctx, stop := context.WithCancel(context.Background())
	cfg := platform.config("code-1", keyFile(t))
	cfg.Client = &http.Client{Transport: stopping{platform.srv.Client().Transport, stop, 30, true}}
	logged := captureLog(&cfg)
	platform.place(op.job("job_1", op.body(nil)))
	_, served := serve(ctx, t, sender.Serving{Server: server(op.h), Release: op.h, Config: cfg, StopLimit: 100 * time.Millisecond})

	err := <-served
	require(t, err != nil && strings.Contains(err.Error(), "within 100ms of the stop") && logged.has("job_1", "not started"), "Serve returned %v with %q logged; want the 100ms limit named, and job_1 logged as not started", err, logged.all())
}

func TestServe_AJobWhoseAnswerBeganBeforeAStopDeliversItsResultAndIsTheLastFetched(t *testing.T) {
	for _, read := range []int64{0, 30, 1 << 20} {
		platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
		ctx, stop := context.WithCancel(context.Background())
		cfg := platform.config("code-1", keyFile(t))
		cfg.Client = &http.Client{Transport: stopping{platform.srv.Client().Transport, stop, read, false}}
		platform.place(op.job("job_1", op.body(nil)))
		_, served := serve(ctx, t, sender.Serving{Server: server(op.h), Release: op.h, Config: cfg, StopLimit: 5 * time.Second})

		status, _ := resultOf(t, platform.nextMessage("result"))
		err, fetches := <-served, len(platform.requests("/v1/agent/fetch"))
		require(t, status == http.StatusOK && err == nil && fetches == 1, "a stop with %d bytes of job_1's answer read: result %d, Serve returned %v, %d fetches; want its 200, nil and one fetch", read, status, err, fetches)
	}
}

func TestRun_AJobWhoseAnswerTheEndOfTheRunCutsOffIsNotStartedAndIsLoggedByWhatArrivedOfItsID(t *testing.T) {
	for read, named := range map[int64]string{0: "a job whose id did not arrive", 30: "job_1", 1 << 20: "job_1"} {
		platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
		ctx, stop := context.WithCancel(context.Background())
		cfg := platform.config("code-1", keyFile(t))
		cfg.Client = &http.Client{Transport: stopping{platform.srv.Client().Transport, stop, read, false}}
		logged := captureLog(&cfg)
		job := op.job("job_1", op.body(nil))
		platform.place(job)

		err := sender.Run(ctx, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("the handler was called") }), cfg)

		require(t, err == nil && logged.has(named, "not started") && !logged.has(job.Signature) && !logged.has(`"claim"`), "a run ended with %d bytes of job_1's answer read returned %v and logged %q; want nil and one line saying %s was not started, with nothing else of the answer", read, err, logged.all(), named)
	}
}

func TestServe_AFailedListenerLeavesTheCallAndJobInFlightTheStopLimitAndReportsWhatStillRunsBesideTheFailure(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	held := make(chan struct{}, 2)
	ln, served := serve(context.Background(), t, sender.Serving{Server: server(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { held <- struct{}{}; <-t.Context().Done() })), Release: op.h, Config: platform.config("code-1", keyFile(t)), StopLimit: 500 * time.Millisecond})
	platform.place(op.job("job_1", op.body(nil)))
	go func() { _, _ = http.Post("http://"+ln.Addr().String()+"/hook", "application/json", nil) }()
	<-held
	<-held

	_ = ln.Close()
	err := <-served

	said := func(s string) bool { return err != nil && strings.Contains(err.Error(), s) }
	require(t, said("serving the platform's calls on "+ln.Addr().String()) && said("calls in flight did not answer within 500ms") && said("jobs this copy fetched did not deliver their results within 500ms of the stop: job_1"), "Serve on a failed listener = %v; want the listener's failure, then the calls in flight and the fetched job_1 still running at the 500ms limit", err)
}

func TestServe_AFailedListenerWithNothingInFlightEndsTheFetchingAndReturnsItsFailureAlone(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	ln, served := serve(context.Background(), t, sender.Serving{Server: server(op.h), Release: op.h, Config: platform.config("code-1", keyFile(t)), StopLimit: 2 * time.Second})
	await(t, platform.fetches, 1, "fetches reached the platform")

	_ = ln.Close()
	err := <-served

	require(t, err != nil && strings.Contains(err.Error(), "serving the platform's calls on") && !strings.Contains(err.Error(), "within 2s"), "Serve on a failed listener with nothing in flight = %v; want its failure alone, with no limit passed", err)
}

func TestServe_AStopWhoseCallOutlivesTheLimitReportsNoUndeliveredJobWhenTheJobsHaveDelivered(t *testing.T) {
	for range 16 {
		ctx, stop := context.WithCancel(t.Context())
		ln, served := serve(ctx, t, sender.Serving{Server: server(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { stop(); <-t.Context().Done() })), Config: sender.Config{BlockID: "test-block", Version: "1.0.0"}, StopLimit: 10 * time.Millisecond})
		go func() { _, _ = http.Post("http://"+ln.Addr().String()+"/hook", "application/json", nil) }()
		err := <-served
		require(t, err != nil && strings.Contains(err.Error(), "calls in flight did not answer") && !strings.Contains(err.Error(), "jobs this copy fetched"), "a stop whose call outlived the 10ms limit, with no job fetched, returned %v; want the call's limit alone", err)
	}
}

func TestServe_AStopWhileTheCopyEnrolsLogsNoStoppedSender(t *testing.T) {
	platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
	ctx, stop := context.WithCancel(context.Background())
	platform.enrolAnswers, platform.retryAfter, platform.answeringAtOnce = []int{http.StatusTooManyRequests}, "30", stop
	cfg := platform.config("code-1", keyFile(t))
	logged := captureLog(&cfg)
	_, served := serve(ctx, t, sender.Serving{Server: server(op.h), Config: cfg, StopLimit: time.Second})

	require(t, <-served == nil && !logged.has("sender: stopped"), "a stop while the copy enrolled logged %q; want Serve returning nil and no stopped sender", logged.all())
}

func TestServe_RefusesAServingMissingWhatItNeedsBeforeItServes(t *testing.T) {
	handled, ln := server(http.NotFoundHandler()), &net.TCPListener{}
	missing := map[string]sender.Serving{
		"Server":         {Listener: ln, StopLimit: time.Second},
		"Server.Handler": {Server: server(nil), Listener: ln, StopLimit: time.Second},
		"Listener":       {Server: handled, StopLimit: time.Second},
		"StopLimit":      {Server: handled, Listener: ln},
		"Release":        {Server: handled, Listener: ln, StopLimit: time.Second},
	}
	for field, s := range missing {
		err := sender.Serve(context.Background(), s)

		require(t, err != nil && strings.Contains(err.Error(), "has no "+field+","), "Serve with no %s = %v; want a refusal saying the Serving has no %s", field, err, field)
	}
}
