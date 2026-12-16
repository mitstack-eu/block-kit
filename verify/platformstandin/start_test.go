package platformstandin_test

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
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func started(t *testing.T, f *cloudtest.Fake, run string) *platformstandin.Scratch {
	t.Helper()
	cfg := scratchConfig(f, run)
	platformstandin.SetDelivery(&cfg, func(context.Context, string, string) error { return nil })
	standIn, err := cfg.Start(context.Background())
	if err != nil {
		t.Fatalf("Start = %v", err)
	}
	return standIn
}

func appliedFirewalls(t *testing.T, f *cloudtest.Fake, serverID int64) []int64 {
	t.Helper()
	server, ok := f.Object(cloudtest.Servers, serverID)
	if !ok {
		t.Fatalf("server %d is gone", serverID)
	}
	var ids []int64
	for _, fw := range server["public_net"].(map[string]any)["firewalls"].([]any) {
		ids = append(ids, fw.(map[string]any)["id"].(int64))
	}
	return ids
}

func TestCutOutbound_AppliesARunFirewallAdmittingOnlyOutboundICMPAndCloseRemovesItLeavingTheServer(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	server := f.AddServer("block-server", map[string]string{"role": "web"})
	standIn := started(t, f, "run-a")

	cutErr := standIn.CutOutbound(context.Background(), server)
	runFirewalls := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.Firewalls]
	applied := appliedFirewalls(t, f, server)
	closeErr := standIn.Close(context.Background())

	if cutErr != nil {
		t.Fatalf("CutOutbound = %v", cutErr)
	}
	if len(runFirewalls) != 1 || !slices.Equal(applied, runFirewalls) {
		t.Errorf("run-a holds firewalls %v and server %d has %v applied; want one run firewall, applied to the server", runFirewalls, server, applied)
	}
	wantRules := []any{map[string]any{"direction": "out", "protocol": "icmp", "destination_ips": []any{"0.0.0.0/0", "::/0"}}}
	if rules := f.Created(cloudtest.Firewalls)[0]["rules"]; !reflect.DeepEqual(rules, wantRules) {
		t.Errorf("the firewall's rules are %v; want %v, one outbound ICMP rule, so Hetzner drops every other outbound packet", rules, wantRules)
	}
	if left := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.Firewalls]; closeErr != nil || len(left) != 0 {
		t.Errorf("Close = %v and left run-a's firewalls %v; want them removed", closeErr, left)
	}
	if left := appliedFirewalls(t, f, server); len(left) != 0 {
		t.Errorf("server %d still has firewalls %v applied after Close; want none, and the server kept", server, left)
	}
}

func TestStart_RemovesAFirewallAnEarlierStartOfTheRunLeftAppliedToAServer(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	server := f.AddServer("block-server", map[string]string{"role": "web"})
	earlier := started(t, f, "run-a")
	if err := earlier.CutOutbound(context.Background(), server); err != nil {
		t.Fatalf("CutOutbound = %v", err)
	}

	started(t, f, "run-a")

	if left := f.Held(platformstandin.RunLabel + "=run-a")[cloudtest.Firewalls]; len(left) != 0 {
		t.Errorf("run-a still holds firewalls %v after a new Start; want the earlier run's firewall removed", left)
	}
	if left := appliedFirewalls(t, f, server); len(left) != 0 {
		t.Errorf("server %d still has firewalls %v applied after a new Start; want none", server, left)
	}
}

func TestCutOutbound_GivesUpAtItsOwnLimitWhenHetznerNeverAnswersUnderACallerContextWithNoDeadline(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	f.Hook = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/firewalls" {
			return false
		}
		// The server sees the caller leave only once the body is read, which is what ends the request's context.
		_, _ = io.Copy(io.Discard, r.Body)
		<-r.Context().Done()
		return true
	}
	server := f.AddServer("block-server", map[string]string{"role": "web"})
	standIn := started(t, f, "run-a")
	platformstandin.SetCutLimit(standIn, 50*time.Millisecond)

	err := standIn.CutOutbound(context.Background(), server)

	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), strconv.FormatInt(server, 10)) {
		t.Errorf("CutOutbound against a Hetzner that never answers = %v; want context.DeadlineExceeded, naming server %d", err, server)
	}
}

func TestClose_GivesUpOnACutRemovalHetznerNeverFinishesAndStillDeletesTheRunsServerAndKeyUnderTheirOwnLimit(t *testing.T) {
	f := cloudtest.New(t, hetznerToken)
	server := f.AddServer("block-server", map[string]string{"role": "web"})
	standIn := started(t, f, "run-a")
	if err := standIn.CutOutbound(context.Background(), server); err != nil {
		t.Fatalf("CutOutbound = %v", err)
	}
	f.Hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/v1/actions/") {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"action": {"id": 1, "command": "remove_firewall", "status": "running"}}`))
		return true
	}
	platformstandin.SetCloseLimit(standIn, 50*time.Millisecond)

	err := standIn.Close(context.Background())

	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Close while Hetzner never finishes removing the cut = %v; want context.DeadlineExceeded from the removal's own limit", err)
	}
	if left := f.Held(platformstandin.RunLabel + "=run-a"); len(left[cloudtest.Servers])+len(left[cloudtest.SSHKeys]) != 0 {
		t.Errorf("after Close the run still holds %v; want its server and SSH key deleted though removing the cut ran out of time", left)
	}
}
