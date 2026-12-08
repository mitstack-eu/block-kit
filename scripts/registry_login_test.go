package scripts_test

// registry-login.sh logs a run in to a registry through OpenBao with the run's GitHub identity, hands Docker the robot's secret on stdin alone, and revokes the run's OpenBao token at logout or when the login fails.

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	loginScript      = "registry-login/registry-login.sh"
	loginRegistry    = "registry.example.test"
	loginRepoID      = "4242"
	loginRole        = "github-" + loginRepoID
	idRequestToken   = "id-request-token-0b5e"
	idToken          = "github-identity-token-of-repository-4242"
	openbaoToken     = "s.openbao-run-token-7d1c"
	robotName        = "robot$proof+vault-" + loginRole + "-1"
	robotSecret      = "robot-secret-91fa3c"
	refusedLoginBody = `{"errors":["claim \"repository_id\" does not match any associated bound claim values"]}`
	deniedBody       = `{"errors":["permission denied"]}`
	loginTimeout     = "2"
	// timeoutCeiling leaves room for bash and curl to start, well under a hang that ignores the bound.
	timeoutCeiling = 10 * time.Second
)

const stubLoginDocker = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/docker-calls"
[ "$1" != push ] || exit 1
[ "$1" != login ] || { cat > "$STUB_LOG/docker-login-stdin"; exit "${STUB_DOCKER_LOGIN_EXIT:-0}"; }
`

type baoRecord struct {
	audiences, reads, revoked []string
	logins                    []map[string]string
	requests                  int
}

type fakeOpenBao struct {
	url, caFile string
	fail        string // the call OpenBao refuses, "login", "read", "revoke", "revoke-error" or "revoke-error-once", or "hang" for an OpenBao that never answers
	errored     bool
	release     chan struct{}
	mu          sync.Mutex
	rec         baoRecord
}

func newFakeOpenBao(t *testing.T, fail string) *fakeOpenBao {
	t.Helper()
	f := &fakeOpenBao{fail: fail, release: make(chan struct{})}
	srv := httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(f.release) })
	f.url, f.caFile = srv.URL, filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(f.caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeOpenBao) seen() baoRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rec
}

func (f *fakeOpenBao) serve(w http.ResponseWriter, r *http.Request) {
	if f.fail == "hang" && r.URL.Path != "/idtoken" {
		// The body is drained first, since the server notices a closed connection only once it reads past the request.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-f.release:
		}
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rec.requests++
	answer := func(code int, body string) { w.WriteHeader(code); _, _ = io.WriteString(w, body) }
	switch {
	case r.URL.Path == "/idtoken" && strings.EqualFold(r.Header.Get("Authorization"), "bearer "+idRequestToken):
		f.rec.audiences = append(f.rec.audiences, r.URL.Query().Get("audience"))
		_ = json.NewEncoder(w).Encode(map[string]string{"value": idToken})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/jwt/login":
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.rec.logins = append(f.rec.logins, body)
		if f.fail == "login" || body["jwt"] != idToken || body["role"] != loginRole {
			answer(http.StatusBadRequest, refusedLoginBody)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"client_token": openbaoToken, "lease_duration": 900}})
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/harbor/creds/"):
		f.rec.reads = append(f.rec.reads, r.URL.Path)
		if f.fail == "read" || r.Header.Get("X-Vault-Token") != openbaoToken {
			answer(http.StatusForbidden, deniedBody)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"lease_id": "harbor/creds/" + loginRole + "/lease", "lease_duration": 600,
			"data": map[string]string{"name": robotName, "secret": robotSecret}})
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/token/revoke-self":
		switch {
		case f.fail == "revoke":
			answer(http.StatusForbidden, deniedBody)
		case f.fail == "revoke-error" || f.fail == "revoke-error-once" && !f.errored:
			f.errored = true
			answer(http.StatusInternalServerError, `{"errors":["internal error"]}`)
		default:
			f.rec.revoked = append(f.rec.revoked, r.Header.Get("X-Vault-Token"))
			w.WriteHeader(http.StatusNoContent)
		}
	default:
		answer(http.StatusNotFound, `{"errors":["unsupported path"]}`)
	}
}

type loginRun struct {
	t   *testing.T
	log string
	env []string
}

func newLoginRun(t *testing.T, bao *fakeOpenBao) *loginRun {
	t.Helper()
	bin, log := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(bin, "docker"), stubLoginDocker)
	return &loginRun{t: t, log: log, env: []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "STUB_LOG=" + log,
		"RUNNER_TEMP=" + t.TempDir(), "GITHUB_REPOSITORY_ID=" + loginRepoID, "CURL_CA_BUNDLE=" + bao.caFile, "SSL_CERT_FILE=" + bao.caFile,
		"ACTIONS_ID_TOKEN_REQUEST_URL=" + bao.url + "/idtoken?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=" + idRequestToken,
		"REGISTRY_LOGIN_METHOD=openbao-jwt", "REGISTRY_LOGIN_ADDRESS=" + bao.url, "REGISTRY_LOGIN_REGISTRY=" + loginRegistry,
		"REGISTRY_LOGIN_TIMEOUT=" + loginTimeout}}
}

// run runs one mode, with each of extra's NAME=value pairs replacing the variable it names.
func (r *loginRun) run(mode string, extra ...string) (string, int) {
	r.t.Helper()
	return runBash(r.t, append(append([]string(nil), r.env...), extra...), loginScript, mode)
}

func (r *loginRun) dockerCalls() []string {
	r.t.Helper()
	if raw := strings.TrimSpace(readLog(r.t, filepath.Join(r.log, "docker-calls"))); raw != "" {
		return strings.Split(raw, "\n")
	}
	return nil
}

func (r *loginRun) wantNoDockerCall(why string) {
	r.t.Helper()
	if calls := r.dockerCalls(); len(calls) != 0 {
		r.t.Errorf("docker calls = %q; want none %s", calls, why)
	}
}

func (r *loginRun) wantLastDockerCall(want string) {
	r.t.Helper()
	if calls := r.dockerCalls(); len(calls) == 0 || calls[len(calls)-1] != want {
		r.t.Errorf("docker calls = %q; want the last to be %q", calls, want)
	}
}

// wantOnlyMasked fails unless each secret reaches the output once, on the runner's mask command, which the runner consumes.
func wantOnlyMasked(t *testing.T, out string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Count(out, secret) != 1 || !strings.Contains("\n"+out, "\n::add-mask::"+secret+"\n") {
			t.Errorf("output carries %q other than once on its mask command:\n%s", secret, out)
		}
	}
}

func TestRegistryLogin_AnAdmittedCallerHandsDockerTheRobotsSecretOnStdinAndNeverPrintsASecret(t *testing.T) {
	bao := newFakeOpenBao(t, "")
	run := newLoginRun(t, bao)

	out, exit := run.run("login")

	wantOutput(t, out, exit, 0, []string{"logged in to " + loginRegistry}, "")
	want := baoRecord{audiences: []string{bao.url}, logins: []map[string]string{{"jwt": idToken, "role": loginRole}},
		reads: []string{"/v1/harbor/creds/" + loginRole}, requests: 3}
	if got := bao.seen(); !reflect.DeepEqual(got, want) {
		t.Errorf("GitHub and OpenBao saw %+v; want one token for the login address, one login of role %s and one read, %+v", got, loginRole, want)
	}
	if calls, want := strings.Join(run.dockerCalls(), "\n"), "login "+loginRegistry+" --username "+robotName+" --password-stdin"; calls != want {
		t.Errorf("docker calls = %q; want one, %q", calls, want)
	}
	if stdin := readLog(t, filepath.Join(run.log, "docker-login-stdin")); strings.TrimSuffix(stdin, "\n") != robotSecret {
		t.Errorf("docker login stdin = %q; want the robot's secret %q", stdin, robotSecret)
	}
	wantOnlyMasked(t, out, idToken, openbaoToken, robotSecret)
}

func TestRegistryLogin_LogoutAfterAFailedPushRevokesTheTokenAndLogsDockerOut(t *testing.T) {
	bao := newFakeOpenBao(t, "")
	run := newLoginRun(t, bao)
	if out, exit := run.run("login"); exit != 0 {
		t.Fatalf("login exit = %d; want 0\n%s", exit, out)
	}
	if out, exit := runBash(t, run.env, "-c", "docker push "+loginRegistry+"/proof/hello:run"); exit != 1 {
		t.Fatalf("the stubbed push exit = %d; want 1\n%s", exit, out)
	}

	out, exit := run.run("logout")

	wantOutput(t, out, exit, 0, []string{"revoked"}, openbaoToken)
	if got := bao.seen().revoked; len(got) != 1 || got[0] != openbaoToken {
		t.Errorf("revoked tokens = %q; want one, the run's token", got)
	}
	run.wantLastDockerCall("logout " + loginRegistry)
	if again, againExit := run.run("logout"); againExit != 0 || len(bao.seen().revoked) != 1 {
		t.Errorf("a second logout exit = %d with %d revokes; want 0 and the one revoke already made\n%s", againExit, len(bao.seen().revoked), again)
	}
}

func TestRegistryLogin_ARefusedLoginFailsNamingTheRoleAndRunsNoDockerLogin(t *testing.T) {
	bao := newFakeOpenBao(t, "login")
	run := newLoginRun(t, bao)

	out, exit := run.run("login")

	wantOutput(t, out, exit, 1, []string{loginRole, bao.url, "400", `claim \"repository_id\" does not match`}, "")
	wantOnlyMasked(t, out, idToken)
	run.wantNoDockerCall("after a refused login")
	if got := bao.seen(); len(got.reads) != 0 || len(got.revoked) != 0 {
		t.Errorf("credential reads = %q and revokes = %q; want none after a refused login, which issues no token", got.reads, got.revoked)
	}
}

