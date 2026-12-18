package sender_test

// Serve answers the platform's calls as the handler does whether or not its sender runs, enrols by token for the release the kit handler names, and lets a job fetched before a stop deliver its result up to the stop limit.

import (
	"context"
	"io"
	"net"
	"net/http"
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

func TestServe_ACopyWithATokenFileEnrolsForTheReleaseItsKitHandlerNamesAndAnswersAJobThroughItsRoutes(t *testing.T) {
	platform, op := newFakePlatform(t, clusterToken), newPlainOperator(t)
	platform.place(op.job("job_1", op.body(nil)))

	serve(t.Context(), t, sender.Serving{Server: server(hookOnly(op.h)), Release: op.h, Config: platform.tokenConfig(tokenFile(t, clusterToken), keyFile(t)), StopLimit: time.Second})
	status, _ := resultOf(t, platform.nextMessage("result"))

	e := platform.requests("/v1/agent/enrol")[0]
	require(t, e.body["serviceAccountToken"] == clusterToken && e.body["blockId"] == "test-block" && e.body["version"] == "1.0.0" && status == http.StatusOK,
		"the copy enrolled with %s and answered its job %d; want the cluster token and release test-block 1.0.0, and the job answered 200 through /hook", e.raw, status)
}

func TestServe_AJobFetchedBeforeAStopDeliversItsResultWithinTheLimitAndOneStillRunningAtTheLimitIsReported(t *testing.T) {
	const limit = time.Second
	for name, answers := range map[string]bool{"answers within the limit": true, "still runs at the limit": false} {
		t.Run(name, func(t *testing.T) {
			platform, op := newFakePlatform(t, "code-1"), newPlainOperator(t)
			started, release := make(chan struct{}), make(chan struct{})
			t.Cleanup(func() { close(release) })
			job := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				close(started)
				<-release
				w.WriteHeader(http.StatusAccepted)
			})
			ctx, stop := context.WithCancel(context.Background())
			_, served := serve(ctx, t, sender.Serving{Server: server(job), Release: op.h, Config: platform.config("code-1", keyFile(t)), StopLimit: limit})
			platform.place(op.job("job_1", op.body(nil)))
			<-started

			stop()
			if answers {
				select {
				case err := <-served:
					t.Fatalf("Serve returned %v on the stop while the job it fetched still ran", err)
				case <-time.After(300 * time.Millisecond):
				}
				release <- struct{}{}
				result := platform.nextMessage("result")
				status, _ := resultOf(t, result)
				require(t, result["job"] == "job_1" && status == http.StatusAccepted, "the platform received %v after the stop; want job_1's 202 result", result)
			}
			err := <-served

			require(t, (err == nil) == answers && (answers || strings.Contains(err.Error(), limit.String())),
				"Serve returned %v; want nil once the fetched job delivered its result, or an error naming the %s limit while it still runs", err, limit)
		})
	}
}

func TestServe_ReturnsTheListenersFailureOnceItsSenderHasStopped(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require(t, err == nil, "listening on a loopback port: %v", err)
	_ = ln.Close()

	err = sender.Serve(context.Background(), sender.Serving{Server: server(newPlainOperator(t).h), Listener: ln, StopLimit: time.Second})

	require(t, err != nil && strings.Contains(err.Error(), "serving the platform's calls on "+ln.Addr().String()), "Serve on a closed listener = %v; want the listener's failure naming its address", err)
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
