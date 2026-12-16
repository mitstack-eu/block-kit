package cloud_test

// A caller makes a labelled server with an address that dies with it, lists its servers by those labels and deletes only them.

import (
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud/cloudtest"
)

func TestCreateServer_MakesALabelledServerAndReturnsItsPublicIPv4(t *testing.T) {
	f, c := newFake(t)
	want := cloud.ServerSpec{Name: "host-a", ServerType: "cx23", Image: "ubuntu-24.04", Location: "nbg1", UserData: "#cloud-config\n", Labels: ours}

	server, err := c.CreateServer(ctx, want)

	if err != nil {
		t.Fatalf("CreateServer = %v", err)
	}
	stored, ok := f.Object(cloudtest.Servers, server.ID)
	if !ok {
		t.Fatalf("CreateServer returned server %d, which Hetzner does not hold", server.ID)
	}
	ipv4 := stored["public_net"].(map[string]any)["ipv4"].(map[string]any)["ip"]
	if server.IPv4 != ipv4 || server.Name != "host-a" {
		t.Errorf("CreateServer = %+v; want the name host-a and the address Hetzner assigned, %v", server, ipv4)
	}
	body := f.Created(cloudtest.Servers)[0]
	if body["user_data"] != want.UserData || body["server_type"] != "cx23" || body["image"] != "ubuntu-24.04" || body["location"] != "nbg1" {
		t.Errorf("the create body is %v; want the spec's type, image, location and user data", body)
	}
}

func TestDeleteServers_DeletesOnlyTheServersOfTheseLabels(t *testing.T) {
	f, c := newFake(t)
	mine := f.AddServer("host-a", ours)
	other := f.AddServer("host-b", theirs)

	listed, err := c.Servers(ctx, ours)
	if err != nil || len(listed) != 1 || listed[0].ID != mine {
		t.Fatalf("Servers(ours) = %+v, %v; want server %d alone", listed, err, mine)
	}
	if err := c.DeleteServers(ctx, ours); err != nil {
		t.Fatalf("DeleteServers = %v", err)
	}

	if _, held := f.Object(cloudtest.Servers, mine); held {
		t.Errorf("server %d of these labels is still held", mine)
	}
	if _, held := f.Object(cloudtest.Servers, other); !held {
		t.Errorf("server %d of other labels was deleted", other)
	}
}

func TestServersAndDeleteServers_RefuseNoLabelsBeforeCallingHetzner(t *testing.T) {
	f, c := newFake(t)
	f.AddServer("host-a", ours)

	_, listErr := c.Servers(ctx, nil)
	deleteErr := c.DeleteServers(ctx, map[string]string{})

	if listErr == nil || deleteErr == nil {
		t.Errorf("Servers = %v and DeleteServers = %v with no labels; want both refused, since no labels select every server in the project", listErr, deleteErr)
	}
	if writes := f.Writes(); !slices.Equal(writes, nil) {
		t.Errorf("a call with no labels wrote %v to Hetzner", writes)
	}
}
