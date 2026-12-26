package robot_test

// Contract tests of the Robot calls against robottest's fake, which answers in the shapes Robot answered a live trial.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/netip"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot"
	"github.com/mitstack-eu/block-kit/capabilities/hetzner/robot/robottest"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/claim"
	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const (
	number  = int64(1234567)
	name    = "mitstack-sub_0123456789ab"
	network = 4711
)

func newFake(t *testing.T, edit ...func(*robottest.Server)) (*robottest.Fake, *robot.Client) {
	t.Helper()
	f := robottest.New(t)
	s := robottest.Server{Number: number, IP: "198.51.100.20", DC: "HEL1-DC1"}
	for _, e := range edit {
		e(&s)
	}
	f.AddServer(s)
	return f, f.Client()
}

func refusedClass(err error) string {
	var r *handler.Refused
	if errors.As(err, &r) {
		return r.Class
	}
	return ""
}

func TestAdopt_NamesAReadyServerAndReadsItsLocation(t *testing.T) {
	f, c := newFake(t)

	got, err := c.Adopt(context.Background(), number, name)

	if err != nil {
		t.Fatalf("Adopt: %v", err)
	}
	if got.Name != name || f.State(number).Name != name {
		t.Errorf("the server is named %q in the answer and %q in Robot, want %q in both", got.Name, f.State(number).Name, name)
	}
	if got.Location() != "hel1" {
		t.Errorf("Location() = %q for DC %s, want hel1", got.Location(), got.DC)
	}
}

func TestAdopt_RefusesAServerItMayNotInstallOverAndWritesNothing(t *testing.T) {
	cases := []struct {
		name, class string
		edit        func(*robottest.Server)
	}{
		{"a cancelled server", "server-cancelled", func(s *robottest.Server) { s.Cancelled = true }},
		{"a server another subscription named", "server-taken", func(s *robottest.Server) { s.Name = "mitstack-sub_other" }},
		{"a server Robot cannot firewall", "firewall-unavailable", func(s *robottest.Server) { s.NoFirewall = true }},
		{"a server the account does not hold", "server-not-found", func(s *robottest.Server) { s.Number = 7 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t, tc.edit)

			_, err := c.Adopt(context.Background(), number, name)

			if got := refusedClass(err); got != tc.class {
				t.Errorf("Adopt refused with class %q (%v), want %q", got, err, tc.class)
			}
			if w := f.Writes(); len(w) != 0 {
				t.Errorf("Adopt wrote %v, want nothing", w)
			}
		})
	}
}

func TestAdopt_ReturnsARetryableErrorForAServerNotReadyYet(t *testing.T) {
	_, c := newFake(t, func(s *robottest.Server) { s.Status = "in process" })

	_, err := c.Adopt(context.Background(), number, name)

	if err == nil || refusedClass(err) != "" {
		t.Errorf("Adopt = %v, want an error that is no refusal", err)
	}
}

func TestBootRescue_AdmitsTheOneTimeKeyAloneAndLeaveRescueDeletesIt(t *testing.T) {
	f, c := newFake(t)
	key, _ := robot.NewRescueKey()
	ctx := context.Background()

	session, err := c.BootRescue(ctx, number, name+"-install", key)
	if err != nil {
		t.Fatalf("BootRescue: %v", err)
	}
	booted := f.State(number)
	if booted.Booted != "rescue" || !slices.Equal(booted.RescueKeys, []string{key.AuthorizedKey()}) {
		t.Errorf("the server booted %s admitting %q, want rescue admitting only %q", booted.Booted, booted.RescueKeys, key.AuthorizedKey())
	}
	if len(session.HostKeys) != 0 {
		t.Errorf("HostKeys = %v, want none, as Robot returned on the trial", session.HostKeys)
	}
	if err := c.LeaveRescue(ctx, session); err != nil {
		t.Fatalf("LeaveRescue: %v", err)
	}
	if keys := f.Keys(); len(keys) != 0 {
		t.Errorf("Robot still holds the keys %v, want none", keys)
	}
	if err := c.Reset(ctx, number); err != nil || f.State(number).Booted != "disk" {
		t.Errorf("the reset after LeaveRescue booted %s (%v), want the disk", f.State(number).Booted, err)
	}
}

