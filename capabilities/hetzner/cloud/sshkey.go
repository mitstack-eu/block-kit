package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
)

// SSHKey is one key in the project's SSH key store.
type SSHKey struct {
	ID        int64
	Name      string
	PublicKey string
}

// SSHKeySpec names a key to register, its PublicKey in OpenSSH authorized_keys form, and Labels are how every later call finds it.
type SSHKeySpec struct {
	Name, PublicKey string
	Labels          map[string]string
}

type wireSSHKey struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	PublicKey string `json:"public_key"`
}

// CreateSSHKey registers the key in the project's store, where a server naming its id in ServerSpec.SSHKeys finds it.
func (c *Client) CreateSSHKey(ctx context.Context, spec SSHKeySpec) (SSHKey, error) {
	if len(spec.Labels) == 0 {
		return SSHKey{}, fmt.Errorf("registering SSH key %s: no labels name it, so nothing could find it to delete it", spec.Name)
	}
	var answer struct {
		Key wireSSHKey `json:"ssh_key"`
	}
	body := map[string]any{"name": spec.Name, "public_key": spec.PublicKey, "labels": spec.Labels}
	if err := c.do(ctx, http.MethodPost, "/ssh_keys", nil, body, &answer); err != nil {
		return SSHKey{}, fmt.Errorf("registering SSH key %s: %w", spec.Name, err)
	}
	return SSHKey{ID: answer.Key.ID, Name: answer.Key.Name, PublicKey: answer.Key.PublicKey}, nil
}

// DeleteSSHKeys deletes every key of these labels, and refuses no labels.
func (c *Client) DeleteSSHKeys(ctx context.Context, labels map[string]string) error {
	keys, err := listLabelled[wireSSHKey](ctx, c, "ssh_keys", labels)
	if err != nil {
		return err
	}
	var errs []error
	for _, k := range keys {
		err := c.do(ctx, http.MethodDelete, "/ssh_keys/"+strconv.FormatInt(k.ID, 10), nil, nil, nil)
		if err != nil && ErrorCode(err) != "not_found" {
			errs = append(errs, fmt.Errorf("deleting SSH key %d (%s): %w", k.ID, k.Name, err))
		}
	}
	return errors.Join(errs...)
}
