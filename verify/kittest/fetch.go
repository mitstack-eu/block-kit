package kittest

import (
	"bytes"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// The routes a copy's sender calls on the platform, and the line it writes when it stands aside.
const (
	agentEnrolPath   = "/v1/agent/enrol"
	agentFetchPath   = "/v1/agent/fetch"
	agentSendPath    = "/v1/agent/send"
	senderStandsDown = "sender: no enrolment"
)

// FetchingProcess says how AssertFetchesJobsOnlyOnceEnrolled runs a block's own main and what call, signed by Signer, it makes to /hook.
type FetchingProcess struct {
	ListenSetting string
	Env           []string
	Signer        *Signer
	Operation     string
	Body          []byte
}

// AssertFetchesJobsOnlyOnceEnrolled runs the block's main with no enrolment, where it must answer the call on /hook, stand its
// sender aside and send nothing to the platform's agent routes, then with an enrolment code, where it must enrol, fetch the same
// call as a job and send back the answer /hook gave. It returns that answer, for a test to compare with its handler's own.
func AssertFetchesJobsOnlyOnceEnrolled(tb testing.TB, p FetchingProcess) (int, []byte) {
	tb.Helper()
	if os.Getenv(runMainSetting) == runMainValue {
		tb.Fatal("the check runs inside the block's process it started; call kittest.RunMainWhenAsked(main) first in TestMain")
	}
	if p.ListenSetting == "" || p.Signer == nil {
		tb.Fatal("FetchingProcess needs ListenSetting, the setting main reads its listen address from, and Signer, the key that signs the call and the job")
	}
	status, answer, answered := answersUnenrolled(tb, p)
	if answered {
		fetchesEnrolled(tb, p, status, answer)
	}
	return status, answer
}

func answersUnenrolled(tb testing.TB, p FetchingProcess) (int, []byte, bool) {
	tb.Helper()
	platform := startAgentPlatform(nil)
	defer platform.srv.Close()
	process, base, started := startFetchingMain(tb, p, platform, "")
	if !started {
		return 0, nil, false
	}
	defer process.stop()
	status, answer, answered := callHook(tb, base, p)
	if !process.output.await(senderStandsDown, mainListenLimit) {
		tb.Errorf("the block's main with no enrolment did not write %q within %s, so it starts no sender beside its server; it wrote: %s",
			senderStandsDown, mainListenLimit, process.output)
	}
	if reached := platform.requests(); len(reached) > 0 {
		tb.Errorf("the block's main with no enrolment called the platform's agent routes %v; want none", reached)
	}
	return status, answer, answered
}

func fetchesEnrolled(tb testing.TB, p FetchingProcess, status int, answer []byte) {
	tb.Helper()
	job, err := json.Marshal(map[string]any{"job": "kittest-job", "claim": 1, "operation": p.Operation, "body": p.Body,
		"keyId": p.Signer.Kid, "signature": p.Signer.SignBody(p.Body)})
	if err != nil {
		tb.Errorf("encoding the job: %v", err)
		return
	}
	platform := startAgentPlatform(job)
	defer platform.srv.Close()
	process, _, started := startFetchingMain(tb, p, platform, "kittest-enrolment-code")
	if !started {
		return
	}
	defer process.stop()
	var result agentResult
	select {
	case result = <-platform.results:
	case <-time.After(mainListenLimit):
		tb.Errorf("the block's main given an enrolment code sent no job result within %s; the agent routes it called: %v. It wrote: %s",
			mainListenLimit, platform.requests(), process.output)
		return
	}
	if reached := platform.requests(); len(reached) < 2 || !slices.Equal(reached[:2], []string{agentEnrolPath, agentFetchPath}) {
		tb.Errorf("the block's main given an enrolment code called the agent routes %v; want it to enrol and then fetch", reached)
	}
	if result.Status != status || !sameAnswer(result.Body, answer) {
		tb.Errorf("the job's result was %d %s; want the answer /hook gave the same call, %d %s", result.Status, result.Body, status, answer)
	}
}

// startFetchingMain starts main pointed at platform, trusting its certificate, with code as its enrolment code.
func startFetchingMain(tb testing.TB, p FetchingProcess, platform *agentPlatform, code string) (mainProcess, string, bool) {
	tb.Helper()
	dir, err := os.MkdirTemp("", "kittest-fetch-")
	if err != nil {
		tb.Errorf("making a directory for the copy's key: %v", err)
		return mainProcess{}, "", false
	}
	certificate := filepath.Join(dir, "platform.pem")
	certificatePEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: platform.srv.Certificate().Raw})
	addr, err := freeLoopbackAddress()
	if err == nil {
		err = os.WriteFile(certificate, certificatePEM, tokenFileMode)
	}
	var process mainProcess
	if err == nil {
		process, err = startMain(addr, append(slices.Clone(p.Env), p.ListenSetting+"="+addr, runMainSetting+"="+runMainValue,
			"MITSTACK_API_ORIGIN="+platform.srv.URL, "SSL_CERT_FILE="+certificate,
			"MITSTACK_SENDER_KEY_FILE="+filepath.Join(dir, "sender-key.json"), "MITSTACK_ENROLMENT_CODE="+code))
	}
	if err != nil {
		_ = os.RemoveAll(dir)
		tb.Error(err)
		return mainProcess{}, "", false
	}
	stop := process.stop
	process.stop = func() { stop(); _ = os.RemoveAll(dir) }
	return process, "http://" + addr, true
}