func TestRegistryLogin_ALoginThatFailsAfterOpenBaoIssuedItsTokenRevokesThatToken(t *testing.T) {
	cases := []struct{ name, fail, dockerLoginExit, want string }{
		{"a refused credential read", "read", "0", "403"},
		{"a login Docker refuses", "", "1", "Docker refused"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bao := newFakeOpenBao(t, tc.fail)
			run := newLoginRun(t, bao)

			out, exit := run.run("login", "STUB_DOCKER_LOGIN_EXIT="+tc.dockerLoginExit)

			wantOutput(t, out, exit, 1, []string{tc.want, "revoked"}, "")
			wantOnlyMasked(t, out, openbaoToken)
			if got := bao.seen().revoked; len(got) != 1 || got[0] != openbaoToken {
				t.Errorf("revoked tokens = %q; want the token the failed login was issued", got)
			}
			logoutOut, logoutExit := run.run("logout")
			wantOutput(t, logoutOut, logoutExit, 0, []string{"no OpenBao token"}, "")
		})
	}
}

func TestRegistryLogin_AFailedLoginWhoseRevokeFailsLeavesItsTokenForLogoutToRevoke(t *testing.T) {
	bao := newFakeOpenBao(t, "revoke-error-once")
	run := newLoginRun(t, bao)

	out, exit := run.run("login", "STUB_DOCKER_LOGIN_EXIT=1")

	wantOutput(t, out, exit, 1, []string{"Docker refused", "500", "logout"}, "")
	logoutOut, logoutExit := run.run("logout")
	wantOutput(t, logoutOut, logoutExit, 0, []string{"revoked"}, openbaoToken)
	if got := bao.seen().revoked; !reflect.DeepEqual(got, []string{openbaoToken}) {
		t.Errorf("revoked tokens = %q; want the failed login's token, revoked by the logout", got)
	}
}

