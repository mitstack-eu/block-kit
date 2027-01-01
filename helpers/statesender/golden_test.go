// The Go form and the script form play the same scenarios, and each must send and log exactly the lines of the scenario's golden file.
package statesender_test

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/statesender"
)

// scenario is the JSON a testdata file holds above its --- line, with the lines both forms must give below it: a sender's steps in order, and mitstack's answers, 200 once they run out.
type scenario struct {
	Start   time.Time
	Random  float64
	Limits  json.RawMessage
	Answers []scriptedAnswer
	Steps   []step
	End     float64
}

type scriptedAnswer struct {
	// After is how many seconds the answer takes.
	After float64
	// None is why no answer came.
	None       string
	Status     int
	RetryAfter string
	Body       json.RawMessage
	// Text is a body that is not JSON.
	Text string
}

type step struct {
	At float64
	// ClockOff is how many seconds the clock is off from here on.
	ClockOff *float64
	Restart  bool
	States   []contract.StateMessage
	Facts    []contract.Fact
	KeySet   json.RawMessage
}

func readScenario(t *testing.T, path string) (scenario, string) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var s scenario
	played, want, _ := strings.Cut(string(raw), "\n---\n")
	if err := json.Unmarshal([]byte(played), &s); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	return s, want
}

type record struct {
	mu    sync.Mutex
	began time.Time
	lines strings.Builder
}

func (r *record) add(kind, text string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	fmt.Fprintf(&r.lines, "+%ss %s %s\n", strconv.FormatFloat(time.Since(r.began).Seconds(), 'g', -1, 64), kind, text)
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func (s *scenario) answer(seen *record) roundTrip {
	return func(r *http.Request) (*http.Response, error) {
		body, _ := io.ReadAll(r.Body)
		seen.add("POST", string(body))
		next := scriptedAnswer{}
		if len(s.Answers) > 0 {
			next, s.Answers = s.Answers[0], s.Answers[1:]
		}
		time.Sleep(seconds(next.After))
		if next.None != "" {
			return nil, errors.New(next.None)
		}
		text := cmp.Or(next.Text, string(next.Body), `{"stored":0,"unchanged":0,"refused":[]}`)
		return &http.Response{StatusCode: cmp.Or(next.Status, http.StatusOK), Header: http.Header{"Retry-After": {next.RetryAfter}},
			Body: io.NopCloser(strings.NewReader(text))}, nil
	}
}

func seconds(s float64) time.Duration { return time.Duration(s * float64(time.Second)) }

// pass moves the clock of the synctest bubble it runs in, and returns once the sender is done with what that woke.
func pass(d time.Duration) {
	time.Sleep(d)
	synctest.Wait()
}

func playGo(t *testing.T, s scenario) string {
	seen := &record{}
	synctest.Test(t, func(t *testing.T) {
		seen.began = time.Now()
		timeFile := filepath.Join(t.TempDir(), "newest-time")
		var off atomic.Int64
		wall := func() time.Time {
			return s.Start.Add(time.Since(seen.began) + time.Duration(off.Load()))
		}
		start := func() (*statesender.Sender, context.CancelFunc) {
			sender, err := statesender.New(statesender.Config{Origin: "https://mitstack.test", TimeFile: timeFile,
				Token:       func() (string, error) { return reportToken, nil },
				Prove:       func(context.Context, []byte) (string, error) { return "a-proof", nil },
				ProveKeySet: func(context.Context, []byte) (string, error) { return "a-key-set-proof", nil },
				Client:      &http.Client{Transport: s.answer(seen)},
				Logf:        func(format string, args ...any) { seen.add("LOG", fmt.Sprintf(format, args...)) }})
			if err != nil {
				t.Fatal(err)
			}
			if err := sender.SetHooks(wall, func() float64 { return s.Random }, s.Limits); err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithCancel(t.Context())
			go sender.Run(ctx)
			return sender, stop
		}

		sender, stop := start()
		for _, step := range s.Steps {
			pass(seconds(step.At) - time.Since(seen.began))
			if step.ClockOff != nil {
				off.Store(int64(seconds(*step.ClockOff)))
			}
			if step.Restart {
				stop()
				synctest.Wait()
				sender, stop = start()
			}
			if step.KeySet != nil {
				sender.ReportKeySet(step.KeySet)
			}
			if step.Facts != nil {
				sender.ReportFacts(step.Facts)
			}
			if step.States != nil {
				sender.Report(step.States)
			}
			synctest.Wait()
		}
		pass(seconds(s.End) - time.Since(seen.began))
		stop()
	})
	return seen.lines.String()
}

// writeScript puts the script in a directory of its own, as a host holds it.
func writeScript(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "send-states.py")
	if err := os.WriteFile(path, []byte(statesender.Script()), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func playScript(t *testing.T, scenarioFile string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "python3", "-I", filepath.Join("testdata", "play.py"),
		writeScript(t), scenarioFile, filepath.Join(t.TempDir(), "newest-time"))
	var stderr strings.Builder
	cmd.Stderr = &stderr
	got, err := cmd.Output()
	if err != nil {
		t.Fatalf("the script form stopped with %v:\n%s", err, stderr.String())
	}
	return string(got)
}

func TestBothForms_SendAndLogTheSameLinesInEveryScenario(t *testing.T) {
	files, err := filepath.Glob(filepath.Join("testdata", "*.txt"))
	if err != nil || len(files) == 0 {
		t.Fatalf("found %d scenarios (%v); want at least one", len(files), err)
	}
	for _, file := range files {
		s, want := readScenario(t, file)
		name := strings.TrimSuffix(filepath.Base(file), ".txt")
		t.Run(name+"/go", func(t *testing.T) {
			if got := playGo(t, s); got != want {
				t.Errorf("the Go form sent and logged\n%s\nwant\n%s", got, want)
			}
		})
		t.Run(name+"/script", func(t *testing.T) {
			if got := playScript(t, file); got != want {
				t.Errorf("the script form sent and logged\n%s\nwant\n%s", got, want)
			}
		})
	}
}
