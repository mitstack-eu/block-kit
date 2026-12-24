package checkactions_test

// The three actions get a token to one repository and report a job's result there as a check on a commit.

import (
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const (
	repository = "acme/widget"
	commit     = "a1b2c3d4e5a1b2c3d4e5a1b2c3d4e5a1b2c3d4e5"
	dispatcher = "https://dispatch.example.test"
	checkRuns  = "https://api.github.com/repos/" + repository + "/check-runs"
	advice     = "Ask for the token again tomorrow"
)

func inputs(action, report string) map[string]string {
	return map[string]map[string]string{
		"repository-token": {"repository": repository, "dispatcher": dispatcher + "/", "audience": "checks & more", "when-refused": advice},
		"open-check":       {"token": "token-1", "repository": repository, "commit": commit, "name": "lint"},
		"close-check":      {"token": "token-1", "repository": repository, "check": "42", "conclusion": "failure", "title": "Lint", "report": report},
	}[action]
}

// fakeCurl logs one line per argument, with the content of a file given by @ in its place, and answers "<status> <body>".
const fakeCurl = `for arg in "$@"; do
  case "$arg" in @*) printf 'from a file: '; cat "${arg#@}" ;; *) printf '%s\n' "$arg" ;; esac
done >> "$LOG"
case "$*" in *audience=*) answer="$IDENTITY" ;; *) answer="$ANSWER" ;; esac
[ "$answer" != down ] || exit 7
while [ "$1" != -o ]; do shift; done
printf '%s' "${answer#* }" > "$2"
printf '%s' "${answer%% *}"`

// runAction runs an action's step with the inputs its action.yml maps to variables, and answers the outputs it maps back and the calls it made.
func runAction(t *testing.T, action string, env, inputs map[string]string) (r kittest.ScriptResult, outputs, calls string) {
	t.Helper()
	path, err := filepath.Abs(action)
	if err != nil {
		t.Fatal(err)
	}
	definition, set, log, scratch := read(t, filepath.Join(path, "action.yml")), filepath.Join(t.TempDir(), "outputs"), filepath.Join(t.TempDir(), "calls"), t.TempDir()
	step := kittest.WorkflowScript{Env: map[string]string{"GITHUB_ACTION_PATH": path, "GITHUB_OUTPUT": set, "LOG": log, "TMPDIR": scratch}}
	var mapped []string
	for _, m := range regexp.MustCompile(`(?m)^        ([A-Z_]+): \$\{\{ inputs\.([a-z-]+) \}\}$`).FindAllStringSubmatch(definition, -1) {
		mapped, step.Env[m[1]] = append(mapped, m[2]), inputs[m[2]]
	}
	slices.Sort(mapped)
	if given := slices.Sorted(maps.Keys(inputs)); !slices.Equal(mapped, given) {
		t.Errorf("%s hands its script the inputs %v; want %v", action, mapped, given)
	}
	_, step.Run, _ = strings.Cut(definition, "\n      run: ")
	r = kittest.RunWorkflowScript(t, step, kittest.ScriptRun{Fakes: map[string]string{"curl": fakeCurl}, Tools: []string{"bash", "cat", "jq", "mktemp", "rm"}, Env: env})
	for _, m := range regexp.MustCompile(`(?m)^    value: \$\{\{ steps\.(\w+)\.outputs\.(\w+) \}\}$`).FindAllStringSubmatch(definition, -1) {
		if strings.Contains(definition, "\n    - id: "+m[1]+"\n") {
			outputs += regexp.MustCompile(`(?m)^` + m[2] + `=.*$`).FindString(read(t, set))
		}
	}
	if left, err := os.ReadDir(scratch); err != nil || len(left) != 0 {
		t.Errorf("%s left %v on the disk (%v); want nothing, since an answer can hold a token", action, left, err)
	}
	return r, outputs, read(t, log)
}

func read(t *testing.T, path string) string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return string(raw)
}

