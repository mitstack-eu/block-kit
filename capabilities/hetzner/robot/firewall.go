package robot

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/claim"
)

const (
	statusInProcess = "in process"
	ephemeralPorts  = "32768-65535"
	// internalRuleName names the two mail-port output rules Robot keeps ahead of whatever a write sends.
	internalRuleName = "Block mail ports"
	rescueRuleName   = "rescue ssh"
	// firewallSettleTimeout outlasts two firewall changes settling, which took up to 131 seconds each on the trial, so it
	// bounds one settle wait and a whole restore alike.
	firewallSettleTimeout = 5 * time.Minute
)

// ReplyRules admit the replies to a server's own TCP, DNS and NTP traffic, which the stateless firewall otherwise drops.
func ReplyRules() []Rule {
	return []Rule{
		{Name: "tcp replies v4", IPVersion: "ipv4", Protocol: "tcp", DstPort: ephemeralPorts, TCPFlags: "ack", Action: "accept"},
		{Name: "tcp replies v6", IPVersion: "ipv6", Protocol: "tcp", DstPort: ephemeralPorts, TCPFlags: "ack", Action: "accept"},
		{Name: "dns replies v4", IPVersion: "ipv4", Protocol: "udp", SrcPort: "53", DstPort: ephemeralPorts, Action: "accept"},
		{Name: "ntp replies v4", IPVersion: "ipv4", Protocol: "udp", SrcPort: "123", DstPort: ephemeralPorts, Action: "accept"},
	}
}

type ruleAnswer struct {
	Name      *string `json:"name"`
	IPVersion *string `json:"ip_version"`
	SrcIP     *string `json:"src_ip"`
	DstIP     *string `json:"dst_ip"`
	Protocol  *string `json:"protocol"`
	SrcPort   *string `json:"src_port"`
	DstPort   *string `json:"dst_port"`
	TCPFlags  *string `json:"tcp_flags"`
	Action    *string `json:"action"`
}

