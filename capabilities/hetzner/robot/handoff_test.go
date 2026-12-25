package robot_test

// The install hand-off against the Robot fake, a rescue session that admits only the key Robot booted it with, and a Cloud.

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot/robottest"
	"github.com/mitstack-eu/block-kit/helpers/claim"
)

const (
	handOffSecret = "a cluster key only the short-lived server holds"
	handOffPin    = "sha256//qHFy7mJk1n0Jt8Yb2Yc8Q2hX3o1oQ8m1Vb1z3C4sY5E="
	firstSerial   = "SERIAL000001"
	hardwareRead  = "efi yes\nmac 02:00:00:00:00:01\ndisk nvme0n1 SERIAL000002 1000215216\ndisk nvme1n1 " + firstSerial + " 1000215216\n"
)

var shortLivedAddress = netip.MustParseAddr("10.0.1.3")

type fakeCloud struct {
	created   []robot.ShortLivedServer
	addressed []int64
	deleted   []int64
	onDelete  func()
}

func (c *fakeCloud) CreateServer(_ context.Context, s robot.ShortLivedServer) (int64, error) {
	c.created = append(c.created, s)
	return int64(len(c.created)), nil
}

func (c *fakeCloud) ServerAddress(_ context.Context, id int64) (netip.Addr, error) {
	c.addressed = append(c.addressed, id)
	return shortLivedAddress, nil
}

func (c *fakeCloud) DeleteServer(ctx context.Context, id int64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if c.onDelete != nil {
		c.onDelete()
	}
	c.deleted = append(c.deleted, id)
	return nil
}

// fakeRescue answers read with hardware or readErr and write with writeErr, and a failed step with failOutput, as the block's rescue script would.
type fakeRescue struct {
	hardware          string
	readErr, writeErr error
	failOutput        string
	runs              [][]string
	closed            bool
	onWrite           func()
}

func (r *fakeRescue) Run(_ context.Context, args ...string) (string, error) {
	r.runs = append(r.runs, args)
	if args[0] == "read" && r.readErr == nil {
		return r.hardware, nil
	}
	if args[0] == "read" {
		return r.failOutput, r.readErr
	}
	if r.onWrite != nil {
		r.onWrite()
	}
	return r.failOutput, r.writeErr
}

func (r *fakeRescue) Close() error {
	r.closed = true
	return nil
}

type handOffHarness struct {
	robot     *robottest.Fake
	cloud     *fakeCloud
	rescue    *fakeRescue
	installer robot.Installer
	target    robot.Target
	dialed    []string
	seen      []robot.Hardware
	vlans     []int
}

func newHandOff(t *testing.T, dc string) *handOffHarness {
	t.Helper()
	f, c := newFake(t, func(s *robottest.Server) { s.DC = dc })
	h := &handOffHarness{robot: f, cloud: &fakeCloud{}, rescue: &fakeRescue{hardware: hardwareRead}}
	h.installer = robot.Installer{
		Robot: c, Cloud: h.cloud, From: netip.MustParseAddr("198.51.100.7"),
		Dial: func(_ context.Context, addr string, key robot.RescueKey, s robot.RescueSession) (robot.RescueShell, error) {
			h.dialed = append(h.dialed, addr)
			state := f.State(s.Server)
			if state.Booted != "rescue" || !slices.Contains(state.RescueKeys, key.AuthorizedKey()) {
				return nil, errors.New("the rescue system does not admit this key")
			}
			return h.rescue, nil
		},
	}
	h.target = robot.Target{
		Server: number, Name: name, VSwitch: "mitstack-shop", Address: netip.MustParsePrefix("10.0.1.2/24"),
		Firewall: robot.Firewall{Status: "active", FilterIPv6: true, WhitelistHOS: true, Input: append(robot.ReplyRules(),
			robot.Rule{Name: "gateway to apid", IPVersion: "ipv4", SrcIP: "10.0.0.2/32", Protocol: "tcp", DstPort: "50000", Action: "accept"})},
	}
	return h
}

func (h *handOffHarness) handOff(hw robot.Hardware, vlan int, location string) (robot.HandOff, error) {
	h.seen, h.vlans = append(h.seen, hw), append(h.vlans, vlan)
	return robot.HandOff{
		Server: robot.ShortLivedServer{Name: name + "-image", Location: location, Image: "docker-ce", UserData: "#cloud-config\n# " + handOffSecret},
		Port:   8443, Pin: handOffPin,
	}, nil
}

// install runs under the claim its copy holds to the end.
func (h *handOffHarness) install(t *testing.T) error {
	t.Helper()
	return h.installer.Install(claim.With(context.Background()), h.target, h.handOff)
}

