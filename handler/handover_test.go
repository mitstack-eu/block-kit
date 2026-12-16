// HandOver hands a provider-made value to the platform's reach-admission route, retrying only while no guard holds the host.
package handler_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/events"
)

const (
	handoverSubscription = "sub_a1b2c3"
	handoverToken        = "evt-token"
	secretOutput         = "apiToken"
)

type admissionTaken struct {
	Path          string
	Authorization string
	Host          string
	Port          int
	Outputs       map[string]string
}

// fakeAdmissions answers each admission as the platform's route does, after the statuses it is told to answer first.
type fakeAdmissions struct {
	*httptest.Server
	mu         sync.Mutex
	first      []int
	retryAfter string
	taken      []admissionTaken
}

func newFakeAdmissions(t *testing.T, first ...int) *fakeAdmissions {
	t.Helper()
	f := &fakeAdmissions{first: first, retryAfter: "0"}
	f.Server = httptest.NewServer(http.HandlerFunc(f.admit))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeAdmissions) admit(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Host    *string           `json:"host"`
		Port    int               `json:"port"`
		Outputs map[string]string `json:"outputs"`
	}
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&body); err != nil || body.Host == nil || r.Method != http.MethodPost {
		http.Error(w, "malformed admission", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.taken = append(f.taken, admissionTaken{r.URL.Path, r.Header.Get("Authorization"), *body.Host, body.Port, body.Outputs})
	var status int
	if len(f.first) > 0 {
		status, f.first = f.first[0], f.first[1:]
	}
	f.mu.Unlock()
	switch {
	case status == http.StatusServiceUnavailable:
		w.Header().Set("Retry-After", f.retryAfter)
		http.Error(w, "no guard serving the block has applied the host yet; send the admission again", status)
	case status != 0:
		http.Error(w, "could not admit the host", status)
	case body.Outputs[secretOutput] != "":
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "output apiToken is secret, so it is never handed over", "code": "secret-output"})
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"host": *body.Host, "port": body.Port, "versions": []string{"1.0.0"}})
	}
}

func (f *fakeAdmissions) requests() []admissionTaken {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]admissionTaken(nil), f.taken...)
}

func (f *fakeAdmissions) call(ctx context.Context) context.Context {
	return events.WithEnvelope(ctx, events.Envelope{
		SubscriptionID: handoverSubscription,
		Callback:       &events.Callback{URL: f.URL + "/v1/webhooks/operator-events", Token: handoverToken},
	})
}

var logsSourceHandover = contract.Handover{Host: "a1b2c3.logs.example.cloud", Port: 443, Outputs: map[string]string{"logsSourceId": "a1b2c3"}}

func wantAdmissions(n int, h contract.Handover) []admissionTaken {
	one := admissionTaken{"/v1/subscriptions/" + handoverSubscription + "/reach-admissions", "Bearer " + handoverToken, h.Host, h.Port, h.Outputs}
	out := make([]admissionTaken, n)
	for i := range out {
		out[i] = one
	}
	return out
}

func TestHandOver_PostsTheValueAndHostToTheSubscriptionsAdmissionRouteWithTheCallbackToken(t *testing.T) {
	platform := newFakeAdmissions(t)

	if err := handler.HandOver(platform.call(context.Background()), logsSourceHandover); err != nil {
		t.Fatalf("HandOver = %v, want nil", err)
	}

	if got, want := platform.requests(), wantAdmissions(1, logsSourceHandover); !reflect.DeepEqual(got, want) {
		t.Errorf("the platform took %+v, want %+v", got, want)
	}
}

func TestHandOver_ASecretOutputTheRouteRefusesIsARefusalCarryingItsCode(t *testing.T) {
	platform := newFakeAdmissions(t)
	secret := contract.Handover{Host: "a1b2c3.logs.example.cloud", Port: 443, Outputs: map[string]string{secretOutput: "a1b2c3"}}

	err := handler.HandOver(platform.call(context.Background()), secret)

	var refused *handler.Refused
	if !errors.As(err, &refused) || refused.Class != "secret-output" {
		t.Fatalf("HandOver = %v, want a refusal of class secret-output", err)
	}
	if !strings.Contains(refused.Detail, "never handed over") {
		t.Errorf("the refusal's detail %q does not carry the platform's reason", refused.Detail)
	}
	if got := len(platform.requests()); got != 1 {
		t.Errorf("the platform took %d admissions, want 1, since a refusal is never sent again", got)
	}
}

