package scripts_test

// registry-login.sh logs a run in to a registry through OpenBao with the run's GitHub identity, hands Docker the robot's secret on stdin alone, and revokes the run's OpenBao token at logout.

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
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
	loginTimeout     = "2"
	// timeoutCeiling leaves room for bash and curl to start, well under a hang that ignores the bound.
	timeoutCeiling = 10 * time.Second
)

const stubLoginDocker = `#!/usr/bin/env bash
printf '%s\n' "$*" >> "$STUB_LOG/docker-calls"
case "$1" in
  login) cat > "$STUB_LOG/docker-login-stdin"; exit "${STUB_DOCKER_LOGIN_EXIT:-0}" ;;
  push) exit "${STUB_DOCKER_PUSH_EXIT:-0}" ;;
esac
`

// baoRecord is what the fake saw: the identity token audiences, the login bodies, the credential paths read and the tokens revoked.
type baoRecord struct {
	audiences []string
	logins    []map[string]string
	reads     []string
	revoked   []string
	requests  int
}

// fakeOpenBao answers GitHub's identity token request and OpenBao's login, credential read and revoke over TLS.
type fakeOpenBao struct {
	url        string
	caFile     string
	refuse     bool // the login role is not bound to the caller's repository
	refuseRead bool // the token's policy does not reach the role's credentials
	refuseEnd  bool // the revoke answers 403
	hang       bool // OpenBao accepts the connection and never answers
	release    chan struct{}

	mu  sync.Mutex
	rec baoRecord
}

func newFakeOpenBao(t *testing.T, configure func(*fakeOpenBao)) *fakeOpenBao {
	t.Helper()
	f := &fakeOpenBao{release: make(chan struct{})}
	if configure != nil {
		configure(f)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(f.release) })
	f.url = srv.URL
	f.caFile = filepath.Join(t.TempDir(), "ca.pem")
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := os.WriteFile(f.caFile, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *fakeOpenBao) record(change func(*baoRecord)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change(&f.rec)
}

func (f *fakeOpenBao) seen() baoRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return baoRecord{audiences: append([]string(nil), f.rec.audiences...), logins: append([]map[string]string(nil), f.rec.logins...),
		reads: append([]string(nil), f.rec.reads...), revoked: append([]string(nil), f.rec.revoked...), requests: f.rec.requests}
}

func (f *fakeOpenBao) serve(w http.ResponseWriter, r *http.Request) {
	f.record(func(rec *baoRecord) { rec.requests++ })
	if r.URL.Path == "/idtoken" {
		f.serveIDToken(w, r)
		return
	}
	if f.hang {
		// The body is drained first, since the server notices a closed connection only once it reads past the request.
		_, _ = io.Copy(io.Discard, r.Body)
		select {
		case <-r.Context().Done():
		case <-f.release:
		}
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/jwt/login":
		f.serveLogin(w, r)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/harbor/creds/"):
		f.serveCreds(w, r)
	case r.Method == http.MethodPost && r.URL.Path == "/v1/auth/token/revoke-self":
		f.serveRevoke(w, r)
	default:
		http.Error(w, `{"errors":["unsupported path"]}`, http.StatusNotFound)
	}
}

func (f *fakeOpenBao) serveIDToken(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Authorization"), "bearer "+idRequestToken) {
		http.Error(w, "bad request token", http.StatusUnauthorized)
		return
	}
	f.record(func(rec *baoRecord) { rec.audiences = append(rec.audiences, r.URL.Query().Get("audience")) })
	_ = json.NewEncoder(w).Encode(map[string]string{"value": idToken})
}

func (f *fakeOpenBao) serveLogin(w http.ResponseWriter, r *http.Request) {
	var body map[string]string
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		http.Error(w, `{"errors":["malformed body"]}`, http.StatusBadRequest)
		return
	}
	f.record(func(rec *baoRecord) { rec.logins = append(rec.logins, body) })
	if f.refuse || body["jwt"] != idToken || body["role"] != loginRole {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(refusedLoginBody))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"auth": map[string]any{"client_token": openbaoToken, "lease_duration": 900}})
}

func (f *fakeOpenBao) serveCreds(w http.ResponseWriter, r *http.Request) {
	f.record(func(rec *baoRecord) { rec.reads = append(rec.reads, r.URL.Path) })
	if f.refuseRead || r.Header.Get("X-Vault-Token") != openbaoToken {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"lease_id": "harbor/creds/" + loginRole + "/lease", "lease_duration": 600,
		"data": map[string]string{"name": robotName, "secret": robotSecret}})
}

