package robot_test

// A helper Cloud server runs one rescue step on a dedicated server and deposits its output, so the operator dials no server.

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot/robottest"
	"github.com/mitstack-eu/block-kit/helpers/mailbox"
	"github.com/mitstack-eu/block-kit/helpers/mailbox/mailboxtest"
)

const (
	helperSubscription = "sub_helper"
	rescueScriptText   = "#!/usr/bin/env bash\necho the block's rescue script\n"
	serverIP           = "198.51.100.20"
)

var helperAddress = netip.MustParseAddr("203.0.113.40")

type fakeHelperCloud struct {
	created []robot.HelperServer
	deleted []int64
	running map[int64]bool
	fail    error
	// failAfterCreate creates the helper and still answers an error, as a create whose action times out does.
	failAfterCreate error
	// failDeletes refuses that many deletes, leaving the helper standing.
	failDeletes int
	onCreate    func()
}

func (c *fakeHelperCloud) CreateHelper(_ context.Context, s robot.HelperServer) (int64, netip.Addr, error) {
	if c.onCreate != nil {
		c.onCreate()
	}
	if c.fail != nil {
		return 0, netip.Addr{}, c.fail
	}
	c.created = append(c.created, s)
	id := int64(len(c.created))
	if c.running == nil {
		c.running = map[int64]bool{}
	}
	c.running[id] = true
	return id, helperAddress, c.failAfterCreate
}

func (c *fakeHelperCloud) DeleteHelper(_ context.Context, id int64) error {
	if c.failDeletes > 0 {
		c.failDeletes--
		return errors.New("the Cloud API is unavailable")
	}
	c.deleted = append(c.deleted, id)
	delete(c.running, id)
	return nil
}

type helperHarness struct {
	robot     *robottest.Fake
	cloud     *fakeHelperCloud
	platform  *mailboxtest.Fake
	mailboxes mailbox.Platform
	helper    robot.Helper
	target    robot.Target
}

func newHelper(t *testing.T, dc string, edit ...func(*robottest.Server)) *helperHarness {
	t.Helper()
	f, c := newFake(t, append([]func(*robottest.Server){func(s *robottest.Server) { s.DC = dc }}, edit...)...)
	p := mailboxtest.New(t, helperSubscription)
	h := &helperHarness{robot: f, cloud: &fakeHelperCloud{}, platform: p}
	h.mailboxes = mailbox.Platform{BaseURL: p.URL, Subscription: helperSubscription, Token: p.Token}
	h.helper = robot.Helper{Robot: c, Cloud: h.cloud, Mailboxes: h.mailboxes, Script: []byte(rescueScriptText)}
	h.target = robot.Target{
		Server: number, Name: name, VSwitch: "mitstack-shop", Address: netip.MustParsePrefix("10.0.1.2/24"),
		Firewall: robot.Firewall{Status: "active", FilterIPv6: true, WhitelistHOS: true, Input: append(robot.ReplyRules(),
			robot.Rule{Name: "gateway to apid", IPVersion: "ipv4", SrcIP: "10.0.0.2/32", Protocol: "tcp", DstPort: "50000", Action: "accept"})},
	}
	return h
}

// assertNothingLeft checks a step left no helper, no open mailbox, no rescue key and no rescue SSH rule, and the server booting its disk.
func assertNothingLeft(t *testing.T, h *helperHarness, booted bool) {
	t.Helper()
	if len(h.cloud.running) != 0 {
		t.Errorf("the helpers %v still stand, want every helper deleted", h.cloud.running)
	}
	if open := h.platform.Open(); open != 0 {
		t.Errorf("the platform holds %d open mailboxes, want 0", open)
	}
	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v, want the one-time rescue key deleted", keys)
	}
	if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) {
		t.Errorf("the firewall holds %v, want the target's %v without the rescue SSH rule", got, want)
	}
	if st := h.robot.State(number); st.RescueActive {
		t.Errorf("the server's rescue boot is still active, want it cleared")
	}
	if booted && h.robot.State(number).Booted != "disk" {
		t.Errorf("the server booted %q, want it reset into its disk", h.robot.State(number).Booted)
	}
}

// assertAsItStood checks a step that failed before its helper stood left no helper, mailbox, key, rescue boot or reset,
// and the server's firewall as it stood.
func assertAsItStood(t *testing.T, h *helperHarness, firewall []string) {
	t.Helper()
	if len(h.cloud.running) != 0 {
		t.Errorf("the helpers %v still stand, want every helper deleted", h.cloud.running)
	}
	if open := h.platform.Open(); open != 0 {
		t.Errorf("the platform holds %d open mailboxes, want 0", open)
	}
	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v, want the one-time rescue key deleted", keys)
	}
	if got := ruleNames(h.robot.Firewall(number).Input); !slices.Equal(got, firewall) {
		t.Errorf("the firewall holds %v, want it as it stood, %v", got, firewall)
	}
	if st := h.robot.State(number); st.RescueActive {
		t.Errorf("the server's rescue boot is still active, want it cleared")
	}
	if resets := h.robot.FirewallsAtReset(number); len(resets) != 0 {
		t.Errorf("the server was reset %d times, want none", len(resets))
	}
}

