package kittest_test

// The egress recorder notes each tunnel a block's tests open and answers it as the host it names, CheckReaches holds those hosts against spec.reaches, and AssertCallsOutThroughTheGuard runs a block's main to see where its calls go.

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const reachingManifest = `apiVersion: mitstack/v1beta
type: block
metadata:
  id: example
  name: Example
spec:
  version: 1.0.0
  resources: [example.thing]
  lifecycle:
    endpoint: https://example.com/hook
    operations: [subscribe, unsubscribe]
    contract: kit/v1
  reaches:
    - api.example.com
    - "{bucket}.s3.example.com"
`

func startRecorder(t *testing.T, answer func(target string) (string, error)) *kittest.EgressRecorder {
	t.Helper()
	recorder, err := kittest.StartEgressRecorder(answer)
	if err != nil {
		t.Fatalf("StartEgressRecorder = %v; want a recorder", err)
	}
	t.Cleanup(func() { _ = recorder.Close() })
	return recorder
}

// clientThrough names the recorder as the client's proxy itself, since the test process read HTTPS_PROXY before the recorder started.
func clientThrough(t *testing.T, recorder *kittest.EgressRecorder, proxyAuthorization string) *http.Client {
	t.Helper()
	proxy, err := url.Parse(recorder.ProxyURL())
	if err != nil {
		t.Fatalf("parsing ProxyURL() %q: %v", recorder.ProxyURL(), err)
	}
	transport := kittest.EgressTransport()
	transport.Proxy = http.ProxyURL(proxy)
	transport.ProxyConnectHeader = http.Header{"Proxy-Authorization": {proxyAuthorization}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

func get(client *http.Client, target string) (string, error) {
	resp, err := client.Get(target)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func callThrough(t *testing.T, recorder *kittest.EgressRecorder, target, proxyAuthorization string) (string, error) {
	t.Helper()
	return get(clientThrough(t, recorder, proxyAuthorization), target)
}

func answeringWith(t *testing.T, body string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) }))
	t.Cleanup(srv.Close)
	return srv
}

func TestEgressRecorder_AsksWhoAnswersAgainForEachRequestOverAKeptTunnel(t *testing.T) {
	var answering atomic.Pointer[httptest.Server]
	answering.Store(answeringWith(t, "first"))
	recorder := startRecorder(t, func(string) (string, error) { return answering.Load().Listener.Addr().String(), nil })
	client := clientThrough(t, recorder, "")

	before, errBefore := get(client, "https://api.example.com/")
	answering.Store(answeringWith(t, "second"))
	after, errAfter := get(client, "https://api.example.com/")

	if errBefore != nil || errAfter != nil || before != "first" || after != "second" {
		t.Errorf("two GETs around a swap of the answering server = %q, %v then %q, %v; want first then second", before, errBefore, after, errAfter)
	}
	if got := len(recorder.Tunnels()); got != 1 {
		t.Errorf("the two GETs opened %d tunnels; want them both over one kept tunnel", got)
	}
}

func TestEgressRecorder_AnswersEachTunnelAsTheHostItNamesAndRecordsIt(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "answered "+r.Host+r.URL.Path)
	}))
	t.Cleanup(upstream.Close)
	recorder := startRecorder(t, func(string) (string, error) { return upstream.Listener.Addr().String(), nil })

	body, err := callThrough(t, recorder, "https://api.example.com/v1/zones", "")

	if err != nil || body != "answered api.example.com/v1/zones" {
		t.Fatalf("GET https://api.example.com/v1/zones through the recorder = %q, %v; want the upstream's answer", body, err)
	}
	if got, want := recorder.Tunnels(), []kittest.EgressTunnel{{Target: "api.example.com:443"}}; !slices.Equal(got, want) {
		t.Errorf("Tunnels() = %+v; want %+v", got, want)
	}
}

func TestEgressRecorder_RecordsATunnelItCannotAnswerWithTheAuthorizationItCarried(t *testing.T) {
	cases := []struct {
		name   string
		answer func(target string) (string, error)
	}{
		{"a recorder that answers no tunnel", nil},
		{"an answer naming an address nothing listens on", func(string) (string, error) { return closedAddress(t), nil }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			recorder := startRecorder(t, tc.answer)

			_, err := callThrough(t, recorder, "https://api.example.com/", "Bearer kittest")

			if err == nil {
				t.Fatal("GET https://api.example.com/ through the recorder succeeded; want the tunnel refused")
			}
			want := []kittest.EgressTunnel{{Target: "api.example.com:443", ProxyAuthorization: "Bearer kittest"}}
			if got := recorder.Tunnels(); !slices.Equal(got, want) {
				t.Errorf("Tunnels() = %+v; want %+v", got, want)
			}
		})
	}
}

func closedAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listening on a loopback port: %v", err)
	}
	addr := listener.Addr().String()
	_ = listener.Close()
	return addr
}

func TestCheckReaches_NamesEachHostNoEntryAdmitsAndEachEntryNoHostFills(t *testing.T) {
	cases := []struct {
		name    string
		targets []string
		want    kittest.ReachesCheck
	}{
		{"every host listed and every entry reached",
			[]string{"api.example.com:443", "photos.s3.example.com:443"}, kittest.ReachesCheck{}},
		{"a host the manifest lacks",
			[]string{"api.example.com:443", "photos.s3.example.com:443", "api.example.net:443"},
			kittest.ReachesCheck{Unlisted: []string{"api.example.net:443"}}},
		{"a listed host on a port its entry does not name",
			[]string{"api.example.com:8443", "photos.s3.example.com:443"},
			kittest.ReachesCheck{Unlisted: []string{"api.example.com:8443"}, Unreached: []string{"api.example.com"}}},
		{"an entry no host fills",
			[]string{"api.example.com:443"}, kittest.ReachesCheck{Unreached: []string{"{bucket}.s3.example.com"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := kittest.CheckReaches([]byte(reachingManifest), tc.targets)

			if err != nil {
				t.Fatalf("CheckReaches(%v) = %v; want a check", tc.targets, err)
			}
			if !slices.Equal(got.Unlisted, tc.want.Unlisted) || !slices.Equal(got.Unreached, tc.want.Unreached) {
				t.Errorf("CheckReaches(%v) = %+v; want %+v", tc.targets, got, tc.want)
			}
		})
	}
}

func TestCheckReaches_RefusesAManifestItCannotParse(t *testing.T) {
	_, err := kittest.CheckReaches([]byte("apiVersion: mitstack/v1beta\nreaches: ["), []string{"api.example.com:443"})

	if err == nil {
		t.Error("CheckReaches(a broken manifest) = nil error; want the parse error")
	}
}

func fakeOperator(env ...string) kittest.OperatorProcess {
	return kittest.OperatorProcess{
		ListenSetting: kittest.FakeOperatorListenSetting,
		Manifest:      []byte(reachingManifest),
		Env:           env,
		CallOut: func(tb testing.TB, base string) {
			tb.Helper()
			resp, err := http.Get(base + "/")
			if err != nil {
				tb.Fatalf("GET %s/ = %v; want the fake operator to answer", base, err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusNoContent {
				tb.Errorf("GET %s/ answered %d; want 204 from the fake operator", base, resp.StatusCode)
			}
		},
	}
}

func TestAssertCallsOutThroughTheGuard_FailsAMainThatNeverWritesTheAddressItListensOn(t *testing.T) {
	t.Parallel()
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorNamesNoAddressSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "did not write the address") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main that listens without writing its address failed %v, logging %q; want it failed saying main did not write the address", rec.failed, logged)
	}
}

func TestAssertCallsOutThroughTheGuard_FailsAMainThatLooksUpAHostItself(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorAlsoDialsItselfSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "looked up") || !strings.Contains(logged, "api.example.com") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main that also dials past every proxy failed %v, logging %q; want it failed naming the host main looked up", rec.failed, logged)
	}
}

func TestAssertCallsOutThroughTheGuard_SaysItCannotSeeACallToAnAddressLiteral(t *testing.T) {
	var reached atomic.Int32
	pastEveryProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		reached.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(pastEveryProxy.Close)

	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorAlsoCallsAddressSetting+"="+pastEveryProxy.URL))
	})

	logged := strings.Join(rec.logs, "\n")
	if reached.Load() == 0 {
		t.Fatalf("the fake main's call to %s never arrived, so this test shows nothing about what the check misses", pastEveryProxy.URL)
	}
	if !strings.Contains(logged, "cannot see a call main dials to an address literal") || !strings.Contains(logged, "a resolver of its own") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main that calls an address literal past every proxy logged %q; want it to say it cannot see such a call or a lookup through a resolver of main's own", logged)
	}
}

func TestAssertCallsOutThroughTheGuard_FailsAMainWhoseInitializerReadsTheProxySettingFirst(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorReadsProxyEarlySetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "no call out reached the guard") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main whose package initializer read the proxy setting before egressforward.Start failed %v, logging %q; want it failed, no call having reached the guard", rec.failed, logged)
	}
}