func (f *fakeOpenBao) serveRevoke(w http.ResponseWriter, r *http.Request) {
	if f.refuseEnd {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"errors":["permission denied"]}`))
		return
	}
	f.record(func(rec *baoRecord) { rec.revoked = append(rec.revoked, r.Header.Get("X-Vault-Token")) })
	w.WriteHeader(http.StatusNoContent)
}

// loginRun is one job's runner: its temporary directory, its Docker stub's log, and the environment the action hands the script.
type loginRun struct {
	t      *testing.T
	log    string
	env    []string
	inputs map[string]string
}

func newLoginRun(t *testing.T, bao *fakeOpenBao) *loginRun {
	t.Helper()
	bin, log := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(bin, "docker"), stubLoginDocker)
	return &loginRun{t: t, log: log,
		env: []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "STUB_LOG=" + log, "RUNNER_TEMP=" + t.TempDir(),
			"GITHUB_REPOSITORY_ID=" + loginRepoID, "CURL_CA_BUNDLE=" + bao.caFile, "SSL_CERT_FILE=" + bao.caFile,
			"ACTIONS_ID_TOKEN_REQUEST_URL=" + bao.url + "/idtoken?api-version=2.0", "ACTIONS_ID_TOKEN_REQUEST_TOKEN=" + idRequestToken},
		inputs: map[string]string{"REGISTRY_LOGIN_METHOD": "openbao-jwt", "REGISTRY_LOGIN_ADDRESS": bao.url,
			"REGISTRY_LOGIN_REGISTRY": loginRegistry, "REGISTRY_LOGIN_TIMEOUT": loginTimeout}}
}

func (r *loginRun) run(mode string, extra ...string) (string, int) {
	r.t.Helper()
	env := append([]string(nil), r.env...)
	for k, v := range r.inputs {
		env = append(env, k+"="+v)
	}
	return runBash(r.t, append(env, extra...), loginScript, mode)
}

func (r *loginRun) dockerCalls() []string {
	r.t.Helper()
	raw := strings.TrimSpace(readLog(r.t, filepath.Join(r.log, "docker-calls")))
	if raw == "" {
		return nil
	}
	return strings.Split(raw, "\n")
}

func (r *loginRun) dockerLogins() []string {
	var logins []string
	for _, call := range r.dockerCalls() {
		if strings.HasPrefix(call, "login") {
			logins = append(logins, call)
		}
	}
	return logins
}

// wantOnlyMasked fails when a secret reaches the output on any line other than the runner's mask command, which the runner consumes.
func wantOnlyMasked(t *testing.T, out string, secrets ...string) {
	t.Helper()
	for _, secret := range secrets {
		for _, line := range strings.Split(out, "\n") {
			if strings.Contains(line, secret) && line != "::add-mask::"+secret {
				t.Errorf("output line %q carries the secret %q outside its mask command", line, secret)
			}
		}
		if !strings.Contains(out, "::add-mask::"+secret+"\n") {
			t.Errorf("output never masks %q:\n%s", secret, out)
		}
	}
}

func TestRegistryLogin_AnAdmittedCallerLogsInWithTheRoleNamedAfterItsRepository(t *testing.T) {
	bao := newFakeOpenBao(t, nil)
	run := newLoginRun(t, bao)

	out, exit := run.run("login")

	got := bao.seen()
	wantOutput(t, out, exit, 0, []string{"logged in to " + loginRegistry}, "")
	if len(got.audiences) != 1 || got.audiences[0] != bao.url {
		t.Errorf("identity token audiences = %q; want one, the login address %q", got.audiences, bao.url)
	}
	if len(got.logins) != 1 || got.logins[0]["role"] != loginRole || got.logins[0]["jwt"] != idToken {
		t.Errorf("OpenBao logins = %v; want one with role %q and the run's identity token", got.logins, loginRole)
	}
	if want := "/v1/harbor/creds/" + loginRole; len(got.reads) != 1 || got.reads[0] != want {
		t.Errorf("credential reads = %q; want one, %q", got.reads, want)
	}
}

func TestRegistryLogin_HandsDockerTheRobotsSecretOnStdinAndNeverPrintsASecret(t *testing.T) {
	bao := newFakeOpenBao(t, nil)
	run := newLoginRun(t, bao)

	out, exit := run.run("login")

	wantOutput(t, out, exit, 0, nil, "")
	wantLogin := "login " + loginRegistry + " --username " + robotName + " --password-stdin"
	if logins := run.dockerLogins(); len(logins) != 1 || logins[0] != wantLogin {
		t.Errorf("docker logins = %q; want one, %q", logins, wantLogin)
	}
	if stdin := readLog(t, filepath.Join(run.log, "docker-login-stdin")); strings.TrimSuffix(stdin, "\n") != robotSecret {
		t.Errorf("docker login stdin = %q; want the robot's secret %q", stdin, robotSecret)
	}
	wantOnlyMasked(t, out, idToken, openbaoToken, robotSecret)
}

func TestRegistryLogin_LogoutAfterAFailedPushRevokesTheTokenAndLogsDockerOut(t *testing.T) {
	bao := newFakeOpenBao(t, nil)
	run := newLoginRun(t, bao)
	if out, exit := run.run("login"); exit != 0 {
		t.Fatalf("login exit = %d; want 0\n%s", exit, out)
	}
	if out, exit := runBash(t, append(run.env, "STUB_DOCKER_PUSH_EXIT=1"), "-c", "docker push "+loginRegistry+"/proof/hello:run"); exit != 1 {
		t.Fatalf("the stubbed push exit = %d; want 1\n%s", exit, out)
	}

	out, exit := run.run("logout")

	wantOutput(t, out, exit, 0, []string{"revoked"}, openbaoToken)
	if got := bao.seen().revoked; len(got) != 1 || got[0] != openbaoToken {
		t.Errorf("revoked tokens = %q; want one, the run's token", got)
	}
	calls := run.dockerCalls()
	if last := calls[len(calls)-1]; last != "logout "+loginRegistry {
		t.Errorf("last docker call = %q; want %q", last, "logout "+loginRegistry)
	}
	if again, againExit := run.run("logout"); againExit != 0 || len(bao.seen().revoked) != 1 {
		t.Errorf("a second logout exit = %d with %d revokes; want 0 and the one revoke already made\n%s", againExit, len(bao.seen().revoked), again)
	}
}

func TestRegistryLogin_ARefusedLoginFailsNamingTheRoleAndRunsNoDockerLogin(t *testing.T) {
	bao := newFakeOpenBao(t, func(f *fakeOpenBao) { f.refuse = true })
	run := newLoginRun(t, bao)

	out, exit := run.run("login")

	wantOutput(t, out, exit, 1, []string{loginRole, bao.url, "400", `claim \"repository_id\" does not match`}, "")
	wantOnlyMasked(t, out, idToken)
	if logins := run.dockerLogins(); len(logins) != 0 {
		t.Errorf("docker logins = %q; want none after a refused login", logins)
	}
	if reads := bao.seen().reads; len(reads) != 0 {
		t.Errorf("credential reads = %q; want none after a refused login", reads)
	}
}

