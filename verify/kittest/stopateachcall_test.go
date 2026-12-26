package kittest_test

import (
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"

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

func TestStopAtEachCall_LetsTheSecondInstanceWorkWhileTheFirstIsStoppedAtEachOfItsCallsInEachWay(t *testing.T) {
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
		"stopped before call 1 is carried out, going on later: SECOND look create; failed: ",
		"stopped before call 2 is carried out, going on later: look SECOND create; failed: ",
		"stopped before call 3 is carried out, going on later: look create SECOND; failed: ",
		"stopped before call 1 is carried out, cut off: SECOND; failed: look create",
		"stopped before call 2 is carried out, cut off: look SECOND; failed: create",
		"stopped before call 3 is carried out, cut off: look create SECOND; failed: ",
		"stopped after call 1 is carried out, going on later: look SECOND create; failed: ",
		"stopped after call 2 is carried out, going on later: look create SECOND; failed: ",
		"stopped after call 3 is carried out, going on later: look create SECOND; failed: ",
		"stopped after call 1 is carried out, cut off: look SECOND; failed: look create",
		"stopped after call 2 is carried out, cut off: look create SECOND; failed: create",
		"stopped after call 3 is carried out, cut off: look create SECOND; failed: ",
	}
	if !slices.Equal(got, want) {
		t.Errorf("the runs were\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestStopAtEachCall_PanicsWhenTheFirstInstanceSendsNoCallThroughIt(t *testing.T) {
	provider := &callRecorder{}
	defer func() {
		if said, _ := recover().(string); !strings.Contains(said, "no call") {
			t.Errorf("a first instance that kept its own transport ended with %q, want a panic saying it sent no call", said)
		}
	}()
	for stop := range kittest.StopAtEachCall(provider) {
		stop.Between(func() { callEach(t, provider, "look") }, func() {})
	}
}

func TestStopAtEachCall_LetsTheFirstInstanceEndWhenTheSecondEndsItsTest(t *testing.T) {
	provider := &callRecorder{}
	for stop := range kittest.StopAtEachCall(provider) {
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			stop.Between(func() { callEach(t, stop, "look") }, runtime.Goexit)
		}()
		<-ended
		break
	}
	if want := []string{"look"}; !slices.Equal(provider.carriedOut, want) {
		t.Errorf("the provider carried out %q, want %q once the second instance had ended", provider.carriedOut, want)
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
	if want := 8; runs != want {
		t.Errorf("one call inside Between made %d runs, want %d, two in each of the four ways", runs, want)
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