func TestCouple_CreatesTheVSwitchOnTheLowestFreeVLANAndWaitsUntilTheServerIsReady(t *testing.T) {
	f, c := newFake(t)
	f.AddVSwitch("other", robot.FirstVLAN, false)
	f.AddVSwitch("cancelled", robot.FirstVLAN+1, true)

	vs, err := c.Couple(context.Background(), name, number)

	if err != nil {
		t.Fatalf("Couple: %v", err)
	}
	if vs.VLAN != robot.FirstVLAN+2 || vs.Name != name || !slices.Equal(vs.Servers, []robot.VSwitchServer{{Number: number, Status: "ready"}}) {
		t.Errorf("Couple made %+v, want vSwitch %q on VLAN %d with the server ready", vs, name, robot.FirstVLAN+2)
	}
	again, err := c.Couple(context.Background(), name, number)
	if err != nil || again.ID != vs.ID || len(f.VSwitches()) != 3 {
		t.Errorf("a second Couple gave vSwitch %d (%v) among %d, want the same %d among 3", again.ID, err, len(f.VSwitches()), vs.ID)
	}
}

// vswitchCalls are the two ways the kit puts a server on its named vSwitch.
var vswitchCalls = []struct {
	name string
	call func(context.Context, *robot.Client) error
}{
	{"Couple", func(ctx context.Context, c *robot.Client) error { _, err := c.Couple(ctx, name, number); return err }},
	{"the call that waits on nothing", func(ctx context.Context, c *robot.Client) error { return c.StartCouple(ctx, name, number) }},
}

// untilSettled repeats call as the platform does while it answers *robot.Settling, letting Robot settle in between.
func untilSettled(f *robottest.Fake, call func() error) error {
	var settling *robot.Settling
	f.NewCall()
	err := call()
	for calls := 1; errors.As(err, &settling) && calls < maxStageCalls; calls++ {
		f.Settle()
		f.NewCall()
		err = call()
	}
	return err
}

// standing are the vSwitches of the name under test that Robot has not cancelled, oldest first.
func standing(f *robottest.Fake) []robot.VSwitch {
	return slices.DeleteFunc(f.VSwitches(), func(v robot.VSwitch) bool { return v.Name != name || v.Cancelled })
}

func TestCouple_TwoInstancesGivenOneOrderEndOnOneVSwitchWhereverTheFirstStops(t *testing.T) {
	for robotAnswers, refuses := range map[string]bool{"refuses": true, "accepts": false} {
		for _, way := range vswitchCalls {
			t.Run(way.name+" where Robot "+robotAnswers+" a second vSwitch on one VLAN", func(t *testing.T) {
				for stop := range kittest.StopAtEachCall(http.DefaultTransport) {
					f, second := newFake(t)
					f.RefuseTakenVLAN = refuses
					first := f.Client()
					first.SetTransport(stop)
					order := func() error { return way.call(context.Background(), second) }
					var firstErr, secondErr error

					stop.Between(func() { firstErr = way.call(context.Background(), first) }, func() { secondErr = untilSettled(f, order) })

					if robot.ErrorCode(firstErr) != "" || secondErr != nil {
						t.Fatalf("the instances answered %v and %v, want no refusal of Robot's and the server on its vSwitch", firstErr, secondErr)
					}
					oldest := standing(f)[0]
					f.CoupleVSwitch(oldest.ID, network)
					if err := untilSettled(f, order); err != nil {
						t.Fatalf("the order sent again answered %v, want nil", err)
					}
					want := []robot.VSwitch{{ID: oldest.ID, Name: name, VLAN: oldest.VLAN, CloudNetworks: []int64{network},
						Servers: []robot.VSwitchServer{{Number: number, Status: "ready"}}}}
					if got := standing(f); !reflect.DeepEqual(got, want) {
						t.Fatalf("the order sent again leaves the vSwitches %+v, want %+v", got, want)
					}
				}
			})
		}
	}
}