func callHook(tb testing.TB, base string, p FetchingProcess) (int, []byte, bool) {
	tb.Helper()
	req, err := http.NewRequest(http.MethodPost, base+"/hook", bytes.NewReader(p.Body))
	if err != nil {
		tb.Errorf("building the call to /hook: %v", err)
		return 0, nil, false
	}
	req.Header.Set("X-Mitstack-Key-Id", p.Signer.Kid)
	req.Header.Set("X-Mitstack-Signature-Ed25519", p.Signer.SignBody(p.Body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		tb.Errorf("calling the block's main on /hook: %v", err)
		return 0, nil, false
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(resp.Body)
	if err != nil {
		tb.Errorf("reading the answer of the block's main: %v", err)
		return 0, nil, false
	}
	return resp.StatusCode, answer, true
}

// sameAnswer compares two answers as JSON, so a field order the encoder picks differently still matches.
func sameAnswer(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return true
	}
	var left, right any
	return json.Unmarshal(a, &left) == nil && json.Unmarshal(b, &right) == nil && reflect.DeepEqual(left, right)
}

// agentPlatform stands in for the platform's agent routes: it enrols any code, hands its one job out once, holds each later
// fetch until the copy goes, and records the path of every request.
type agentPlatform struct {
	srv     *httptest.Server
	mu      sync.Mutex
	job     []byte
	paths   []string
	results chan agentResult
}

type agentResult struct {
	Kind   string `json:"kind"`
	Status int    `json:"status"`
	Body   []byte `json:"body"`
}

func startAgentPlatform(job []byte) *agentPlatform {
	p := &agentPlatform{job: job, results: make(chan agentResult, 1)}
	p.srv = httptest.NewTLSServer(http.HandlerFunc(p.serve))
	return p
}

func (p *agentPlatform) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	p.paths = append(p.paths, r.URL.Path)
	job := p.job
	if r.URL.Path == agentFetchPath {
		p.job = nil
	}
	p.mu.Unlock()
	switch r.URL.Path {
	case agentEnrolPath:
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"enrolmentId":"kittest-enrolment"}`))
	case agentFetchPath:
		if job == nil {
			<-r.Context().Done()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(job)
	case agentSendPath:
		var msg agentResult
		if json.Unmarshal(raw, &msg) == nil && msg.Kind == "result" {
			select {
			case p.results <- msg:
			default:
			}
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		http.NotFound(w, r)
	}
}

func (p *agentPlatform) requests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.paths)
}

// await reports whether main's output holds text within limit, waking on each write.
func (o *namedOutput) await(text string, limit time.Duration) bool {
	deadline := time.NewTimer(limit)
	defer deadline.Stop()
	for !strings.Contains(o.raw(), text) {
		select {
		case <-o.wrote:
		case <-deadline.C:
			return false
		}
	}
	return true
}
