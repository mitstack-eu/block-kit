package platformstandin_test

// A scratch run refuses a missing token before calling Hetzner, replaces only its own leftover server, and deletes only that server on close.

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud/cloudtest"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

const hetznerToken = "scratch-hetzner-token"

func TestStart_RefusesAMissingHetznerTokenBeforeAnyHetznerCallAndNamesTheVariable(t *testing.T) {
	var calls atomic.Int32
	hetzner := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(hetzner.Close)
	cfg := platformstandin.Config{Run: "run-a", HetznerEndpoint: hetzner.URL + "/v1", Getenv: func(string) string { return "" }}

	_, err := cfg.Start(context.Background())

	if err == nil || !strings.Contains(err.Error(), "HCLOUD_SCRATCH_TOKEN") {
		t.Errorf("Start with no Hetzner token = %v; want an error naming HCLOUD_SCRATCH_TOKEN", err)
	}
	if n := calls.Load(); n != 0 {
		t.Errorf("Start with no Hetzner token made %d calls to Hetzner; want none", n)
	}
}

func TestStart_ReplacesALeftoverServerOfTheSameRunAndCloseDeletesOnlyItsOwnServer(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	leftover := f.AddServer("platform-standin-run-a", map[string]string{platformstandin.RunLabel: "run-a"})
	otherRun := f.AddServer("platform-standin-run-b", map[string]string{platformstandin.RunLabel: "run-b"})
	unrelated := f.AddServer("someone-elses", map[string]string{"role": "web"})
	cfg := platformstandin.Config{Run: "run-a", HetznerEndpoint: f.URL(), Getenv: func(name string) string {
		if name == platformstandin.TokenVariable {
			return hetznerToken
		}
		return ""
	}}
	var deliveredTo []string
	platformstandin.SetDelivery(&cfg, func(_ context.Context, address string) error {
		deliveredTo = append(deliveredTo, address)
		return nil
	})

	standIn, err := cfg.Start(context.Background())
	if err != nil {
		t.Fatalf("Start = %v", err)
	}
	held := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.Servers]
	closeErr := standIn.Close(context.Background())

	if len(held) != 1 || held[0] == leftover {
		t.Errorf("run-a held servers %v after Start; want one new server in place of leftover %d", held, leftover)
	}
	if len(deliveredTo) != 1 || standIn.Origin != "https://"+deliveredTo[0] || standIn.Token == "" {
		t.Errorf("Start delivered to %v and serves %q with a token set %t; want one delivery, served at https://<its address> with a token", deliveredTo, standIn.Origin, standIn.Token != "")
	}
	if remaining := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.Servers]; closeErr != nil || len(remaining) != 0 {
		t.Errorf("Close = %v and left run-a's servers %v; want them deleted", closeErr, remaining)
	}
	for _, id := range []int64{otherRun, unrelated} {
		if _, ok := f.Object(cloudtest.Servers, id); !ok {
			t.Errorf("server %d of another run or owner was deleted", id)
		}
	}
}