func TestCouple_CancelsASecondVSwitchOnlyWhenNothingUsesItAndTheOldestCarriesANetwork(t *testing.T) {
	for _, tc := range []struct {
		name    string
		coupled bool
		use     func(f *robottest.Fake, younger int64)
		class   string
		stand   int
	}{
		{"the oldest carries the network and nothing uses the younger", true, func(*robottest.Fake, int64) {}, "", 1},
		{"the oldest carries no network yet", false, func(*robottest.Fake, int64) {}, "", 2},
		{"the younger holds a server", true, func(f *robottest.Fake, id int64) { f.PutVSwitchServer(id, number+1, "ready") }, "ambiguous-vswitch", 2},
		{"the younger carries a network", true, func(f *robottest.Fake, id int64) { f.CoupleVSwitch(id, network+1) }, "ambiguous-vswitch", 2},
		{"the younger holds a booked subnet", true, func(f *robottest.Fake, id int64) { f.BookVSwitchSubnet(id, "203.0.113.64") }, "ambiguous-vswitch", 2},
	} {
		for _, way := range vswitchCalls {
			t.Run(tc.name+", by "+way.name, func(t *testing.T) {
				f, c := newFake(t)
				oldest, younger := f.AddVSwitch(name, robot.FirstVLAN, false), f.AddVSwitch(name, robot.FirstVLAN+1, false)
				if tc.coupled {
					f.CoupleVSwitch(oldest, network)
				}
				tc.use(f, younger)

				err := untilSettled(f, func() error { return way.call(context.Background(), c) })

				if got := refusedClass(err); got != tc.class || (tc.class == "" && err != nil) {
					t.Errorf("the call answered class %q (%v), want class %q", got, err, tc.class)
				}
				if got := standing(f); len(got) != tc.stand || got[0].ID != oldest {
					t.Errorf("the call leaves the vSwitches %+v, want %d with %d the oldest", got, tc.stand, oldest)
				}
				if w := f.Writes(); tc.class != "" && len(w) != 0 {
					t.Errorf("the refused call wrote %v, want nothing", w)
				}
			})
		}
	}
}

// transport is a round trip the test writes itself.
type transport func(*http.Request) (*http.Response, error)

func (send transport) RoundTrip(r *http.Request) (*http.Response, error) { return send(r) }

func TestCouple_ACreateRobotRefusesWhileNoVSwitchOfTheNameStandsEndsInRobotsOwnError(t *testing.T) {
	f, c := newFake(t)
	c.SetTransport(transport(func(r *http.Request) (*http.Response, error) {
		f.SetRateLimited(r.Method == http.MethodPost)
		return http.DefaultTransport.RoundTrip(r)
	}))

	_, err := c.Couple(context.Background(), name, number)

	if robot.ErrorCode(err) != "RATE_LIMIT_EXCEEDED" {
		t.Errorf("Couple = %v, want the RATE_LIMIT_EXCEEDED Robot answered the create", err)
	}
}

func TestCouple_JudgesTheYoungerVSwitchAgainRightBeforeItCancelsIt(t *testing.T) {
	for _, way := range vswitchCalls {
		t.Run(way.name, func(t *testing.T) {
			f, c := newFake(t)
			oldest, taken, gone := f.AddVSwitch(name, robot.FirstVLAN, false), f.AddVSwitch(name, robot.FirstVLAN+1, false), f.AddVSwitch(name, robot.FirstVLAN+2, false)
			f.CoupleVSwitch(oldest, network)
			c.SetTransport(transport(func(r *http.Request) (*http.Response, error) {
				answer, err := http.DefaultTransport.RoundTrip(r)
				if r.URL.Path == fmt.Sprintf("/vswitch/%d", taken) && len(standing(f)) == 3 {
					f.PutVSwitchServer(taken, number+1, "ready")
					f.ForgetVSwitch(gone)
				}
				return answer, err
			}))

			err := untilSettled(f, func() error { return way.call(context.Background(), c) })

			if got := standing(f); refusedClass(err) != "ambiguous-vswitch" || len(got) != 2 {
				t.Errorf("the call answered %v and left %+v, want it to refuse and leave the vSwitch another server joined meanwhile", err, got)
			}
		})
	}
}

func TestCouple_WaitsWhileRobotStillUpdatesTheVSwitchForAnotherCall(t *testing.T) {
	f, c := newFake(t)
	f.JoinReads = 3
	id := f.AddVSwitch(name, robot.FirstVLAN, false)
	f.PutVSwitchServer(id, number+1, "in process")

	vs, err := c.Couple(context.Background(), name, number)

	if err != nil || !slices.Contains(vs.Servers, robot.VSwitchServer{Number: number, Status: "ready"}) {
		t.Errorf("Couple = %+v, %v, want the server ready once Robot took the change", vs, err)
	}
}

