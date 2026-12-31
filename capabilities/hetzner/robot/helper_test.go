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
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot/robottest"
	"github.com/mitstack-eu/block-kit/helpers/claim"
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
	failDeletes        int
	onCreate, onDelete func()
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

func (c *fakeHelperCloud) DeleteHelper(ctx context.Context, id int64) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if c.onDelete != nil {
		c.onDelete()
	}
	if c.failDeletes > 0 {
		c.failDeletes--
		return errors.New("the Cloud API is unavailable")
	}
	c.deleted = append(c.deleted, id)
	delete(c.running, id)
	return nil
}

type helperHarness struct {
	// ctx is the job's, whose claim this copy holds.
	ctx       context.Context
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
	h := &helperHarness{ctx: claim.With(context.Background()), robot: f, cloud: &fakeHelperCloud{}, platform: p}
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

// assertAsItStood checks a step that failed before its helper stood left nothing, and never reset the server.
func assertAsItStood(t *testing.T, h *helperHarness) {
	t.Helper()
	assertNothingLeft(t, h, false)
	if resets := h.robot.FirewallsAtReset(number); len(resets) != 0 {
		t.Errorf("the server was reset %d times, want none", len(resets))
	}
}

func TestHelper_BeginStartsAHelperTheRescueWindowAloneAdmitsInEachLocation(t *testing.T) {
	for _, tc := range []struct{ location, dc string }{{"fsn1", "FSN1-DC14"}, {"nbg1", "NBG1-DC3"}, {"hel1", "HEL1-DC1"}} {
		t.Run(tc.location, func(t *testing.T) {
			h := newHelper(t, tc.dc)

			pending, err := launch(t, h, "read")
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
	pending, _ := beginAndRender(t, h, "read")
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
	pending := deposited(t, h, "read", "exit 0\n"+hardwareRead)

	out, done, err := h.helper.Finish(h.ctx, h.target, pending)

	if err != nil || !done || out != hardwareRead {
		t.Fatalf("Finish answered %q done=%v, %v, want the rescue step's output", out, done, err)
	}
	if !slices.Equal(h.cloud.deleted, []int64{1}) {
		t.Errorf("the Cloud deleted %v, want helper 1", h.cloud.deleted)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AStepThatFailedAnswersWhyAndLeavesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, deposit string
		failed        robot.StepFailed
	}{
		{"its script failed", "exit 3\nrescue: no disk has serial X\n", robot.StepFailed{Status: 3, Output: "rescue: no disk has serial X\n"}},
		{"its deposit is unreadable", "not a status line\n", robot.StepFailed{}},
		{"its helper deposited nothing before the expiry", "", robot.StepFailed{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			pending, _ := beginAndRender(t, h, "read")
			if tc.deposit == "" {
				h.platform.Advance(16 * time.Minute)
			} else if err := h.platform.Deposit(pending.Mailbox, []byte(tc.deposit)); err != nil {
				t.Fatal(err)
			}

			_, done, err := h.helper.Finish(h.ctx, h.target, pending)

			failed := &robot.StepFailed{}
			if errors.As(err, &failed); !done || err == nil || *failed != tc.failed {
				t.Fatalf("Finish answered done=%v, %v, want an error that ends the step, holding the *StepFailed %+v unless that is empty", done, err, tc.failed)
			}
			assertNothingLeft(t, h, true)
		})
	}
}

func TestHelper_ACopyThatLosesItsClaimMidInstallWritesNothingMoreAndTheNextCopyCompletesTheStep(t *testing.T) {
	for _, tc := range []struct {
		name string
		when func(t *testing.T, h *helperHarness, lost func())
	}{
		{"with the rescue boot armed and its helper and key standing", func(_ *testing.T, h *helperHarness, lost func()) { h.cloud.onCreate = lost }},
		{"once the server is reset into its rescue system", func(t *testing.T, h *helperHarness, lost func()) {
			proxy, _ := proxyTo(t, h.robot, func(resp *http.Response) error {
				if strings.HasPrefix(resp.Request.URL.Path, "/reset/") {
					lost()
				}
				return nil
			})
			h.helper.Robot = h.robot.ClientAt(proxy.URL)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			direct, writes := h.helper.Robot, 0
			job, lose := context.WithCancel(h.ctx)
			h.ctx = claim.With(job)
			tc.when(t, h, sync.OnceFunc(func() { writes = len(h.robot.Writes()); lose() }))

			_, err := launch(t, h, "read")

			if late := h.robot.Writes()[writes:]; err == nil || writes == 0 || len(late) != 0 {
				t.Errorf("Begin answered %v and wrote %+v to Robot after its claim ended, want an error and no write", err, late)
			}
			if !h.cloud.running[1] || h.platform.Open() != 1 || len(h.robot.Keys()) != 1 {
				t.Fatalf("helpers %v, %d mailboxes and keys %v stand, want the one of each that the copy left", h.cloud.running, h.platform.Open(), h.robot.Keys())
			}
			h.ctx, h.cloud.onCreate, h.helper.Robot = claim.With(context.Background()), nil, direct
			// The block deletes a helper it lost track of before it begins again, and a mailbox nobody closed expires.
			delete(h.cloud.running, 1)
			out, done, err := h.helper.Finish(h.ctx, h.target, deposited(t, h, "read", "exit 0\n"+hardwareRead))
			if err != nil || !done || out != hardwareRead {
				t.Fatalf("the next copy's step answered %q done=%v, %v, want its output", out, done, err)
			}
			h.platform.Advance(16 * time.Minute)
			assertNothingLeft(t, h, true)
		})
	}
}

func TestHelper_ACleanUpEndsWithItsCopysClaimAndTheNextCopyFinishesIt(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	pending := deposited(t, h, "read", "exit 0\n"+hardwareRead)
	job, lose := context.WithCancel(h.ctx)
	h.cloud.onDelete = lose
	writes := len(h.robot.Writes())

	_, _, err := h.helper.Finish(claim.With(job), h.target, pending)

	if late := h.robot.Writes()[writes:]; !errors.As(err, new(*robot.CleanUpFailed)) || len(late) != 0 {
		t.Errorf("Finish answered %v and wrote %+v to Robot after its claim ended, want a *robot.CleanUpFailed and no write", err, late)
	}
	if err := h.helper.Abandon(h.ctx, h.target, pending); err != nil {
		t.Fatalf("the next copy's Abandon: %v", err)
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
		{"its call ends while its copy still holds the job", func(h *helperHarness) {
			call, end := context.WithCancel(h.ctx)
			h.ctx, h.cloud.onCreate = call, end
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			tc.break_(h)
			others := h.platform.Open()

			_, err := launch(t, h, "read")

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
			if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) {
				t.Errorf("the firewall holds %v, want the target's %v, which the stages before the launch wrote, without a rescue window", got, want)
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
	pending, _ := beginAndRender(t, h, "read")

	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	// Robot applies the restored firewall in the minutes between two calls.
	h.robot.Settle()
	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Errorf("a second Abandon answered %v, want nil, so a lost clean-up can run again", err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AbandonOfAPendingTheCallerLostClearsTheServerItSaysMayBeInRescue(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx := context.Background()
	if _, err := launch(t, h, "read"); err != nil {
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

	pending, err := launch(t, h, "read")

	if err == nil {
		t.Fatal("Begin succeeded, want the failure")
	}
	if pending.Helper != 1 || pending.Mailbox == "" || !pending.Prepared || pending.Booted {
		t.Fatalf("Begin answered %+v beside its failed clean-up, want helper 1 and its mailbox, the server prepared and not booted, so Abandon can finish the clean-up", pending)
	}
	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	assertAsItStood(t, h)
}

func TestHelper_AHelperCreatedBesideAnErrorIsDeleted(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.cloud.failAfterCreate = errors.New("the create action timed out")

	pending, err := launch(t, h, "read")

	if err == nil {
		t.Fatal("Begin succeeded, want the failure")
	}
	if pending != (robot.Pending{}) {
		t.Errorf("Begin answered %+v after a clean-up that succeeded, want an empty Pending", pending)
	}
	assertAsItStood(t, h)
}

func TestHelper_AFinishWhoseCleanUpFailsStillAnswersTheStepsOutput(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	ctx, pending := h.ctx, deposited(t, h, "read", "exit 0\n"+hardwareRead)
	h.cloud.failDeletes = 1

	out, done, err := h.helper.Finish(ctx, h.target, pending)

	var cleanUp *robot.CleanUpFailed
	if !done || out != hardwareRead || !errors.As(err, &cleanUp) {
		t.Fatalf("Finish answered %q done=%v, %v, want the step's output beside a *robot.CleanUpFailed", out, done, err)
	}
	h.robot.Settle()
	if err := h.helper.Abandon(ctx, h.target, pending); err != nil {
		t.Fatalf("Abandon after the failed clean-up: %v", err)
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_ALaunchWhoseHelperTheCloudRefusesRemovesTheMailboxKeyAndHelperResetsNothingAndWaitsOnNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	limit := errors.New("the project holds its limit of servers")
	h.cloud.fail = limit
	polls := -1
	h.cloud.onCreate = func() { polls = h.robot.Polls() }

	_, err := launch(t, h, "read")

	if !errors.Is(err, limit) {
		t.Fatalf("Begin answered %v, want the Cloud's refusal kept, so the caller can name it", err)
	}
	if got := h.robot.Polls(); polls < 0 || got != polls {
		t.Errorf("the launch's clean-up polled Robot %d times, want none, so its call ends in time", got-polls)
	}
	if resets := h.robot.FirewallsAtReset(number); len(resets) != 0 {
		t.Errorf("the server was reset %d times, want none, since no helper stood to use its rescue system", len(resets))
	}
	assertAsItStood(t, h)
	if got := h.robot.State(number).Name; got != name {
		t.Errorf("the server is named %q, want %q kept, so the next launch finds it adopted", got, name)
	}
}

func TestHelper_BeginResetsTheServerOnlyOnceItsHelperStands(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	resetsAtCreate := -1
	h.cloud.onCreate = func() { resetsAtCreate = len(h.robot.FirewallsAtReset(number)) }

	pending, err := launch(t, h, "read")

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
	ctx, pending := h.ctx, deposited(t, h, "write", "exit 0\nwritten\n")
	h.cloud.failDeletes = 1

	_, done, err := h.helper.Finish(ctx, h.target, pending)

	var cleanUp *robot.CleanUpFailed
	if !done || !errors.As(err, &cleanUp) {
		t.Fatalf("Finish answered done=%v, %v, want a *robot.CleanUpFailed", done, err)
	}
	if cleanUp.Left.Booted || cleanUp.Left.Helper != pending.Helper {
		t.Fatalf("the clean-up left %+v, want helper %d without a reset owed, since its reset landed", cleanUp.Left, pending.Helper)
	}
	h.robot.Settle()
	if err := h.helper.Abandon(ctx, h.target, cleanUp.Left); err != nil {
		t.Fatalf("Abandon: %v", err)
	}
	if resets := h.robot.FirewallsAtReset(number); len(resets) != 2 {
		t.Errorf("the server was reset %d times, want 2, into its rescue system and back, and none by the retried clean-up, which would restart the worker just written", len(resets))
	}
	assertNothingLeft(t, h, true)
}

func TestHelper_AFinishWhoseCleanUpRobotRefusesLeavesTheResetOwed(t *testing.T) {
	// The stand-in resets the server before it answers the refusal, as Robot may.
	for call, resets := range map[string]int{"POST /reset/": 2, "DELETE /boot/": 1, "GET /server/": 1} {
		t.Run(call, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			pending := deposited(t, h, "read", "exit 0\n"+hardwareRead)
			direct := h.helper.Robot
			refused := refuseOnceAs(t, h, "CONFLICT", func(r *http.Request) bool {
				return strings.HasPrefix(r.Method+" "+r.URL.Path, call)
			})

			_, _, err := h.helper.Finish(h.ctx, h.target, pending)

			var cleanUp *robot.CleanUpFailed
			if !refused.Load() || !errors.As(err, &cleanUp) || !cleanUp.Left.Booted || !cleanUp.Left.Prepared {
				t.Fatalf("Finish answered %v with %s refused %v, want a clean-up that leaves the reset owed", err, call, refused.Load())
			}
			if got := len(h.robot.FirewallsAtReset(number)); got != resets {
				t.Errorf("the server was reset %d times, want %d", got, resets)
			}
			h.robot.Settle()
			h.helper.Robot = direct
			if err := h.helper.Abandon(h.ctx, h.target, cleanUp.Left); err != nil {
				t.Fatalf("Abandon: %v", err)
			}
			assertNothingLeft(t, h, true)
		})
	}
}

// serverWrites are the writes to the server itself, leaving out those to the account's keys.
func serverWrites(writes []robottest.Request) []string {
	var out []string
	for _, w := range writes {
		if !strings.HasPrefix(w.Path, "/key") {
			out = append(out, w.Method+" "+w.Path)
		}
	}
	return out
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

	_, err := launch(t, h, "read")

	if got := refusedClass(err); got != "server-taken" {
		t.Fatalf("Begin refused with class %q (%v), want server-taken", got, err)
	}
	if wrote := serverWrites(h.robot.Writes()[renamed:]); wrote != nil {
		t.Errorf("Begin wrote %v to the server another subscription named, want only its own key deleted", wrote)
	}
	if keys := h.robot.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v, want the one-time rescue key deleted", keys)
	}
}

func TestHelper_AbandonOfAServerRenamedWhileItRunsClosesWhatTheStepOpenedAndResetsNothing(t *testing.T) {
	for server, tc := range map[string]struct {
		pending robot.Pending
		renamed string
		writes  []string
		refused string
	}{
		"in rescue, renamed by its owner":              {robot.Pending{Helper: 1, Prepared: true, Booted: true}, "the-owners-name", []string{"DELETE /boot/1234567/rescue", "POST /firewall/1234567"}, "server-taken"},
		"in rescue, its firewall not to be restored":   {robot.Pending{Helper: 1, Booted: true}, "the-owners-name", []string{"DELETE /boot/1234567/rescue", "POST /firewall/1234567"}, "server-taken"},
		"in rescue, named by another subscription":     {robot.Pending{Helper: 1, Prepared: true, Booted: true}, "mitstack-sub_other", nil, "server-taken"},
		"owing no reset, renamed by its owner":         {robot.Pending{Helper: 1, Prepared: true}, "the-owners-name", []string{"DELETE /boot/1234567/rescue", "POST /firewall/1234567"}, ""},
		"never adopted, named by another subscription": {robot.Pending{Helper: 1}, "mitstack-sub_other", nil, ""},
		"in rescue, its name cleared by its owner":     {robot.Pending{Helper: 1, Prepared: true, Booted: true, Taken: true}, "", []string{"DELETE /boot/1234567/rescue", "POST /firewall/1234567"}, "server-taken"},
		"in rescue, its name cleared by a release":     {robot.Pending{Helper: 1, Prepared: true, Booted: true}, "", []string{"DELETE /boot/1234567/rescue", "POST /firewall/1234567", "POST /reset/1234567"}, ""},
	} {
		t.Run(server, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			rename := func(to string) {
				h.robot.EditServer(number, func(_ *robottest.Server, st *robottest.State) { st.Name = to })
			}
			rename(h.target.Name)
			opened := robot.Firewall{Status: "active", WhitelistHOS: true, Input: append(slices.Clone(h.target.Firewall.Input),
				robot.Rule{Name: "rescue ssh", IPVersion: "ipv4", SrcIP: "192.0.2.7/32", Protocol: "tcp", DstPort: "22", Action: "accept"})}
			h.robot.SetFirewall(number, opened)
			h.helper.Robot.ReadWindow = robot.ReadWindow
			if _, err := h.helper.Robot.GetServer(h.ctx, number); err != nil {
				t.Fatal(err)
			}
			h.cloud.onDelete = func() { rename(tc.renamed) }

			err := h.helper.Abandon(h.ctx, h.target, tc.pending)

			var cleanUp *robot.CleanUpFailed
			if got := refusedClass(err); got != tc.refused || errors.As(err, &cleanUp) && !cleanUp.Left.Booted {
				t.Errorf("Abandon answered %v, want class %q with the reset still recorded as owed", err, tc.refused)
			}
			if got := serverWrites(h.robot.Writes()); !slices.Equal(got, tc.writes) {
				t.Errorf("the step wrote %v, want %v", got, tc.writes)
			}
			if slices.Contains(tc.writes, "POST /firewall/1234567") {
				if got, want := ruleNames(h.robot.Firewall(number).Input), ruleNames(h.target.Firewall.Input); !slices.Equal(got, want) {
					t.Errorf("the firewall holds %v, want %v without the rescue SSH rule", got, want)
				}
			}
		})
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

	_, err := launch(t, h, "read")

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

			_, err := launch(t, h, "read")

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

// maxStageCalls bounds the calls a launch takes when Robot settles between each: adopt and the vSwitch, the firewall,
// then the launch itself, with room to spare.
const maxStageCalls = 6

// launch calls Begin as the operator does, once per call, with Robot settling between calls, and answers the first
// answer other than Settling, once the rescue window settled as it does while the helper boots.
func launch(t *testing.T, h *helperHarness, args ...string) (pending robot.Pending, err error) {
	t.Helper()
	err = untilSettled(h.robot, func() error { pending, err = h.helper.Begin(h.ctx, h.target, args...); return err })
	h.robot.Settle()
	if (stageCall{err: err}).settling() {
		t.Fatalf("Begin still answered Settling after %d calls with Robot settling between them", maxStageCalls)
	}
	return pending, err
}

func beginAndRender(t *testing.T, h *helperHarness, args ...string) (robot.Pending, string) {
	t.Helper()
	pending, err := launch(t, h, args...)
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	return pending, h.cloud.created[0].UserData
}

// deposited is step begun, with content in its mailbox as its helper leaves it.
func deposited(t *testing.T, h *helperHarness, step, content string) robot.Pending {
	t.Helper()
	pending, _ := beginAndRender(t, h, step)
	if err := h.platform.Deposit(pending.Mailbox, []byte(content)); err != nil {
		t.Fatal(err)
	}
	return pending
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
		code     string
	}{
		{"Robot answers the rescue boot with an error after making it", func(r *http.Request) bool {
			return r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/boot/") && strings.HasSuffix(r.URL.Path, "/rescue")
		}, false, "CONFLICT"},
		{"Robot answers the rescue window's firewall write with an error after making it", firewallWrite(2), true, "CONFLICT"},
		// A launch that failed must not read as a stage of Begin to call again.
		{"Robot answers the rescue window's firewall write as in process", firewallWrite(2), true, "FIREWALL_IN_PROCESS"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			failed := refuseOnceAs(t, h, tc.code, tc.fails)

			_, err := launch(t, h, "read")

			if err == nil || !failed.Load() {
				t.Fatalf("Begin answered %v with the failure sent %v, want the failure", err, failed.Load())
			}
			if tc.prepared {
				var cleanUp *robot.CleanUpFailed
				if !errors.As(err, &cleanUp) || !cleanUp.Left.Prepared || cleanUp.Left.Booted {
					t.Fatalf("Begin answered %v, want a *robot.CleanUpFailed leaving the firewall owed and no reset, since Robot still applies the window it made", err)
				}
				h.robot.NewCall()
				if err := h.helper.Abandon(context.Background(), h.target, cleanUp.Left); err != nil {
					t.Fatalf("Abandon once the window settled: %v", err)
				}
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

// refuseOnceAs sends the helper's Robot calls through a proxy that answers the first request that fails matches with a
// 409 of Robot's error code after Robot made it, and reports whether it did.
func refuseOnceAs(t *testing.T, h *helperHarness, code string, fails func(*http.Request) bool) *atomic.Bool {
	t.Helper()
	var refused atomic.Bool
	proxy, _ := proxyTo(t, h.robot, func(resp *http.Response) error {
		if !refused.Load() && fails(resp.Request) {
			refused.Store(true)
			_ = resp.Body.Close()
			resp.StatusCode, resp.Status = http.StatusConflict, "409 Conflict"
			resp.Body = io.NopCloser(strings.NewReader(`{"error":{"status":409,"code":"` + code + `","message":"refused by the test"}}`))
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

// settledWrite is a write Robot answers before applying it: a server joining a vSwitch, or a firewall.
func settledWrite(w robottest.Request) bool {
	return isFirewallWrite(w) || isVSwitchJoin(w)
}

func isFirewallWrite(w robottest.Request) bool {
	return w.Method == http.MethodPost && strings.HasPrefix(w.Path, "/firewall/")
}

func isVSwitchJoin(w robottest.Request) bool {
	return w.Method == http.MethodPost && strings.HasPrefix(w.Path, "/vswitch/") && strings.HasSuffix(w.Path, "/server")
}

func isNaming(w robottest.Request) bool {
	return w.Method == http.MethodPost && w.Path == fmt.Sprintf("/server/%d", number)
}

// stageCall is one call of Begin and what it sent Robot.
type stageCall struct {
	pending robot.Pending
	err     error
	writes  []robottest.Request
	polls   int
}

func (c stageCall) settling() bool {
	var settling *robot.Settling
	return errors.As(c.err, &settling)
}

// callBegin makes one call of Begin as the operator does, with nothing settling during it.
func callBegin(t *testing.T, h *helperHarness) stageCall {
	t.Helper()
	h.robot.NewCall()
	writes, polls := len(h.robot.Writes()), h.robot.Polls()
	pending, err := h.helper.Begin(context.Background(), h.target, "read")
	return stageCall{pending: pending, err: err, writes: h.robot.Writes()[writes:], polls: h.robot.Polls() - polls}
}

// callBeginSettling makes one call of Begin and fails the test unless it answers Settling.
func callBeginSettling(t *testing.T, h *helperHarness) stageCall {
	t.Helper()
	c := callBegin(t, h)
	if !c.settling() {
		t.Fatalf("Begin answered %+v, %v, want *robot.Settling", c.pending, c.err)
	}
	return c
}

// callUntilWritten calls Begin, letting Robot settle between calls, until a call makes a write written matches.
func callUntilWritten(t *testing.T, h *helperHarness, written func(robottest.Request) bool) {
	t.Helper()
	for range maxStageCalls {
		if slices.ContainsFunc(callBeginSettling(t, h).writes, written) {
			return
		}
		h.robot.Settle()
	}
	t.Fatalf("no call of Begin in %d made the write the test waits for", maxStageCalls)
}

func TestHelper_EachCallOfBeginPollsRobotNeverAndWritesAtMostOneThingRobotSettles(t *testing.T) {
	for _, tc := range []struct {
		name   string
		settle bool
	}{
		{"with Robot settling between calls", true},
		{"with every change still applying at the next call", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			h.robot.JoinReads, h.robot.SettleReads = 2, 2
			var calls []stageCall

			for range 4 * maxStageCalls {
				c := callBegin(t, h)
				calls = append(calls, c)
				if !c.settling() {
					break
				}
				if tc.settle {
					h.robot.Settle()
				}
			}

			last := calls[len(calls)-1]
			if last.err != nil || last.pending.Helper == 0 {
				t.Fatalf("Begin's last call answered %+v, %v, want the launched step", last.pending, last.err)
			}
			for i, c := range calls {
				if c.polls != 0 {
					t.Errorf("call %d polled Robot %d times, want none", i+1, c.polls)
				}
				settled := slices.DeleteFunc(slices.Clone(c.writes), func(w robottest.Request) bool { return !settledWrite(w) })
				if len(settled) > 1 {
					t.Errorf("call %d wrote %v, want at most one thing Robot settles", i+1, settled)
				}
			}
		})
	}
}

func TestHelper_ACallWhileRobotStillCouplesTheServerToItsVSwitchAnswersSettlingAndWritesAndPollsNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.robot.JoinReads = 3
	callUntilWritten(t, h, isVSwitchJoin)

	next := callBeginSettling(t, h)

	if len(next.writes) != 0 || next.polls != 0 {
		t.Errorf("the call while the couple applies wrote %v and polled %d times, want neither", next.writes, next.polls)
	}
	if h.platform.Open() != 0 || len(h.cloud.created) != 0 {
		t.Errorf("Begin opened %d mailboxes and created %v before the couple settled, want neither", h.platform.Open(), h.cloud.created)
	}
}

func TestHelper_ACallWhileRobotStillUpdatesTheVSwitchForAnotherServerAnswersSettlingAndALaterCallJoinsTheServer(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	h.robot.JoinReads = 3
	id := h.robot.AddVSwitch(h.target.VSwitch, robot.FirstVLAN, false)
	h.robot.PutVSwitchServer(id, number+1, "in process")

	refused := callBegin(t, h)

	if !refused.settling() || refused.polls != 0 {
		t.Fatalf("the call while Robot updates the vSwitch answered %v and polled %d times, want *robot.Settling and no poll", refused.err, refused.polls)
	}
	if servers := h.robot.VSwitches()[0].Servers; slices.ContainsFunc(servers, func(s robot.VSwitchServer) bool { return s.Number == number }) {
		t.Fatalf("the vSwitch lists %v while Robot refused the add, want the server not on it", servers)
	}
	h.robot.Settle()
	if _, err := launch(t, h, "read"); err != nil {
		t.Fatalf("Begin once the vSwitch settled: %v", err)
	}
	if servers := h.robot.VSwitches()[0].Servers; !slices.Contains(servers, robot.VSwitchServer{Number: number, Status: "ready"}) {
		t.Errorf("the vSwitch lists %v, want the server ready on it", servers)
	}
}

func TestHelper_ABeginWhoseServerRobotReadsFailedOnItsVSwitchAnswersAnErrorNamingItAndNotSettling(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	id := h.robot.AddVSwitch(h.target.VSwitch, robot.FirstVLAN, false)
	h.robot.PutVSwitchServer(id, number, "failed")

	var last stageCall
	_ = untilSettled(h.robot, func() error { last = callBegin(t, h); return last.err })

	if last.err == nil || last.settling() || !strings.Contains(last.err.Error(), "failed") {
		t.Errorf("Begin answered %v, want an error saying Robot reads the server failed on its vSwitch, since no later call would see it settle", last.err)
	}
	if len(h.cloud.created) != 0 || h.platform.Open() != 0 {
		t.Errorf("Begin created %v and opened %d mailboxes, want neither", h.cloud.created, h.platform.Open())
	}
}

func TestHelper_ACallWhileRobotStillAppliesTheFirewallAnswersSettlingAgainAndWritesAndPollsNothing(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	// Each read stands for one call during a settle as slow as the trial's slowest, 131 seconds.
	h.robot.SettleReads = 4
	callUntilWritten(t, h, isFirewallWrite)

	for i := range 3 {
		c := callBeginSettling(t, h)

		if len(c.writes) != 0 || c.polls != 0 {
			t.Errorf("call %d wrote %v and polled %d times, want neither", i+1, c.writes, c.polls)
		}
	}
}

func TestHelper_AStageWhoseWriteLandedAndWhoseAnswerWasLostMovesOnWithoutWritingAgain(t *testing.T) {
	for _, tc := range []struct {
		stage string
		write func(robottest.Request) bool
		// launches is whether the repeated call reaches the launch, whose rescue window is a firewall write of its own.
		launches bool
	}{
		{"adopt", isNaming, false},
		{"vSwitch", isVSwitchJoin, false},
		{"firewall", isFirewallWrite, true},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			callUntilWritten(t, h, tc.write)
			h.robot.Settle()

			again := callBegin(t, h)

			want := 0
			if tc.launches {
				want = 1
				if again.err != nil || again.pending.Helper == 0 {
					t.Fatalf("the call after the firewall settled answered %+v, %v, want it to move on to the launch", again.pending, again.err)
				}
			}
			if got := slices.DeleteFunc(slices.Clone(again.writes), func(w robottest.Request) bool { return !tc.write(w) }); len(got) != want {
				t.Errorf("the repeated call wrote %v, want %d such writes, since the %s stage reads its write done", got, want, tc.stage)
			}
			if again.polls != 0 {
				t.Errorf("the repeated call polled Robot %d times, want none", again.polls)
			}
		})
	}
}

func TestHelper_AnAdoptAfterAnotherSubscriptionNamedTheServerSinceTheInspectIsRefusedAndTouchesNothingOfIt(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	var renamed atomic.Int32
	renamed.Store(-1)
	proxy, _ := proxyTo(t, h.robot, func(resp *http.Response) error {
		if resp.Request.Method == http.MethodGet && strings.HasPrefix(resp.Request.URL.Path, "/firewall/") && renamed.Load() < 0 {
			h.robot.EditServer(number, func(_ *robottest.Server, st *robottest.State) { st.Name = "mitstack-sub_other" })
			renamed.Store(int32(len(h.robot.Writes())))
		}
		return nil
	})
	h.helper.Robot = h.robot.ClientAt(proxy.URL)

	_, err := h.helper.Begin(context.Background(), h.target, "read")

	if got := refusedClass(err); got != "server-taken" {
		t.Fatalf("Begin refused with class %q (%v), want server-taken", got, err)
	}
	if renamed.Load() < 0 {
		t.Fatal("the test never renamed the server after Begin's inspect")
	}
	for _, w := range h.robot.Writes()[renamed.Load():] {
		if !strings.HasPrefix(w.Path, "/key") {
			t.Errorf("Begin wrote %s %s to the server another subscription named, want nothing of it touched", w.Method, w.Path)
		}
	}
	if st := h.robot.State(number); st.Name != "mitstack-sub_other" || st.RescueActive || len(h.robot.FirewallsAtReset(number)) != 0 {
		t.Errorf("the other subscription's server stands %+v with %d resets, want its name kept, no rescue armed and no reset", st, len(h.robot.FirewallsAtReset(number)))
	}
	if len(h.cloud.created) != 0 || h.platform.Open() != 0 {
		t.Errorf("Begin created %v and opened %d mailboxes, want neither", h.cloud.created, h.platform.Open())
	}
}

func TestHelper_ACleanUpWhoseFirewallRestoreRobotStillAppliesHandsTheFirewallBackAndALaterCallFinishesIt(t *testing.T) {
	for _, tc := range []struct {
		name  string
		other func(h *helperHarness) robot.Firewall
	}{
		// Another change, such as a lost launch's rescue window, still applies when the step finishes.
		{"another change", func(*helperHarness) robot.Firewall {
			return robot.Firewall{Status: "active", WhitelistHOS: true, Input: []robot.Rule{{Name: "rescue ssh", Action: "accept"}}}
		}},
		// Robot's documentation does not say whether a read during a change lists the rules before it or after it.
		{"the target's own rules", func(h *helperHarness) robot.Firewall {
			fw := h.target.Firewall
			fw.Output = []robot.Rule{{Name: "Allow all", Action: "accept"}}
			return fw
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHelper(t, "FSN1-DC14")
			h.robot.SettleReads = 3
			ctx, pending := h.ctx, deposited(t, h, "read", "exit 0\n"+hardwareRead)
			if err := h.robot.Client().SetFirewall(ctx, number, tc.other(h)); err != nil {
				t.Fatal(err)
			}
			h.robot.NewCall()
			polls, firewallWrites := h.robot.Polls(), len(slices.DeleteFunc(h.robot.Writes(), func(w robottest.Request) bool { return !isFirewallWrite(w) }))

			out, done, err := h.helper.Finish(ctx, h.target, pending)

			var cleanUp *robot.CleanUpFailed
			if !done || out != hardwareRead || !errors.As(err, &cleanUp) {
				t.Fatalf("Finish answered %q done=%v, %v, want the step's output beside a *robot.CleanUpFailed", out, done, err)
			}
			if left := cleanUp.Left; !left.Prepared || left.Booted {
				t.Errorf("the clean-up left %+v, want the firewall owed and the reset done", left)
			}
			if got := h.robot.Polls() - polls; got != 0 {
				t.Errorf("the clean-up polled Robot %d times, want none", got)
			}
			if got := len(slices.DeleteFunc(h.robot.Writes(), func(w robottest.Request) bool { return !isFirewallWrite(w) })); got != firewallWrites {
				t.Errorf("the clean-up wrote the firewall %d times while Robot applied another change, want none", got-firewallWrites)
			}
			h.robot.Settle()
			h.robot.NewCall()
			if err := h.helper.Abandon(ctx, h.target, cleanUp.Left); err != nil {
				t.Fatalf("Abandon once the firewall settled: %v", err)
			}
			assertNothingLeft(t, h, true)
		})
	}
}

// windowSettleBound is the kit's bound on one firewall settle.
const windowSettleBound = 5 * time.Minute

// mailboxLifetime is how long the platform keeps a mailbox open for the helper's deposit.
const mailboxLifetime = 15 * time.Minute

func TestHelper_TheHelpersLoginKeepsTryingLongerThanTheRescueWindowTakesToSettleAndStopsBeforeItsMailboxExpires(t *testing.T) {
	h := newHelper(t, "FSN1-DC14")
	_, userData := beginAndRender(t, h, "read")

	run := runUserData(t, userData, hardwareRead, 0, "SHA256:unused", "00:00")

	options := map[string]string{}
	args := strings.Split(strings.TrimSpace(run.read(t, "ssh-first-args")), "\n")
	for i, a := range args {
		if a == "-o" && i+1 < len(args) {
			k, v, _ := strings.Cut(args[i+1], "=")
			options[k] = v
		}
	}
	attempts, _ := strconv.Atoi(options["ConnectionAttempts"])
	timeout, _ := strconv.Atoi(options["ConnectTimeout"])
	tries := time.Duration(attempts*timeout) * time.Second
	if tries <= windowSettleBound || tries >= mailboxLifetime {
		t.Errorf("the first login tries %d times for %d seconds each, %v in all, want longer than a window settles, %v, and shorter than the mailbox lives, %v",
			attempts, timeout, tries, windowSettleBound, mailboxLifetime)
	}
	if got := run.read(t, "deposit"); got != "exit 0\n"+hardwareRead {
		t.Errorf("the helper deposited %q once its login landed, want the step's status and output", got)
	}
}