func TestHelper_BeginStartsAHelperTheRescueWindowAloneAdmitsInEachLocation(t *testing.T) {
	for _, tc := range []struct{ location, dc string }{{"fsn1", "FSN1-DC14"}, {"nbg1", "NBG1-DC3"}, {"hel1", "HEL1-DC1"}} {
		t.Run(tc.location, func(t *testing.T) {
			h := newHelper(t, tc.dc)

			pending, err := h.helper.Begin(context.Background(), h.target, "read")
			if err != nil {
				t.Fatalf("Begin: %v", err)
			}

			if pending.Helper != 1 || !strings.HasPrefix(pending.Mailbox, "mbx_") {
				t.Errorf("Begin answered %+v, want helper 1 and the mailbox it opened", pending)
			}
			if st := h.robot.State(number); st.Booted != "rescue" || len(st.RescueKeys) != 1 {
				t.Errorf("the server stands %+v, want it booted into a rescue system admitting one key", st)
			}
			if len(h.cloud.created) != 1 || h.cloud.created[0].Location != tc.location {
				t.Fatalf("the Cloud created %+v, want one helper in %s", h.cloud.created, tc.location)
			}
			platform := netip.MustParseAddrPort(strings.TrimPrefix(h.platform.URL, "http://"))
			want := []netip.AddrPort{netip.MustParseAddrPort(serverIP + ":22"), platform}
			if got := h.cloud.created[0].Outbound; !slices.Equal(got, want) {
				t.Errorf("the helper may reach %v, want exactly %v: the rescue system's SSH and the port the upload address names", got, want)
			}
			var window []robot.Rule
			for _, r := range h.robot.Firewall(number).Input {
				if r.Name == "rescue ssh" {
					window = append(window, r)
				}
			}
			if len(window) != 1 || window[0].SrcIP != helperAddress.String()+"/32" || window[0].DstIP != serverIP+"/32" || window[0].DstPort != "22" {
				t.Errorf("the rescue window holds %+v, want one rule admitting port 22 from the helper's %s/32 alone", window, helperAddress)
			}
			if open := h.platform.Open(); open != 1 {
				t.Errorf("the platform holds %d open mailboxes, want 1", open)
			}
		})
	}
}

func TestHelper_FinishWaitsWhileTheMailboxIsEmptyAndChangesNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	writes := len(h.robot.Writes())

	out, done, err := h.helper.Finish(ctx, h.target, pending)

	if err != nil || done || out != "" {
		t.Fatalf("Finish before the deposit answered %q done=%v, %v, want it waiting", out, done, err)
	}
	if len(h.robot.Writes()) != writes || len(h.cloud.deleted) != 0 || h.platform.Open() != 1 {
		t.Errorf("a waiting Finish changed Robot, the helper or the mailbox")
	}
}