func ruleNames(rules []robot.Rule) []string {
	var names []string
	for _, r := range rules {
		names = append(names, r.Name)
	}
	return names
}

// assertCleanedUp checks the install left no rescue key and no rescue SSH rule, and reset the server into its disk.
func assertCleanedUp(t *testing.T, h *handOffHarness) {
	t.Helper()
	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v, want the one-time rescue key deleted", keys)
	}
	if got := ruleNames(h.robot.Firewall(number).Input); slices.Contains(got, "rescue ssh") {
		t.Errorf("the firewall keeps the rules %v, want the rescue SSH rule removed", got)
	}
	if booted := h.robot.State(number).Booted; booted != "disk" {
		t.Errorf("the server booted %q after the install, want disk", booted)
	}
}

func TestInstall_HandsOffThroughTheShortLivedServerInEachLocation(t *testing.T) {
	for _, tc := range []struct{ location, dc string }{{"fsn1", "FSN1-DC14"}, {"nbg1", "NBG1-DC3"}, {"hel1", "HEL1-DC1"}} {
		t.Run(tc.location, func(t *testing.T) {
			h := newHandOff(t, tc.dc)

			if err := h.install(t); err != nil {
				t.Fatalf("Install: %v", err)
			}

			if got := h.robot.State(number).Name; got != name {
				t.Errorf("the server is named %q, want %q", got, name)
			}
			if vs := h.robot.VSwitches(); len(vs) != 1 || vs[0].VLAN != robot.FirstVLAN || len(vs[0].Servers) != 1 || vs[0].Servers[0].Number != number {
				t.Errorf("the vSwitches are %+v, want one at VLAN %d holding server %d", vs, robot.FirstVLAN, number)
			}
			if resets := h.robot.FirewallsAtReset(number); len(resets) != 2 || !slices.Contains(ruleNames(resets[0].Input), "rescue ssh") {
				t.Errorf("the firewalls at reset are %+v, want two resets, the rescue boot's admitting the rescue SSH rule", resets)
			}
			if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) {
				t.Errorf("the firewall after the install holds %v, want the target's %v", got, want)
			}
			if want := []string{"198.51.100.20:22"}; !slices.Equal(h.dialed, want) {
				t.Errorf("the rescue session dialled %v, want %v", h.dialed, want)
			}
			wantHW := robot.Hardware{EFI: true, MAC: net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}, Disk: firstSerial}
			if len(h.seen) != 1 || h.seen[0].EFI != wantHW.EFI || h.seen[0].MAC.String() != wantHW.MAC.String() || h.seen[0].Disk != wantHW.Disk || h.vlans[0] != robot.FirstVLAN {
				t.Errorf("the hand-off was asked for with %+v on VLANs %v, want %+v on VLAN %d", h.seen, h.vlans, wantHW, robot.FirstVLAN)
			}
			wantRuns := [][]string{{"read"}, {"write", "4000", "10.0.1.2/24", "10.0.1.1", "10.0.1.3", "8443", handOffPin, firstSerial}}
			if !slices.EqualFunc(h.rescue.runs, wantRuns, slices.Equal[[]string]) {
				t.Errorf("the rescue session ran %q, want %q", h.rescue.runs, wantRuns)
			}
			if len(h.cloud.created) != 1 || h.cloud.created[0].Location != tc.location || h.cloud.created[0].Name != name+"-image" {
				t.Errorf("the Cloud created %+v, want one short-lived server in %s", h.cloud.created, tc.location)
			}
			if !slices.Equal(h.cloud.deleted, []int64{1}) || !h.rescue.closed {
				t.Errorf("the Cloud deleted %v and the session closed=%v, want server 1 deleted and the session closed", h.cloud.deleted, h.rescue.closed)
			}
			assertCleanedUp(t, h)
		})
	}
}

func TestInstall_SendsNoSecretOverTheRescueSession(t *testing.T) {
	h := newHandOff(t, "FSN1-DC14")

	if err := h.install(t); err != nil {
		t.Fatalf("Install: %v", err)
	}

	if len(h.rescue.runs) == 0 {
		t.Fatal("the rescue session ran nothing, so the check below proves nothing")
	}
	for _, run := range h.rescue.runs {
		for _, secret := range []string{handOffSecret, robottest.Password, h.cloud.created[0].UserData} {
			if strings.Contains(strings.Join(run, " "), secret) {
				t.Errorf("the rescue session ran %q, which carries the secret %q", run, secret)
			}
		}
	}
}

