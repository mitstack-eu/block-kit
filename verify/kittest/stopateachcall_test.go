package kittest_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"testing/synctest"
	"time"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

// callRecorder is a provider that notes the path of each call it carries out.
type callRecorder struct{ carriedOut []string }

func (p *callRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	p.carriedOut = append(p.carriedOut, r.URL.Path[1:])
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(r.URL.Path[1:])), Request: r}, nil
}

// callEach calls each path in turn and answers with those that got an error in place of the provider's answer.
func callEach(t *testing.T, through http.RoundTripper, paths ...string) (failed []string) {
	t.Helper()
	client := &http.Client{Transport: through}
	for _, path := range paths {
		resp, err := client.Get("https://provider.example/" + path)
		if err != nil {
			failed = append(failed, path)
			continue
		}
		if body, err := io.ReadAll(resp.Body); err != nil || string(body) != path {
			t.Errorf("the answer to %s read %q, %v, want the provider's own", path, body, err)
		}
		_ = resp.Body.Close()
	}
	return failed
}

func TestStopAtEachCall_RunsOnceWithoutAStopAndThenStopsTheFirstInstanceAtEachOfItsCallsInEachWay(t *testing.T) {
	var got []string
	provider := &callRecorder{}
	for stop := range kittest.StopAtEachCall(provider) {
		provider.carriedOut = nil
		var failed []string

		stop.Between(func() { failed = callEach(t, stop, "look", "create") }, func() { callEach(t, provider, "SECOND") })

		if says := strings.HasSuffix(stop.String(), "cut off"); stop.CutOff() != says {
			t.Errorf("%s: CutOff() = %v, want %v", stop, stop.CutOff(), says)
		}
		got = append(got, stop.String()+": "+strings.Join(provider.carriedOut, " ")+"; failed: "+strings.Join(failed, " "))
	}

	want := []string{
		"not stopped: look create SECOND; failed: ",
		"stopped before call 1 is carried out, going on later: SECOND look create; failed: ",
		"stopped before call 2 is carried out, going on later: look SECOND create; failed: ",
		"stopped before call 1 is carried out, cut off: SECOND; failed: look create",
		"stopped before call 2 is carried out, cut off: look SECOND; failed: create",
		"stopped after call 1 is carried out, going on later: look SECOND create; failed: ",
		"stopped after call 2 is carried out, going on later: look create SECOND; failed: ",
		"stopped after call 1 is carried out, cut off: look SECOND; failed: look create",
		"stopped after call 2 is carried out, cut off: look create SECOND; failed: create",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the runs were\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestStopAtEachCall_PanicsWhenItsRunsWouldProveNothing(t *testing.T) {
	for _, tc := range []struct {
		name, says string
		sends      func(run int) []string
	}{
		{"the first instance sends no call through its Stop", "no call", func(int) []string { return nil }},
		{"the first instance finds its work done by an earlier run", "ended before call 2", func(run int) []string { return []string{"look", "create"}[:max(1, 3-run)] }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer func() {
				if said, _ := recover().(string); !strings.Contains(said, tc.says) {
					t.Errorf("the runs ended with %q, want a panic that says %q", said, tc.says)
				}
			}()
			run := 0
			for stop := range kittest.StopAtEachCall(&callRecorder{}) {
				run++
				stop.Between(func() { callEach(t, stop, tc.sends(run)...) }, func() {})
			}
		})
	}
}

func TestStopAtEachCall_LetsTheFirstInstanceEndWhenTheSecondEndsItsTest(t *testing.T) {
	provider := &callRecorder{}
	for stop := range kittest.StopAtEachCall(provider) {
		provider.carriedOut = nil
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			stop.Between(func() { callEach(t, stop, "look") }, runtime.Goexit)
		}()
		<-ended
		if want := []string{"look"}; !stop.CutOff() && !slices.Equal(provider.carriedOut, want) {
			t.Errorf("%s: the provider carried out %q, want %q once the second instance had ended", stop, provider.carriedOut, want)
		}
	}
}

func TestStopAtEachCall_CarriesOutACallWhoseDeadlinePassedWhileItsInstanceWasStoppedAndLosesItsAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := &callRecorder{}
		for stop := range kittest.StopAtEachCall(realTransport(t, provider)) {
			provider.carriedOut = nil
			var ended <-chan struct{}
			client := &http.Client{Transport: notesTheDeadline{stop, &ended}, Timeout: time.Second}
			var failed error

			stop.Between(func() {
				resp, err := client.Get("http://provider.example/create")
				if failed = err; err == nil {
					_ = resp.Body.Close()
				}
			}, func() { <-ended; synctest.Wait() })

			if !stop.CutOff() && len(provider.carriedOut) != 1 {
				t.Errorf("%s: the provider carried out %q, want the late call to reach it", stop, provider.carriedOut)
			}
			if late := strings.HasSuffix(stop.String(), "going on later"); late && !errors.Is(failed, context.DeadlineExceeded) {
				t.Errorf("%s: the call ended with error %v, want its passed deadline", stop, failed)
			}
		}
	})
}

