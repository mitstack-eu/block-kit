package events_test

import (
	"context"
	"encoding/json"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/events"
)

var redriveCallback = flag.String("redrive-callback", "", "the callback URL a redrive's fresh process posts one heartbeat to")

func TestEmit(t *testing.T) {
	progress := func(ctx context.Context) error { return events.EmitProgress(ctx, "creating instance") }
	completed := events.EmitCompleted
	failed := func(ctx context.Context) error { return events.EmitFailed(ctx, "it broke") }
	if *redriveCallback != "" {
		if err := progress(events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: "sub-1", IdempotencyKey: "idem-1", Callback: &events.Callback{URL: *redriveCallback}})); err != nil {
			t.Fatal(err)
		}
		return
	}
	redriveFromAFreshProcess := func(ctx context.Context) error {
		env, _ := events.EnvelopeFrom(ctx)
		return exec.CommandContext(ctx, os.Args[0], "-test.run=^TestEmit$", "-redrive-callback="+env.Callback.URL).Run()
	}
	posted := func(status, detail, key string) map[string]any {
		return map[string]any{"subscriptionId": "sub-1", "operation": "", "status": status, "detail": detail, "idempotencyKey": key, "token": ""}
	}
	heartbeat := posted("progress", "creating instance", "idem-1")
	cases := []struct {
		name  string
		env   *events.Envelope
		emits []func(context.Context) error
		want  []map[string]any
	}{
		{"every emit is silent rather than an error when an older engine sends no callback", &events.Envelope{SubscriptionID: "sub-1"},
			[]func(context.Context) error{progress, completed, failed}, nil},
		{"an emit on a context with no envelope is silent", nil, []func(context.Context) error{progress}, nil},
		{"a progress event posts the whole envelope with its detail", &events.Envelope{SubscriptionID: "sub-1", Operation: "subscribe", IdempotencyKey: "idem-1", Callback: &events.Callback{Token: "tok-abc"}},
			[]func(context.Context) error{progress},
			[]map[string]any{{"subscriptionId": "sub-1", "operation": "subscribe", "status": "progress", "detail": "creating instance", "idempotencyKey": "idem-1", "token": "tok-abc"}}},
		{"completed and failed carry their status", &events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{}},
			[]func(context.Context) error{completed, failed}, []map[string]any{posted("completed", "", ""), posted("failed", "it broke", "")}},
		{"a secret in the detail is scrubbed before it leaves the process", &events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{}},
			[]func(context.Context) error{func(ctx context.Context) error {
				return events.EmitFailed(ctx, "auth failed: token=ghp_supersecretvalue while calling API")
			}}, []map[string]any{posted("failed", "auth failed: token= [REDACTED] while calling API", "")}},
		{"each secret value the envelope carries and each secret shape is cut by the one filter", &events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{}, Secrets: []string{"hunter2-db"}},
			[]func(context.Context) error{func(ctx context.Context) error {
				return events.EmitFailed(ctx, "dialled with hunter2-db, cloned with ghp_abcdefghijklmnopqrstuvwxyz0123")
			}}, []map[string]any{posted("failed", "dialled with [REDACTED], cloned with [REDACTED]", "")}},
		{"two identical heartbeats under one envelope post two events, the second numbered above the first", &events.Envelope{SubscriptionID: "sub-1", IdempotencyKey: "idem-1", Callback: &events.Callback{}},
			[]func(context.Context) error{progress, progress}, []map[string]any{heartbeat, heartbeat}},
		{"a redrive from a fresh process under the same key numbers its heartbeat above the first drive's", &events.Envelope{SubscriptionID: "sub-1", IdempotencyKey: "idem-1", Callback: &events.Callback{}},
			[]func(context.Context) error{progress, redriveFromAFreshProcess}, []map[string]any{heartbeat, heartbeat}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []map[string]any
			var last float64
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var ev map[string]any
				_ = json.NewDecoder(r.Body).Decode(&ev)
				seq, _ := ev["sequence"].(float64)
				if seq <= last {
					t.Errorf("a %v event carries sequence %v after %.0f; want a number above it, the first at least 1", ev["status"], ev["sequence"], last)
				}
				last = seq
				delete(ev, "sequence")
				got = append(got, ev)
			}))
			ctx := context.Background()
			if tc.env != nil {
				env := *tc.env
				if env.Callback != nil {
					env.Callback = &events.Callback{URL: srv.URL, Token: env.Callback.Token}
				}
				ctx = events.WithEnvelope(ctx, env)
			}

			for i, emit := range tc.emits {
				if err := emit(ctx); err != nil {
					t.Errorf("emit #%d returned %v, want nil", i+1, err)
				}
			}
			srv.Close()

			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("posted events = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestCutSecrets(t *testing.T) {
	cases := []struct {
		name, text string
		secrets    []string
		want       string
		wantCuts   int
	}{
		{"a secret value of four characters the job carries is cut", "pushed with abcd to the host", []string{"abcd"}, "pushed with [REDACTED] to the host", 1},
		{"each occurrence of a secret value is its own cut", "s3cr3tvalue then s3cr3tvalue", []string{"s3cr3tvalue"}, "[REDACTED] then [REDACTED]", 2},
		{"a value under four characters is kept, since it cannot be told from text", "the abc step", []string{"abc"}, "the abc step", 0},
		{"a secret-shaped assignment is cut after its separator", "auth failed: password=hunter22", nil, "auth failed: password= [REDACTED]", 1},
		{"a GitHub token is cut", "cloned with ghp_abcdefghijklmnopqrstuvwxyz0123", nil, "cloned with [REDACTED]", 1},
		{"an AWS access key id is cut", "key AKIAIOSFODNN7EXAMPLE was used", nil, "key [REDACTED] was used", 1},
		{"a bearer token is cut after the word bearer", "sent Bearer abc.def-ghi", nil, "sent Bearer [REDACTED]", 1},
		{"a long bearer token of letters alone is cut", "sent bearer abcdefghijklmnopqrstuvwxyz", nil, "sent bearer [REDACTED]", 1},
		{"prose after the word bearer is kept whole", "the bearer of the request was refused, as the Bearer token expired", nil, "the bearer of the request was refused, as the Bearer token expired", 0},
		{"the bearer of the code beside a short bearer token keeps the prose and cuts the token", "the bearer of the code sent Bearer abc1234", nil, "the bearer of the code sent Bearer [REDACTED]", 1},
		{"a bearer token of mixed-case letters is cut", "sent Bearer AbCdEfGhIjKlMn", nil, "sent Bearer [REDACTED]", 1},
		{"each secret-shaped assignment is cut whatever its separator and case", "api_key: AKIAEXAMPLE and Secret = s3cr3t and credential:abc123 and private_key=-----BEGIN", nil,
			"api_key: [REDACTED] and Secret = [REDACTED] and credential: [REDACTED] and private_key= [REDACTED]", 4},
		{"an identifier that holds no secret shape is kept", "instance i-abc123 is running", nil, "instance i-abc123 is running", 0},
		{"a value already cut is not cut or counted again", "token=[REDACTED]", nil, "token=[REDACTED]", 0},
		{"a value that only starts with the marker is cut", "password: [REDACTED]x", nil, "password: [REDACTED]", 1},
		{"a JSON web token is cut", "token eyJhbGciOiJFZERTQSJ9.eyJzdWIiOiJ4In0.c2ln seen", nil, "token [REDACTED] seen", 1},
		{"a private key block is cut whole", "key -----BEGIN PRIVATE KEY-----\nMC4CAQAwBQYDK2VwBCIEI\n-----END PRIVATE KEY----- end", nil, "key [REDACTED] end", 1},
		{"a password in a URL is cut and its user kept", "cloning https://deploy:pa55word@git.example/repo", nil, "cloning https://deploy:[REDACTED]@git.example/repo", 1},
		{"a URL password holding a slash is cut whole", "to postgres://app:Xy/9+Qz@db:5432 now", nil, "to postgres://app:[REDACTED]@db:5432 now", 1},
		{"a URL password holding an at sign is cut whole", "to postgres://app:p@ss@db:5432/app", nil, "to postgres://app:[REDACTED]@db:5432/app", 1},
		{"text holding nothing secret is unchanged", "Applied 3 of 7 resources", []string{"abcd"}, "Applied 3 of 7 resources", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, cuts := events.CutSecrets(tc.text, tc.secrets...)

			if got != tc.want || cuts != tc.wantCuts {
				t.Errorf("CutSecrets(%q, %q) = %q, %d cuts; want %q, %d cuts", tc.text, tc.secrets, got, cuts, tc.want, tc.wantCuts)
			}
		})
	}
}

