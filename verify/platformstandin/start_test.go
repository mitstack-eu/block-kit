package platformstandin_test

// A scratch run refuses a missing token or address, makes its server with its own labelled SSH key, and replaces and deletes only its own server and key.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud/cloudtest"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

const hetznerToken = "scratch-hetzner-token"

func scratchConfig(f *cloudtest.Fake, run string) platformstandin.Config {
	return platformstandin.Config{Run: run, HetznerEndpoint: f.URL(), Getenv: func(name string) string {
		if name == platformstandin.TokenVariable {
			return hetznerToken
		}
		return ""
	}}
}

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
	cfg := scratchConfig(f, "run-a")
	var deliveredTo []string
	platformstandin.SetDelivery(&cfg, func(_ context.Context, address, _ string) error {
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

func TestStart_MakesTheServerWithTheRunsLabelledKeyAndCloseDeletesOnlyThatKey(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	leftover := f.AddSSHKey("platform-standin-run-a", map[string]string{platformstandin.RunLabel: "run-a"})
	otherRun := f.AddSSHKey("platform-standin-run-b", map[string]string{platformstandin.RunLabel: "run-b"})
	cfg := scratchConfig(f, "run-a")
	var loggedInWith string
	platformstandin.SetDelivery(&cfg, func(_ context.Context, _, authorizedKey string) error {
		loggedInWith = authorizedKey
		return nil
	})

	standIn, err := cfg.Start(context.Background())
	if err != nil {
		t.Fatalf("Start = %v", err)
	}
	keys := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.SSHKeys]
	if len(keys) != 1 || keys[0] == leftover {
		t.Fatalf("run-a held SSH keys %v after Start; want one new key in place of leftover %d", keys, leftover)
	}
	key, _ := f.Object(cloudtest.SSHKeys, keys[0])
	closeErr := standIn.Close(context.Background())

	if loggedInWith == "" || key["public_key"] != loggedInWith {
		t.Errorf("run-a's key at Hetzner is %v; want the public key the delivery logs in with, %q", key["public_key"], loggedInWith)
	}
	if admitted := f.Created(cloudtest.Servers)[0]["ssh_keys"]; !slices.Equal(admitted.([]any), []any{float64(keys[0])}) {
		t.Errorf("the server's create body names ssh_keys %v; want run-a's key %d alone", admitted, keys[0])
	}
	if remaining := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.SSHKeys]; closeErr != nil || len(remaining) != 0 {
		t.Errorf("Close = %v and left run-a's SSH keys %v; want them deleted", closeErr, remaining)
	}
	if _, ok := f.Object(cloudtest.SSHKeys, otherRun); !ok {
		t.Errorf("SSH key %d of another run was deleted", otherRun)
	}
}

func TestStart_RefusesAServerHetznerReportsWithNoPublicAddressAndDeletesWhatItMade(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	fake, _ := url.Parse(strings.TrimSuffix(f.URL(), "/v1"))
	proxy := httputil.NewSingleHostReverseProxy(fake)
	proxy.ModifyResponse = func(r *http.Response) error {
		if r.Request.Method != http.MethodPost || !strings.HasSuffix(r.Request.URL.Path, "/servers") {
			return nil
		}
		var answer map[string]any
		if err := json.NewDecoder(r.Body).Decode(&answer); err != nil {
			return err
		}
		answer["server"].(map[string]any)["public_net"] = map[string]any{"ipv4": nil}
		body, err := json.Marshal(answer)
		r.Body, r.ContentLength = io.NopCloser(bytes.NewReader(body)), int64(len(body))
		r.Header.Del("Content-Length")
		return err
	}
	hetzner := httptest.NewServer(proxy)
	t.Cleanup(hetzner.Close)
	cfg := scratchConfig(f, "run-a")
	cfg.HetznerEndpoint = hetzner.URL + "/v1"
	var delivered bool
	platformstandin.SetDelivery(&cfg, func(context.Context, string, string) error {
		delivered = true
		return nil
	})

	_, err := cfg.Start(context.Background())

	if err == nil || !strings.Contains(err.Error(), "has no public IPv4 address") {
		t.Errorf("Start with a server reported without an address = %v; want an error saying it has no public IPv4 address", err)
	}
	if delivered {
		t.Error("Start delivered the stand-in to a server with no address; want it stopped before the delivery")
	}
	if left := f.Held(platformstandin.RunLabel + "=run-a"); len(f.Created(cloudtest.Servers)) != 1 || len(left[cloudtest.Servers])+len(left[cloudtest.SSHKeys]) != 0 {
		t.Errorf("Start made %d servers and left run-a's resources %v; want one server made, then it and its key deleted", len(f.Created(cloudtest.Servers)), left)
	}
}

func TestStart_AFailedStartDeletesTheServerAndKeyItMade(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	cfg := scratchConfig(f, "run-a")
	platformstandin.SetDelivery(&cfg, func(context.Context, string, string) error {
		return errors.New("the server never answered SSH")
	})

	_, err := cfg.Start(context.Background())

	if err == nil || !strings.Contains(err.Error(), "the server never answered SSH") {
		t.Errorf("Start with a failed delivery = %v; want the delivery's error", err)
	}
	if made := len(f.Created(cloudtest.Servers)) + len(f.Created(cloudtest.SSHKeys)); made != 2 {
		t.Fatalf("Start made %d servers and keys before the delivery; want one of each", made)
	}
	if left := f.Held(platformstandin.RunLabel + "=run-a"); len(left[cloudtest.Servers])+len(left[cloudtest.SSHKeys]) != 0 {
		t.Errorf("a failed Start left run-a's resources %v; want its server and key deleted", left)
	}
}
