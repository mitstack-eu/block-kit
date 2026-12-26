package robot

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	"github.com/mitstack-eu/block-kit/handler"
)

// FirstVLAN and LastVLAN bound the VLAN ids Robot gives a vSwitch.
const (
	FirstVLAN = 4000
	LastVLAN  = 4091
)

const (
	// codeVSwitchInProcess is Robot's refusal of a server added to or taken off a vSwitch while another update runs.
	codeVSwitchInProcess = "VSWITCH_IN_PROCESS"
	// codeNotFound is Robot's answer for a vSwitch or key it does not hold.
	codeNotFound = "NOT_FOUND"
)

type vswitchAnswer struct {
	ID        int64  `json:"id"`
	Name      string `json:"name"`
	VLAN      int    `json:"vlan"`
	Cancelled bool   `json:"cancelled"`
	Server    []struct {
		Number int64  `json:"server_number"`
		Status string `json:"status"`
	} `json:"server"`
	Subnet []struct {
		IP string `json:"ip"`
	} `json:"subnet"`
	CloudNetwork []struct {
		ID int64 `json:"id"`
	} `json:"cloud_network"`
}

func (a vswitchAnswer) vswitch() VSwitch {
	v := VSwitch{ID: a.ID, Name: a.Name, VLAN: a.VLAN, Cancelled: a.Cancelled}
	for _, s := range a.Server {
		v.Servers = append(v.Servers, VSwitchServer{Number: s.Number, Status: s.Status})
	}
	for _, s := range a.Subnet {
		v.Subnets = append(v.Subnets, s.IP)
	}
	for _, n := range a.CloudNetwork {
		v.CloudNetworks = append(v.CloudNetworks, n.ID)
	}
	return v
}

func (c *Client) ListVSwitches(ctx context.Context) ([]VSwitch, error) {
	var answer []vswitchAnswer
	if err := c.do(ctx, http.MethodGet, "/vswitch", nil, &answer); err != nil {
		return nil, err
	}
	out := make([]VSwitch, 0, len(answer))
	for _, a := range answer {
		out = append(out, a.vswitch())
	}
	return out, nil
}

func (c *Client) GetVSwitch(ctx context.Context, id int64) (VSwitch, error) {
	var answer vswitchAnswer
	err := c.do(ctx, http.MethodGet, numbered("/vswitch/", id), nil, &answer)
	return answer.vswitch(), err
}

func (c *Client) CreateVSwitch(ctx context.Context, name string, vlan int) (VSwitch, error) {
	var answer vswitchAnswer
	err := c.do(ctx, http.MethodPost, "/vswitch", url.Values{"name": {name}, "vlan": {strconv.Itoa(vlan)}}, &answer)
	return answer.vswitch(), err
}

func (c *Client) AddVSwitchServer(ctx context.Context, id, number int64) error {
	return c.do(ctx, http.MethodPost, numbered("/vswitch/", id)+"/server", url.Values{"server[]": {strconv.FormatInt(number, 10)}}, nil)
}

func (c *Client) RemoveVSwitchServer(ctx context.Context, id, number int64) error {
	return c.do(ctx, http.MethodDelete, numbered("/vswitch/", id)+"/server", url.Values{"server[]": {strconv.FormatInt(number, 10)}}, nil)
}

// CancelVSwitch cancels the vSwitch at once, which deletes it, and treats one already cancelled or gone as done.
func (c *Client) CancelVSwitch(ctx context.Context, id int64) error {
	err := c.do(ctx, http.MethodDelete, numbered("/vswitch/", id), url.Values{"cancellation_date": {"now"}}, nil)
	if code := ErrorCode(err); code == "CONFLICT" || code == codeNotFound {
		return nil
	}
	return err
}