// notesTheDeadline hands out the signal that a call's deadline has passed.
type notesTheDeadline struct {
	http.RoundTripper
	ended *<-chan struct{}
}

func (n notesTheDeadline) RoundTrip(r *http.Request) (*http.Response, error) {
	*n.ended = r.Context().Done()
	return n.RoundTripper.RoundTrip(r)
}

// realTransport reaches provider as a client reaches a server, so it sends nothing for a call that has ended.
func realTransport(t *testing.T, provider http.RoundTripper) http.RoundTripper {
	return &http.Transport{DisableKeepAlives: true, DialContext: func(context.Context, string, string) (net.Conn, error) {
		// Only after this wait has the transport seen every call that ended before it was sent.
		synctest.Wait()
		near, far := net.Pipe()
		go serveOneCall(t, far, provider)
		return near, nil
	}}
}

func serveOneCall(t *testing.T, conn net.Conn, provider http.RoundTripper) {
	defer func() { _ = conn.Close() }()
	r, err := http.ReadRequest(bufio.NewReader(conn))
	if err != nil {
		return // The transport gave the call up before it sent it.
	}
	resp, err := provider.RoundTrip(r)
	if err != nil {
		t.Errorf("the provider answered %s with the error %v", r.URL, err)
		return
	}
	_ = resp.Write(conn)
}

func TestStopAtEachCall_LetsEachRunHaveASynctestBubbleOfItsOwn(t *testing.T) {
	provider := &callRecorder{}
	for stop := range kittest.StopAtEachCall(provider) {
		provider.carriedOut = nil
		synctest.Test(t, func(t *testing.T) {
			stop.Between(func() {
				time.Sleep(time.Second)
				callEach(t, stop, "create")
			}, func() { callEach(t, provider, "SECOND") })
		})
		if !slices.Contains(provider.carriedOut, "SECOND") {
			t.Errorf("%s: the provider carried out %q, want the second instance's call among them", stop, provider.carriedOut)
		}
	}
}

// oneAtATime is a provider that carries out no call while an earlier answer is not read to its end.
type oneAtATime struct{ busy chan struct{} }

func (p oneAtATime) RoundTrip(r *http.Request) (*http.Response, error) {
	p.busy <- struct{}{}
	near, far := io.Pipe()
	go func() {
		defer func() { <-p.busy }()
		_, err := io.WriteString(far, r.URL.Path[1:])
		_ = far.CloseWithError(err)
	}()
	return &http.Response{StatusCode: http.StatusOK, Body: near, Request: r}, nil
}

func TestStopAtEachCall_LeavesAProviderThatAnswersOneCallAtATimeFreeForTheSecondInstance(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		provider := oneAtATime{busy: make(chan struct{}, 1)}
		for stop := range kittest.StopAtEachCall(provider) {
			var second []string

			stop.Between(func() { callEach(t, stop, "create") }, func() { second = callEach(t, provider, "SECOND") })

			if len(second) != 0 {
				t.Errorf("%s: the second instance's calls %q failed, want each answered", stop, second)
			}
		}
	})
}

// breaksOff is a provider whose every answer breaks off after its first bytes.
type breaksOff struct{}

func (breaksOff) RoundTrip(r *http.Request) (*http.Response, error) {
	body := io.MultiReader(strings.NewReader("cre"), iotest.ErrReader(io.ErrUnexpectedEOF))
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(body), Request: r}, nil
}

func TestStopAtEachCall_HandsAnAnswerThatBrokeOffToTheFirstInstanceAsItCame(t *testing.T) {
	for stop := range kittest.StopAtEachCall(breaksOff{}) {
		var got []byte
		var broke error

		stop.Between(func() {
			resp, err := (&http.Client{Transport: stop}).Get("https://provider.example/create")
			if err != nil {
				return // The instance was cut off.
			}
			got, broke = io.ReadAll(resp.Body)
			_ = resp.Body.Close()
		}, func() {})

		if !stop.CutOff() && (string(got) != "cre" || !errors.Is(broke, io.ErrUnexpectedEOF)) {
			t.Errorf("%s: the answer read %q, %v, want its first bytes and then the break", stop, got, broke)
		}
	}
}

// answersWithoutABody is a provider whose answers hold no body at all, which http.Client accepts.
type answersWithoutABody struct{}

func (answersWithoutABody) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusNoContent, Request: r}, nil
}