func TestInstallAndRead_RefuseALocationOutsideTheThreeAndChangeNothing(t *testing.T) {
	h := newHandOff(t, "ASH-DC1")
	_, readErr := h.installer.Read(context.Background(), h.target)

	for _, err := range []error{h.install(t), readErr} {
		if refusedClass(err) != "location-unsupported" || !strings.Contains(err.Error(), "fsn1, nbg1 or hel1") {
			t.Fatalf("Install and Read = %v, want the location-unsupported refusal naming fsn1, nbg1 or hel1", err)
		}
	}
	if writes := h.robot.Writes(); len(writes) != 0 || len(h.cloud.created) != 0 || len(h.dialed) != 0 {
		t.Errorf("the refused calls wrote %v to Robot, created %v and dialled %v, want nothing", writes, h.cloud.created, h.dialed)
	}
}

func TestInstall_ACopyThatLosesItsClaimSendsNothingMoreAndTheNextCopyCompletesTheInstall(t *testing.T) {
	for _, tc := range []struct {
		name        string
		when        func(h *handOffHarness, lost func())
		wantDeleted []int64
	}{
		{"while the disk is written", func(h *handOffHarness, lost func()) { h.rescue.onWrite = lost }, nil},
		{"during its clean-up", func(h *handOffHarness, lost func()) { h.cloud.onDelete = lost }, []int64{1}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOff(t, "FSN1-DC14")
			job, lose := context.WithCancel(context.Background())
			writes := 0
			tc.when(h, func() { writes = len(h.robot.Writes()); lose() })

			err := h.installer.Install(claim.With(job), h.target, h.handOff)

			if late := h.robot.Writes()[writes:]; !errors.Is(err, context.Canceled) || writes == 0 || len(late) != 0 {
				t.Errorf("Install answered %v and wrote %+v to Robot after its claim ended, want the ended claim and no write", err, late)
			}
			if !slices.Equal(h.cloud.deleted, tc.wantDeleted) || len(h.robot.Keys()) != 1 {
				t.Errorf("the Cloud deleted %v and the keys %v stand, want %v deleted and the one key left", h.cloud.deleted, h.robot.Keys(), tc.wantDeleted)
			}
			h.rescue.onWrite, h.cloud.onDelete = nil, nil
			if err := h.install(t); err != nil {
				t.Fatalf("the next copy's Install: %v", err)
			}
			if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) || h.cloud.deleted[len(h.cloud.deleted)-1] != 2 {
				t.Errorf("the next copy left the firewall %v and deleted %v, want the target's %v and its own server 2 deleted", got, h.cloud.deleted, want)
			}
			assertCleanedUp(t, h)
		})
	}
}

func TestInstall_DeletesTheShortLivedServerWhenTheHandOffFails(t *testing.T) {
	for _, tc := range []struct{ name, writeErr string }{
		{"it presents another key", "the image server presented a TLS key other than the pinned one"},
		{"it never answers", "the image server at 10.0.1.3 gave no answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOff(t, "NBG1-DC3")
			h.rescue.writeErr = errors.New(tc.writeErr)

			err := h.install(t)

			if err == nil || !strings.Contains(err.Error(), tc.writeErr) {
				t.Fatalf("Install = %v, want the rescue script's %q", err, tc.writeErr)
			}
			if !slices.Equal(h.cloud.deleted, []int64{1}) {
				t.Errorf("the Cloud deleted %v, want the short-lived server 1 deleted", h.cloud.deleted)
			}
			assertCleanedUp(t, h)
		})
	}
}

// The hand-off sends the rescue session no secret, so its scripts' output may stand in the error.
func TestInstall_AFailedRescueStepNamesTheScriptsOutputWhenItPrintedAny(t *testing.T) {
	for _, step := range []string{"read", "write"} {
		for _, output := range []string{"mkfs: /dev/nvme0n1 is apparently in use by the system\n", ""} {
			t.Run(fmt.Sprintf("%s printing %q", step, output), func(t *testing.T) {
				h := newHandOff(t, "FSN1-DC14")
				failed := errors.New("the rescue script " + step + " failed: Process exited with status 3")
				if step == "read" {
					h.rescue.readErr = failed
				} else {
					h.rescue.writeErr = failed
				}
				h.rescue.failOutput = output

				err := h.install(t)

				want := failed.Error()
				if output != "" {
					want += "; its output ended: " + output
				}
				if !errors.Is(err, failed) || !strings.HasSuffix(err.Error(), want) {
					t.Fatalf("Install = %v, want it to end with %q", err, want)
				}
				assertCleanedUp(t, h)
			})
		}
	}
}