// Couple finds the oldest vSwitch named name, or creates it on the lowest free VLAN, adds the server, waits until
// Robot reads the server ready on it and cancels each younger one of the name once the oldest carries a Cloud network.
func (c *Client) Couple(ctx context.Context, name string, number int64) (VSwitch, error) {
	ctx = afresh(ctx)
	vs, spares, err := c.namedVSwitch(ctx, name)
	if err != nil {
		return vs, err
	}
	added := false
	err = c.wait(ctx, fmt.Sprintf("server %d to be ready on vSwitch %d", number, vs.ID), func() (bool, error) {
		read, err := c.GetVSwitch(ctx, vs.ID)
		if err != nil {
			return false, fmt.Errorf("reading vSwitch %d: %w", vs.ID, err)
		}
		vs = read
		i := slices.IndexFunc(vs.Servers, func(s VSwitchServer) bool { return s.Number == number })
		if i < 0 && !added {
			err := c.AddVSwitchServer(ctx, vs.ID, number)
			if ErrorCode(err) == codeVSwitchInProcess {
				return false, nil
			}
			added = true
			return false, err
		}
		return i >= 0 && vs.Servers[i].Status == "ready", nil
	})
	if err != nil {
		return vs, err
	}
	return vs, c.cancelSpares(ctx, vs, spares)
}

// startCouple finds or creates the vSwitch as Couple does and adds the server to it once, answering *Settling while
// Robot applies a change to the vSwitch, so it waits on nothing.
func (c *Client) startCouple(ctx context.Context, name string, number int64) error {
	ctx = afresh(ctx)
	named, spares, err := c.namedVSwitch(ctx, name)
	if err != nil {
		return err
	}
	vs, err := c.GetVSwitch(ctx, named.ID)
	if err != nil {
		return fmt.Errorf("reading vSwitch %d: %w", named.ID, err)
	}
	if err := c.cancelSpares(ctx, vs, spares); err != nil {
		return err
	}
	joining := &Settling{What: fmt.Sprintf("server %d joining vSwitch %d", number, vs.ID)}
	i := slices.IndexFunc(vs.Servers, func(s VSwitchServer) bool { return s.Number == number })
	switch {
	case i < 0:
		err := c.AddVSwitchServer(ctx, vs.ID, number)
		switch {
		case ErrorCode(err) == codeVSwitchInProcess:
			return &Settling{What: fmt.Sprintf("an update of vSwitch %d", vs.ID)}
		case err != nil:
			return fmt.Errorf("adding server %d to vSwitch %d: %w", number, vs.ID, err)
		}
		return joining
	case vs.Servers[i].Status == statusInProcess:
		return joining
	case vs.Servers[i].Status != "ready":
		return fmt.Errorf("server %d reads %s on vSwitch %d in Robot, which no later call would see settle", number, vs.Servers[i].Status, vs.ID)
	}
	return nil
}

// namedVSwitch is the oldest vSwitch named name, created on the lowest free VLAN when there is none, and the unused
// younger ones, since Robot documents no refusal of a second one that another instance creates at the same moment.
func (c *Client) namedVSwitch(ctx context.Context, name string) (oldest VSwitch, spares []VSwitch, err error) {
	all, err := c.ListVSwitches(ctx)
	if err != nil {
		return VSwitch{}, nil, fmt.Errorf("listing vSwitches: %w", err)
	}
	named := VSwitchesNamed(name, all)
	if len(named) == 0 {
		if named, err = c.createVSwitch(ctx, name, all); err != nil {
			return VSwitch{}, nil, err
		}
	}
	oldest, spares = named[0], named[1:]
	for _, spare := range spares {
		if err := c.refuseUsed(ctx, spare); err != nil {
			return VSwitch{}, nil, err
		}
	}
	return oldest, spares, nil
}

// VSwitchesNamed are the vSwitches of all that carry name and are not cancelled, the lowest id first, which is the one
// Couple uses. A block puts its Cloud network on that one, and its removal cancels them all.
func VSwitchesNamed(name string, all []VSwitch) []VSwitch {
	named := slices.DeleteFunc(slices.Clone(all), func(v VSwitch) bool { return v.Name != name || v.Cancelled })
	slices.SortFunc(named, func(a, b VSwitch) int { return cmp.Compare(a.ID, b.ID) })
	return named
}