func TestRegistryLogin_ARefusedCredentialReadLeavesTheTokenForLogoutToRevoke(t *testing.T) {
	bao := newFakeOpenBao(t, func(f *fakeOpenBao) { f.refuseRead = true })
	run := newLoginRun(t, bao)

	out, exit := run.run("login")
	logoutOut, logoutExit := run.run("logout")

	wantOutput(t, out, exit, 1, []string{loginRole, "403"}, "")
	wantOnlyMasked(t, out, openbaoToken)
	if logins := run.dockerLogins(); len(logins) != 0 {
		t.Errorf("docker logins = %q; want none after a refused credential read", logins)
	}
	wantOutput(t, logoutOut, logoutExit, 0, []string{"revoked"}, openbaoToken)
	if got := bao.seen().revoked; len(got) != 1 || got[0] != openbaoToken {
		t.Errorf("revoked tokens = %q; want the token the refused read was made with", got)
	}
}

func TestRegistryLogin_AnUnreachableOpenBaoFailsWithinItsTimeBoundNamingTheLoginAddress(t *testing.T) {
	cases := []struct {
		name    string
		address func(bao *fakeOpenBao) string
	}{
		{"an OpenBao that accepts the connection and never answers fails at the bound", func(bao *fakeOpenBao) string { return bao.url }},
		{"an address where nothing listens fails at once", func(*fakeOpenBao) string { return "https://127.0.0.1:1" }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bao := newFakeOpenBao(t, func(f *fakeOpenBao) { f.hang = true })
			run := newLoginRun(t, bao)
			address := tc.address(bao)
			run.inputs["REGISTRY_LOGIN_ADDRESS"] = address

			start := time.Now()
			out, exit := run.run("login")
			elapsed := time.Since(start)

			wantOutput(t, out, exit, 1, []string{address}, "")
			if elapsed > timeoutCeiling {
				t.Errorf("login took %s with a %ss bound; want under %s", elapsed, loginTimeout, timeoutCeiling)
			}
			if logins := run.dockerLogins(); len(logins) != 0 {
				t.Errorf("docker logins = %q; want none when OpenBao does not answer", logins)
			}
		})
	}
}

