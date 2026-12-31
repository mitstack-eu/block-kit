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
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/claim"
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
	// Prepared is whether this subscription adopted the server, so its clean-up may write the target's firewall.
	Prepared bool
	// Booted is whether the server was reset into its rescue system and owes a reset back to its disk.
	Booted bool
	// Taken is the caller's finding that the owner took the server back, since an empty name reads as one Release cleared.
	Taken bool
}

// StepFailed is a step whose rescue script, or the helper's login, exited non-zero; 255 is the helper's or its login's own failure.
type StepFailed struct {
	Status int
	Output string
}

func (e *StepFailed) Error() string {
	return withOutput(fmt.Errorf("the rescue step exited %d", e.Status), strings.TrimSpace(e.Output)).Error()
}

// Begin adopts, couples and firewalls the server in stages, answering *Settling while Robot applies one, then launches.
func (h Helper) Begin(ctx context.Context, t Target, args ...string) (Pending, error) {
	for _, a := range args {
		if !stepArgRe.MatchString(a) {
			return Pending{}, fmt.Errorf("refusing to send the rescue system the argument %q, which matches no pattern", a)
		}
	}
	server, firewall, err := inspect(ctx, h.Robot, t)
	if err != nil {
		return Pending{}, err
	}
	if err := h.prepare(ctx, t, server, firewall); err != nil {
		return Pending{}, err
	}
	p := Pending{Prepared: true}
	err = h.launch(ctx, t, server, firewall, args, &p)
	if err == nil {
		return p, nil
	}
	if left, cleanErr := h.cleanUp(ctx, t, p); cleanErr != nil {
		return left, errors.Join(err, &CleanUpFailed{Err: cleanErr, Left: left})
	}
	return Pending{}, err
}

// CleanUpFailed is a clean-up that left something of the step standing; Abandon with Left tries again.
type CleanUpFailed struct {
	Err error
	// Left is the step as the clean-up left it, owing no reset once the clean-up's own reset landed.
	Left Pending
}

func (e *CleanUpFailed) Error() string { return "cleaning up the helper's step: " + e.Err.Error() }

func (e *CleanUpFailed) Unwrap() error { return e.Err }

// prepare acts on inspect's read of the firewall, since a second read of one Robot still applies would be a poll.
func (h Helper) prepare(ctx context.Context, t Target, server Server, firewall Firewall) error {
	if server.Name != t.Name {
		// Adopt repeats inspect's refusals, since another subscription may have named the server since.
		if _, err := h.Robot.Adopt(ctx, t.Server, t.Name); err != nil {
			return err
		}
	}
	if err := h.Robot.startCouple(ctx, t.VSwitch, t.Server); err != nil {
		return fmt.Errorf("coupling server %d to vSwitch %s: %w", t.Server, t.VSwitch, err)
	}
	if err := h.Robot.startFirewall(ctx, t.Server, firewall, t.Firewall); err != nil {
		return fmt.Errorf("writing the firewall of server %d: %w", t.Server, err)
	}
	return nil
}