func TestCutMessage_CutsEveryTextFieldAndNamesOneFieldPerCut(t *testing.T) {
	msg := contract.Message{Kind: contract.MessageProgress, Job: "job_1", Claim: 1,
		Facts: map[string]any{"stage": "apply with abcd1234", "done": 3.0, "of": 7.0},
		Text:  "token=xyz987 and abcd1234"}

	fields := events.CutMessage(&msg, "abcd1234")

	wantFacts := map[string]any{"stage": "apply with [REDACTED]", "done": 3.0, "of": 7.0}
	if msg.Text != "token= [REDACTED] and [REDACTED]" || !reflect.DeepEqual(msg.Facts, wantFacts) {
		t.Errorf("CutMessage left text %q and facts %v; want %q and %v", msg.Text, msg.Facts, "token= [REDACTED] and [REDACTED]", wantFacts)
	}
	slices.Sort(fields)
	if want := []string{"facts.stage", "text", "text"}; !slices.Equal(fields, want) {
		t.Errorf("CutMessage named fields %q; want %q", fields, want)
	}
}

func TestEmit_AnEventUnderASinkGoesToTheSinkAndNotToTheCallback(t *testing.T) {
	var posted int
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { posted++ }))
	defer srv.Close()
	var sunk []events.Event
	ctx := events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{URL: srv.URL}})
	ctx = events.WithSink(ctx, func(_ context.Context, e events.Event) error {
		sunk = append(sunk, e)
		return nil
	})

	err := events.EmitProgress(ctx, "creating instance")

	if err != nil || posted != 0 || len(sunk) != 1 {
		t.Fatalf("EmitProgress under a sink = %v, posted %d to the callback, sank %d; want nil, 0 and 1", err, posted, len(sunk))
	}
	if sunk[0].Status != "progress" || sunk[0].Detail != "creating instance" || sunk[0].Sequence < 1 {
		t.Errorf("the sink took %+v; want status progress, detail %q and a sequence of at least 1", sunk[0], "creating instance")
	}
}

