package k3stest_test

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/helpers/k3stest"
)

// recordingTB records a failure in place of failing the test that holds it.
type recordingTB struct {
	testing.TB
	failure string
}

func (r *recordingTB) Fatalf(format string, a ...any) {
	r.failure = fmt.Sprintf(format, a...)
	runtime.Goexit()
}

// failureOf runs fn on its own goroutine, which a Fatalf ends.
func failureOf(t *testing.T, fn func(testing.TB)) string {
	rec, done := &recordingTB{TB: t}, make(chan struct{})
	go func() {
		defer close(done)
		fn(rec)
	}()
	<-done
	return rec.failure
}

func start(tb testing.TB) { k3stest.Start(tb) }

func putDocker(t *testing.T, body string) {
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "docker"), []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
}

// fakeDocker puts a docker on PATH that runs body, and returns a reader of the calls it got, one per line.
func fakeDocker(t *testing.T, body string) func() []string {
	log := filepath.Join(t.TempDir(), "calls")
	putDocker(t, fmt.Sprintf("echo $(echo \"$*\") >>'%s'\n%s", log, body))
	return func() []string {
		raw, _ := os.ReadFile(log)
		return strings.Split(strings.TrimSpace(string(raw)), "\n")
	}
}

const (
	k3sUp     = `case "$*" in "logs --follow "*) echo 'level=info msg="k3s is up and running"' ;; esac` + "\n"
	lastLines = `case "$*" in "logs --tail "*) echo "it is in an invalid state" >&2 ;; esac` + "\n"
)

func TestStart_FailsWithTheCauseAndTheLastLogLinesAndRemovesTheContainerWithItsVolumes(t *testing.T) {
	for _, c := range []struct {
		name, docker string
		want         []string
	}{
		{"docker refuses to start the container", `[ "$1" != run ] || { echo "no space left on device" >&2; exit 125; }`, []string{"no space left on device"}},
		{"k3s stops before its API server answers", lastLines, []string{"k3s is up and running", "it is in an invalid state"}},
		{"the node never gets Ready", k3sUp + lastLines + `[ "$1" != exec ] || { echo "timed out waiting for the condition" >&2; exit 1; }`,
			[]string{"timed out waiting for the condition", "it is in an invalid state"}},
		{"the cluster never takes a pod", k3sUp + `case "$*" in *" serviceaccount/default "*) echo "no service account" >&2; exit 1 ;; esac`, []string{"no service account"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			calls := fakeDocker(t, c.docker)
			t.Cleanup(func() {
				got := calls()
				_, name, _ := strings.Cut(got[0], " --name ")
				name, _, _ = strings.Cut(name, " ")
				if last := got[len(got)-1]; name == "" || last != "rm -f -v "+name {
					t.Errorf("the last docker call was %q; want rm -f -v of the container %q the first call named", last, name)
				}
			})

			failure := failureOf(t, start)

			for _, want := range c.want {
				if !strings.Contains(failure, want) {
					t.Errorf("Start failed with %q; want it to hold %q", failure, want)
				}
			}
		})
	}
}

func TestStart_RunsNoCommandInTheContainerBeforeK3sIsUp(t *testing.T) {
	calls := fakeDocker(t, k3sUp)

	failure := failureOf(t, start)

	followed := slices.IndexFunc(calls(), func(c string) bool { return strings.HasPrefix(c, "logs --follow ") })
	entered := slices.IndexFunc(calls(), func(c string) bool { return strings.HasPrefix(c, "exec ") })
	if failure != "" || followed < 0 || entered < followed {
		t.Errorf("Start called docker %q, failure %q; want its first exec after it read in the log that k3s is up", calls(), failure)
	}
}

func TestCluster_KubectlFailsTheTestWithTheErrorAndTryKubectlReturnsIt(t *testing.T) {
	fakeDocker(t, k3sUp+`case "$*" in
*" kubectl apply -f -") cat; echo "a warning" >&2 ;;
*" kubectl get nothing") echo "half a list"; echo "no such resource" >&2; exit 1 ;;
esac`)
	cluster := k3stest.Start(t)

	applied := string(cluster.Kubectl([]byte("kind: Job"), "apply", "-f", "-"))
	refused, err := cluster.TryKubectl("get", "nothing")
	failure := failureOf(t, func(tb testing.TB) { k3stest.Start(tb).Kubectl(nil, "get", "nothing") })

	if applied != "kind: Job" {
		t.Errorf("Kubectl returned %q; want what kubectl wrote to its output, with no warning in it", applied)
	}
	if err == nil || refused != "half a list\nno such resource\n" {
		t.Errorf("TryKubectl returned %q, %v; want kubectl's own words and an error", refused, err)
	}
	if !strings.Contains(failure, "kubectl get nothing") || !strings.Contains(failure, "no such resource\nhalf a list\n") {
		t.Errorf("Kubectl failed with %q; want the command and all kubectl printed", failure)
	}
}
