package cloud_test

// A caller registers a labelled SSH key that a server it makes admits, and deletes only the keys of its labels.

import (
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud/cloudtest"
)

const publicKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

func TestCreateSSHKey_RegistersALabelledKeyThatAServerMadeWithItAdmits(t *testing.T) {
	f, c := newFake(t)

	key, err := c.CreateSSHKey(ctx, cloud.SSHKeySpec{Name: "key-a", PublicKey: publicKey, Labels: ours})
	if err != nil {
		t.Fatalf("CreateSSHKey = %v", err)
	}
	_, err = c.CreateServer(ctx, cloud.ServerSpec{Name: "host-a", ServerType: "cx23", Image: "ubuntu-24.04", Location: "nbg1", SSHKeys: []int64{key.ID}, Labels: ours})
	if err != nil {
		t.Fatalf("CreateServer = %v", err)
	}

	stored, ok := f.Object(cloudtest.SSHKeys, key.ID)
	if !ok || stored["public_key"] != publicKey || stored["name"] != "key-a" {
		t.Fatalf("CreateSSHKey returned key %d, which Hetzner holds as %v; want key-a with the given public key", key.ID, stored)
	}
	if held := f.Held("block=b,subscription=sub_a")[cloudtest.SSHKeys]; !slices.Equal(held, []int64{key.ID}) {
		t.Errorf("the keys of these labels are %v; want key %d", held, key.ID)
	}
	if admitted := f.Created(cloudtest.Servers)[0]["ssh_keys"]; !slices.Equal(admitted.([]any), []any{float64(key.ID)}) {
		t.Errorf("the server's create body names ssh_keys %v; want key %d alone", admitted, key.ID)
	}
}

func TestDeleteSSHKeys_DeletesOnlyTheKeysOfTheseLabels(t *testing.T) {
	f, c := newFake(t)
	mine := f.AddSSHKey("key-a", ours)
	other := f.AddSSHKey("key-b", theirs)

	err := c.DeleteSSHKeys(ctx, ours)

	if err != nil {
		t.Fatalf("DeleteSSHKeys = %v", err)
	}
	if _, held := f.Object(cloudtest.SSHKeys, mine); held {
		t.Errorf("key %d of these labels is still held", mine)
	}
	if _, held := f.Object(cloudtest.SSHKeys, other); !held {
		t.Errorf("key %d of other labels was deleted", other)
	}
}

func TestCreateSSHKeyAndDeleteSSHKeys_RefuseNoLabelsBeforeCallingHetzner(t *testing.T) {
	f, c := newFake(t)
	f.AddSSHKey("key-a", ours)

	_, createErr := c.CreateSSHKey(ctx, cloud.SSHKeySpec{Name: "key-b", PublicKey: publicKey})
	deleteErr := c.DeleteSSHKeys(ctx, nil)

	if createErr == nil || deleteErr == nil {
		t.Errorf("CreateSSHKey = %v and DeleteSSHKeys = %v with no labels; want both refused, since no labels select every key in the project", createErr, deleteErr)
	}
	if writes := f.Writes(); !slices.Equal(writes, nil) {
		t.Errorf("a call with no labels wrote %v to Hetzner", writes)
	}
}