func TestEnvelopeFrom(t *testing.T) {
	full := events.Envelope{SubscriptionID: "sub-1", Resource: "web", CheckID: "chk-1", Operation: "subscribe", IdempotencyKey: "key-1", Callback: &events.Callback{URL: "https://api.mitstack.dev/v1/webhooks/operator-events", Token: "evt-token"}}
	cases := []struct {
		name   string
		ctx    context.Context
		want   events.Envelope
		wantOK bool
	}{
		{"it returns the envelope WithEnvelope stashed", events.WithEnvelope(context.Background(), full), full, true},
		{"an envelope with no callback is found, with a nil callback", events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: "sub-1"}), events.Envelope{SubscriptionID: "sub-1"}, true},
		{"a context with no envelope reports not found", context.Background(), events.Envelope{}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := events.EnvelopeFrom(tc.ctx)

			if ok != tc.wantOK || !reflect.DeepEqual(got, tc.want) {
				t.Errorf("EnvelopeFrom = %+v, %v; want %+v, %v", got, ok, tc.want, tc.wantOK)
			}
		})
	}
}

func TestReportCommit(t *testing.T) {
	const repository, commit = "acme/docker-host-sub-host0123456789", "2d266ec0449adf437f9226b938817a45da1ed95c"
	type taken struct{ path, authorization, body string }
	cases := []struct {
		name     string
		status   int
		envelope *events.Envelope
		want     []taken
		wantErr  string
	}{
		{"one report posts the repository and the commit with the callback's token as its bearer", http.StatusAccepted,
			&events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{Token: "evt-token"}},
			[]taken{{"/v1/gitops-commits", "Bearer evt-token", `{"repository":"` + repository + `","commit":"` + commit + `"}`}}, ""},
		{"a platform answering 503 takes one request and the report is an error naming the status", http.StatusServiceUnavailable,
			&events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{Token: "evt-token"}},
			[]taken{{"/v1/gitops-commits", "Bearer evt-token", `{"repository":"` + repository + `","commit":"` + commit + `"}`}}, "503"},
		{"a call with no events callback sends nothing and the report is an error", http.StatusAccepted,
			&events.Envelope{SubscriptionID: "sub-1"}, nil, "callback"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var got []taken
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				got = append(got, taken{r.URL.Path, r.Header.Get("Authorization"), strings.TrimSpace(string(raw))})
				w.WriteHeader(tc.status)
			}))
			env := *tc.envelope
			if env.Callback != nil {
				env.Callback = &events.Callback{URL: srv.URL + "/v1/webhooks/operator-events", Token: env.Callback.Token}
			}

			err := events.ReportCommit(events.WithEnvelope(context.Background(), env), repository, commit)
			srv.Close()

			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ReportCommit sent %v, want %v", got, tc.want)
			}
			switch {
			case tc.wantErr == "" && err != nil:
				t.Errorf("ReportCommit = %v, want nil", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr) || strings.Contains(err.Error(), "evt-token")):
				t.Errorf("ReportCommit = %v, want an error naming %q and carrying no token", err, tc.wantErr)
			}
		})
	}
}