func TestRegistryLogin_RefusesAMissingOrMalformedInputNamingIt(t *testing.T) {
	cases := []struct {
		name  string
		mode  string
		input string
		value string
		want  string
	}{
		{"a caller that passes no login address is refused naming the input", "login", "REGISTRY_LOGIN_ADDRESS", "", "login-address"},
		{"a login address over plain http is refused", "login", "REGISTRY_LOGIN_ADDRESS", "http://openbao.example.test", "login-address"},
		{"a login address carrying a path is refused", "login", "REGISTRY_LOGIN_ADDRESS", "https://openbao.example.test/v1?x=1", "login-address"},
		{"a caller that passes no registry is refused naming the input", "login", "REGISTRY_LOGIN_REGISTRY", "", "registry"},
		{"a registry carrying a scheme is refused", "login", "REGISTRY_LOGIN_REGISTRY", "https://registry.example.test", "registry"},
		{"a method the action does not run is refused naming it", "login", "REGISTRY_LOGIN_METHOD", "aws-ecr", "aws-ecr"},
		{"a time bound that is no whole number of seconds is refused", "login", "REGISTRY_LOGIN_TIMEOUT", "2s", "timeout-seconds"},
		{"a job without an identity token is told to grant id-token write", "login", "ACTIONS_ID_TOKEN_REQUEST_URL", "", "id-token: write"},
		{"a run with no numeric repository id is refused", "login", "GITHUB_REPOSITORY_ID", "acme/app", "GITHUB_REPOSITORY_ID"},
		{"a logout with no login address is refused naming the input", "logout", "REGISTRY_LOGIN_ADDRESS", "", "login-address"},
		{"a mode other than login or logout is refused", "status", "", "", "login or logout"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bao := newFakeOpenBao(t, nil)
			run := newLoginRun(t, bao)
			var extra []string
			if _, isInput := run.inputs[tc.input]; isInput {
				run.inputs[tc.input] = tc.value
			} else if tc.input != "" {
				extra = append(extra, tc.input+"="+tc.value)
			}

			out, exit := run.run(tc.mode, extra...)

			wantOutput(t, out, exit, 1, []string{tc.want}, "")
			if calls := run.dockerCalls(); len(calls) != 0 {
				t.Errorf("docker calls = %q; want none for a refused input", calls)
			}
			if n := bao.seen().requests; n != 0 {
				t.Errorf("requests to GitHub or OpenBao = %d; want none for a refused input", n)
			}
		})
	}
}

func TestRegistryLogin_LogoutWithNoLoginLogsDockerOutAndRevokesNothing(t *testing.T) {
	bao := newFakeOpenBao(t, nil)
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

func TestRegistryLogin_LogoutFailsNamingTheAnswerWhenOpenBaoRefusesTheRevoke(t *testing.T) {
	bao := newFakeOpenBao(t, func(f *fakeOpenBao) { f.refuseEnd = true })
	run := newLoginRun(t, bao)
	if out, exit := run.run("login"); exit != 0 {
		t.Fatalf("login exit = %d; want 0\n%s", exit, out)
	}

	out, exit := run.run("logout")

	wantOutput(t, out, exit, 1, []string{"403", bao.url}, openbaoToken)
	if calls := run.dockerCalls(); calls[len(calls)-1] != "logout "+loginRegistry {
		t.Errorf("last docker call = %q; want the logout to run before the refused revoke is reported", calls[len(calls)-1])
	}
}