func TestUncouple_TakesTheServerOffOnceAndAnswersSettlingWithoutAPollUntilRobotNoLongerListsIt(t *testing.T) {
	f, c := newFake(t)
	ctx := context.Background()
	vs, err := c.Couple(ctx, name, number)
	if err != nil {
		t.Fatal(err)
	}
	var settling *robot.Settling
	removals := 0

	for call := 1; ; call++ {
		f.NewCall()
		polls := f.Polls()
		err := c.Uncouple(ctx, vs.ID, number)
		removals = f.Calls(http.MethodDelete, fmt.Sprintf("/vswitch/%d/server", vs.ID))
		if got := f.Polls() - polls; got != 0 {
			t.Errorf("call %d of Uncouple polled Robot %d times, want none", call, got)
		}
		if err == nil {
			break
		}
		if !errors.As(err, &settling) || call > 4 {
			t.Fatalf("call %d of Uncouple answered %v, want *robot.Settling until Robot no longer lists the server", call, err)
		}
	}

	if removals != 1 {
		t.Errorf("Uncouple asked Robot %d times to take the server off, want once", removals)
	}
	if err := c.CancelVSwitch(ctx, vs.ID); err != nil {
		t.Fatalf("CancelVSwitch after Uncouple: %v", err)
	}
	if err := c.CancelVSwitch(ctx, vs.ID); err != nil {
		t.Errorf("a second CancelVSwitch = %v, want the cancelled vSwitch read as done", err)
	}
	if got := f.VSwitches()[0]; !got.Cancelled || len(got.Servers) != 0 {
		t.Errorf("the vSwitch reads %+v, want it cancelled with no server", got)
	}
	f.ForgetVSwitch(vs.ID)
	if err := c.CancelVSwitch(ctx, vs.ID); err != nil {
		t.Errorf("CancelVSwitch of one Robot no longer holds = %v, want it read as done", err)
	}
}

func TestUncouple_TakesOffAServerRobotReadsFailedOrRefusesWhileAnotherServerJoinsAndAnswersSettlingUntilItIsGone(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state func(f *robottest.Fake, id int64)
	}{
		{"failed", func(f *robottest.Fake, id int64) { f.PutVSwitchServer(id, number, "failed") }},
		{"another server joining", func(f *robottest.Fake, id int64) {
			f.PutVSwitchServer(id, number, "ready")
			f.PutVSwitchServer(id, number+1, "in process")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t)
			f.JoinReads = 3
			id := f.AddVSwitch(name, robot.FirstVLAN, false)
			tc.state(f, id)

			err := untilSettled(f, func() error { return c.Uncouple(context.Background(), id, number) })

			if err != nil {
				t.Fatalf("Uncouple answered %v, want *robot.Settling until Robot no longer lists the server", err)
			}
			if servers := f.VSwitches()[0].Servers; slices.ContainsFunc(servers, func(s robot.VSwitchServer) bool { return s.Number == number }) {
				t.Errorf("after Uncouple the vSwitch lists %v, want the server gone", servers)
			}
			if f.Polls() != 0 {
				t.Errorf("Uncouple polled Robot %d times, want none", f.Polls())
			}
		})
	}
}

func TestWriteFirewall_SendsNoInternalRuleBackAndWaitsUntilRobotAppliesIt(t *testing.T) {
	f, c := newFake(t)
	allowAll := robot.Rule{Name: "Allow all", Action: "accept"}
	f.SetFirewall(number, robot.Firewall{Status: "active", WhitelistHOS: true, Output: append(slices.Clone(robottest.InternalRules), allowAll)})
	want := robot.Firewall{Status: "active", FilterIPv6: true, WhitelistHOS: true, Input: robot.ReplyRules()}

	if err := c.WriteFirewall(context.Background(), number, want); err != nil {
		t.Fatalf("WriteFirewall: %v", err)
	}
	got := f.Firewall(number)
	if wantOut := append(slices.Clone(robottest.InternalRules), allowAll); !slices.Equal(got.Output, wantOut) {
		t.Errorf("the output rules read %v, want Robot's two internal rules and the client's allow-all once: %v", got.Output, wantOut)
	}
	if !slices.Equal(got.Input, want.Input) || !got.WhitelistHOS || got.Status != "active" {
		t.Errorf("the firewall reads %+v, want the input rules written and active", got)
	}
}