// launch arms the rescue before the helper, whose user data names its keys, and waits for no window the login outlasts.
func (h Helper) launch(ctx context.Context, t Target, server Server, current Firewall, args []string, p *Pending) error {
	rescueIP, err := netip.ParseAddr(server.IP)
	if err != nil || !rescueIP.Is4() {
		return fmt.Errorf("dedicated server %d names the address %q, which is no IPv4 address", t.Server, server.IP)
	}
	key, hostKeys, err := armRescue(ctx, h.Robot, t)
	if err != nil {
		return err
	}
	for _, k := range hostKeys {
		if !hostKeyRe.MatchString(k) {
			return fmt.Errorf("robot named the rescue host key fingerprint %q, which matches no pattern", k)
		}
	}
	box, err := h.Mailboxes.Open(ctx)
	if err != nil {
		return fmt.Errorf("opening the mailbox of server %d's helper: %w", t.Server, err)
	}
	p.Mailbox = box.ID
	outbound, err := helperOutbound(rescueIP, box)
	if err != nil {
		return err
	}
	userData, err := helperUserData(key, hostKeys, rescueIP, h.Script, args, box)
	if err != nil {
		return err
	}
	id, public, err := h.Cloud.CreateHelper(ctx, HelperServer{Name: t.Name + "-helper", Location: server.Location(), UserData: userData, Outbound: outbound})
	p.Helper = id
	if err != nil {
		return fmt.Errorf("creating the helper of server %d: %w", t.Server, err)
	}
	named, err := h.Robot.GetServer(afresh(ctx), t.Server)
	if err != nil {
		return fmt.Errorf("reading dedicated server %d: %w", t.Server, err)
	}
	if named.Name != t.Name {
		p.Prepared = false
		return handler.Refuse("server-taken", "dedicated server %d is named %s since this subscription adopted it, so another subscription took it", t.Server, named.Name)
	}
	// A reset Robot answers with an error may still have landed, so the step owes a reset from here on.
	p.Booted = true
	if err := h.Robot.Reset(ctx, t.Server); err != nil {
		return fmt.Errorf("resetting server %d into the rescue system: %w", t.Server, err)
	}
	if err := h.Robot.SetFirewall(ctx, t.Server, rescueWindow(current, server.IP, public)); err != nil {
		return fmt.Errorf("opening port 22 for the rescue session: %w", err)
	}
	return nil
}

// Finish answers false while the helper has not deposited, and otherwise cleans up as Abandon does and answers the step's output or why there is none.
func (h Helper) Finish(ctx context.Context, t Target, p Pending) (string, bool, error) {
	content, filled, err := h.Mailboxes.Take(ctx, p.Mailbox)
	switch {
	case errors.Is(err, mailbox.ErrMissing):
		return "", true, errors.Join(fmt.Errorf("the platform holds no deposit from the helper of server %d: its mailbox expired empty, or a lost answer already took it", t.Server),
			cleanUpFailed(h.cleanUp(ctx, t, p)))
	case err != nil:
		return "", false, err
	case !filled:
		return "", false, nil
	}
	out, stepErr := readDeposit(content)
	return out, true, errors.Join(stepErr, cleanUpFailed(h.cleanUp(ctx, t, p)))
}

func cleanUpFailed(left Pending, err error) error {
	if err == nil {
		return nil
	}
	return &CleanUpFailed{Err: err, Left: left}
}

// Abandon cleans up as p says, so a caller that lost its Pending sets Prepared and Booted; it fails with *CleanUpFailed.
func (h Helper) Abandon(ctx context.Context, t Target, p Pending) error {
	return cleanUpFailed(h.cleanUp(ctx, t, p))
}

func (p Pending) takenFrom(t Target, server Server) bool {
	renamed := (p.Prepared || p.Booted) && server.Name != "" || strings.HasPrefix(server.Name, NamePrefix)
	return p.Taken || server.Name != t.Name && renamed
}

// notAStage keeps a firewall write the clean-up still owes from reading as a stage of Begin to call again.
func notAStage(err error) error {
	if errors.As(err, new(*Settling)) {
		return errors.New(err.Error())
	}
	return err
}

// leaveTaken closes what the step opened on a server its owner took back, and never resets what may be in use again.
func (h Helper) leaveTaken(ctx context.Context, t Target, p Pending, name string) error {
	if !strings.HasPrefix(name, NamePrefix) {
		if err := errors.Join(h.Robot.DeactivateRescue(ctx, t.Server), notAStage(h.Robot.closeRescueWindow(ctx, t.Server))); err != nil {
			return fmt.Errorf("closing what the step opened on server %d, now named %q: %w", t.Server, name, err)
		}
	}
	if !p.Booted {
		return nil
	}
	return handler.Refuse("server-taken", "dedicated server %d, now named %q, was taken back after this subscription booted its rescue system, so it was not reset; if it still runs the rescue system, reset it in Robot to boot its disk", t.Server, name)
}