func TestRepositoryToken_ComesFromTheDispatcherAndAnUnusableAnswerFailsNamingWhy(t *testing.T) {
	const identity, token, offered = `200 {"value":"identity-1"}`, `200 {"token":"token-1"}`, "https://identity.example.test?v=1"
	for name, c := range map[string]struct{ identity, answer, offered, naming string }{
		"a token from each":            {identity, token, offered, ""},
		"a dispatcher that refuses":    {identity, `403 {"error":"no"}`, offered, repository + ".*403.*" + advice},
		"a dispatcher that fails":      {identity, `500 {"error":"no"}`, offered, repository + ".*500"},
		"a dispatcher out of reach":    {identity, "down", offered, repository + ".*cannot be reached"},
		"an answer that is no JSON":    {identity, "200 <html>", offered, repository + ".*no JSON"},
		"an answer of null":            {identity, `200 {"token":null}`, offered, repository + ".*no token"},
		"a token of two lines":         {identity, `200 {"token":"token-1\ntoken-2"}`, offered, repository + ".*no token"},
		"GitHub refusing the identity": {`403 {"message":"no"}`, token, offered, "GitHub.*403"},
		"a job without the permission": {identity, token, "", "id-token: write"},
	} {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{"IDENTITY": c.identity, "ANSWER": c.answer, "ACTIONS_ID_TOKEN_REQUEST_URL": c.offered, "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "request-1"}
			r, outputs, calls := runAction(t, "repository-token", env, inputs("repository-token", ""))

			if c.naming == "" {
				if r.ExitCode != 0 || outputs != "token=token-1" || r.Stdout != "::add-mask::identity-1\n::add-mask::token-1\n" {
					t.Errorf("the action ended %d with %q, printing %q%s; want the token, and only the masks printed", r.ExitCode, outputs, r.Stdout, r.Stderr)
				}
				asked, exchanged := "from a file: Authorization: bearer request-1\n"+offered+"&audience=checks%20%26%20more\n", "-X\nPOST\n-H\nContent-Type: application/json\n-d\n"+`{"repo":"`+repository+`"}`+"\n"+dispatcher+"/repo-token\n"
				if !strings.Contains(calls, asked) || !strings.Contains(calls, "from a file: Authorization: Bearer identity-1\n") || !strings.Contains(calls, exchanged) {
					t.Errorf("the calls read %q; want %q and then, with the identity token from a file, %q", calls, asked, exchanged)
				}
				return
			}
			named, advised := regexp.MustCompile("(?m)^::error::.*"+c.naming).MatchString(r.Stdout), strings.Contains(r.Stdout, advice)
			if r.ExitCode == 0 || outputs != "" || !named || advised != strings.HasSuffix(c.naming, advice) {
				t.Errorf("the action ended %d with %q, saying %q; want a failure naming %q, and the advice only when the dispatcher refuses", r.ExitCode, outputs, r.Stdout, c.naming)
			}
		})
	}
}