func TestStopAtEachCall_HandsOnAnAnswerWithoutABody(t *testing.T) {
	for _, c := range []struct {
		name     string
		deadline time.Duration
		want     error
	}{
		{"in time", time.Hour, nil},
		{"after the call's deadline", time.Second, context.DeadlineExceeded},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				for stop := range kittest.StopAtEachCall(answersWithoutABody{}) {
					client := &http.Client{Transport: stop, Timeout: c.deadline}
					var failed error

					stop.Between(func() {
						resp, err := client.Get("https://provider.example/create")
						if failed = err; err == nil {
							_ = resp.Body.Close()
						}
					}, func() { time.Sleep(time.Minute) })

					if late := strings.HasSuffix(stop.String(), "going on later"); late && !errors.Is(failed, c.want) {
						t.Errorf("%s: the call ended with error %v, want %v", stop, failed, c.want)
					}
				}
			})
		})
	}
}

func TestStopAtEachCall_LeavesTheCallsOutsideBetweenAlone(t *testing.T) {
	provider, runs := &callRecorder{}, 0
	for stop := range kittest.StopAtEachCall(provider) {
		runs++
		provider.carriedOut = nil
		failed := callEach(t, stop, "token")

		stop.Between(func() { failed = append(failed, callEach(t, stop, "create")...) }, func() {})
		lost := slices.Contains(failed, "create")

		failed = append(failed, callEach(t, stop, "later")...)
		if provider.carriedOut[0] != "token" || slices.Contains(failed, "token") || slices.Contains(failed, "later") != lost {
			t.Errorf("%s: the provider carried out %q and %q failed, want the token before Between answered and the later call lost only with its instance", stop, provider.carriedOut, failed)
		}
	}
	if want := 5; runs != want {
		t.Errorf("one call inside Between made %d runs, want %d, one without a stop and one in each of the four ways", runs, want)
	}
}

func TestStopAtEachCall_SaysSoWhenARunNeverCallsBetween(t *testing.T) {
	defer func() {
		if said, _ := recover().(string); !strings.Contains(said, "never called Between") {
			t.Errorf("a run without Between ended with %q, want a panic that says so", said)
		}
	}()
	for stop := range kittest.StopAtEachCall(&callRecorder{}) {
		callEach(t, stop, "look")
	}
}

func TestStop_PanicsWithTheReasonAtItsSecondBetween(t *testing.T) {
	provider := &callRecorder{}
	for stop := range kittest.StopAtEachCall(provider) {
		stop.Between(func() { callEach(t, stop, "look") }, func() {})
		defer func() {
			if said, _ := recover().(string); !strings.Contains(said, "one Between") {
				t.Errorf("a second Between on one Stop ended with %q, want a panic naming the limit of one Between", said)
			}
		}()
		stop.Between(func() {}, func() {})
	}
}

// closeNoter is a request body that notes when it is closed.
type closeNoter struct {
	io.Reader
	closed bool
}

func (b *closeNoter) Close() error {
	b.closed = true
	return nil
}

func TestStop_NeverSendsACallThatHadEndedBeforeItWasMade(t *testing.T) {
	ended, end := context.WithCancel(t.Context())
	end()
	provider, runs := &callRecorder{}, 0
	for stop := range kittest.StopAtEachCall(provider) {
		runs++
		provider.carriedOut = nil
		body := &closeNoter{Reader: strings.NewReader("a")}

		stop.Between(func() {
			callEach(t, stop, "create")
			r, err := http.NewRequestWithContext(ended, http.MethodPost, "https://provider.example/undo", body)
			if err != nil {
				t.Error(err)
				return
			}
			if resp, err := stop.RoundTrip(r); err == nil {
				_ = resp.Body.Close()
				t.Errorf("%s: a call that had ended was answered, want an error", stop)
			}
		}, func() {})

		if slices.Contains(provider.carriedOut, "undo") || !body.closed {
			t.Errorf("%s: the provider carried out %q, body closed %v, want the ended call kept from it and its body closed", stop, provider.carriedOut, body.closed)
		}
	}
	if want := 5; runs != want {
		t.Errorf("%d runs, want %d, since only the call that was sent is one to stop at", runs, want)
	}
}

func TestStop_ClosesTheBodyOfACallItDoesNotCarryOut(t *testing.T) {
	provider := &callRecorder{}
	for stop := range kittest.StopAtEachCall(provider) {
		provider.carriedOut = nil
		bodies := []*closeNoter{{Reader: strings.NewReader("a")}, {Reader: strings.NewReader("b")}}
		stop.Between(func() {
			for _, body := range bodies {
				r, err := http.NewRequest(http.MethodPost, "https://provider.example/create", body)
				if err != nil {
					t.Error(err)
					return
				}
				if resp, err := stop.RoundTrip(r); err == nil {
					_ = resp.Body.Close()
				}
			}
		}, func() {})
		for i := len(provider.carriedOut); i < len(bodies); i++ {
			if !bodies[i].closed {
				t.Errorf("%s: the body of call %d stayed open, want it closed, since no provider read it", stop, i+1)
			}
		}
	}
}
