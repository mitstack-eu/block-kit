package robot

// Robot names no host key for the rescue system, so the session runs only a fixed script with patterned arguments and no
// secret; the secret comes over the vSwitch from a short-lived server whose TLS key the script checks against a pin.

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/claim"
)

// Locations are where a Robot server's vSwitch reaches a Cloud network.
var Locations = []string{"fsn1", "nbg1", "hel1"}

const handOffCleanupTimeout = 10 * time.Minute

var (
	serialRe = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	pinRe    = regexp.MustCompile(`^sha256//[A-Za-z0-9+/]{43}=$`)
)

// ShortLivedServer serves the hand-off on the vSwitch. Its UserData holds the secret, so it is deleted after use.
type ShortLivedServer struct {
	Name, Location, Image, UserData string
}

// Cloud places the short-lived server in the Cloud network whose subnet is coupled to the vSwitch.
type Cloud interface {
	CreateServer(ctx context.Context, s ShortLivedServer) (int64, error)
	ServerAddress(ctx context.Context, id int64) (netip.Addr, error)
	DeleteServer(ctx context.Context, id int64) error
}

// RescueShell runs the block's fixed rescue script on the rescue system with args, and returns its output beside any error.
type RescueShell interface {
	Run(ctx context.Context, args ...string) (string, error)
	Close() error
}

// Hardware is what the rescue script's read reports; Disk is the serial that sorts first, since kernel names change between boots.
type Hardware struct {
	EFI  bool
	MAC  net.HardwareAddr
	Disk string
}

// HandOff is the short-lived server for the hardware read, the port it serves on and its TLS key's pin.
type HandOff struct {
	Server ShortLivedServer
	// Standing is the Cloud ID of a server made elsewhere, which replaces Server and is deleted after use like it.
	Standing int64
	Port     int
	Pin      string
}

type Reading struct {
	Hardware Hardware
	VLAN     int
	Location string
}

type Target struct {
	Server  int64
	Name    string
	VSwitch string
	// Address lies on the vSwitch subnet, whose first address is Hetzner's vSwitch gateway.
	Address  netip.Prefix
	Firewall Firewall
}

type Installer struct {
	Robot *Client
	Cloud Cloud
	// Dial opens a session on the rescue system at addr that admits key, accepting only a host key s names.
	Dial func(ctx context.Context, addr string, key RescueKey, s RescueSession) (RescueShell, error)
	// From is the public IPv4 address the rescue session leaves from, the one address the firewall admits SSH from.
	From          netip.Addr
	RescueAddress func(ip string) string
}

// Install runs from adoption to the reset that boots the written disk, longer than a subscribe waits, so a block runs it in the background, under claim.CleanUp, since another copy may take the job.
// It refuses a server outside Locations before any write.
func (i Installer) Install(ctx context.Context, t Target, handOff func(hw Hardware, vlan int, location string) (HandOff, error)) error {
	if handOff == nil {
		return fmt.Errorf("the install of server %d names no hand-off, so it would write nothing", t.Server)
	}
	_, err := i.install(ctx, t, handOff)
	return err
}

// Read runs Install's steps up to the hardware read, then boots the server back into its disk unwritten.
func (i Installer) Read(ctx context.Context, t Target) (Reading, error) {
	j, err := i.install(ctx, t, nil)
	if err != nil {
		return Reading{}, err
	}
	return Reading{Hardware: j.hw, VLAN: j.vlan, Location: j.server.Location()}, nil
}

// prepare refuses a server outside Locations, then adopts it, couples it to its vSwitch and writes its firewall.
func prepare(ctx context.Context, c *Client, t Target) (Server, VSwitch, error) {
	server, err := c.GetServer(ctx, t.Server)
	if err != nil && ErrorCode(err) != "SERVER_NOT_FOUND" {
		return Server{}, VSwitch{}, fmt.Errorf("reading dedicated server %d: %w", t.Server, err)
	}
	if err == nil && !slices.Contains(Locations, server.Location()) {
		return Server{}, VSwitch{}, handler.Refuse("location-unsupported", "dedicated server %d is in %s, and a Robot server is installed only in fsn1, nbg1 or hel1, where its vSwitch reaches a Cloud network, so nothing was changed",
			t.Server, server.DC)
	}
	if server, err = c.Adopt(ctx, t.Server, t.Name); err != nil {
		return Server{}, VSwitch{}, err
	}
	vs, err := join(ctx, c, t)
	return server, vs, err
}