func TestOpenAndCloseCheck_ReportOnTheCommitAndFailNamingWhyGitHubDoesNot(t *testing.T) {
	const noReport = `"summary":"The job ended with failure, and its log says more.\n"`
	for name, c := range map[string]struct{ action, report, id, sent string }{
		"a check opens":                   {"open-check", "", "id=42", "-X\nPOST\n-d\n" + `{"name":"lint","head_sha":"` + commit + `","status":"in_progress"}` + "\n" + checkRuns + "\n"},
		"a check closes with its report":  {"close-check", "two lines are too long\n", "", "-X\nPATCH\n-d\nfrom a file: " + `{"status":"completed","conclusion":"failure","output":{"title":"Lint","summary":"two lines are too long\n"}}` + "\n" + checkRuns + "/42\n"},
		"a check closes without a report": {"close-check", "", "", noReport},
		"a report over GitHub's limit":    {"close-check", "x" + strings.Repeat("€", 70000), "", `"summary":"x` + strings.Repeat("€", 59999) + `"`},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "report.txt")
			if err := os.WriteFile(path, []byte(c.report), 0o600); err != nil {
				t.Fatal(err)
			}

			r, outputs, calls := runAction(t, c.action, map[string]string{"ANSWER": `201 {"id":42}`}, inputs(c.action, path))

			if r.ExitCode != 0 || outputs != c.id || r.Stdout != "" || !strings.Contains(calls, "from a file: Authorization: Bearer token-1\n") || !strings.Contains(calls, c.sent) {
				t.Errorf("the action ended %d with %q, printing %q%s after the call %q; want 0 with %q, nothing printed and %q sent", r.ExitCode, outputs, r.Stdout, r.Stderr, calls, c.id, c.sent)
			}
			for answer, naming := range map[string]string{`403 {"id":42}`: "403.*" + repository, "down": repository + ".*cannot be reached"} {
				if failed, _, _ := runAction(t, c.action, map[string]string{"ANSWER": answer}, inputs(c.action, path)); failed.ExitCode == 0 || !regexp.MustCompile("(?m)^::error::.*"+naming+"$").MatchString(failed.Stdout) {
					t.Errorf("the action ended %d saying %q when GitHub is %q; want a failure naming %q", failed.ExitCode, failed.Stdout, answer, naming)
				}
			}
		})
	}
	for name, path := range map[string]string{"in a folder nobody made": filepath.Join(t.TempDir(), "out", "report.txt"), "that is a folder": t.TempDir(), "with no path": ""} {
		if r, _, calls := runAction(t, "close-check", map[string]string{"ANSWER": "200 {}"}, inputs("close-check", path)); r.ExitCode != 0 || !strings.Contains(calls, noReport) {
			t.Errorf("close-check ended %d saying %q%s after the call %q for a report %s; want the check closed with %q", r.ExitCode, r.Stdout, r.Stderr, calls, name, noReport)
		}
	}
	if r, outputs, _ := runAction(t, "open-check", map[string]string{"ANSWER": "201 <html>"}, inputs("open-check", "")); r.ExitCode == 0 || outputs != "" {
		t.Errorf("open-check ended %d with %q for an answer without an id; want a failure and no output", r.ExitCode, outputs)
	}
}

func TestActions_RefuseAnInputThatWouldChangeTheAddressTheyCall(t *testing.T) {
	for input, c := range map[string]struct {
		actions []string
		values  []string
	}{
		"repository": {[]string{"repository-token", "open-check", "close-check"}, []string{"", "widget", "acme/..", "acme/widget/../other", "acme/widget?a=b"}},
		"dispatcher": {[]string{"repository-token"}, []string{"", "http://dispatch.example.test", dispatcher + "?a=b"}},
		"audience":   {[]string{"repository-token"}, []string{""}},
		"commit":     {[]string{"open-check"}, []string{"main", commit + "\n::error::main"}},
		"check":      {[]string{"close-check"}, []string{"", "42/../43"}},
	} {
		for _, action := range c.actions {
			for _, value := range c.values {
				given := inputs(action, "")
				given[input] = value
				r, _, calls := runAction(t, action, map[string]string{"ACTIONS_ID_TOKEN_REQUEST_URL": dispatcher, "ACTIONS_ID_TOKEN_REQUEST_TOKEN": "request-1", "IDENTITY": "down", "ANSWER": "down"}, given)

				if r.ExitCode == 0 || calls != "" || !regexp.MustCompile("^::error::the input "+input+" is no [^\n]+\n$").MatchString(r.Stdout) {
					t.Errorf("%s with the %s %q ended %d saying %q after the calls %q; want one line that refuses the input, and no call", action, input, value, r.ExitCode, r.Stdout, calls)
				}
			}
		}
	}
}
