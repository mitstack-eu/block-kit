package cloud_test

// A caller applies a labelled firewall to servers and returns once Hetzner applied it, and deletes only the firewalls of its labels, each removed from its servers first.

import (
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud/cloudtest"
)

var outboundICMPOnly = []cloud.FirewallRule{{Direction: "out", Protocol: "icmp", DestinationIPs: []string{"0.0.0.0/0", "::/0"}}}

func firewallsOf(t *testing.T, f *cloudtest.Fake, serverID int64) []int64 {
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

// countActionReads counts each read of an action, the call a waiter makes until Hetzner finishes it.
func countActionReads(f *cloudtest.Fake) *atomic.Int32 {
	var reads atomic.Int32
	f.Hook = func(_ http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/actions/") {
			reads.Add(1)
		}
		return false
	}
	return &reads
}

func TestCreateFirewall_AppliesALabelledFirewallToTheServersAndReturnsOnceHetznerFinishedApplyingIt(t *testing.T) {
	f, c := newFake(t)
	server := f.AddServer("host-a", ours)
	reads := countActionReads(f)

	fw, err := c.CreateFirewall(ctx, cloud.FirewallSpec{Name: "cut-a", Labels: ours, Rules: outboundICMPOnly, Servers: []int64{server}})

	if err != nil {
		t.Fatalf("CreateFirewall = %v", err)
	}
	if applied := firewallsOf(t, f, server); !slices.Equal(applied, []int64{fw.ID}) {
		t.Errorf("server %d has firewalls %v applied; want firewall %d", server, applied, fw.ID)
	}
	if reads.Load() == 0 {
		t.Error("CreateFirewall read no action; want it to wait for Hetzner's apply action to finish")
	}
	body := f.Created(cloudtest.Firewalls)[0]
	wantRules := []any{map[string]any{"direction": "out", "protocol": "icmp", "destination_ips": []any{"0.0.0.0/0", "::/0"}}}
	wantApply := []any{map[string]any{"type": "server", "server": map[string]any{"id": float64(server)}}}
	if !reflect.DeepEqual(body["rules"], wantRules) || !reflect.DeepEqual(body["apply_to"], wantApply) || body["name"] != "cut-a" {
		t.Errorf("the firewall's create body is %v; want name cut-a, rules %v and apply_to %v", body, wantRules, wantApply)
	}
	if held := f.Held("block=b,subscription=sub_a")[cloudtest.Firewalls]; !slices.Equal(held, []int64{fw.ID}) {
		t.Errorf("the firewalls of these labels are %v; want firewall %d", held, fw.ID)
	}
}

func TestCreateFirewall_FailsNamingHetznersErrorWhenTheApplyActionFails(t *testing.T) {
	f, c := newFake(t)
	server := f.AddServer("host-a", ours)
	f.Hook = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/v1/actions/") {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"action": {"id": 1, "command": "apply_firewall", "status": "error", "error": {"code": "server_locked", "message": "the server is locked"}}}`))
		return true
	}

	_, err := c.CreateFirewall(ctx, cloud.FirewallSpec{Name: "cut-a", Labels: ours, Rules: outboundICMPOnly, Servers: []int64{server}})

	if err == nil || !strings.Contains(err.Error(), "server_locked") || !strings.Contains(err.Error(), "the server is locked") {
		t.Errorf("CreateFirewall with a failed apply action = %v; want an error naming Hetzner's code and message", err)
	}
}

func TestCreateFirewall_FailsNamingTheStatusWhenAnActionEndsNeitherSucceededNorFailed(t *testing.T) {
	for _, tc := range []struct{ name, answer, want string }{
		{"an unknown status", `{"action": {"id": 1, "command": "apply_firewall", "status": "paused"}}`, `"paused"`},
		{"no action member", `{}`, `""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t)
			server := f.AddServer("host-a", ours)
			f.Hook = func(w http.ResponseWriter, r *http.Request) bool {
				if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/v1/actions/") {
					return false
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(tc.answer))
				return true
			}

			_, err := c.CreateFirewall(ctx, cloud.FirewallSpec{Name: "cut-a", Labels: ours, Rules: outboundICMPOnly, Servers: []int64{server}})

			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("CreateFirewall when the action read answers %s = %v; want an error naming the status %s, since only success means applied", tc.answer, err, tc.want)
			}
		})
	}
}

func TestDeleteFirewalls_RemovesEachOfTheseLabelsFromItsServersThenDeletesItAndKeepsOtherLabels(t *testing.T) {
	f, c := newFake(t)
	server := f.AddServer("host-a", ours)
	mine, err := c.CreateFirewall(ctx, cloud.FirewallSpec{Name: "cut-a", Labels: ours, Rules: outboundICMPOnly, Servers: []int64{server}})
	if err != nil {
		t.Fatalf("CreateFirewall = %v", err)
	}
	other, err := c.CreateFirewall(ctx, cloud.FirewallSpec{Name: "cut-b", Labels: theirs, Rules: outboundICMPOnly, Servers: []int64{server}})
	if err != nil {
		t.Fatalf("CreateFirewall = %v", err)
	}

	err = c.DeleteFirewalls(ctx, ours)

	if err != nil {
		t.Fatalf("DeleteFirewalls = %v", err)
	}
	if _, held := f.Object(cloudtest.Firewalls, mine.ID); held {
		t.Errorf("firewall %d of these labels is still held", mine.ID)
	}
	if _, held := f.Object(cloudtest.Firewalls, other.ID); !held {
		t.Errorf("firewall %d of other labels was deleted", other.ID)
	}
	if applied := firewallsOf(t, f, server); !slices.Equal(applied, []int64{other.ID}) {
		t.Errorf("server %d has firewalls %v applied; want only firewall %d of other labels", server, applied, other.ID)
	}
}

func TestCreateFirewallAndDeleteFirewalls_RefuseNoLabelsBeforeCallingHetzner(t *testing.T) {
	f, c := newFake(t)
	server := f.AddServer("host-a", ours)

	_, createErr := c.CreateFirewall(ctx, cloud.FirewallSpec{Name: "cut-a", Rules: outboundICMPOnly, Servers: []int64{server}})
	deleteErr := c.DeleteFirewalls(ctx, nil)

	if createErr == nil || deleteErr == nil {
		t.Errorf("CreateFirewall = %v and DeleteFirewalls = %v with no labels; want both refused, since no labels select every firewall in the project", createErr, deleteErr)
	}
	if writes := f.Writes(); !slices.Equal(writes, nil) {
		t.Errorf("a call with no labels wrote %v to Hetzner", writes)
	}
}