// join couples an adopted server to its vSwitch and writes its firewall.
func join(ctx context.Context, c *Client, t Target) (VSwitch, error) {
	vs, err := c.Couple(ctx, t.VSwitch, t.Server)
	if err != nil {
		return VSwitch{}, fmt.Errorf("coupling server %d to vSwitch %s: %w", t.Server, t.VSwitch, err)
	}
	if err := c.WriteFirewall(ctx, t.Server, t.Firewall); err != nil {
		return VSwitch{}, fmt.Errorf("writing the firewall of server %d: %w", t.Server, err)
	}
	return vs, nil
}

// inspect makes the refusals prepare makes before any write, writing nothing, and answers the firewall it read.
func inspect(ctx context.Context, c *Client, t Target) (Server, Firewall, error) {
	server, firewall, err := c.adoptable(ctx, t.Server, t.Name)
	if err != nil {
		return Server{}, Firewall{}, err
	}
	if !slices.Contains(Locations, server.Location()) {
		return Server{}, Firewall{}, handler.Refuse("location-unsupported", "dedicated server %d is in %s, and a Robot server is installed only in fsn1, nbg1 or hel1, where its vSwitch reaches a Cloud network, so nothing was changed",
			t.Server, server.DC)
	}
	return server, firewall, nil
}

// armRescue first deletes any key a step that died before its clean-up left behind, and resets nothing.
func armRescue(ctx context.Context, c *Client, t Target) (RescueKey, []string, error) {
	keyName := rescueKeyName(t)
	if err := c.DeleteKeys(ctx, keyName); err != nil {
		return RescueKey{}, nil, err
	}
	key, err := NewRescueKey()
	if err != nil {
		return RescueKey{}, nil, err
	}
	session, err := c.ArmRescue(ctx, t.Server, keyName, key)
	return key, session.HostKeys, err
}

func rescueKeyName(t Target) string { return t.Name + "-rescue" }

// bootRescue first deletes any key a job that died before its clean-up left behind.
func bootRescue(ctx context.Context, c *Client, t Target) (RescueKey, RescueSession, error) {
	keyName := rescueKeyName(t)
	if err := c.DeleteKeys(ctx, keyName); err != nil {
		return RescueKey{}, RescueSession{}, err
	}
	key, err := NewRescueKey()
	if err != nil {
		return RescueKey{}, RescueSession{}, err
	}
	session, err := c.BootRescue(ctx, t.Server, keyName, key)
	return key, session, err
}

func (i Installer) install(ctx context.Context, t Target, handOff func(Hardware, int, string) (HandOff, error)) (job *install, err error) {
	server, vs, err := prepare(ctx, i.Robot, t)
	if err != nil {
		return nil, err
	}
	restore, err := i.Robot.OpenRescueWindow(ctx, t.Server, i.From)
	if err != nil {
		return nil, err
	}
	job = &install{Installer: i, target: t, server: server, vlan: vs.VLAN, handOff: handOff}
	defer func() { err = errors.Join(err, job.cleanUp(ctx, restore)) }()
	return job, job.run(ctx)
}

type install struct {
	Installer
	target   Target
	server   Server
	vlan     int
	handOff  func(Hardware, int, string) (HandOff, error)
	hw       Hardware
	session  *RescueSession
	serverID int64
}

func (j *install) run(ctx context.Context) error {
	key, session, err := bootRescue(ctx, j.Robot, j.target)
	if session.Fingerprint != "" {
		j.session = &session
	}
	if err != nil {
		return err
	}
	rescue, err := j.Dial(ctx, j.rescueAddress(), key, session)
	if err != nil {
		return err
	}
	defer rescue.Close()
	hw, err := readHardware(ctx, rescue)
	if err != nil || j.handOff == nil {
		j.hw = hw
		return err
	}
	offer, err := j.handOff(hw, j.vlan, j.server.Location())
	if j.serverID = offer.Standing; err != nil {
		return err
	}
	if j.serverID == 0 {
		if j.serverID, err = j.Cloud.CreateServer(ctx, offer.Server); err != nil {
			return fmt.Errorf("creating the short-lived server of server %d: %w", j.target.Server, err)
		}
	}
	addr, err := j.Cloud.ServerAddress(ctx, j.serverID)
	if err != nil {
		return fmt.Errorf("reading the address of short-lived server %d: %w", j.serverID, err)
	}
	if err := write(ctx, rescue, j.vlan, j.target.Address, addr, offer, hw.Disk); err != nil {
		return fmt.Errorf("handing off to server %d: %w", j.target.Server, err)
	}
	return nil
}

