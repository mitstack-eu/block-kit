package robot

// The operator never dials the dedicated server: a helper Cloud server logs in to its rescue system, runs one step of
// the block's script and deposits the output in a platform mailbox the operator takes on a later call.

import (
	"context"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/mailbox"
)

const (
	// helperPowerOffMinutes outlives the mailbox's 15 minutes, so a helper whose script dies stops on its own.
	helperPowerOffMinutes = 20
	// depositOutputBytes leaves room under the mailbox's 4096 bytes for the status line.
	depositOutputBytes = 3800
)

var (
	stepArgRe     = regexp.MustCompile(`^[A-Za-z0-9._:/+=@-]{1,128}$`)
	hostKeyRe     = regexp.MustCompile(`^(SHA256:[A-Za-z0-9+/]{43}|[0-9a-f]{2}(:[0-9a-f]{2}){15})$`)
	uploadURLRe   = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]{1,5})?/[A-Za-z0-9/_.-]+$`)
	depositHeadRe = regexp.MustCompile(`^exit ([0-9]{1,3})\n`)
)

// HelperServer is the helper's Cloud server. Its firewall admits nothing inbound and, outbound, TCP to Outbound alone.
type HelperServer struct {
	Name, Location, UserData string
	Outbound                 []netip.AddrPort
}

// HelperCloud creates and deletes helpers; deleting one already gone is done.
type HelperCloud interface {
	CreateHelper(ctx context.Context, s HelperServer) (id int64, public netip.Addr, err error)
	DeleteHelper(ctx context.Context, id int64) error
}

// Mailboxes are the platform's one-time mailboxes of the operator's subscription, as mailbox.Platform reaches them.
type Mailboxes interface {
	Open(ctx context.Context) (mailbox.Box, error)
	Take(ctx context.Context, id string) ([]byte, bool, error)
	Close(ctx context.Context, id string) error
}

// Helper runs one step of the block's rescue Script on a dedicated server from a helper Cloud server.
type Helper struct {
	Robot     *Client
	Cloud     HelperCloud
	Mailboxes Mailboxes
	Script    []byte
}

// Pending is a begun step, which the caller records so a later call finishes or abandons it.
type Pending struct {
	Helper  int64
	Mailbox string
}

// StepFailed is a step whose rescue script, or the helper's login, exited non-zero; 255 is the login's own failure.
type StepFailed struct {
	Status int
	Output string
}

func (e *StepFailed) Error() string {
	return withOutput(fmt.Errorf("the rescue step exited %d", e.Status), strings.TrimSpace(e.Output)).Error()
}

// Begin adopts the server, boots its rescue system with a one-time key and starts a helper the rescue window alone
// admits, which runs the script with args. A failure leaves no helper, mailbox, key or window behind.
func (h Helper) Begin(ctx context.Context, t Target, args ...string) (Pending, error) {
	for _, a := range args {
		if !stepArgRe.MatchString(a) {
			return Pending{}, fmt.Errorf("refusing to send the rescue system the argument %q, which matches no pattern", a)
		}
	}
	server, err := h.Robot.GetServer(ctx, t.Server)
	if err != nil && ErrorCode(err) != "SERVER_NOT_FOUND" {
		return Pending{}, fmt.Errorf("reading dedicated server %d: %w", t.Server, err)
	}
	if err == nil && !isLocation(server.Location()) {
		return Pending{}, handler.Refuse("location-unsupported", "dedicated server %d is in %s, and a Robot server is installed only in fsn1, nbg1 or hel1, where its vSwitch reaches a Cloud network, so nothing was changed",
			t.Server, server.DC)
	}
	if server, err = h.Robot.Adopt(ctx, t.Server, t.Name); err != nil {
		return Pending{}, err
	}
	if _, err := h.Robot.Couple(ctx, t.VSwitch, t.Server); err != nil {
		return Pending{}, fmt.Errorf("coupling server %d to vSwitch %s: %w", t.Server, t.VSwitch, err)
	}
	if err := h.Robot.WriteFirewall(ctx, t.Server, t.Firewall); err != nil {
		return Pending{}, fmt.Errorf("writing the firewall of server %d: %w", t.Server, err)
	}
	var p Pending
	booted, err := h.begin(ctx, t, server, args, &p)
	if err != nil {
		return Pending{}, errors.Join(err, h.cleanUp(ctx, t, p, booted))
	}
	return p, nil
}

func (h Helper) begin(ctx context.Context, t Target, server Server, args []string, p *Pending) (booted bool, err error) {
	rescueIP, err := netip.ParseAddr(server.IP)
	if err != nil || !rescueIP.Is4() {
		return false, fmt.Errorf("dedicated server %d names the address %q, which is no IPv4 address", t.Server, server.IP)
	}
	keyName := rescueKeyName(t)
	// A step that died before its clean-up leaves its key behind.
	if err := h.Robot.DeleteKeys(ctx, keyName); err != nil {
		return false, err
	}
	key, err := NewRescueKey()
	if err != nil {
		return false, err
	}
	session, err := h.Robot.BootRescue(ctx, t.Server, keyName, key)
	booted = session.Fingerprint != ""
	if err != nil {
		return booted, err
	}
	for _, k := range session.HostKeys {
		if !hostKeyRe.MatchString(k) {
			return booted, fmt.Errorf("robot named the rescue host key fingerprint %q, which matches no pattern", k)
		}
	}
	box, err := h.Mailboxes.Open(ctx)
	if err != nil {
		return booted, fmt.Errorf("opening the mailbox of server %d's helper: %w", t.Server, err)
	}
	p.Mailbox = box.ID
	outbound, err := helperOutbound(rescueIP, box)
	if err != nil {
		return booted, err
	}
	userData, err := helperUserData(key, session.HostKeys, rescueIP, h.Script, args, box)
	if err != nil {
		return booted, err
	}
	id, public, err := h.Cloud.CreateHelper(ctx, HelperServer{Name: t.Name + "-helper", Location: server.Location(), UserData: userData, Outbound: outbound})
	if err != nil {
		return booted, fmt.Errorf("creating the helper of server %d: %w", t.Server, err)
	}
	p.Helper = id
	if _, err := h.Robot.OpenRescueWindow(ctx, t.Server, public); err != nil {
		return booted, err
	}
	return booted, nil
}

// Finish answers false while the helper has not deposited. Once it has, or once its mailbox is gone, it cleans up as
// Abandon does and answers the step's output, a *StepFailed, or why the helper reported nothing.
func (h Helper) Finish(ctx context.Context, t Target, p Pending) (string, bool, error) {
	content, filled, err := h.Mailboxes.Take(ctx, p.Mailbox)
	switch {
	case errors.Is(err, mailbox.ErrMissing):
		return "", true, errors.Join(fmt.Errorf("the helper of server %d deposited nothing before its mailbox expired", t.Server), h.cleanUp(ctx, t, p, true))
	case err != nil:
		return "", false, err
	case !filled:
		return "", false, nil
	}
	out, stepErr := readDeposit(content)
	return out, true, errors.Join(stepErr, h.cleanUp(ctx, t, p, true))
}

// Abandon deletes the helper and the mailbox p names, clears the rescue boot and its key, and restores the firewall.
// It resets the server into its disk only once p names a helper or a mailbox, since only then had the rescue boot begun.
func (h Helper) Abandon(ctx context.Context, t Target, p Pending) error {
	return h.cleanUp(ctx, t, p, p != Pending{})
}

func (h Helper) cleanUp(ctx context.Context, t Target, p Pending, booted bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), handOffCleanupTimeout)
	defer cancel()
	var errs []error
	if p.Helper != 0 {
		errs = append(errs, h.Cloud.DeleteHelper(ctx, p.Helper))
	}
	if p.Mailbox != "" {
		errs = append(errs, h.Mailboxes.Close(ctx, p.Mailbox))
	}
	if err := h.Robot.DeactivateRescue(ctx, t.Server); err != nil {
		errs = append(errs, fmt.Errorf("clearing the rescue activation of server %d: %w", t.Server, err))
	}
	errs = append(errs, h.Robot.DeleteKeys(ctx, rescueKeyName(t)))
	if err := h.Robot.WriteFirewall(ctx, t.Server, t.Firewall); err != nil {
		errs = append(errs, fmt.Errorf("restoring the firewall of server %d: %w", t.Server, err))
	}
	if booted {
		errs = append(errs, h.Robot.Reset(ctx, t.Server))
	}
	return errors.Join(errs...)
}

func rescueKeyName(t Target) string { return t.Name + "-rescue" }

func isLocation(l string) bool {
	for _, want := range Locations {
		if l == want {
			return true
		}
	}
	return false
}

func readDeposit(content []byte) (string, error) {
	m := depositHeadRe.FindSubmatch(content)
	if m == nil {
		return "", errors.New("the helper deposited no status line, so its step's outcome is unknown")
	}
	out := string(content[len(m[0]):])
	status, _ := strconv.Atoi(string(m[1]))
	if status != 0 {
		return "", &StepFailed{Status: status, Output: out}
	}
	return out, nil
}

// helperOutbound admits the rescue system's SSH and the platform's HTTPS on 443, the port the platform serves
// mailboxes on, whatever port a stand-in's upload address names.
func helperOutbound(rescue netip.Addr, box mailbox.Box) ([]netip.AddrPort, error) {
	if _, err := uploadPort(box.UploadURL); err != nil {
		return nil, err
	}
	outbound := []netip.AddrPort{netip.AddrPortFrom(rescue, 22)}
	for _, a := range box.Addresses {
		outbound = append(outbound, netip.AddrPortFrom(a, 443))
	}
	return outbound, nil
}

func uploadPort(raw string) (uint16, error) {
	u, err := url.Parse(raw)
	if err != nil || !uploadURLRe.MatchString(raw) {
		return 0, fmt.Errorf("the mailbox's upload address %q matches no pattern", raw)
	}
	if p := u.Port(); p != "" {
		n, err := strconv.ParseUint(p, 10, 16)
		return uint16(n), err
	}
	if u.Scheme == "http" {
		return 80, nil
	}
	return 443, nil
}

func helperUserData(key RescueKey, hostKeys []string, rescue netip.Addr, script []byte, args []string, box mailbox.Box) (string, error) {
	block, err := ssh.MarshalPrivateKey(key.PrivateKey(), "")
	if err != nil {
		return "", fmt.Errorf("encoding the rescue key for the helper: %w", err)
	}
	u, err := url.Parse(box.UploadURL)
	if err != nil {
		return "", err
	}
	resolve := ""
	if _, err := netip.ParseAddr(u.Hostname()); err != nil {
		port, err := uploadPort(box.UploadURL)
		if err != nil {
			return "", err
		}
		addrs := make([]string, len(box.Addresses))
		for i, a := range box.Addresses {
			addrs[i] = a.String()
		}
		resolve = fmt.Sprintf("--resolve %s:%d:%s", u.Hostname(), port, strings.Join(addrs, ","))
	}
	b64 := base64.StdEncoding.EncodeToString
	replacer := strings.NewReplacer(
		"@KEY@", b64(pem.EncodeToMemory(block)),
		"@SCRIPT@", b64(script),
		"@HEADER@", b64([]byte("Authorization: Bearer "+box.UploadToken)),
		"@RESCUE@", rescue.String(),
		"@HOSTKEYS@", strings.Join(hostKeys, " "),
		"@ARGS@", strings.Join(args, " "),
		"@URL@", box.UploadURL,
		"@RESOLVE@", resolve,
		"@POWEROFF@", strconv.Itoa(helperPowerOffMinutes),
		"@KEEP@", strconv.Itoa(depositOutputBytes),
	)
	return replacer.Replace(helperScript), nil
}

// helperScript is the helper's cloud-init user data. Every value it holds is base64 or matched a pattern.
const helperScript = `#!/bin/bash
set -u
shutdown -P +@POWEROFF@
umask 077
work=$(mktemp -d)
printf '%s' '@KEY@' | base64 -d > "$work/key"
printf '%s' '@SCRIPT@' | base64 -d > "$work/rescue.sh"
known=$work/known_hosts
login=(ssh -i "$work/key" -o BatchMode=yes -o IdentitiesOnly=yes -o UserKnownHostsFile="$known" -o ConnectTimeout=10 -o ServerAliveInterval=15 -o LogLevel=ERROR)
status=0
"${login[@]}" -o ConnectionAttempts=60 -o StrictHostKeyChecking=accept-new root@@RESCUE@ true > "$work/out" 2>&1 || status=$?
named='@HOSTKEYS@'
if [ "$status" -eq 0 ] && [ -n "$named" ]; then
  presented=$( (ssh-keygen -l -E md5 -f "$known" | awk '{sub(/^MD5:/, "", $2); print $2}'; ssh-keygen -l -E sha256 -f "$known" | awk '{print $2}') 2>&1)
  match=no
  for fp in $named; do
    if printf '%s\n' "$presented" | grep -qxF -- "$fp"; then match=yes; fi
  done
  if [ "$match" = no ]; then
    status=255
    echo "helper: the rescue system presented a host key Robot did not name" > "$work/out"
  fi
fi
if [ "$status" -eq 0 ]; then
  "${login[@]}" -o StrictHostKeyChecking=yes root@@RESCUE@ bash -s -- @ARGS@ < "$work/rescue.sh" > "$work/out" 2>&1 || status=$?
fi
{ printf 'exit %d\n' "$status"; tail -c @KEEP@ "$work/out"; } > "$work/deposit"
printf '%s' '@HEADER@' | base64 -d | curl --silent --show-error --fail --retry 5 --retry-all-errors --retry-delay 3 --connect-timeout 10 --max-time 30 @RESOLVE@ -X PUT -H @- --data-binary @"$work/deposit" '@URL@'
rm -rf "$work"
shutdown -P now
`