func TestRegistryLogin_ASecondLoginWhileTheRunHoldsATokenIsRefusedNamingLogout(t *testing.T) {
	bao := newFakeOpenBao(t, "")
	run := newLoginRun(t, bao)
	if out, exit := run.run("login"); exit != 0 {
		t.Fatalf("login exit = %d; want 0\n%s", exit, out)
	}

	out, exit := run.run("login")

	wantOutput(t, out, exit, 1, []string{"logout"}, "")
	if got := bao.seen(); got.requests != 3 || len(got.revoked) != 0 {
		t.Errorf("requests = %d and revokes = %q after the second login; want the first login's 3 and none", got.requests, got.revoked)
	}
	if logoutOut, logoutExit := run.run("logout"); logoutExit != 0 || !reflect.DeepEqual(bao.seen().revoked, []string{openbaoToken}) {
		t.Errorf("logout exit = %d with revokes %q; want 0 and the first login's token\n%s", logoutExit, bao.seen().revoked, logoutOut)
	}
}

func TestRegistryLogin_AnUnreachableOpenBaoFailsWithinItsTimeBoundNamingTheLoginAddress(t *testing.T) {
	for name, address := range map[string]string{
		"an OpenBao that accepts the connection and never answers fails at the bound": "",
		"an address where nothing listens fails within the bound":                     "https://127.0.0.1:1",
	} {
		t.Run(name, func(t *testing.T) {
			bao := newFakeOpenBao(t, "hang")
			run := newLoginRun(t, bao)
			if address == "" {
				address = bao.url
			}

			start := time.Now()
			out, exit := run.run("login", "REGISTRY_LOGIN_ADDRESS="+address)

			if elapsed := time.Since(start); elapsed > timeoutCeiling {
				t.Errorf("login took %s with a %ss bound; want under %s", elapsed, loginTimeout, timeoutCeiling)
			}
			wantOutput(t, out, exit, 1, []string{address}, "")
			run.wantNoDockerCall("when OpenBao does not answer")
		})
	}
}