func (h Helper) cleanUp(ctx context.Context, t Target, p Pending) (Pending, error) {
	ctx, cancel := claim.CleanUp(ctx, handOffCleanupTimeout)
	defer cancel()
	var errs []error
	if p.Helper != 0 {
		errs = append(errs, h.Cloud.DeleteHelper(ctx, p.Helper))
	}
	if p.Mailbox != "" {
		errs = append(errs, h.Mailboxes.Close(ctx, p.Mailbox))
	}
	errs = append(errs, h.Robot.DeleteKeys(ctx, rescueKeyName(t)))
	server, err := h.Robot.GetServer(afresh(ctx), t.Server)
	switch {
	case ErrorCode(err) == "SERVER_NOT_FOUND":
		return p, errors.Join(errs...)
	case err != nil:
		return p, errors.Join(append(errs, fmt.Errorf("reading dedicated server %d: %w", t.Server, err))...)
	case p.takenFrom(t, server):
		return p, errors.Join(append(errs, h.leaveTaken(ctx, t, p, server.Name))...)
	}
	if err := h.Robot.DeactivateRescue(ctx, t.Server); err != nil {
		// A reset now would boot the rescue system again, so the reset stays owed.
		return p, errors.Join(append(errs, fmt.Errorf("clearing the rescue activation of server %d: %w", t.Server, err))...)
	}
	if p.Prepared {
		// A write Robot accepted needs no later call, since Robot applies it on its own.
		_, err := h.Robot.putBackFirewall(ctx, t.Server, t.Firewall)
		if err = notAStage(err); err != nil {
			errs = append(errs, fmt.Errorf("restoring the firewall of server %d: %w", t.Server, err))
		}
	}
	if p.Booted {
		if err := h.Robot.Reset(ctx, t.Server); err != nil {
			errs = append(errs, fmt.Errorf("resetting server %d into its disk: %w", t.Server, err))
		} else {
			p.Booted = false
		}
	}
	return p, errors.Join(errs...)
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

// depositDeadline is when curl starts no new deposit retry, shortly before the mailbox expires and refuses one.
func depositDeadline(box mailbox.Box) time.Time {
	if box.ExpiresAt.IsZero() {
		return time.Now().Add(14 * time.Minute)
	}
	return box.ExpiresAt.Add(-30 * time.Second)
}

func helperOutbound(rescue netip.Addr, box mailbox.Box) ([]netip.AddrPort, error) {
	port, err := uploadPort(box.UploadURL)
	if err != nil {
		return nil, err
	}
	outbound := []netip.AddrPort{netip.AddrPortFrom(rescue, 22)}
	for _, a := range box.Addresses {
		outbound = append(outbound, netip.AddrPortFrom(a, port))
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
		"@DEADLINE@", strconv.FormatInt(depositDeadline(box).Unix(), 10),
	)
	return replacer.Replace(helperScript), nil
}

// helperScript is the helper's cloud-init user data. Every value it holds is base64 or matched a pattern.
const helperScript = `#!/bin/bash
set -u
shutdown -P +@POWEROFF@
umask 077
work=$(mktemp -d) || { shutdown -P now; exit 1; }
known=$work/known_hosts
login=(ssh -i "$work/key" -o BatchMode=yes -o IdentitiesOnly=yes -o UserKnownHostsFile="$known" -o ConnectTimeout=10 -o ServerAliveInterval=15 -o LogLevel=ERROR)
status=0
if ! printf '%s' '@KEY@' | base64 -d > "$work/key" 2> "$work/out" || ! printf '%s' '@SCRIPT@' | base64 -d > "$work/rescue.sh" 2> "$work/out"; then
  status=255
  echo "helper: the key or the rescue script in the user data did not decode" > "$work/out"
fi
if [ "$status" -eq 0 ]; then
  "${login[@]}" -o ConnectionAttempts=60 -o StrictHostKeyChecking=accept-new root@@RESCUE@ true > "$work/out" 2>&1 || status=$?
fi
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
left=$(( @DEADLINE@ - $(date +%s) ))
retry=(--retry 0)
if [ "$left" -gt 0 ]; then retry=(--retry 1000 --retry-all-errors --retry-max-time "$left"); fi
printf '%s' '@HEADER@' | base64 -d | curl --silent --show-error --fail --connect-timeout 10 --max-time 30 "${retry[@]}" @RESOLVE@ -X PUT -H @- --data-binary @"$work/deposit" '@URL@'
rm -rf "$work"
shutdown -P now
`