func TestWriteFirewall_GivesUpOnAFirewallStuckInProcessOnceTheKitsBoundRunsOut(t *testing.T) {
	cases := []struct {
		name      string
		stick     func(ctx context.Context, f *robottest.Fake, c *robot.Client) error
		newWrites int
	}{
		{"an earlier change never settles, so nothing is written", func(ctx context.Context, f *robottest.Fake, c *robot.Client) error {
			f.SettleReads = 1_000_000
			return c.SetFirewall(ctx, number, robot.Firewall{Status: "active", Input: robot.ReplyRules()})
		}, 0},
		{"its own write never settles", func(_ context.Context, f *robottest.Fake, _ *robot.Client) error {
			f.SettleReads = 1_000_000
			return nil
		}, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, c := newFake(t)
			c.SetFirewallSettleTimeout(20 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := tc.stick(ctx, f, c); err != nil {
				t.Fatal(err)
			}
			writes := len(f.Writes())

			err := c.WriteFirewall(ctx, number, robot.Firewall{Status: "active", FilterIPv6: true, WhitelistHOS: true, Input: robot.ReplyRules()})

			want := "waiting for the firewall of server 1234567 to settle: the Robot API read it in process after 20ms"
			if err == nil || !strings.Contains(err.Error(), want) || !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("WriteFirewall = %v; want an error naming %q that matches context.DeadlineExceeded", err, want)
			}
			if ctx.Err() != nil {
				t.Errorf("WriteFirewall ran until the caller's context ended (%v), want it to end at the kit's bound", ctx.Err())
			}
			if got := len(f.Writes()) - writes; got != tc.newWrites {
				t.Errorf("WriteFirewall sent %d writes, want %d", got, tc.newWrites)
			}
		})
	}
}

func TestWriteFirewall_EndsWithTheCallersContextWhenItEndsBeforeTheKitsBound(t *testing.T) {
	f, c := newFake(t)
	f.SettleReads = 1_000_000
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	err := c.WriteFirewall(ctx, number, robot.Firewall{Status: "active", Input: robot.ReplyRules()})

	if !errors.Is(err, context.DeadlineExceeded) || strings.Contains(err.Error(), "in process after") {
		t.Errorf("WriteFirewall = %v; want the caller's context.DeadlineExceeded, not the kit's bound", err)
	}
}

// proxyTo forwards every request to f, counting them, and lets modify edit each answer on its way back.
func proxyTo(t *testing.T, f *robottest.Fake, modify func(*http.Response) error) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	target, err := url.Parse(f.URL)
	if err != nil {
		t.Fatal(err)
	}
	forward := httputil.NewSingleHostReverseProxy(target)
	forward.ModifyResponse = modify
	var forwarded atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		forwarded.Add(1)
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(proxy.Close)
	return proxy, &forwarded
}

// editSettledReadsAfterAWrite passes edit each settled firewall read Robot answers once a firewall write has gone through.
func editSettledReadsAfterAWrite(edit func(fw map[string]any)) func(*http.Response) error {
	var written atomic.Bool
	return func(resp *http.Response) error {
		if !strings.HasPrefix(resp.Request.URL.Path, "/firewall/") {
			return nil
		}
		if resp.Request.Method != http.MethodGet {
			written.Store(true)
			return nil
		}
		var answer map[string]map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
			return err
		}
		_ = resp.Body.Close()
		if fw := answer["firewall"]; written.Load() && fw["status"] != "in process" {
			edit(fw)
		}
		raw, err := json.Marshal(answer)
		resp.Body, resp.ContentLength = io.NopCloser(bytes.NewReader(raw)), int64(len(raw))
		resp.Header.Set("Content-Length", strconv.Itoa(len(raw)))
		return err
	}
}