func orEmpty(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func decodeRules(answers []ruleAnswer) []Rule {
	var out []Rule
	for _, r := range answers {
		out = append(out, Rule{
			Name: orEmpty(r.Name), IPVersion: orEmpty(r.IPVersion), SrcIP: orEmpty(r.SrcIP), DstIP: orEmpty(r.DstIP),
			Protocol: orEmpty(r.Protocol), SrcPort: orEmpty(r.SrcPort), DstPort: orEmpty(r.DstPort), TCPFlags: orEmpty(r.TCPFlags),
			Action: orEmpty(r.Action),
		})
	}
	return out
}

// GetFirewall answers an Error with code FIREWALL_NOT_AVAILABLE for a server Robot cannot firewall.
func (c *Client) GetFirewall(ctx context.Context, number int64) (Firewall, error) {
	var answer struct {
		Firewall struct {
			Status       string `json:"status"`
			FilterIPv6   bool   `json:"filter_ipv6"`
			WhitelistHOS bool   `json:"whitelist_hos"`
			Rules        struct {
				Input  []ruleAnswer `json:"input"`
				Output []ruleAnswer `json:"output"`
			} `json:"rules"`
		} `json:"firewall"`
	}
	if err := c.do(ctx, http.MethodGet, numbered("/firewall/", number), nil, &answer); err != nil {
		return Firewall{}, err
	}
	fw := answer.Firewall
	return Firewall{Status: fw.Status, FilterIPv6: fw.FilterIPv6, WhitelistHOS: fw.WhitelistHOS, Input: decodeRules(fw.Rules.Input), Output: decodeRules(fw.Rules.Output)}, nil
}

// SetFirewall sends one write of both directions, as rules[direction][i][field], the shape Robot's documentation gives.
func (c *Client) SetFirewall(ctx context.Context, number int64, fw Firewall) error {
	form := url.Values{
		"status":        {fw.Status},
		"filter_ipv6":   {strconv.FormatBool(fw.FilterIPv6)},
		"whitelist_hos": {strconv.FormatBool(fw.WhitelistHOS)},
	}
	for direction, rules := range map[string][]Rule{"input": fw.Input, "output": fw.Output} {
		for i, r := range rules {
			prefix := fmt.Sprintf("rules[%s][%d]", direction, i)
			for field, value := range map[string]string{
				"name": r.Name, "ip_version": r.IPVersion, "src_ip": r.SrcIP, "dst_ip": r.DstIP, "protocol": r.Protocol,
				"src_port": r.SrcPort, "dst_port": r.DstPort, "tcp_flags": r.TCPFlags, "action": r.Action,
			} {
				if value != "" {
					form.Set(prefix+"["+field+"]", value)
				}
			}
		}
	}
	return c.do(ctx, http.MethodPost, numbered("/firewall/", number), form, nil)
}

// WriteFirewall writes want once an earlier change settles and returns once Robot reads every field as written, each
// wait ending within firewallSettleTimeout, so a restore may outlive its call.
func (c *Client) WriteFirewall(ctx context.Context, number int64, want Firewall) error {
	ctx = afresh(ctx)
	current, err := c.settledFirewall(ctx, number)
	if err != nil {
		return err
	}
	want = withCurrentOutput(want, current)
	if err := c.SetFirewall(ctx, number, want); err != nil {
		return fmt.Errorf("writing the firewall of server %d: %w", number, err)
	}
	applied, err := c.settledFirewall(ctx, number)
	if err != nil {
		return err
	}
	if differences := firewallDifferences(applied, want); len(differences) > 0 {
		return fmt.Errorf("the firewall of server %d reads otherwise than written once settled: %s", number, strings.Join(differences, "; "))
	}
	return nil
}

// withCurrentOutput gives a want naming no output rules the current ones, since a write replaces every rule.
func withCurrentOutput(want, current Firewall) Firewall {
	if want.Output != nil {
		return want
	}
	// Robot keeps its internal rules itself and would list them twice, and the trial server admitted all output before any write.
	for _, r := range current.Output {
		if r.Name != internalRuleName && !slices.Contains(want.Output, r) {
			want.Output = append(want.Output, r)
		}
	}
	if want.Output == nil {
		want.Output = []Rule{{Name: "Allow all", Action: "accept"}}
	}
	return want
}

func firewallSettling(number int64) *Settling {
	return &Settling{What: fmt.Sprintf("a change to the firewall of server %d", number)}
}

// startFirewall writes want unless current, this call's read, shows it, and answers *Settling until Robot applies it.
func (c *Client) startFirewall(ctx context.Context, number int64, current, want Firewall) error {
	wrote, err := c.applyFirewall(ctx, number, current, want)
	if err == nil && wrote {
		return firewallSettling(number)
	}
	return err
}

func (c *Client) putBackFirewall(ctx context.Context, number int64, want Firewall) (wrote bool, err error) {
	current, err := c.GetFirewall(afresh(ctx), number)
	if err != nil {
		return false, fmt.Errorf("reading the firewall of server %d: %w", number, err)
	}
	return c.applyFirewall(ctx, number, current, want)
}

// applyFirewall writes want once unless current shows it applied; while current reads in process it writes nothing
// and answers *Settling, since Robot's documentation does not say whose rules such a read lists.
func (c *Client) applyFirewall(ctx context.Context, number int64, current, want Firewall) (wrote bool, err error) {
	if current.Status == statusInProcess {
		return false, firewallSettling(number)
	}
	want = withCurrentOutput(want, current)
	if len(firewallDifferences(current, want)) == 0 {
		return false, nil
	}
	return true, c.setFirewallOnce(ctx, number, want)
}

// setFirewallOnce reads Robot's refusal of a write while another change applies as that change settling.
func (c *Client) setFirewallOnce(ctx context.Context, number int64, want Firewall) error {
	err := c.SetFirewall(ctx, number, want)
	switch {
	case ErrorCode(err) == "FIREWALL_IN_PROCESS":
		return firewallSettling(number)
	case err != nil:
		return fmt.Errorf("writing the firewall of server %d: %w", number, err)
	}
	return nil
}

func firewallDifferences(applied, want Firewall) []string {
	var differences []string
	if applied.Status != want.Status {
		differences = append(differences, fmt.Sprintf("status %s, want %s", applied.Status, want.Status))
	}
	if applied.FilterIPv6 != want.FilterIPv6 {
		differences = append(differences, fmt.Sprintf("filter_ipv6 %v, want %v", applied.FilterIPv6, want.FilterIPv6))
	}
	if applied.WhitelistHOS != want.WhitelistHOS {
		differences = append(differences, fmt.Sprintf("whitelist_hos %v, want %v", applied.WhitelistHOS, want.WhitelistHOS))
	}
	if !sameRules(applied.Input, want.Input) {
		differences = append(differences, fmt.Sprintf("input rules %v, want %v", applied.Input, want.Input))
	}
	if got, wrote := withoutInternalRules(applied.Output), withoutInternalRules(want.Output); !sameRules(got, wrote) {
		differences = append(differences, fmt.Sprintf("output rules %v, want %v", got, wrote))
	}
	return differences
}

func sameRules(a, b []Rule) bool {
	return slices.EqualFunc(a, b, func(x, y Rule) bool { return hostForm(x) == hostForm(y) })
}

// withoutInternalRules drops the rules Robot keeps itself, which a read lists ahead of the written ones or not at all.
func withoutInternalRules(rules []Rule) []Rule {
	return slices.DeleteFunc(slices.Clone(rules), func(r Rule) bool { return r.Name == internalRuleName })
}

func (c *Client) settledFirewall(ctx context.Context, number int64) (Firewall, error) {
	bound := c.firewallSettleTimeout
	ctx, cancel := context.WithTimeoutCause(ctx, bound, fmt.Errorf("the Robot API read it %s after %s: %w", statusInProcess, bound, context.DeadlineExceeded))
	defer cancel()
	var fw Firewall
	err := c.wait(ctx, fmt.Sprintf("the firewall of server %d to settle", number), func() (bool, error) {
		var err error
		if fw, err = c.GetFirewall(ctx, number); err != nil {
			return false, fmt.Errorf("reading the firewall of server %d: %w", number, err)
		}
		return fw.Status != statusInProcess, nil
	})
	return fw, err
}

// hostForm reads a host address with or without /32 alike, since Robot's documentation does not say which it reads back.
func hostForm(r Rule) Rule {
	r.SrcIP, r.DstIP = strings.TrimSuffix(r.SrcIP, "/32"), strings.TrimSuffix(r.DstIP, "/32")
	return r
}

// rescueWindow admits Hetzner's own services too, which the rescue boot needed on the trial.
func rescueWindow(found Firewall, serverIP string, installer netip.Addr) Firewall {
	window := found
	window.Output = withoutInternalRules(found.Output)
	window.WhitelistHOS = true
	window.Input = append(slices.Clone(found.Input), Rule{
		Name: rescueRuleName, IPVersion: "ipv4", SrcIP: installer.String() + "/32", DstIP: serverIP + "/32", Protocol: "tcp", DstPort: "22", Action: "accept",
	})
	return window
}

// closeRescueWindow takes the rescue window's rule out of whatever firewall the server has now.
func (c *Client) closeRescueWindow(ctx context.Context, number int64) error {
	want, err := c.GetFirewall(afresh(ctx), number)
	if err != nil {
		return fmt.Errorf("reading the firewall of server %d: %w", number, err)
	}
	current := want
	want.Input = slices.DeleteFunc(slices.Clone(want.Input), func(r Rule) bool { return r.Name == rescueRuleName })
	want.Output = nil
	if current.Status != statusInProcess && len(want.Input) == len(current.Input) {
		return nil
	}
	_, err = c.applyFirewall(ctx, number, current, want)
	return err
}

// OpenRescueWindow writes the rescue window and waits until Robot applies it; restore writes back the firewall it found, under the context its caller gives it.
func (c *Client) OpenRescueWindow(ctx context.Context, number int64, installer netip.Addr) (restore func(context.Context) error, err error) {
	if !installer.Is4() {
		return nil, fmt.Errorf("the installer's address %s is no IPv4 address", installer)
	}
	ctx = afresh(ctx)
	server, err := c.GetServer(ctx, number)
	if err != nil {
		return nil, fmt.Errorf("reading dedicated server %d: %w", number, err)
	}
	found, err := c.settledFirewall(ctx, number)
	if err != nil {
		return nil, err
	}
	found.Output = nil
	window := rescueWindow(found, server.IP, installer)
	restore = func(ctx context.Context) error { return c.WriteFirewall(ctx, number, found) }
	if err := c.WriteFirewall(ctx, number, window); err != nil {
		// A write Robot took may still apply, so the rules found go back even once ctx ended, unless the claim did.
		rctx, cancel := claim.CleanUp(ctx, firewallSettleTimeout)
		defer cancel()
		return nil, errors.Join(fmt.Errorf("opening port 22 for the rescue session: %w", err), restore(rctx))
	}
	return restore, nil
}