func TestPlatformFrom(t *testing.T) {
	withURL := func(url string) context.Context {
		return events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: "sub-1", Callback: &events.Callback{URL: url, Token: "evt-token"}})
	}
	cases := []struct {
		name, wantBase string
		ctx            context.Context
	}{
		{"the callback URL without its operator-events path is the platform's base", "https://api.mitstack.dev", withURL("https://api.mitstack.dev/v1/webhooks/operator-events")},
		{"a context with no envelope is an error", "", context.Background()},
		{"an envelope with no callback is an error", "", events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: "sub-1"})},
		{"a callback URL without the operator-events path is an error", "", withURL("https://api.mitstack.dev/v1/webhooks/something-else")},
		{"a platform on a port of its own keeps the port", "https://api.mitstack.dev:8443", withURL("https://api.mitstack.dev:8443/v1/webhooks/operator-events")},
		{"a platform on this machine needs no https", "http://localhost:8080", withURL("http://localhost:8080/v1/webhooks/operator-events")},
		{"a platform at this machine's IPv6 address needs no https", "http://[::1]:8080", withURL("http://[::1]:8080/v1/webhooks/operator-events")},
		{"another machine without https is an error", "", withURL("http://api.mitstack.dev/v1/webhooks/operator-events")},
		{"a name that only starts as this machine's is an error without https", "", withURL("http://localhost.example/v1/webhooks/operator-events")},
		{"an address with a user in front of its host is an error", "", withURL("https://api.mitstack.dev@other.example/v1/webhooks/operator-events")},
		{"an address with a path in front of the operator-events path is an error", "", withURL("https://api.mitstack.dev/other/v1/webhooks/operator-events")},
		{"an address with the operator-events path in its query is an error", "", withURL("https://other.example?at=/v1/webhooks/operator-events")},
		{"an address with a line break is an error", "", withURL("https://api.mitstack.dev\n/v1/webhooks/operator-events")},
		{"an address with no host is an error", "", withURL("/v1/webhooks/operator-events")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			base, token, err := events.PlatformFrom(tc.ctx)

			if tc.wantBase == "" {
				if err == nil || strings.Contains(err.Error(), "evt-token") {
					t.Errorf("PlatformFrom = %q, token set %v, %v; want an error carrying no token", base, token != "", err)
				}
				return
			}
			if err != nil || base != tc.wantBase || token != "evt-token" {
				t.Errorf("PlatformFrom = %q, token %q, %v; want %q and the callback's token", base, token, err, tc.wantBase)
			}
		})
	}
}
