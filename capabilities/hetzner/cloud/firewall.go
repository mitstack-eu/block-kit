package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
)

// Firewall is one Cloud firewall.
type Firewall struct {
	ID   int64
	Name string
}

// FirewallRule is one rule as Hetzner takes it: an outbound rule names DestinationIPs, an inbound one SourceIPs, and Port is
// for tcp and udp alone.
type FirewallRule struct {
	Direction      string   `json:"direction"`
	Protocol       string   `json:"protocol"`
	Port           string   `json:"port,omitempty"`
	SourceIPs      []string `json:"source_ips,omitempty"`
	DestinationIPs []string `json:"destination_ips,omitempty"`
}

// FirewallSpec names a firewall to make and the servers it applies to, and Labels are how every later call finds it.
type FirewallSpec struct {
	Name    string
	Labels  map[string]string
	Rules   []FirewallRule
	Servers []int64
}

type wireAppliedServer struct {
	Type   string `json:"type"`
	Server struct {
		ID int64 `json:"id"`
	} `json:"server"`
}

type wireFirewall struct {
	ID        int64               `json:"id"`
	Name      string              `json:"name"`
	AppliedTo []wireAppliedServer `json:"applied_to"`
}

type wireAction struct {
	ID     int64  `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

const (
	actionRunning = "running"
	actionSuccess = "success"
	actionError   = "error"
)

func applyToServers(ids []int64) []map[string]any {
	resources := make([]map[string]any, 0, len(ids))
	for _, id := range ids {
		resources = append(resources, map[string]any{"type": "server", "server": map[string]any{"id": id}})
	}
	return resources
}

// CreateFirewall makes the firewall and returns once Hetzner has applied it to every server the spec names.
func (c *Client) CreateFirewall(ctx context.Context, spec FirewallSpec) (Firewall, error) {
	if len(spec.Labels) == 0 {
		return Firewall{}, fmt.Errorf("creating firewall %s: no labels name it, so nothing could find it to delete it", spec.Name)
	}
	body := map[string]any{"name": spec.Name, "labels": spec.Labels, "rules": spec.Rules, "apply_to": applyToServers(spec.Servers)}
	var answer struct {
		Firewall wireFirewall `json:"firewall"`
		Actions  []wireAction `json:"actions"`
	}
	if err := c.do(ctx, http.MethodPost, "/firewalls", nil, body, &answer); err != nil {
		return Firewall{}, fmt.Errorf("creating firewall %s: %w", spec.Name, err)
	}
	fw := Firewall{ID: answer.Firewall.ID, Name: answer.Firewall.Name}
	what := fmt.Sprintf("firewall %s (%d) to apply to servers %v", spec.Name, fw.ID, spec.Servers)
	return fw, WaitForActions(ctx, c.awaitActions, what, answer.Actions...)
}

// DeleteFirewalls removes every firewall of these labels from the servers it applies to, since Hetzner refuses to delete
// one still applied, then deletes it, and refuses no labels.
func (c *Client) DeleteFirewalls(ctx context.Context, labels map[string]string) error {
	firewalls, err := listLabelled[wireFirewall](ctx, c, "firewalls", labels)
	if err != nil {
		return err
	}
	var errs []error
	for _, fw := range firewalls {
		if err := c.deleteFirewall(ctx, fw); err != nil {
			errs = append(errs, fmt.Errorf("deleting firewall %d (%s): %w", fw.ID, fw.Name, err))
		}
	}
	return errors.Join(errs...)
}

func (c *Client) deleteFirewall(ctx context.Context, fw wireFirewall) error {
	path := "/firewalls/" + strconv.FormatInt(fw.ID, 10)
	var servers []int64
	for _, applied := range fw.AppliedTo {
		if applied.Type == "server" {
			servers = append(servers, applied.Server.ID)
		}
	}
	if len(servers) > 0 {
		var answer struct {
			Actions []wireAction `json:"actions"`
		}
		body := map[string]any{"remove_from": applyToServers(servers)}
		if err := c.do(ctx, http.MethodPost, path+"/actions/remove_from_resources", nil, body, &answer); err != nil {
			return fmt.Errorf("removing it from servers %v: %w", servers, err)
		}
		if err := WaitForActions(ctx, c.awaitActions, fmt.Sprintf("its removal from servers %v", servers), answer.Actions...); err != nil {
			return err
		}
	}
	err := c.do(ctx, http.MethodDelete, path, nil, nil, nil)
	if err != nil && ErrorCode(err) != "not_found" {
		return err
	}
	return nil
}

// awaitActions is this client's waiter for WaitForActions: Hetzner sends no signal when an action finishes, so it reads each
// running one on PollBackoff's growing schedule until it finishes or ctx ends.
func (c *Client) awaitActions(ctx context.Context, actions ...wireAction) error {
	for _, action := range actions {
		for retries := 0; action.Status == actionRunning; retries++ {
			var answer struct {
				Action wireAction `json:"action"`
			}
			if err := c.do(ctx, http.MethodGet, "/actions/"+strconv.FormatInt(action.ID, 10), nil, nil, &answer); err != nil {
				return fmt.Errorf("reading action %d: %w", action.ID, err)
			}
			action = answer.Action
			if action.Status != actionRunning {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("waiting for action %d: %w", action.ID, ctx.Err())
			case <-time.After(PollBackoff(retries)):
			}
		}
		switch action.Status {
		case actionSuccess:
		case actionError:
			return actionFailed(action)
		default:
			return fmt.Errorf("action %d ended with status %q, which is not success", action.ID, action.Status)
		}
	}
	return nil
}

func actionFailed(action wireAction) error {
	if action.Error == nil {
		return fmt.Errorf("action %d failed with no error Hetzner named", action.ID)
	}
	return fmt.Errorf("action %d failed: %s: %s", action.ID, action.Error.Code, action.Error.Message)
}