func TestWriteFirewall_FailsNamingEachFieldRobotReadsBackOtherThanWritten(t *testing.T) {
	rules := func(fw map[string]any, direction string) []any {
		return fw["rules"].(map[string]any)[direction].([]any)
	}
	setRules := func(fw map[string]any, direction string, r []any) { fw["rules"].(map[string]any)[direction] = r }
	otherStatus := func(fw map[string]any) { fw["status"] = "disabled" }
	ipv6Unfiltered := func(fw map[string]any) { fw["filter_ipv6"] = false }
	hosUnlisted := func(fw map[string]any) { fw["whitelist_hos"] = false }
	inputDropped := func(fw map[string]any) { setRules(fw, "input", rules(fw, "input")[1:]) }
	outputAdded := func(fw map[string]any) {
		setRules(fw, "output", append(rules(fw, "output"), map[string]any{"name": "stray", "action": "accept"}))
	}
	fields := []string{"status", "filter_ipv6", "whitelist_hos", "input rules", "output rules"}
	cases := []struct {
		name  string
		edit  func(fw map[string]any)
		named []string
	}{
		{"Robot reads every field as written", func(map[string]any) {}, nil},
		{"Robot lists no internal output rule ahead of those written", func(fw map[string]any) {
			setRules(fw, "output", rules(fw, "output")[len(robottest.InternalRules):])
		}, nil},
		{"Robot reads another status", otherStatus, []string{"status"}},
		{"Robot reads IPv6 unfiltered", ipv6Unfiltered, []string{"filter_ipv6"}},
		{"Robot reads Hetzner's services not admitted", hosUnlisted, []string{"whitelist_hos"}},
		{"Robot reads an input rule fewer", inputDropped, []string{"input rules"}},
		{"Robot reads an output rule it was not sent", outputAdded, []string{"output rules"}},
		{"Robot reads every field otherwise", func(fw map[string]any) {
			otherStatus(fw)
			ipv6Unfiltered(fw)
			hosUnlisted(fw)
			inputDropped(fw)
			outputAdded(fw)
		}, fields},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := newFake(t)
			proxy, _ := proxyTo(t, f, editSettledReadsAfterAWrite(tc.edit))
			want := robot.Firewall{Status: "active", FilterIPv6: true, WhitelistHOS: true, Input: robot.ReplyRules()}

			err := f.ClientAt(proxy.URL).WriteFirewall(context.Background(), number, want)

			if (err != nil) != (len(tc.named) > 0) {
				t.Fatalf("WriteFirewall = %v; want an error naming %v", err, tc.named)
			}
			for _, field := range fields {
				if err != nil && strings.Contains(err.Error(), field) != slices.Contains(tc.named, field) {
					t.Errorf("WriteFirewall = %v; naming %s is %v, want %v", err, field, !slices.Contains(tc.named, field), slices.Contains(tc.named, field))
				}
			}
		})
	}
}

func TestWait_KeepsTheErrorARobotReadReturnedAsTheContextEnded(t *testing.T) {
	refusal := &robot.Error{Status: http.StatusForbidden, Code: "UNAUTHORIZED", Message: "Unauthorized"}
	cases := []struct {
		name        string
		read        func(ctx context.Context) error
		wantRefusal bool
	}{
		{"Robot refused the read as the context ended, so the refusal is kept beside the wait's cause",
			func(context.Context) error { return refusal }, true},
		{"the read failed only because the context ended, so the wait names that once",
			func(ctx context.Context) error { return fmt.Errorf("reading the firewall: %w", ctx.Err()) }, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, c := newFake(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			err := c.Wait(ctx, "the firewall to settle", func() (bool, error) {
				cancel()
				return false, tc.read(ctx)
			})

			var got *robot.Error
			if !errors.Is(err, context.Canceled) || errors.As(err, &got) != tc.wantRefusal {
				t.Errorf("wait = %v; want it to match context.Canceled and to carry Robot's refusal: %v", err, tc.wantRefusal)
			}
			if n := strings.Count(err.Error(), context.Canceled.Error()); n != 1 {
				t.Errorf("wait = %q names %q %d times; want once", err, context.Canceled, n)
			}
		})
	}
}

func TestFakeClientAt_ReachesTheFakeThroughAnotherAddressAndPollsWithoutWaiting(t *testing.T) {
	f, _ := newFake(t)
	proxy, forwarded := proxyTo(t, f, nil)

	c := f.ClientAt(proxy.URL)
	_, err := c.GetServer(context.Background(), number)

	if err != nil || forwarded.Load() != 1 || f.Calls(http.MethodGet, "/server/1234567") != 1 {
		t.Errorf("GetServer through the proxy = %v after %d forwarded requests and %d at the fake, want nil after 1 and 1",
			err, forwarded.Load(), f.Calls(http.MethodGet, "/server/1234567"))
	}
	if c.PollInterval != time.Millisecond || c.ReadWindow != 0 {
		t.Errorf("the client polls every %s with a read window of %s, want 1ms and none", c.PollInterval, c.ReadWindow)
	}
}

func newWorker(t *testing.T) (*robottest.Fake, *robot.Client, robot.Firewall) {
	t.Helper()
	f, c := newFake(t)
	worker := robot.Firewall{Status: "active", FilterIPv6: true, WhitelistHOS: true, Input: robot.ReplyRules()}
	if err := c.WriteFirewall(context.Background(), number, worker); err != nil {
		t.Fatal(err)
	}
	return f, c, worker
}