func TestRegistryLogin_RefusesAMissingOrMalformedInputOrAnUntrustedCertificate(t *testing.T) {
	cases := []struct{ name, mode, input, value, want string }{
		{"a caller that passes no login address is refused naming the input", "login", "REGISTRY_LOGIN_ADDRESS", "", "login-address"},
		{"a login address over plain http is refused", "login", "REGISTRY_LOGIN_ADDRESS", "http://openbao.example.test", "login-address"},
		{"a login address carrying a path is refused", "login", "REGISTRY_LOGIN_ADDRESS", "https://openbao.example.test/v1?x=1", "login-address"},
		{"a caller that passes no registry is refused naming the input", "login", "REGISTRY_LOGIN_REGISTRY", "", "registry"},
		{"a registry carrying a scheme is refused", "login", "REGISTRY_LOGIN_REGISTRY", "https://registry.example.test", "registry"},
		{"a registry Docker would read as a flag is refused", "login", "REGISTRY_LOGIN_REGISTRY", "--help", "registry"},
		{"a method the action does not run is refused naming it", "login", "REGISTRY_LOGIN_METHOD", "aws-ecr", "aws-ecr"},
		{"a time bound that is no whole number of seconds is refused", "login", "REGISTRY_LOGIN_TIMEOUT", "2s", "timeout-seconds"},
		{"a job without an identity token is told to grant id-token write", "login", "ACTIONS_ID_TOKEN_REQUEST_URL", "", "id-token: write"},
		{"a run with no numeric repository id is refused", "login", "GITHUB_REPOSITORY_ID", "acme/app", "GITHUB_REPOSITORY_ID"},
		{"a certificate no trusted authority signed is refused", "login", "CURL_CA_BUNDLE", "/etc/ssl/certs/ca-certificates.crt", "certificate"},
		{"a logout with no login address is refused naming the input", "logout", "REGISTRY_LOGIN_ADDRESS", "", "login-address"},
		{"a mode other than login or logout is refused", "status", "REGISTRY_LOGIN_METHOD", "openbao-jwt", "login or logout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bao := newFakeOpenBao(t, "")
			run := newLoginRun(t, bao)

			out, exit := run.run(tc.mode, tc.input+"="+tc.value)

			wantOutput(t, out, exit, 1, []string{tc.want}, "")
			run.wantNoDockerCall("for a refused input")
			if n := bao.seen().requests; n != 0 {
				t.Errorf("requests to GitHub or OpenBao = %d; want none for a refused input", n)
			}
		})
	}
}

func TestRegistryLogin_LogoutWithNoLoginLogsDockerOutAndRevokesNothing(t *testing.T) {
	bao := newFakeOpenBao(t, "")
	run := newLoginRun(t, bao)

	out, exit := run.run("logout")

	wantOutput(t, out, exit, 0, []string{"no OpenBao token"}, "")
	if calls := run.dockerCalls(); len(calls) != 1 || calls[0] != "logout "+loginRegistry {
		t.Errorf("docker calls = %q; want one logout of %s", calls, loginRegistry)
	}
	if n := bao.seen().requests; n != 0 {
		t.Errorf("requests to OpenBao = %d; want none when the run holds no token", n)
	}
}

func TestRegistryLogin_LogoutReadsAnUnknownTokenAsEndedAndFailsOnAnyOtherRefusal(t *testing.T) {
	cases := []struct {
		name, fail string
		exit       int
		want       []string
	}{
		{"a token OpenBao no longer knows, such as one past its lease, has already ended", "revoke", 0, []string{"already ended"}},
		{"any other refusal fails naming the answer", "revoke-error", 1, []string{"500", "internal error"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bao := newFakeOpenBao(t, tc.fail)
			run := newLoginRun(t, bao)
			if out, exit := run.run("login"); exit != 0 {
				t.Fatalf("login exit = %d; want 0\n%s", exit, out)
			}

			out, exit := run.run("logout")

			wantOutput(t, out, exit, tc.exit, append(tc.want, bao.url), openbaoToken)
			run.wantLastDockerCall("logout " + loginRegistry)
		})
	}
}