func TestHandOver_AServerErrorIsAnErrorNamingTheStatusAfterOneRequest(t *testing.T) {
	platform := newFakeAdmissions(t, http.StatusInternalServerError)

	err := handler.HandOver(platform.call(context.Background()), logsSourceHandover)

	if err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("HandOver = %v, want an error naming 500", err)
	}
	var refused *handler.Refused
	if errors.As(err, &refused) {
		t.Errorf("HandOver = %v, a refusal, want a retryable error", err)
	}
	if got := len(platform.requests()); got != 1 {
		t.Errorf("the platform took %d admissions, want 1", got)
	}
}

func TestHandOver_SendsTheAdmissionAgainWhileTheRouteAnswersThatNoGuardAppliedTheHostYet(t *testing.T) {
	platform := newFakeAdmissions(t, http.StatusServiceUnavailable, http.StatusServiceUnavailable)

	if err := handler.HandOver(platform.call(context.Background()), logsSourceHandover); err != nil {
		t.Fatalf("HandOver = %v, want nil once the third admission is answered 200", err)
	}

	if got, want := platform.requests(), wantAdmissions(3, logsSourceHandover); !reflect.DeepEqual(got, want) {
		t.Errorf("the platform took %+v, want %+v", got, want)
	}
}

func TestHandOver_GivesUpAfterFiveAdmissionsWhileNoGuardHoldsTheHost(t *testing.T) {
	unavailable := http.StatusServiceUnavailable
	platform := newFakeAdmissions(t, unavailable, unavailable, unavailable, unavailable, unavailable, unavailable)

	err := handler.HandOver(platform.call(context.Background()), logsSourceHandover)

	if err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("HandOver = %v, want an error naming 503", err)
	}
	if got := len(platform.requests()); got != 5 {
		t.Errorf("the platform took %d admissions, want 5", got)
	}
}

func TestHandOver_WaitsTheSecondsTheRoutesRetryAfterNamesBeforeSendingAgain(t *testing.T) {
	platform := newFakeAdmissions(t, http.StatusServiceUnavailable)
	platform.retryAfter = "1"
	start := time.Now()

	if err := handler.HandOver(platform.call(context.Background()), logsSourceHandover); err != nil {
		t.Fatalf("HandOver = %v, want nil once the second admission is answered 200", err)
	}

	if waited := time.Since(start); waited < time.Second {
		t.Errorf("HandOver sent the admission again after %s, want at least the 1s Retry-After names", waited)
	}
}

func TestHandOver_APlatformItCannotReachIsAnErrorAndNoRefusal(t *testing.T) {
	platform := newFakeAdmissions(t)
	ctx := platform.call(context.Background())
	platform.Close()

	err := handler.HandOver(ctx, logsSourceHandover)

	var refused *handler.Refused
	if err == nil || errors.As(err, &refused) {
		t.Errorf("HandOver = %v, want an error that is no refusal", err)
	}
}

func TestHandOver_SendsNothingForACallThatMayNotHandOver(t *testing.T) {
	platform := newFakeAdmissions(t)
	cases := []struct {
		name     string
		ctx      context.Context
		handover contract.Handover
		want     error
	}{
		{"a validate that settles no verb", contract.WithReadOnly(platform.call(context.Background())), logsSourceHandover, contract.ErrReadOnly},
		{"a call with no events callback", events.WithEnvelope(context.Background(), events.Envelope{SubscriptionID: handoverSubscription}), logsSourceHandover, nil},
		{"a call naming no subscription", events.WithEnvelope(context.Background(), events.Envelope{
			Callback: &events.Callback{URL: platform.URL + "/v1/webhooks/operator-events", Token: handoverToken},
		}), logsSourceHandover, nil},
		{"a hand-over naming no value", platform.call(context.Background()), contract.Handover{Host: "api.example.cloud", Port: 443}, nil},
		{"a value that is no single DNS label", platform.call(context.Background()),
			contract.Handover{Host: "a1b2c3.logs.example.cloud", Port: 443, Outputs: map[string]string{"logsSourceId": "A1B2C3.example"}}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := handler.HandOver(tc.ctx, tc.handover)

			if err == nil || (tc.want != nil && !errors.Is(err, tc.want)) {
				t.Errorf("HandOver = %v, want an error wrapping %v", err, tc.want)
			}
		})
	}
	if got := platform.requests(); len(got) != 0 {
		t.Errorf("the platform took %+v, want nothing", got)
	}
}