func TestOpenRescueWindow_AdmitsSSHOnlyFromTheInstallerAndRestoreBringsBackTheRules(t *testing.T) {
	f, c, worker := newWorker(t)
	ctx := context.Background()

	restore, err := c.OpenRescueWindow(ctx, number, netip.MustParseAddr("203.0.113.9"))
	if err != nil {
		t.Fatalf("OpenRescueWindow: %v", err)
	}
	open := f.Firewall(number)
	ssh := slices.DeleteFunc(slices.Clone(open.Input), func(r robot.Rule) bool { return slices.Contains(worker.Input, r) })
	if want := []robot.Rule{{Name: "rescue ssh", IPVersion: "ipv4", SrcIP: "203.0.113.9/32", DstIP: "198.51.100.20/32", Protocol: "tcp", DstPort: "22", Action: "accept"}}; !slices.Equal(ssh, want) {
		t.Errorf("the window added %v, want only %v", ssh, want)
	}
	if err := restore(ctx); err != nil {
		t.Fatalf("restore: %v", err)
	}
	if got := f.Firewall(number); !slices.Equal(got.Input, worker.Input) || got.Status != "active" {
		t.Errorf("after restore the input rules read %v, want the worker's %v", got.Input, worker.Input)
	}
}

func TestOpenRescueWindow_AWindowThatNeverReadsAppliedIsTakenBackOnlyWhileItsCopyHoldsTheClaim(t *testing.T) {
	for _, tc := range []struct {
		name       string
		claim      time.Duration
		wantWrites int
	}{
		{"the claim holds", time.Hour, 2},
		// Robot reads the window in process a hundred times, a millisecond apart, so the restore still waits when the claim ends.
		{"the claim ends during the restore", 40 * time.Millisecond, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, c, worker := newWorker(t)
			f.SettleReads = 100
			before := len(f.Writes())
			job, lose := context.WithTimeout(context.Background(), tc.claim)
			defer lose()
			ctx, cancel := context.WithTimeout(claim.With(job), 20*time.Millisecond)
			defer cancel()

			if _, err := c.OpenRescueWindow(ctx, number, netip.MustParseAddr("203.0.113.9")); err == nil {
				t.Fatal("OpenRescueWindow succeeded on a window Robot never read applied")
			}
			back := slices.Equal(f.Firewall(number).Input, worker.Input)
			if writes := f.Writes()[before:]; len(writes) != tc.wantWrites || back != (tc.wantWrites == 2) {
				t.Errorf("the failed window wrote %+v and the worker's rules are back: %v, want %d writes", writes, back, tc.wantWrites)
			}
		})
	}
}

// newAdopted is a server the subscription adopted, behind a firewall Robot applies after settleReads reads of it.
func newAdopted(t *testing.T, settleReads int) (*robottest.Fake, *robot.Client) {
	t.Helper()
	f, c := newFake(t)
	f.SettleReads = settleReads
	if _, err := c.Adopt(context.Background(), number, name); err != nil {
		t.Fatal(err)
	}
	if err := c.SetFirewall(context.Background(), number, robot.Firewall{Status: "active", WhitelistHOS: true, Input: robot.ReplyRules()}); err != nil {
		t.Fatal(err)
	}
	return f, c
}

func assertAdmitsEverything(t *testing.T, fw robot.Firewall) {
	t.Helper()
	if len(fw.Input) != 1 || fw.Input[0].Action != "accept" || fw.Input[0].SrcIP != "" {
		t.Errorf("after Release the input rules read %v, want one that admits everything", fw.Input)
	}
}

func TestRelease_ResetsAServerItNamedAndLeavesAnotherSubscriptionsServerAlone(t *testing.T) {
	f, c := newAdopted(t, 0)
	ctx := context.Background()
	key, _ := robot.NewRescueKey()
	if _, err := c.BootRescue(ctx, number, name+"-install", key); err != nil {
		t.Fatal(err)
	}
	f.EditServer(number, func(_ *robottest.Server, s *robottest.State) { s.RescueActive = true })
	f.Settle()

	if err := c.Release(ctx, number, "mitstack-sub_other"); err != nil || f.State(number).Name != name {
		t.Fatalf("Release under another name = %v and left the name %q, want nothing changed", err, f.State(number).Name)
	}
	f.NewCall()
	err := c.Release(ctx, number, name)
	var settling *robot.Settling
	if !errors.As(err, &settling) || f.State(number).Name != name {
		t.Fatalf("Release right after its firewall write answered %v and left the name %q, want *robot.Settling and the name kept until Robot reads the firewall applied", err, f.State(number).Name)
	}
	f.Settle()
	f.NewCall()
	if err := c.Release(ctx, number, name); err != nil {
		t.Fatalf("Release once its firewall settled: %v", err)
	}
	if f.Polls() != 0 {
		t.Errorf("Release polled Robot %d times, want none", f.Polls())
	}
	got := f.State(number)
	if got.Name != "" || got.RescueActive || len(f.Keys()) != 0 {
		t.Errorf("after Release the server is named %q with rescue active %v and keys %v, want no name, no rescue, no key", got.Name, got.RescueActive, f.Keys())
	}
	assertAdmitsEverything(t, f.Firewall(number))
}