func TestInstall_StopsBeforeAnyServerWhenTheRescueSessionIsRefused(t *testing.T) {
	h := newHandOff(t, "HEL1-DC1")
	refused := errors.New("the rescue system of server 1234567 presented host key SHA256:x, none of the host keys Robot named")
	h.installer.Dial = func(context.Context, string, robot.RescueKey, robot.RescueSession) (robot.RescueShell, error) {
		return nil, refused
	}

	err := h.install(t)

	if !errors.Is(err, refused) {
		t.Fatalf("Install = %v, want the dial's refusal", err)
	}
	if len(h.cloud.created) != 0 || len(h.rescue.runs) != 0 {
		t.Errorf("the refused session created %v and ran %q, want neither", h.cloud.created, h.rescue.runs)
	}
	assertCleanedUp(t, h)
}

func TestInstall_RefusesToSendAPinOrAddressMatchingNoPattern(t *testing.T) {
	for _, tc := range []struct {
		name, address string
		edit          func(*robot.HandOff)
	}{
		{"a pin with a space", "", func(o *robot.HandOff) { o.Pin = "sha256//x; reboot" }},
		{"a port out of range", "", func(o *robot.HandOff) { o.Port = 70000 }},
		{"an IPv6 address", "fd00::2/64", func(*robot.HandOff) {}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOff(t, "FSN1-DC14")
			if tc.address != "" {
				h.target.Address = netip.MustParsePrefix(tc.address)
			}
			handOff := func(hw robot.Hardware, vlan int, location string) (robot.HandOff, error) {
				o, err := h.handOff(hw, vlan, location)
				tc.edit(&o)
				return o, err
			}

			err := h.installer.Install(context.Background(), h.target, handOff)

			if err == nil || !strings.Contains(err.Error(), "match no pattern") {
				t.Fatalf("Install = %v, want a refusal to send arguments that match no pattern", err)
			}
			if len(h.rescue.runs) != 1 || len(h.cloud.deleted) != len(h.cloud.created) {
				t.Errorf("the session ran %q and the Cloud created %v and deleted %v, want read alone and every server deleted", h.rescue.runs, h.cloud.created, h.cloud.deleted)
			}
			assertCleanedUp(t, h)
		})
	}
}

func TestInstall_ReadsTheHardwareTheRescueSystemReports(t *testing.T) {
	for _, tc := range []struct{ name, read, wantErr, wantClass string }{
		{"a disk without a serial pattern is skipped", "efi no\nmac 02:00:00:00:00:01\ndisk sda bad/serial 1\ndisk sdb S1 1\n", "", ""},
		{"no MAC", "efi yes\ndisk sda S1 1\n", "named no MAC", ""},
		{"no disk", "efi yes\nmac 02:00:00:00:00:01\n", "", "no-disk"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOff(t, "HEL1-DC1")
			h.rescue.hardware = tc.read

			err := h.install(t)

			switch {
			case tc.wantClass != "":
				if refusedClass(err) != tc.wantClass {
					t.Fatalf("Install = %v, want the %s refusal", err, tc.wantClass)
				}
			case tc.wantErr != "":
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Install = %v, want an error naming %q", err, tc.wantErr)
				}
			default:
				if err != nil || len(h.seen) != 1 || h.seen[0].EFI || h.seen[0].Disk != "S1" {
					t.Fatalf("Install = %v with hardware %+v, want a BIOS boot onto disk S1 handed to the caller", err, h.seen)
				}
			}
			if tc.wantErr != "" || tc.wantClass != "" {
				if len(h.cloud.created) != 0 {
					t.Errorf("the Cloud created %v, want no short-lived server for hardware it cannot write", h.cloud.created)
				}
				assertCleanedUp(t, h)
			}
		})
	}
}

func TestInstall_ReturnsTheHandOffsRefusalAndDeletesOnlyTheStandingServerItNames(t *testing.T) {
	for _, tc := range []struct {
		offer       robot.HandOff
		wantDeleted []int64
	}{{robot.HandOff{}, nil}, {robot.HandOff{Standing: 42}, []int64{42}}} {
		h := newHandOff(t, "FSN1-DC14")
		refused := errors.New("the server is not the one the image was rendered for")

		err := h.installer.Install(context.Background(), h.target, func(robot.Hardware, int, string) (robot.HandOff, error) { return tc.offer, refused })

		if !errors.Is(err, refused) {
			t.Fatalf("Install = %v, want the hand-off's refusal", err)
		}
		if len(h.cloud.created) != 0 || !slices.Equal(h.cloud.deleted, tc.wantDeleted) || len(h.rescue.runs) != 1 {
			t.Errorf("the Cloud created %v and deleted %v and the session ran %q, want none created, %v deleted and only the read run", h.cloud.created, h.cloud.deleted, h.rescue.runs, tc.wantDeleted)
		}
		assertCleanedUp(t, h)
	}
}

