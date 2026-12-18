package kittest

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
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

	"github.com/mitstack-eu/block-kit/helpers/sender"
)

// senderStandsDown must stay a prefix of the line helpers/sender logs when it has no enrolment.
const (
	agentEnrolPath     = "/v1/agent/enrol"
	agentFetchPath     = "/v1/agent/fetch"
	agentSendPath      = "/v1/agent/send"
	senderStandsDown   = "sender: no enrolment"
	agentEnrolmentCode = "kittest-enrolment-code"
	agentClusterToken  = "kittest-cluster-token"
	agentJob           = "kittest-job"
	agentClaim         = 1
)

// enrolment is what a run gives the block's main to enrol by: a code, or its cluster's token with no code.
type enrolment struct {
	given, code, token string
}

var (
	byCode  = enrolment{given: "given an enrolment code", code: agentEnrolmentCode}
	byToken = enrolment{given: "given its cluster's token", token: agentClusterToken}
)

// FetchingProcess says how AssertFetchesJobsOnlyOnceEnrolled runs a block's own main and what call, signed by Signer, it makes to /hook.
type FetchingProcess struct {
	ListenSetting string
	Env           []string
	Signer        *Signer
	Operation     string
	Body          []byte
}

// AssertFetchesJobsOnlyOnceEnrolled fails a block whose main, with no enrolment, calls the agent routes or starts no sender, or, given an enrolment code or else its cluster's token, does not fetch the call as a job and send back the answer /hook gave, and returns that answer for a test to compare with its handler's own.
func AssertFetchesJobsOnlyOnceEnrolled(tb testing.TB, p FetchingProcess) (int, []byte) {
	tb.Helper()
	if os.Getenv(runMainSetting) == runMainValue {
		tb.Fatal("the check runs inside the block's process it started; call kittest.RunMainWhenAsked(main) first in TestMain")
	}
	if p.ListenSetting == "" || p.Signer == nil {
		tb.Fatal("FetchingProcess needs ListenSetting, the setting main reads its listen address from, and Signer, the key that signs the call and the job")
	}
	status, answer, answered := answersUnenrolled(tb, p)
	if answered && (status == http.StatusUnauthorized || status == http.StatusForbidden) {
		tb.Errorf("/hook answered %d to the call Signer signed, so main does not trust Signer and the check proves nothing; give main Signer's key set through Env", status)
		return status, answer
	}
	if answered {
		if fetchesEnrolled(tb, p, byCode, status, answer) {
			fetchesEnrolled(tb, p, byToken, status, answer)
		}
	}
	return status, answer
}

func answersUnenrolled(tb testing.TB, p FetchingProcess) (int, []byte, bool) {
	tb.Helper()
	platform := startAgentPlatform(nil, enrolment{})
	defer platform.srv.Close()
	process, base, started := startFetchingMain(tb, p, platform, enrolment{})
	if !started {
		return 0, nil, false
	}
	status, answer, answered := callHook(tb, base, p)
	if !process.output.await(senderStandsDown, mainListenLimit) {
		tb.Errorf("the block's main with no enrolment did not write %q within %s, so it starts no sender beside its server; it wrote: %s",
			senderStandsDown, mainListenLimit, process.output)
	}
	process.stop()
	if opened := platform.connectionCount(); opened > 0 {
		tb.Errorf("the block's main with no enrolment opened %d connection(s) to the platform's agent routes, reaching %v; want none", opened, platform.requests())
	}
	return status, answer, answered
}

// fetchesEnrolled reports whether the block's main, given e, enrolled, fetched the call as a job and sent back the answer /hook gave.
func fetchesEnrolled(tb testing.TB, p FetchingProcess, e enrolment, status int, answer []byte) bool {
	tb.Helper()
	job, err := json.Marshal(map[string]any{"job": agentJob, "claim": agentClaim, "operation": p.Operation, "body": p.Body,
		"keyId": p.Signer.Kid, "signature": p.Signer.SignBody(p.Body)})
	if err != nil {
		tb.Errorf("encoding the job: %v", err)
		return false
	}
	platform := startAgentPlatform(job, e)
	defer platform.srv.Close()
	process, _, started := startFetchingMain(tb, p, platform, e)
	if !started {
		return false
	}
	var result agentResult
	select {
	case result = <-platform.results:
	case <-time.After(mainListenLimit):
		tb.Errorf("the block's main %s sent no job result within %s; the agent routes it called: %v, refusing %v. It wrote: %s",
			e.given, mainListenLimit, platform.requests(), platform.refusals(), process.output)
		process.stop()
		return false
	}
	process.stop()
	var wrong []string
	if reached := platform.requests(); len(reached) < 2 || !slices.Equal(reached[:2], []string{agentEnrolPath, agentFetchPath}) {
		wrong = append(wrong, fmt.Sprintf("the block's main %s called the agent routes %v; want it to enrol and then fetch", e.given, reached))
	}
	if refused := platform.refusals(); len(refused) > 0 {
		wrong = append(wrong, "the stand-in platform refused what the block's main sent: "+strings.Join(refused, "; "))
	}
	if result.Job != agentJob || result.Claim != agentClaim {
		wrong = append(wrong, fmt.Sprintf("the job's result named job %q claim %d; want job %q claim %d", result.Job, result.Claim, agentJob, agentClaim))
	}
	if result.Status != status || !sameAnswer(result.Body, answer) {
		wrong = append(wrong, fmt.Sprintf("the job's result was %d %s; want the answer /hook gave the same call, %d %s", result.Status, result.Body, status, answer))
	}
	for _, w := range wrong {
		tb.Error(w)
	}
	return len(wrong) == 0
}