// createVSwitch creates one and lists again, also after a refused create, so an instance that lost the race takes the
// other's.
func (c *Client) createVSwitch(ctx context.Context, name string, all []VSwitch) ([]VSwitch, error) {
	vlan, ok := freeVLAN(all)
	if !ok {
		return nil, handler.Refuse("vlan-exhausted", "every VLAN from %d to %d is taken by a vSwitch in this Robot account, so no vSwitch could be created", FirstVLAN, LastVLAN)
	}
	created, createErr := c.CreateVSwitch(ctx, name, vlan)
	all, err := c.ListVSwitches(ctx)
	if err != nil {
		return nil, errors.Join(createErr, fmt.Errorf("listing vSwitches after creating %s: %w", name, err))
	}
	if named := VSwitchesNamed(name, all); len(named) > 0 {
		return named, nil
	}
	if createErr != nil {
		return nil, fmt.Errorf("creating vSwitch %s: %w", name, createErr)
	}
	return nil, fmt.Errorf("vSwitch %d named %s was created, and Robot does not list it", created.ID, name)
}

// refuseUsed reads the younger vSwitch again and refuses one that holds a server, a booked subnet or a Cloud network.
func (c *Client) refuseUsed(ctx context.Context, younger VSwitch) error {
	read, err := c.GetVSwitch(ctx, younger.ID)
	if ErrorCode(err) == codeNotFound {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading vSwitch %d: %w", younger.ID, err)
	}
	if len(read.Servers)+len(read.Subnets)+len(read.CloudNetworks) == 0 {
		return nil
	}
	return handler.Refuse("ambiguous-vswitch", "vSwitch %d is in use and is not the only one named %s, so it was left as it is; cancel the extra ones in Robot and retry", younger.ID, younger.Name)
}

// cancelSpares waits for the Cloud network on the oldest, since until then the network may still take a younger one.
func (c *Client) cancelSpares(ctx context.Context, oldest VSwitch, spares []VSwitch) error {
	if len(oldest.CloudNetworks) == 0 {
		return nil
	}
	for _, spare := range spares {
		if err := c.refuseUsed(ctx, spare); err != nil {
			return err
		}
		if err := c.CancelVSwitch(ctx, spare.ID); err != nil {
			return fmt.Errorf("cancelling the unused vSwitch %d: %w", spare.ID, err)
		}
	}
	return nil
}

// freeVLAN counts a cancelled vSwitch's VLAN as taken, since Robot may hold it until the cancellation completes.
func freeVLAN(all []VSwitch) (int, bool) {
	for vlan := FirstVLAN; vlan <= LastVLAN; vlan++ {
		if !slices.ContainsFunc(all, func(v VSwitch) bool { return v.VLAN == vlan }) {
			return vlan, true
		}
	}
	return 0, false
}

// Uncouple takes the server off the vSwitch once and answers *Settling until Robot no longer lists it, since Robot
// refuses to cancel a vSwitch it is still updating, so it waits on nothing.
func (c *Client) Uncouple(ctx context.Context, id, number int64) error {
	vs, err := c.GetVSwitch(afresh(ctx), id)
	if err != nil {
		return fmt.Errorf("reading vSwitch %d: %w", id, err)
	}
	i := slices.IndexFunc(vs.Servers, func(s VSwitchServer) bool { return s.Number == number })
	switch {
	case i < 0:
		return nil
	case vs.Servers[i].Status != statusInProcess:
		err := c.RemoveVSwitchServer(ctx, id, number)
		if err != nil && ErrorCode(err) != codeVSwitchInProcess {
			return fmt.Errorf("taking server %d off vSwitch %d: %w", number, id, err)
		}
	}
	return &Settling{What: fmt.Sprintf("server %d leaving vSwitch %d", number, id)}
}