func TestHelper_FinishAnswersTheDepositAndLeavesNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.platform.Deposit(pending.Mailbox, []byte("exit 0\n"+hardwareRead)); err != nil {
		t.Fatal(err)
	}

	out, done, err := h.helper.Finish(ctx, h.target, pending)

	if err != nil || !done || out != hardwareRead {
		t.Fatalf("Finish answered %q done=%v, %v, want the rescue step's output", out, done, err)
	}
	if !slices.Equal(h.cloud.deleted, []int64{1}) {
		t.Errorf("the Cloud deleted %v, want helper 1", h.cloud.deleted)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AFailedStepAnswersItsStatusAndOutputAndLeavesNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.platform.Deposit(pending.Mailbox, []byte("exit 3\nrescue: no disk has serial X\n")); err != nil {
		t.Fatal(err)
	}

	_, done, err := h.helper.Finish(ctx, h.target, pending)

	var failed *robot.StepFailed
	if !done || !errors.As(err, &failed) || failed.Status != 3 || failed.Output != "rescue: no disk has serial X\n" {
		t.Fatalf("Finish answered done=%v, %v, want a *StepFailed with status 3 and the step's output", done, err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AHelperThatDepositsNothingBeforeTheExpiryFailsAndLeavesNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	h.platform.Advance(16 * 60 * 1e9)

	_, done, err := h.helper.Finish(ctx, h.target, pending)

	if !done || err == nil {
		t.Fatalf("Finish after the expiry answered done=%v, %v, want an error that ends the step", done, err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AnUnreadableDepositFailsAndLeavesNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.platform.Deposit(pending.Mailbox, []byte("not a status line\n")); err != nil {
		t.Fatal(err)
	}

	_, done, err := h.helper.Finish(ctx, h.target, pending)

	if !done || err == nil {
		t.Fatalf("Finish of an unreadable deposit answered done=%v, %v, want an error", done, err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AFailureHalfwayThroughBeginLeavesNothingRunning(t *testing.T) {
	for _, tc := range []struct {
		name   string
		break_ func(h *helperHarness)
	}{
		{"the mailbox open is refused", func(h *helperHarness) {
			for range 4 {
				if _, err := h.mailboxes.Open(context.Background()); err != nil {
					t.Fatal(err)
				}
			}
		}},
		{"Robot names a host key no pattern matches", func(h *helperHarness) { h.robot.HostKeys = []string{"'; rm -rf / #"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			tc.break_(h)
			ctx := context.Background()
			others := h.platform.Open()
			before := ruleNames(h.robot.Firewall(number).Input)

			_, err := h.helper.Begin(ctx, h.target, "read")

			if err == nil {
				t.Fatal("Begin succeeded, want the failure")
			}
			if len(h.cloud.running) != 0 {
				t.Errorf("the helpers %v still stand", h.cloud.running)
			}
			if open := h.platform.Open(); open != others {
				t.Errorf("the platform holds %d open mailboxes, want the %d the test opened, none of Begin's", open, others)
			}
			if keys := h.robot.Keys(); len(keys) != 0 {
				t.Errorf("Robot still holds the keys %v", keys)
			}
			if got := ruleNames(h.robot.Firewall(number).Input); !slices.Equal(got, before) {
				t.Errorf("the firewall holds %v, want it as it stood, %v, since no helper stood to prepare the server for", got, before)
			}
			if resets := h.robot.FirewallsAtReset(number); len(resets) != 0 {
				t.Errorf("the server was reset %d times, want none", len(resets))
			}
		})
	}
}

func TestHelper_AbandonLeavesNothingAndRunsTwice(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}

	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Errorf("a second Abandon answered %v, want nil, so a lost clean-up can run again", err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AbandonOfAPendingTheCallerLostClearsTheServerItSaysMayBeInRescue(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	if _, err := h.helper.Begin(ctx, h.target, "read"); err != nil {
		t.Fatal(err)
	}
	h.cloud.running = nil

	if err := h.helper.Abandon(ctx, h.target, robot.Pending{Prepared: true, Booted: true}); err != nil {
		t.Fatalf("Abandon: %v", err)
	}

	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v", keys)
	}
	if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) {
		t.Errorf("the firewall holds %v, want the target's %v", got, want)
	}
	if st := h.robot.State(number); st.Booted != "disk" {
		t.Errorf("the server booted %q, want it reset into its disk, since the caller says the lost step may have booted its rescue system", st.Booted)
	}
}

func TestHelper_ABeginWhoseCleanUpFailsAnswersThePendingAbandonNeeds(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.cloud.failAfterCreate = errors.New("the create action timed out")
	h.cloud.failDeletes = 1
	ctx := context.Background()
	before := ruleNames(h.robot.Firewall(number).Input)

	pending, err := h.helper.Begin(ctx, h.target, "read")

	if err == nil {
		t.Fatal("Begin succeeded, want the failure")
	}
	if pending.Helper != 1 || pending.Mailbox == "" || pending.Prepared || pending.Booted {
		t.Fatalf("Begin answered %+v beside its failed clean-up, want helper 1 and its mailbox, the server neither prepared nor booted, so Abandon can finish the clean-up", pending)
	}
	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	assertAsItStood(t, h, before)
}

func TestHelper_AHelperCreatedBesideAnErrorIsDeleted(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.cloud.failAfterCreate = errors.New("the create action timed out")
	before := ruleNames(h.robot.Firewall(number).Input)

	pending, err := h.helper.Begin(context.Background(), h.target, "read")

	if err == nil {
		t.Fatal("Begin succeeded, want the failure")
	}
	if pending != (robot.Pending{}) {
		t.Errorf("Begin answered %+v after a clean-up that succeeded, want an empty Pending", pending)
	}
	assertAsItStood(t, h, before)
}

func TestHelper_AFinishWhoseCleanUpFailsStillAnswersTheStepsOutput(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.platform.Deposit(pending.Mailbox, []byte("exit 0\n"+hardwareRead)); err != nil {
		t.Fatal(err)
	}
	h.cloud.failDeletes = 1

	out, done, err := h.helper.Finish(ctx, h.target, pending)

	var cleanUp *robot.CleanUpFailed
	if !done || out != hardwareRead || !errors.As(err, &cleanUp) {
		t.Fatalf("Finish answered %q done=%v, %v, want the step's output beside a *robot.CleanUpFailed", out, done, err)
	}
	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Fatalf("Abandon after the failed clean-up: %v", err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AHelperTheCloudRefusesLeavesTheDedicatedServerUntouched(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	limit := errors.New("the project holds its limit of servers")
	h.cloud.fail = limit
	before := h.robot.State(number)

	_, err := h.helper.Begin(context.Background(), h.target, "read")

	if !errors.Is(err, limit) {
		t.Fatalf("Begin answered %v, want the Cloud's refusal kept, so the caller can name it", err)
	}
	for _, w := range h.robot.Writes() {
		if !strings.HasPrefix(w.Path, "/key") && !strings.HasPrefix(w.Path, "/boot/") {
			t.Errorf("Begin wrote %s %s to Robot, want only the rescue key and the rescue activation, each undone", w.Method, w.Path)
		}
	}
	if resets := h.robot.FirewallsAtReset(number); len(resets) != 0 {
		t.Errorf("the server was reset %d times, want none, since no helper stood to use its rescue system", len(resets))
	}
	if after := h.robot.State(number); after.Name != before.Name || after.Booted != before.Booted || after.RescueActive {
		t.Errorf("the server stands %+v, want it as it stood, %+v", after, before)
	}
	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v", keys)
	}
	if open := h.platform.Open(); open != 0 {
		t.Errorf("the platform holds %d open mailboxes, want 0", open)
	}
}

func TestHelper_BeginResetsTheServerOnlyOnceItsHelperStands(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	resetsAtCreate := -1
	h.cloud.onCreate = func() { resetsAtCreate = len(h.robot.FirewallsAtReset(number)) }

	pending, err := h.helper.Begin(context.Background(), h.target, "read")

	if err != nil {
		t.Fatal(err)
	}
	if resetsAtCreate != 0 {
		t.Errorf("the server was reset %d times before its helper was created, want none", resetsAtCreate)
	}
	resets := h.robot.FirewallsAtReset(number)
	if len(resets) != 1 || slices.Contains(ruleNames(resets[0].Input), "rescue ssh") {
		t.Errorf("the firewalls at each reset were %+v, want one reset, before the rescue window opens, so the helper never reaches the system the reset ends", resets)
	}
	if !pending.Booted {
		t.Errorf("Begin answered %+v, want Booted, since the server owes a reset back to its disk", pending)
	}
}

func TestHelper_AFinishWhoseResetLandedBeforeItsCleanUpFailedIsNotResetAgain(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "write")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.platform.Deposit(pending.Mailbox, []byte("exit 0\nwritten\n")); err != nil {
		t.Fatal(err)
	}
	h.cloud.failDeletes = 1

	_, done, err := h.helper.Finish(ctx, h.target, pending)

	var cleanUp *robot.CleanUpFailed
	if !done || !errors.As(err, &cleanUp) {
		t.Fatalf("Finish answered done=%v, %v, want a *robot.CleanUpFailed", done, err)
	}
	if cleanUp.Left.Booted || cleanUp.Left.Helper != pending.Helper {
		t.Fatalf("the clean-up left %+v, want helper %d without a reset owed, since its reset landed", cleanUp.Left, pending.Helper)
	}
	if err := h.helper.Abandon(ctx, h.target, cleanUp.Left); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	if resets := h.robot.FirewallsAtReset(number); len(resets) != 2 {
		t.Errorf("the server was reset %d times, want 2, into its rescue system and back, and none by the retried clean-up, which would restart the worker just written", len(resets))
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AFinishWhoseResetFailsLeavesTheResetOwed(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.platform.Deposit(pending.Mailbox, []byte("exit 0\n"+hardwareRead)); err != nil {
		t.Fatal(err)
	}
	refused := refuseOnce(t, h, func(r *http.Request) bool {
		return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/reset/")
	})

	_, _, err = h.helper.Finish(ctx, h.target, pending)

	var cleanUp *robot.CleanUpFailed
	if !refused.Load() || !errors.As(err, &cleanUp) || !cleanUp.Left.Booted {
		t.Fatalf("Finish answered %v with the reset refused %v, want a clean-up that leaves the reset owed", err, refused.Load())
	}
	if err := h.helper.Abandon(ctx, h.target, cleanUp.Left); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_ACleanUpThatCannotClearTheRescueBootLeavesTheResetOwed(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	pending, err := h.helper.Begin(ctx, h.target, "read")
	if err != nil {
		t.Fatal(err)
	}
	direct := h.helper.Robot
	refused := refuseOnce(t, h, func(r *http.Request) bool {
		return r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/boot/")
	})

	err = h.helper.Abandon(ctx, h.target, pending)

	var cleanUp *robot.CleanUpFailed
	if !refused.Load() || !errors.As(err, &cleanUp) || !cleanUp.Left.Booted {
		t.Fatalf("Abandon answered %v with the rescue clear refused %v, want a clean-up that leaves the reset owed", err, refused.Load())
	}
	if resets := len(h.robot.FirewallsAtReset(number)); resets != 1 {
		t.Errorf("the server was reset %d times, want only Begin's, since a reset with the rescue boot still armed boots the rescue system again", resets)
	}
	h.helper.Robot = direct
	if err := h.helper.Abandon(ctx, h.target, cleanUp.Left); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_ABeginThatLosesTheServerToAnotherSubscriptionLeavesItsBootAndFirewallAlone(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	other := h.robot.Client()
	var renamed int
	h.cloud.onCreate = func() {
		if err := other.SetServerName(ctx, number, "mitstack-sub_other"); err != nil {
			t.Fatal(err)
		}
		renamed = len(h.robot.Writes())
	}

	_, err := h.helper.Begin(ctx, h.target, "read")

	if got := refusedClass(err); got != "server-taken" {
		t.Fatalf("Begin refused with class %q (%v), want server-taken", got, err)
	}
	for _, w := range h.robot.Writes()[renamed:] {
		if !strings.HasPrefix(w.Path, "/key") {
			t.Errorf("Begin wrote %s %s to the server another subscription named, want only its own key deleted", w.Method, w.Path)
		}
	}
	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v, want the one-time rescue key deleted", keys)
	}
}

func TestHelper_AbandonOfAStepThatNeverAdoptedReadsTheServersNameAfresh(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.helper.Robot.ReadWindow = robot.ReadWindow
	ctx := context.Background()
	if _, err := h.helper.Robot.GetServer(ctx, number); err != nil {
		t.Fatal(err)
	}
	h.robot.EditServer(number, func(_ *robottest.Server, st *robottest.State) { st.Name = "mitstack-sub_other" })
	before := len(h.robot.Writes())

	err := h.helper.Abandon(ctx, h.target, robot.Pending{})

	if err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	for _, w := range h.robot.Writes()[before:] {
		if !strings.HasPrefix(w.Path, "/key") {
			t.Errorf("Abandon wrote %s %s to a server another process's subscription named within the read window, want only its own key deleted", w.Method, w.Path)
		}
	}
}

func TestHelper_AbandonOfAStepThatNeverAdoptedAServerTheAccountNoLongerHoldsSucceeds(t *testing.T) {
	h := newHelper(t, "FSN1-DC14", func(s *robottest.Server) { s.Number = 7 })

	err := h.helper.Abandon(context.Background(), h.target, robot.Pending{})

	if err != nil {
		t.Errorf("Abandon answered %v, want nil, since a server the account no longer holds has nothing left to clean", err)
	}
}

func TestHelper_TheUserDataRetriesItsDepositUntilItLands(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")
	t.Setenv("STUB_CURL_FAILS", "3")

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	if got := strings.TrimSpace(run.read(t, "curl-runs")); got != "1" {
		t.Errorf("the helper ran curl %s times, want once, with curl's own retries and no wait loop of the helper's", got)
	}
	if got := strings.TrimSpace(run.read(t, "curl-attempts")); got != "4" {
		t.Errorf("curl tried %s times, want 4: three refused deposits and the one that landed", got)
	}
	args := strings.Split(strings.TrimSpace(run.read(t, "curl-args")), "\n")
	left := -1
	if i := slices.Index(args, "--retry-max-time"); i >= 0 && i+1 < len(args) {
		left, _ = strconv.Atoi(args[i+1])
	}
	if left <= 0 || left > 15*60-30 {
		t.Errorf("curl was given --retry-max-time %d, want the seconds left before the deposit deadline", left)
	}
	if got := run.read(t, "deposit"); got != "exit 0\n"+hardwareRead {
		t.Errorf("the helper deposited %q, want the step's status and output", got)
	}
}

func TestParseHardware_RefusesAReadWithoutItsFirmwareLine(t *testing.T) {
	if _, err := robot.ParseHardware("mac 02:00:00:00:00:01\ndisk nvme0n1 " + firstSerial + " 1\n"); err == nil {
		t.Error("ParseHardware read no efi line and succeeded, want an error, since a missing line would install for BIOS")
	}
}

func TestHelper_BeginRefusesAServerOutsideTheLocationsBeforeAnyWrite(t *testing.T) {
	h := newHelper(t, "ASH-DC1")

	_, err := h.helper.Begin(context.Background(), h.target, "read")

	if err == nil || !strings.Contains(err.Error(), "location-unsupported") && !strings.Contains(fmt.Sprintf("%#v", err), "location-unsupported") {
		t.Errorf("Begin answered %v, want the refusal location-unsupported", err)
	}
	if w := h.robot.Writes(); len(w) != 0 || len(h.cloud.created) != 0 || h.platform.Open() != 0 {
		t.Errorf("Begin wrote %v to Robot, created %v and opened %d mailboxes, want nothing", w, h.cloud.created, h.platform.Open())
	}
}

func TestHelper_BeginRefusesAServerItMayNotAdoptBeforeAnyWrite(t *testing.T) {
	for _, tc := range []struct {
		name, class string
		edit        func(*robottest.Server)
	}{
		{"a cancelled server", "server-cancelled", func(s *robottest.Server) { s.Cancelled = true }},
		{"a server another subscription named", "server-taken", func(s *robottest.Server) { s.Name = "mitstack-sub_other" }},
		{"a server Robot cannot firewall", "firewall-unavailable", func(s *robottest.Server) { s.NoFirewall = true }},
		{"a server the account does not hold", "server-not-found", func(s *robottest.Server) { s.Number = 7 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14", tc.edit)

			_, err := h.helper.Begin(context.Background(), h.target, "read")

			if got := refusedClass(err); got != tc.class {
				t.Errorf("Begin refused with class %q (%v), want %q", got, err, tc.class)
			}
			if w := h.robot.Writes(); len(w) != 0 || len(h.cloud.created) != 0 || h.platform.Open() != 0 {
				t.Errorf("Begin wrote %v to Robot, created %v and opened %d mailboxes, want nothing", w, h.cloud.created, h.platform.Open())
			}
		})
	}
}

func TestHelper_BeginRefusesAnArgumentNoPatternMatchesBeforeAnyWrite(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")

	_, err := h.helper.Begin(context.Background(), h.target, "write", "$(reboot)")

	if err == nil {
		t.Fatal("Begin accepted the argument $(reboot)")
	}
	if w := h.robot.Writes(); len(w) != 0 || len(h.cloud.created) != 0 {
		t.Errorf("Begin wrote %v to Robot and created %v, want nothing", w, h.cloud.created)
	}
}

// helperRun is one run of the helper's user data under stub commands, and what each stub recorded.
type helperRun struct {
	dir string
}

func (r helperRun) read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(r.dir, name))
	if err != nil {
		return ""
	}
	return string(b)
}

// runUserData runs the helper's user data with ssh, ssh-keygen, curl and shutdown replaced by stubs: the rescue login
// prints output and exits status, and the host key it presents has the fingerprints sha and md5.
func runUserData(t *testing.T, userData, output string, status int, sha, md5 string) helperRun {
	t.Helper()
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash is not installed")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "bin")
	if err := os.Mkdir(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	stubs := map[string]string{
		"ssh": `#!/bin/bash
known=
for a in "$@"; do case "$a" in UserKnownHostsFile=*) known=${a#UserKnownHostsFile=} ;; esac; done
last=${@: -1}
if [ "$last" = true ]; then
  echo "198.51.100.20 ssh-ed25519 AAAAhostkey" > "$known"
  printf '%s\n' "$@" > "$STUB_DIR/ssh-first-args"
  key=$(printf '%s\n' "$@" | grep -A1 -x -- -i | tail -1)
  cp "$key" "$STUB_DIR/key"
  exit 0
fi
printf '%s\n' "$@" > "$STUB_DIR/ssh-args"
cat > "$STUB_DIR/ssh-stdin"
printf '%s' "$STUB_OUTPUT"
exit "$STUB_STATUS"
`,
		"ssh-keygen": `#!/bin/bash
case "$*" in
  *md5*) echo "256 MD5:$STUB_MD5 root@rescue (ED25519)" ;;
  *) echo "256 $STUB_SHA root@rescue (ED25519)" ;;
esac
`,
		"curl": `#!/bin/bash
echo $(( $(cat "$STUB_DIR/curl-runs" 2>/dev/null || echo 0) + 1 )) > "$STUB_DIR/curl-runs"
printf '%s\n' "$@" > "$STUB_DIR/curl-args"
retries=0 every=no prev= data=
for a in "$@"; do
  case "$prev" in --retry) retries=$a ;; --data-binary) data=${a#@} ;; esac
  if [ "$a" = --retry-all-errors ]; then every=yes; fi
  prev=$a
done
if [ "$every" = no ]; then retries=0; fi
stdin=$(cat)
for (( try = 0; try <= retries; try++ )); do
  attempts=$(( $(cat "$STUB_DIR/curl-attempts" 2>/dev/null || echo 0) + 1 ))
  echo "$attempts" > "$STUB_DIR/curl-attempts"
  if [ "$attempts" -gt "${STUB_CURL_FAILS:-0}" ]; then
    printf '%s\n' "$stdin" > "$STUB_DIR/curl-stdin"
    cp "$data" "$STUB_DIR/deposit"
    exit 0
  fi
done
exit 7
`,
		"shutdown": `#!/bin/bash
echo "$*" >> "$STUB_DIR/shutdown"
`,
		"date": `#!/bin/bash
if [ -n "${STUB_NOW:-}" ] && [ "$1" = +%s ]; then echo "$STUB_NOW"; else exec ` + realDate(t) + ` "$@"; fi
`,
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-c", userData)
	cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "STUB_DIR="+dir, "STUB_OUTPUT="+output,
		fmt.Sprintf("STUB_STATUS=%d", status), "STUB_SHA="+sha, "STUB_MD5="+md5, "TMPDIR="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the user data exited %v: %s", err, out)
	}
	return helperRun{dir: dir}
}

func beginAndRender(t *testing.T, h *helperHarness, args ...string) (robot.Pending, string) {
	t.Helper()
	pending, err := h.helper.Begin(context.Background(), h.target, args...)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return pending, h.cloud.created[0].UserData
}

func TestHelper_TheUserDataRunsTheStepOnTheRescueSystemAndDepositsItsOutput(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "write", "4000", "10.0.1.2/24", handOffPin)

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	args := strings.Split(strings.TrimSpace(run.read(t, "ssh-args")), "\n")
	want := []string{"root@" + serverIP, "bash", "-s", "--", "write", "4000", "10.0.1.2/24", handOffPin}
	if len(args) < len(want) || !slices.Equal(args[len(args)-len(want):], want) {
		t.Errorf("the rescue login ran %q, want it to end %q", args, want)
	}
	if !slices.Contains(args, "StrictHostKeyChecking=yes") {
		t.Errorf("the step's login ran with %q, want StrictHostKeyChecking=yes against the key the first login recorded", args)
	}
	if got := run.read(t, "ssh-stdin"); got != rescueScriptText {
		t.Errorf("the rescue login read %q on its standard input, want the block's rescue script", got)
	}
	if got := run.read(t, "deposit"); got != "exit 0\n"+hardwareRead {
		t.Errorf("the helper deposited %q, want the status line and the step's output", got)
	}
	curlArgs := run.read(t, "curl-args")
	box := h.platform.Boxes()[0]
	if !strings.Contains(curlArgs, box.UploadURL) || !strings.Contains(curlArgs, "PUT") {
		t.Errorf("curl ran %q, want a PUT to %s", curlArgs, box.UploadURL)
	}
	if strings.Contains(curlArgs, box.UploadToken) {
		t.Errorf("curl's arguments carry the upload token, which any process on the helper could read")
	}
	if got := run.read(t, "curl-stdin"); !strings.Contains(got, "Authorization: Bearer "+box.UploadToken) {
		t.Errorf("curl read %q on its standard input, want the upload token's bearer header", got)
	}
	if got := run.read(t, "shutdown"); !strings.Contains(got, "-P now") {
		t.Errorf("shutdown ran %q, want the helper powered off once it deposited", got)
	}
}

func TestHelper_TheUserDataLogsInWithTheKeyRobotAdmitted(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	signer, err := ssh.ParsePrivateKey([]byte(run.read(t, "key")))
	if err != nil {
		t.Fatalf("the helper's key is no OpenSSH private key: %v", err)
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
	if keys := h.robot.State(number).RescueKeys; !slices.Contains(keys, authorized) {
		t.Errorf("the helper logs in with %s, want the key the rescue boot admitted, one of %v", authorized, keys)
	}
}

func TestHelper_TheUserDataPowersOffEvenWhenItsScriptDies(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")

	run := runUserData(t, userData, "", 0, "SHA256:unused", "00:00")

	lines := strings.Split(strings.TrimSpace(run.read(t, "shutdown")), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "-P +") {
		t.Errorf("shutdown first ran %q, want a power-off scheduled before any step, so a helper whose script dies stops on its own", lines)
	}
}

func TestHelper_TheUserDataRefusesARescueSystemPresentingAHostKeyRobotDidNotName(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	named := "SHA256:" + strings.Repeat("A", 43)
	h.robot.HostKeys = []string{named}
	_, userData := beginAndRender(t, h, "read")

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:"+strings.Repeat("B", 43), "11:22")

	if args := run.read(t, "ssh-args"); args != "" {
		t.Errorf("the helper ran the step on a rescue system Robot did not vouch for, with %q", args)
	}
	if got := run.read(t, "deposit"); !strings.HasPrefix(got, "exit 255\n") || !strings.Contains(got, "host key") {
		t.Errorf("the helper deposited %q, want status 255 naming the refused host key", got)
	}
}

func TestHelper_TheUserDataAcceptsARescueSystemPresentingAHostKeyRobotNamed(t *testing.T) {
	for _, tc := range []struct{ name, named, sha, md5 string }{
		{"by SHA256", "SHA256:" + strings.Repeat("A", 43), "SHA256:" + strings.Repeat("A", 43), "11:22"},
		{"by MD5", "cb:8b:ef:a7:fe:04:87:3f:e5:55:cd:12:e3:e8:9f:99", "SHA256:" + strings.Repeat("B", 43), "cb:8b:ef:a7:fe:04:87:3f:e5:55:cd:12:e3:e8:9f:99"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			h.robot.HostKeys = []string{tc.named}
			_, userData := beginAndRender(t, h, "read")

			run := runUserData(t, userData, hardwareRead, 0, tc.sha, tc.md5)

			if got := run.read(t, "deposit"); got != "exit 0\n"+hardwareRead {
				t.Errorf("the helper deposited %q, want the step's output", got)
			}
		})
	}
}

func TestHelper_TheUserDataKeepsTheDepositWithinTheMailboxsLimit(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")
	long := strings.Repeat("rescue: a line of a long failure\n", 400) + "the last line\n"

	run := runUserData(t, userData, long, 1, "SHA256:unused", "00:00")

	got := run.read(t, "deposit")
	if len(got) > 4096 || !strings.HasPrefix(got, "exit 1\n") || !strings.HasSuffix(got, "the last line\n") {
		t.Errorf("the helper deposited %d bytes starting %.20q and ending %q, want at most 4096 keeping the status and the output's end", len(got), got, got[max(0, len(got)-20):])
	}
}

func TestParseHardware_ReadsTheRescueScriptsReadAndChoosesTheFirstSerial(t *testing.T) {
	hw, err := robot.ParseHardware(hardwareRead)

	if err != nil || !hw.EFI || hw.MAC.String() != "02:00:00:00:00:01" || hw.Disk != firstSerial {
		t.Errorf("ParseHardware answered %+v, %v, want UEFI, card 02:00:00:00:00:01 and disk %s", hw, err, firstSerial)
	}
}

func TestHelper_TheUserDataRunsTheStepWhenRobotNamesNoHostKey(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.robot.HostKeys = nil
	_, userData := beginAndRender(t, h, "read")

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	if first := run.read(t, "ssh-first-args"); !strings.Contains(first, "StrictHostKeyChecking=accept-new") {
		t.Errorf("the first login ran %q, want it to accept and record the key the rescue system presents", first)
	}
	if args := run.read(t, "ssh-args"); !strings.Contains(args, "StrictHostKeyChecking=yes") {
		t.Errorf("the step's login ran %q, want it held to the key the first login recorded", args)
	}
	if got := run.read(t, "ssh-stdin"); got != rescueScriptText {
		t.Errorf("the rescue login read %q, want the block's rescue script and nothing else", got)
	}
	if got := run.read(t, "deposit"); got != "exit 0\n"+hardwareRead {
		t.Errorf("the helper deposited %q, want the step's output", got)
	}
}

func TestHelper_TheUserDataGivesUpItsDepositAtTheDeadlineAndPowersOff(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")
	t.Setenv("STUB_CURL_FAILS", "1000")
	t.Setenv("STUB_NOW", "99999999999")

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	if got := strings.TrimSpace(run.read(t, "curl-attempts")); got != "1" {
		t.Errorf("curl tried %s times past the deadline, want 1", got)
	}
	if got := strings.TrimSpace(run.read(t, "curl-runs")); got != "1" {
		t.Errorf("the helper ran curl %s times past the deadline, want 1", got)
	}
	if got := run.read(t, "shutdown"); !strings.Contains(got, "-P now") {
		t.Errorf("shutdown ran %q, want the helper powered off once it gave up", got)
	}
}

func TestHelper_TheUserDataDepositsAFailureWhenItsScriptCannotBeDecoded(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")
	encoded := base64.StdEncoding.EncodeToString([]byte(rescueScriptText))
	if !strings.Contains(userData, encoded) {
		t.Fatal("the user data does not carry the rescue script base64-encoded")
	}
	userData = strings.Replace(userData, encoded, "!!not base64!!", 1)

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	if args := run.read(t, "ssh-args"); args != "" {
		t.Errorf("the helper ran a step it could not decode, with %q", args)
	}
	if got := run.read(t, "deposit"); !strings.HasPrefix(got, "exit 255\n") {
		t.Errorf("the helper deposited %q, want status 255, since an empty script would answer a success", got)
	}
}

func TestHelper_ABeginThatFailsAtTheRescueBootOrItsWindowLeavesNothingRunning(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fails func(r *http.Request) bool
		// prepared is whether the failure came once the helper stood and the server took the target's firewall.
		prepared bool
	}{
		{"Robot answers the rescue boot with an error after making it", func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/boot/") && strings.HasSuffix(r.URL.Path, "/rescue")
		}, false},
		{"Robot answers the rescue window's firewall write with an error after making it", firewallWrite(2), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			failed := refuseOnce(t, h, tc.fails)

			_, err := h.helper.Begin(context.Background(), h.target, "read")

			if err == nil || !failed.Load() {
				t.Fatalf("Begin answered %v with the failure sent %v, want the failure", err, failed.Load())
			}
			if tc.prepared {
				assertNothingLeft(t, h, true)
				return
			}
			if len(h.cloud.created) != 0 || len(h.robot.Keys()) != 0 || h.robot.State(number).RescueActive || len(h.robot.FirewallsAtReset(number)) != 0 {
				t.Errorf("Begin created %v and left keys %v, rescue active %v and %d resets, want nothing done to the server",
					h.cloud.created, h.robot.Keys(), h.robot.State(number).RescueActive, len(h.robot.FirewallsAtReset(number)))
			}
		})
	}
}

// refuseOnce sends the helper's Robot calls through a proxy that answers the first request that fails matches with a
// 409 after Robot made it, and reports whether it did.
func refuseOnce(t *testing.T, h *helperHarness, fails func(*http.Request) bool) *atomic.Bool {
	t.Helper()
	var refused atomic.Bool
	proxy, _ := proxyTo(t, h.robot, func(resp *http.Response) error {
		if !refused.Load() && fails(resp.Request) {
			refused.Store(true)
			_ = resp.Body.Close()
			resp.StatusCode, resp.Status = http.StatusConflict, "409 Conflict"
			resp.Body = io.NopCloser(strings.NewReader(`{"error":{"status":409,"code":"CONFLICT","message":"refused by the test"}}`))
			resp.ContentLength = -1
			resp.Header.Del("Content-Length")
		}
		return nil
	})
	h.helper.Robot = h.robot.ClientAt(proxy.URL)
	return &refused
}

// firewallWrite matches the nth firewall write.
func firewallWrite(n int32) func(r *http.Request) bool {
	var seen atomic.Int32
	return func(r *http.Request) bool {
		return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/firewall/") && seen.Add(1) == n
	}
}

func realDate(t *testing.T) string {
	t.Helper()
	path, err := exec.LookPath("date")
	if err != nil {
		t.Skip("date is not installed")
	}
	return path
}