// cleanUp runs after every run, handed off or failed: it deletes the short-lived server and the rescue key, restores
// the firewall and, once the rescue boot began, resets the server so it boots its disk, all only while the copy holds its claim.
func (j *install) cleanUp(ctx context.Context, restore func(context.Context) error) error {
	ctx, cancel := claim.CleanUp(ctx, handOffCleanupTimeout)
	defer cancel()
	var errs []error
	if j.serverID != 0 {
		errs = append(errs, j.Cloud.DeleteServer(ctx, j.serverID))
	}
	if j.session != nil {
		errs = append(errs, j.Robot.LeaveRescue(ctx, *j.session))
	}
	errs = append(errs, restore(ctx))
	if j.session != nil {
		errs = append(errs, j.Robot.Reset(ctx, j.target.Server))
	}
	return errors.Join(errs...)
}

func (j *install) rescueAddress() string {
	if j.RescueAddress != nil {
		return j.RescueAddress(j.server.IP)
	}
	return net.JoinHostPort(j.server.IP, "22")
}

func readHardware(ctx context.Context, rescue RescueShell) (Hardware, error) {
	out, err := rescue.Run(ctx, "read")
	if err != nil {
		return Hardware{}, withOutput(err, out)
	}
	return ParseHardware(out)
}

// ParseHardware reads the rescue script's read output; the lowest disk serial is the disk an install chooses.
func ParseHardware(out string) (Hardware, error) {
	var hw Hardware
	var err error
	var serials []string
	firmware := false
	scanner := bufio.NewScanner(strings.NewReader(out))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		switch {
		case len(fields) == 2 && fields[0] == "efi":
			hw.EFI, firmware = fields[1] == "yes", true
		case len(fields) == 2 && fields[0] == "mac":
			if hw.MAC, err = net.ParseMAC(fields[1]); err != nil {
				return hw, fmt.Errorf("the rescue system named the MAC %q: %w", fields[1], err)
			}
		case len(fields) == 4 && fields[0] == "disk" && serialRe.MatchString(fields[2]):
			serials = append(serials, fields[2])
		}
	}
	slices.Sort(serials)
	switch {
	case scanner.Err() != nil:
		return hw, fmt.Errorf("reading the rescue system's hardware read: %w", scanner.Err())
	case !firmware:
		return hw, errors.New("the rescue system's read names no firmware, so the install cannot tell a UEFI boot from a BIOS one")
	case hw.MAC == nil:
		return hw, errors.New("the rescue system named no MAC for the card its default route leaves by")
	case len(serials) == 0:
		return hw, handler.Refuse("no-disk", "the rescue system found no NVMe or SATA disk with a serial number, and the install chooses its disk only by serial")
	}
	hw.Disk = serials[0]
	return hw, nil
}

func write(ctx context.Context, rescue RescueShell, vlan int, address netip.Prefix, server netip.Addr, offer HandOff, serial string) error {
	gateway := address.Masked().Addr().Next()
	if !serialRe.MatchString(serial) || !pinRe.MatchString(offer.Pin) || offer.Port < 1 || offer.Port > 65535 || !server.Is4() || !address.Addr().Is4() {
		return fmt.Errorf("refusing to send the rescue system the serial %q, the pin %q, the port %d or the addresses %s and %s, which match no pattern",
			serial, offer.Pin, offer.Port, server, address)
	}
	out, err := rescue.Run(ctx, "write", strconv.Itoa(vlan), address.String(), gateway.String(), server.String(), strconv.Itoa(offer.Port), offer.Pin, serial)
	if err != nil {
		return withOutput(err, out)
	}
	return nil
}

func withOutput(err error, out string) error {
	if out == "" {
		return err
	}
	return fmt.Errorf("%w; its output ended: %s", err, out)
}