func startFetchingMain(tb testing.TB, p FetchingProcess, platform *agentPlatform, e enrolment) (mainProcess, string, bool) {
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
	env := append(slices.Clone(p.Env), p.ListenSetting+"="+addr, runMainSetting+"="+runMainValue,
		sender.OriginSetting+"="+platform.srv.URL, "SSL_CERT_FILE="+certificate,
		sender.KeyFileSetting+"="+filepath.Join(dir, "sender-key.json"), sender.EnrolmentCodeSetting+"="+e.code)
	if token := filepath.Join(dir, "platform-token"); err == nil && e.token != "" {
		err = os.WriteFile(token, []byte(e.token), tokenFileMode)
		env = append(env, sender.TokenFileSetting+"="+token)
	}
	var process mainProcess
	if err == nil {
		process, err = startMain(addr, env)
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
	ctx, cancel := context.WithTimeout(context.Background(), mainListenLimit)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, base+"/hook", bytes.NewReader(p.Body))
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

// agentPlatform stands in for the platform's agent routes and leaves the token's signature to the sender's own tests.
type agentPlatform struct {
	srv         *httptest.Server
	enrolment   enrolment
	mu          sync.Mutex
	job         []byte
	paths       []string
	connections int
	refused     []string
	results     chan agentResult
}

type agentResult struct {
	Job    string `json:"job"`
	Claim  int    `json:"claim"`
	Kind   string `json:"kind"`
	Status int    `json:"status"`
	Body   []byte `json:"body"`
}

func startAgentPlatform(job []byte, e enrolment) *agentPlatform {
	p := &agentPlatform{job: job, enrolment: e, results: make(chan agentResult, 1)}
	p.srv = httptest.NewUnstartedServer(http.HandlerFunc(p.serve))
	p.srv.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			p.mu.Lock()
			p.connections++
			p.mu.Unlock()
		}
	}
	p.srv.StartTLS()
	return p
}

func (p *agentPlatform) serve(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.paths = append(p.paths, r.URL.Path)
	p.mu.Unlock()
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		p.refuse("a %s body it could not read: %v", r.URL.Path, err)
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if r.URL.Path != agentEnrolPath && !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		p.refuse("%s with no bearer token", r.URL.Path)
	}
	switch r.URL.Path {
	case agentEnrolPath:
		p.checkEnrolment(raw)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"enrolmentId":"kittest-enrolment"}`))
	case agentFetchPath:
		p.mu.Lock()
		job := p.job
		p.job = nil
		p.mu.Unlock()
		if job == nil {
			<-r.Context().Done()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(job)
	case agentSendPath:
		var msg agentResult
		if json.Unmarshal(raw, &msg) != nil {
			p.refuse("a message it could not read: %q", raw)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if msg.Kind == "result" {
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

// checkEnrolment refuses an enrolment that does not carry what the copy was given, or that offers its cluster's token without naming the release the platform admits it for.
func (p *agentPlatform) checkEnrolment(raw []byte) {
	var enrol struct {
		Code    string `json:"code"`
		Token   string `json:"serviceAccountToken"`
		BlockID string `json:"blockId"`
		Version string `json:"version"`
	}
	decoded := json.Unmarshal(raw, &enrol) == nil
	switch {
	case !decoded || enrol.Code != p.enrolment.code:
		p.refuse("an enrolment code %q, where the copy was given %q", enrol.Code, p.enrolment.code)
	case p.enrolment.token != "" && (enrol.Token != p.enrolment.token || enrol.BlockID == "" || enrol.Version == ""):
		p.refuse("a token enrolment carrying the cluster's token %t and naming block %q version %q; want the token from %s and the release the block serves",
			enrol.Token == p.enrolment.token, enrol.BlockID, enrol.Version, sender.TokenFileSetting)
	}
}

func (p *agentPlatform) refuse(format string, args ...any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.refused = append(p.refused, fmt.Sprintf(format, args...))
}

func (p *agentPlatform) requests() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.paths)
}

func (p *agentPlatform) refusals() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.refused)
}

func (p *agentPlatform) connectionCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.connections
}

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