func TestRead_ReportsTheHardwareVLANAndLocationAndBootsTheServerBackIntoItsDiskWithNoWrite(t *testing.T) {
	h := newHandOff(t, "NBG1-DC3")

	got, err := h.installer.Read(context.Background(), h.target)

	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := robot.Reading{Hardware: robot.Hardware{EFI: true, MAC: net.HardwareAddr{0x02, 0x00, 0x00, 0x00, 0x00, 0x01}, Disk: firstSerial}, VLAN: robot.FirstVLAN, Location: "nbg1"}
	if got.Hardware.EFI != want.Hardware.EFI || got.Hardware.MAC.String() != want.Hardware.MAC.String() || got.Hardware.Disk != want.Hardware.Disk || got.VLAN != want.VLAN || got.Location != want.Location {
		t.Errorf("Read = %+v, want %+v", got, want)
	}
	if wantRuns := [][]string{{"read"}}; !slices.EqualFunc(h.rescue.runs, wantRuns, slices.Equal[[]string]) || !h.rescue.closed {
		t.Errorf("the rescue session ran %q and closed=%v, want the read alone and the session closed", h.rescue.runs, h.rescue.closed)
	}
	if len(h.cloud.created) != 0 || len(h.cloud.deleted) != 0 {
		t.Errorf("the Cloud created %v and deleted %v, want no short-lived server", h.cloud.created, h.cloud.deleted)
	}
	if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) {
		t.Errorf("the firewall after the read holds %v, want the target's %v", got, want)
	}
	assertCleanedUp(t, h)
}

func TestInstall_HandsOffThroughAStandingServerItDidNotCreateAndDeletesIt(t *testing.T) {
	const standing = 42
	for _, tc := range []struct{ name, writeErr string }{
		{"the write succeeds", ""},
		{"the write fails", "the image server at 10.0.1.3 gave no answer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHandOff(t, "FSN1-DC14")
			if tc.writeErr != "" {
				h.rescue.writeErr = errors.New(tc.writeErr)
			}

			err := h.installer.Install(context.Background(), h.target, func(robot.Hardware, int, string) (robot.HandOff, error) {
				return robot.HandOff{Standing: standing, Port: 8443, Pin: handOffPin}, nil
			})

			if tc.writeErr == "" && err != nil {
				t.Fatalf("Install: %v", err)
			}
			if tc.writeErr != "" && (err == nil || !strings.Contains(err.Error(), tc.writeErr)) {
				t.Fatalf("Install = %v, want the rescue script's %q", err, tc.writeErr)
			}
			if len(h.cloud.created) != 0 || !slices.Equal(h.cloud.addressed, []int64{standing}) {
				t.Errorf("the Cloud created %v and was asked the address of %v, want no server created and the standing %d's address read", h.cloud.created, h.cloud.addressed, standing)
			}
			wantWrite := []string{"write", "4000", "10.0.1.2/24", "10.0.1.1", "10.0.1.3", "8443", handOffPin, firstSerial}
			if len(h.rescue.runs) != 2 || !slices.Equal(h.rescue.runs[1], wantWrite) {
				t.Errorf("the rescue session ran %q, want the read and then %q", h.rescue.runs, wantWrite)
			}
			if !slices.Equal(h.cloud.deleted, []int64{standing}) {
				t.Errorf("the Cloud deleted %v, want the standing server %d deleted, since it holds the secret", h.cloud.deleted, standing)
			}
			assertCleanedUp(t, h)
		})
	}
}

func TestInstall_RefusesANilHandOffBeforeAnyRobotCall(t *testing.T) {
	h := newHandOff(t, "FSN1-DC14")

	err := h.installer.Install(context.Background(), h.target, nil)

	if err == nil {
		t.Fatal("Install with no hand-off succeeded, want an error, since nothing would be written")
	}
	if requests := h.robot.Requests(); len(requests) != 0 || len(h.dialed) != 0 {
		t.Errorf("Install sent Robot %v and dialled %v, want nothing", requests, h.dialed)
	}
}

func TestRead_WhoseRescueReadFailsStillBootsTheServerBackIntoItsDisk(t *testing.T) {
	h := newHandOff(t, "HEL1-DC1")
	h.rescue.hardware = "efi yes\ndisk sda S1 1\n"

	_, err := h.installer.Read(context.Background(), h.target)

	if err == nil || !strings.Contains(err.Error(), "named no MAC") {
		t.Fatalf("Read = %v, want the read's error naming the missing MAC", err)
	}
	assertCleanedUp(t, h)
}