func TestAssertCallsOutThroughTheGuard_FailsAMainThatLogsTheGuardsToken(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorLogsTokenSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "main's output carries the egress guard's token") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main that logs the guard's token failed %v, logging %q; want it failed naming the token", rec.failed, logged)
	}
	if strings.Contains(logged, kittest.EgressTestToken) {
		t.Errorf("AssertCallsOutThroughTheGuard printed the guard's token in %q; want main's output printed with the token held back", logged)
	}
}

func TestAssertCallsOutThroughTheGuard_HoldsBackTheTokenWhenMainFailsToStart(t *testing.T) {
	for _, tc := range []struct {
		name, setting, want string
	}{
		{"main exits before it listens", kittest.FakeOperatorExitsAtStartSetting, "ended before it wrote the address"},
		{"main never writes its address", kittest.FakeOperatorNamesNoAddressSetting, "did not write the address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := runAndCollect(func(tb testing.TB) {
				kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorLogsTokenAtStartSetting+"=1", tc.setting+"=1"))
			})

			logged := strings.Join(rec.logs, "\n")
			if !rec.failed || !strings.Contains(logged, tc.want) || !strings.Contains(logged, "starting with token") {
				t.Errorf("AssertCallsOutThroughTheGuard when %s failed %v, logging %q; want it failed saying it %s, with main's output", tc.name, rec.failed, logged, tc.want)
			}
			if strings.Contains(logged, kittest.EgressTestToken) {
				t.Errorf("AssertCallsOutThroughTheGuard when %s printed the guard's token in %q; want main's output printed with the token held back", tc.name, logged)
			}
		})
	}
}

func TestAssertCallsOutThroughTheGuard_FailsACallToAHostSpecReachesLacks(t *testing.T) {
	process := fakeOperator()
	process.Manifest = []byte(strings.Replace(reachingManifest, "- api.example.com", "- api.example.net", 1))

	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, process)
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "spec.reaches") || !strings.Contains(logged, "api.example.com:443") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main calling a host its manifest lacks failed %v, logging %q; want it failed naming the host and spec.reaches", rec.failed, logged)
	}
}

func TestAssertCallsOutThroughTheGuard_RefusesAProcessWithNoManifest(t *testing.T) {
	process := fakeOperator()
	process.Manifest = nil

	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, process)
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "Manifest") {
		t.Errorf("AssertCallsOutThroughTheGuard with no manifest failed %v, logging %q; want it refused naming the missing Manifest", rec.failed, logged)
	}
}

func TestAssertCallsOutThroughTheGuard_PassesAMainThatStartsTheForwarderFirst(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator())
	})

	if rec.failed {
		t.Errorf("AssertCallsOutThroughTheGuard failed a main that starts the forwarder first: %s", strings.Join(rec.logs, "\n"))
	}
}

func TestAssertCallsOutThroughTheGuard_RefusesToRunInsideTheProcessItStarted(t *testing.T) {
	t.Setenv(kittest.RunMainSetting, kittest.RunMainValue)

	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator())
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "RunMainWhenAsked") {
		t.Errorf("AssertCallsOutThroughTheGuard inside the process it started failed %v, logging %q; want it refused naming RunMainWhenAsked, so a TestMain without it starts no further process", rec.failed, logged)
	}
}

func TestAssertCallsOutThroughTheGuard_RefusesAProcessMissingItsListenSettingOrCallOut(t *testing.T) {
	noListen := fakeOperator()
	noListen.ListenSetting = ""
	noCallOut := fakeOperator()
	noCallOut.CallOut = nil
	for _, tc := range []struct {
		name    string
		process kittest.OperatorProcess
		want    string
	}{
		{"no listen setting", noListen, "ListenSetting"},
		{"no call out", noCallOut, "CallOut"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := runAndCollect(func(tb testing.TB) {
				kittest.AssertCallsOutThroughTheGuard(tb, tc.process)
			})

			logged := strings.Join(rec.logs, "\n")
			if !rec.failed || !strings.Contains(logged, tc.want) {
				t.Errorf("AssertCallsOutThroughTheGuard with %s failed %v, logging %q; want it refused naming %s", tc.name, rec.failed, logged, tc.want)
			}
		})
	}
}

func TestAssertCallsOutThroughTheGuard_FailsAMainThatCallsOutDirectly(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertCallsOutThroughTheGuard(tb, fakeOperator(kittest.FakeOperatorSkipsForwarderSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "with a guard named") || !strings.Contains(logged, "api.example.com:443") {
		t.Errorf("AssertCallsOutThroughTheGuard on a main that never starts the forwarder failed %v, logging %q; want it failed naming the guarded case and the host", rec.failed, logged)
	}
}