func TestRelease_OfAServerWhoseFirewallRobotStillAppliesAnswersSettlingWithNoWriteAndNoPollAndALaterCallFinishesIt(t *testing.T) {
	f, c := newAdopted(t, 3)
	ctx := context.Background()
	f.NewCall()
	writes := len(f.Writes())

	err := c.Release(ctx, number, name)

	var settling *robot.Settling
	if !errors.As(err, &settling) {
		t.Fatalf("Release answered %v, want *robot.Settling while Robot applies the firewall", err)
	}
	if fw := f.Writes()[writes:]; slices.ContainsFunc(fw, func(w robottest.Request) bool { return strings.HasPrefix(w.Path, "/firewall/") }) || f.State(number).Name != name {
		t.Errorf("Release wrote %v and left the name %q, want no firewall write and the name kept, so a later call finds the server its own", fw, f.State(number).Name)
	}
	if f.Polls() != 0 {
		t.Errorf("Release polled Robot %d times, want none", f.Polls())
	}
	f.Settle()
	if err := untilSettled(f, func() error { return c.Release(ctx, number, name) }); err != nil {
		t.Fatalf("Release once the firewall settled answered %v, want *robot.Settling until Robot reads the released firewall applied", err)
	}
	if got := f.State(number); got.Name != "" || f.Polls() != 0 {
		t.Errorf("the later Release left the name %q and polled %d times, want the name cleared and no poll", got.Name, f.Polls())
	}
	assertAdmitsEverything(t, f.Firewall(number))
}

func TestClient_KeepsTheLoginOutOfEveryError(t *testing.T) {
	f, _ := newFake(t)
	wrong := robot.NewAt(f.URL, robottest.User, "a-wrong-password-0002")

	_, err := wrong.GetServer(context.Background(), number)

	if robot.ErrorCode(err) != "UNAUTHORIZED" || strings.Contains(err.Error(), "a-wrong-password-0002") {
		t.Errorf("GetServer with a wrong login = %v, want UNAUTHORIZED without the password", err)
	}
}

func TestName_KeepsTheWholeSubscriptionIDSoNoOtherSubscriptionMatchesIt(t *testing.T) {
	for id, want := range map[string]string{
		"sub_0123456789ab": "mitstack-sub-0123456789ab",
		"SUB_0123456789AB": "mitstack-sub-0123456789ab",
		"sub_01.23 45":     "mitstack-sub-01-23-45",
	} {
		if got := robot.Name(id); got != want {
			t.Errorf("Name(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestGetServer_AnAnswerPastItsBoundFailsNamingTheCallAndTheBound(t *testing.T) {
	webservice := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"pad":"` + strings.Repeat("a", 1<<20+1-len(`{"pad":""}`)) + `"}`))
	}))
	t.Cleanup(webservice.Close)

	_, err := robot.NewAt(webservice.URL, robottest.User, robottest.Password).GetServer(context.Background(), number)

	if want := "GET /server/1234567: the answer is longer than 1048576 bytes"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("GetServer = %v; want an error naming %q", err, want)
	}
}

func TestClient_AContextMarkedReadOnlyWritesNothingAndStillReads(t *testing.T) {
	f, c := newFake(t)
	marked := contract.WithReadOnly(context.Background())

	for call, err := range map[string]error{
		"Reset":         c.Reset(marked, number),
		"SetServerName": c.SetServerName(marked, number, name),
		"DeleteKey":     c.DeleteKey(marked, "fingerprint"),
	} {
		if !errors.Is(err, contract.ErrReadOnly) {
			t.Errorf("%s for a read-only context = %v, want an error wrapping contract.ErrReadOnly", call, err)
		}
	}
	_, readErr := c.GetServer(marked, number)

	if writes := f.Writes(); len(writes) != 0 {
		t.Errorf("a read-only context sent %v, want no write", writes)
	}
	if readErr != nil {
		t.Errorf("GetServer for a read-only context = %v, want the read to go through", readErr)
	}
}
