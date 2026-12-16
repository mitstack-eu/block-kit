package cloud

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
)

// Server is one Cloud server, with the public IPv4 Hetzner assigned it.
type Server struct {
	ID     int64
	Name   string
	Status string
	IPv4   string
}

// ServerSpec names a server to make. It takes an IPv4 address that dies with it and no firewall, and Labels are how every later call finds it.
type ServerSpec struct {
	Name, ServerType, Image, Location, UserData string
	Labels                                      map[string]string
}

type wireServer struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status"`
	PublicNet struct {
		IPv4 struct {
			IP string `json:"ip"`
		} `json:"ipv4"`
	} `json:"public_net"`
}

func (w wireServer) server() Server {
	return Server{ID: w.ID, Name: w.Name, Status: w.Status, IPv4: w.PublicNet.IPv4.IP}
}

// CreateServer makes the server and returns it as Hetzner first reports it, which may be before it has booted.
func (c *Client) CreateServer(ctx context.Context, spec ServerSpec) (Server, error) {
	if len(spec.Labels) == 0 {
		return Server{}, fmt.Errorf("creating server %s: no labels name it, so nothing could find it to delete it", spec.Name)
	}
	body := map[string]any{
		"name": spec.Name, "server_type": spec.ServerType, "image": spec.Image, "location": spec.Location,
		"user_data": spec.UserData, "labels": spec.Labels, "start_after_create": true,
		"public_net": map[string]any{"enable_ipv4": true, "enable_ipv6": false},
	}
	var answer struct {
		Server wireServer `json:"server"`
	}
	if err := c.do(ctx, http.MethodPost, "/servers", nil, body, &answer); err != nil {
		return Server{}, fmt.Errorf("creating server %s: %w", spec.Name, err)
	}
	return answer.Server.server(), nil
}

// Servers lists every server of these labels, and refuses no labels.
func (c *Client) Servers(ctx context.Context, labels map[string]string) ([]Server, error) {
	sel, err := selector(labels)
	if err != nil {
		return nil, err
	}
	var servers []Server
	for page := 1; page != 0; {
		var answer struct {
			Servers []wireServer `json:"servers"`
			Meta    struct {
				Pagination struct {
					NextPage int `json:"next_page"`
				} `json:"pagination"`
			} `json:"meta"`
		}
		query := url.Values{"label_selector": {sel}, "page": {strconv.Itoa(page)}, "per_page": {strconv.Itoa(primaryIPsPerPage)}}
		if err := c.do(ctx, http.MethodGet, "/servers", query, nil, &answer); err != nil {
			return nil, fmt.Errorf("listing servers: %w", err)
		}
		for _, w := range answer.Servers {
			servers = append(servers, w.server())
		}
		page = answer.Meta.Pagination.NextPage
	}
	return servers, nil
}

// DeleteServers asks Hetzner to delete every server of these labels; each is gone once Hetzner's delete action finishes.
func (c *Client) DeleteServers(ctx context.Context, labels map[string]string) error {
	servers, err := c.Servers(ctx, labels)
	if err != nil {
		return err
	}
	var errs []error
	for _, s := range servers {
		err := c.do(ctx, http.MethodDelete, "/servers/"+strconv.FormatInt(s.ID, 10), nil, nil, nil)
		if err != nil && ErrorCode(err) != "not_found" {
			errs = append(errs, fmt.Errorf("deleting server %d (%s): %w", s.ID, s.Name, err))
		}
	}
	return errors.Join(errs...)
}
