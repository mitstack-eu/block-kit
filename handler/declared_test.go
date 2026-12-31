package handler_test

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
	"github.com/mitstack-eu/block-kit/webhook"
)

var noon = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

func downMessage(resource, reason string, minutes time.Duration) contract.StateMessage {
	return contract.StateMessage{Subscription: "sub-1", Resource: resource, State: contract.StateDown, Reason: reason, At: noon.Add(minutes * time.Minute), JudgedAgainst: "shop@sha256:new"}
}

type messageReader struct{}

func (messageReader) ObserveResource(_ context.Context, r contract.ResourceRef) (contract.Observation, error) {
	o := contract.Observation{State: contract.Present}
	if m, ok := r.NewerMessage(noon); ok && m.State == contract.StateDown && m.JudgedAgainst == r.Desired.Params["image"] {
		o.Unhealthy = &contract.Unhealthy{Cause: "the container has stopped", Detail: m.Reason}
	}
	return o, nil
}

func TestDeclared_AStateMessageReachesTheObserverOfTheResourceItNamesAloneAndAnyOtherLeavesTheAnswersBytes(t *testing.T) {
	ofOldImage, ofAnother := downMessage("a", "a stopped", 1), downMessage("a", "a stopped", 1)
	ofOldImage.JudgedAgainst, ofAnother.Subscription = "shop@sha256:old", "sub-2"
	validate, subscribe := map[string]any{"operation": "validate"}, map[string]any{"operation": "subscribe"}
	type messages []contract.StateMessage
	for _, tc := range []struct {
		name    string
		request map[string]any
		sent    messages
		want    map[string]string
	}{
		{"for one of two resources", validate, messages{downMessage("a", "a stopped", 1)}, map[string]string{"a": "a stopped"}},
		{"for each of two resources", validate, messages{downMessage("b", "b stopped", 1), downMessage("a", "a stopped", 1)}, map[string]string{"a": "a stopped", "b": "b stopped"}},
		{"two for one resource, the newest first", validate, messages{downMessage("a", "newer", 2), downMessage("a", "older", 1)}, map[string]string{"a": "newer"}},
		{"two for one resource, the newest last", validate, messages{downMessage("a", "older", 1), downMessage("a", "newer", 2)}, map[string]string{"a": "newer"}},
		{"older than the observer's read", validate, messages{downMessage("a", "a stopped", -1)}, nil},
		{"about the image an update replaces", validate, messages{ofOldImage}, nil},
		{"for a resource the block does not declare", validate, messages{downMessage("cache", "cache stopped", 1)}, nil},
		{"for another subscription's resource of that name", validate, messages{ofAnother}, nil},
		{"on a subscribe", subscribe, messages{downMessage("a", "a stopped", 1)}, nil},
		{"on a teardown's probe", map[string]any{"operation": "validate", "resource": "a", "resourceUnsubscribing": true}, messages{downMessage("a", "a stopped", 1)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := newHarness(t, &blockResource{cloud: newFakeCloud()}, withManifest(blockLevelManifest), func(c *handler.Config) {
				c.Observers = map[string]handler.Observer{"aws.vpc": messageReader{}, "aws.ec2-instance": messageReader{}, "a": messageReader{}, "b": messageReader{}}
			})
			image := map[string]any{"params": map[string]any{"image": "shop@sha256:new"}}

			status, raw := x.post(tc.request, image, map[string]any{"stateMessages": tc.sent})

			got := map[string]string{}
			for name, r := range decodeResponse(t, raw).Resources {
				if r.Observe.Unhealthy != nil {
					got[name] = r.Observe.Unhealthy.Detail
				}
			}
			if _, without := x.post(tc.request, image); status != http.StatusOK || !maps.Equal(got, tc.want) || len(tc.want) == 0 && !bytes.Equal(raw, without) {
				t.Errorf("answered %d, unhealthy %v, want %v\nwith the messages:    %s\nwithout any message: %s", status, got, tc.want, raw, without)
			}
		})
	}
}

func TestDeclared_AValidateAnswersTheIdentityReadAndACauseWithEachSecretMaskedUnlessTheResourcesTypeListsIt(t *testing.T) {
	const token, output, own = "ghp_unlisted-cause-leak-41c9", "marker-output-77ab", "marker-own-12cd"
	listing := []func(*handler.Config){func(c *handler.Config) {
		c.Types = contract.TypeSnapshot{Version: 1, Types: []contract.SnapshotType{{ID: "aws.iam-role", Failures: []contract.SnapshotFailure{{Class: "permanent", Cause: "container-not-running"}}}}}
	}}
	for _, tc := range []struct {
		name, cause, want string
		config            []func(*handler.Config)
	}{
		{name: "a listed cause beside an app secret spelling one of its words reads whole", cause: "container-not-running", want: "container-not-running", config: listing},
		{name: "a cause the type does not list stays masked", cause: "the role lacks permission for " + token, want: "the role lacks permission for [REDACTED]", config: listing},
		{name: "a cause quoting a secret output and an own secret of its own observation is masked", cause: "the role refused " + output + " and " + own, want: "the role refused [REDACTED] and [REDACTED]", config: listing},
		{name: "a block passing no type snapshot masks its cause as before", cause: "container-not-running", want: "[REDACTED]-not-running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := asObservers(blockObservers(standingCloud()))
			read, seen := map[string]string{"roleName": "a-role-read"}, contract.Unhealthy{Cause: tc.cause, Detail: "shop-web's container reads exited with " + own}
			obs["a"] = fixed(contract.Observation{State: contract.Present, Identity: read, Unhealthy: &seen, Degraded: (*contract.Degraded)(&seen),
				SecretOutputs: map[string]string{"roleToken": output}, OwnSecrets: map[string]string{"roleKey": own}})
			fields := githubToken(token)
			fields["appSecrets"] = map[string]any{"APP_ROLE": "container"}

			_, resp := serveBlock(t, blockCall{r: &blockResource{}, obs: obs, op: "validate", fields: fields, config: tc.config})

			want := contract.Unhealthy{Cause: tc.want, Detail: "shop-web's [REDACTED] reads exited with [REDACTED]"}
			if got := resp.Resources["a"].Observe; got == nil || !maps.Equal(got.Identity, read) || got.Unhealthy == nil || *got.Unhealthy != want || got.Degraded == nil || *got.Degraded != contract.Degraded(want) || resp.Pending {
				t.Errorf("a observe = %+v, pending %t; want the identity its observer read, %v, and settled present, unhealthy and degraded with %+v", got, resp.Pending, read, want)
			}
		})
	}
}

func TestDeclared_AValidateAnswersAResourcesDegradedCauseAndDetailScrubbed(t *testing.T) {
	const token = "leak-leak-leak"
	goldens, err := contract.ValidResponseGoldens()
	if err != nil {
		t.Fatal(err)
	}
	golden := decodeResponse(t, goldens["degraded"])
	files := fixed(contract.Observation{State: contract.Present, Degraded: &contract.Degraded{
		Cause: "the newest change to the files did not merge", Detail: "the check of pull request 4 refused the token " + token}})

	status, resp := serveBlock(t, blockCall{r: &blockResource{}, obs: map[string]handler.Observer{"files": files}, op: "validate", fields: githubToken(token),
		config: []func(*handler.Config){withManifest(v1betaManifest("files-block", []string{"{ name: files, type: github.repository }"}))}})

	wantOK(t, status, resp)
	if got, want := resp.Resources["files"].Observe, golden.Resources["files"].Observe; resp.Pending || !reflect.DeepEqual(got, want) {
		t.Errorf("files observe = %+v, pending %t; want the golden's %+v, settled present", got, resp.Pending, want)
	}
}

func TestDeclared_AValidateAnswersForEveryResourceWhenSomeFailOrWaitAndTakesTheWorstOutcome(t *testing.T) {
	const failed contract.State = "failed"
	badGateway, throttled := errors.New("github answered 502"), errors.New("describe role: throttled")
	later := &handler.Waiting{Detail: "the role is still attaching"}
	present, absent := contract.Observation{State: contract.Present}, contract.Observation{State: contract.Absent}
	panics := cloudBlock(func(context.Context, string) error { panic("assignment to entry in nil map") })
	for _, tc := range []struct {
		name                string
		deploy, push, audit handler.Observer
		status              int
		detail              string
		want                [3]contract.State
	}{
		{"the first fails", &observer{err: badGateway}, fixed(present), fixed(present), http.StatusInternalServerError, "github answered 502", [3]contract.State{failed, contract.Present, contract.Present}},
		{"the first fails and the rest are absent", &observer{err: badGateway}, fixed(absent), fixed(absent), http.StatusInternalServerError, "github answered 502", [3]contract.State{failed, contract.Absent, contract.Absent}},
		{"two fail", &observer{err: badGateway}, &observer{err: throttled}, fixed(present), http.StatusInternalServerError, "github answered 502", [3]contract.State{failed, failed, contract.Present}},
		{"the first is refused", &observer{err: handler.Refuse("no-access", "the token reads no role")}, fixed(present), fixed(present), http.StatusBadRequest, "refused:no-access: the token reads no role", [3]contract.State{failed, contract.Present, contract.Present}},
		{"the first panics", panics, fixed(present), fixed(present), http.StatusInternalServerError, "handler: the block panicked during validate", [3]contract.State{failed, contract.Present, contract.Present}},
		{"the first is refused and the second panics", &observer{err: handler.Refuse("no-access", "the token reads no role")}, panics, fixed(present), http.StatusBadRequest, "refused:no-access: the token reads no role", [3]contract.State{failed, failed, contract.Present}},
		{"the second waits", fixed(present), &observer{err: heldRead}, fixed(present), http.StatusOK, heldRead.Error(), [3]contract.State{contract.Present, contract.Unknown, contract.Present}},
		{"the second waits and the rest are absent", fixed(absent), &observer{err: heldRead}, fixed(absent), http.StatusOK, heldRead.Error(), [3]contract.State{contract.Absent, contract.Unknown, contract.Absent}},
		{"two wait", fixed(present), &observer{err: heldRead}, &observer{err: later}, http.StatusOK, heldRead.Error(), [3]contract.State{contract.Present, contract.Unknown, contract.Unknown}},
		{"one waits before one fails", &observer{err: heldRead}, fixed(present), &observer{err: badGateway}, http.StatusInternalServerError, "github answered 502", [3]contract.State{contract.Unknown, contract.Present, failed}},
		{"one fails before one waits", &observer{err: badGateway}, &observer{err: heldRead}, fixed(present), http.StatusInternalServerError, "github answered 502", [3]contract.State{failed, contract.Unknown, contract.Present}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := map[string]handler.Observer{"deploy-role": tc.deploy, "ecr-push-role": tc.push, "audit-role": tc.audit}

			status, resp := serveBlock(t, blockCall{r: &blockResource{cloud: newFakeCloud()}, obs: obs, op: "validate", fields: map[string]any{"settling": true}, config: []func(*handler.Config){withManifest(roleBlockManifest)}})

			waits := tc.status == http.StatusOK
			if status != tc.status || resp.Pending != waits || resp.Absent != nil || cmp.Or(resp.StatusDetail, resp.Error) != tc.detail || waits != carries(resp.LookAgainAt, &heldRead.Until) {
				t.Errorf("validate answered %d, pending %t, absent %v, detail %q, error %q, lookAgainAt %v; want %d saying %q, pending %t with the held read's end, and nothing claimed absent",
					status, resp.Pending, resp.Absent, resp.StatusDetail, resp.Error, resp.LookAgainAt, tc.status, tc.detail, waits)
			}
			for i, name := range []string{"deploy-role", "ecr-push-role", "audit-role"} {
				o := resp.Resources[name].Observe
				if o == nil || tc.want[i] == failed && (o.Error == "" || o.State != "") || tc.want[i] != failed && (o.Error != "" || o.State != tc.want[i]) {
					t.Errorf("%s observe = %+v, want it answered %s", name, o, tc.want[i])
				}
			}
		})
	}
}

func TestDeclared_AValidateAsksForTheNextSubscribeOfOneResourceWhileAnotherWaitsAndNeverBesideAFailure(t *testing.T) {
	next := fixed(contract.Observation{State: contract.Unknown, StatusDetail: "the new gateway is attached and starts next", Redrive: true})
	working := fixed(contract.Observation{State: contract.Unknown, StatusDetail: "the new gateway starts"})
	present := fixed(contract.Observation{State: contract.Present})
	for _, tc := range []struct {
		name                string
		deploy, push, audit handler.Observer
		status              int
		redrive             bool
	}{
		{"the finished work is read before the wait", next, &observer{err: heldRead}, present, http.StatusOK, true},
		{"the finished work is read after the wait", &observer{err: heldRead}, present, next, http.StatusOK, true},
		{"the work beside the wait still runs", working, &observer{err: heldRead}, present, http.StatusOK, false},
		{"a third resource fails", next, &observer{err: heldRead}, &observer{err: errors.New("github answered 502")}, http.StatusInternalServerError, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := map[string]handler.Observer{"deploy-role": tc.deploy, "ecr-push-role": tc.push, "audit-role": tc.audit}

			status, resp := serveBlock(t, blockCall{r: &blockResource{cloud: newFakeCloud()}, obs: obs, op: "validate", fields: map[string]any{"settling": true}, config: []func(*handler.Config){withManifest(roleBlockManifest)}})

			if status != tc.status || resp.Pending != (tc.status == http.StatusOK) || resp.Redrive != tc.redrive {
				t.Errorf("validate answered %d, pending %t, redrive %t; want %d with redrive %t: a wait says nothing about work another resource finished", status, resp.Pending, resp.Redrive, tc.status, tc.redrive)
			}
		})
	}
}

func TestDeclared_AValidateOfSeveralWaitsAsksForTheNextSubscribeWhenAnyOfThemDoesAndNotBeforeTheLatestPauseEnds(t *testing.T) {
	next := fixed(contract.Observation{State: contract.Unknown, StatusDetail: "the new gateway is attached and starts next", Redrive: true})
	present := fixed(contract.Observation{State: contract.Present})
	report := &observer{err: handler.Wait("no node report names the workers yet")}
	later := heldRead.Until.Add(time.Minute)
	pacedWrite := &observer{err: &handler.Waiting{Detail: "the next write has its turn later", Redrive: true, LookAgainAt: later}}
	for _, tc := range []struct {
		name                string
		deploy, push, audit handler.Observer
		redrive             bool
		lookAgainAt         *time.Time
	}{
		{"finished work beside a wait and a held read", report, &observer{err: heldRead}, next, true, &heldRead.Until},
		{"finished work beside two pauses", &observer{err: heldRead}, pacedWrite, next, true, &later},
		{"a later wait that asks itself", report, pacedWrite, present, true, &later},
		{"no wait that asks and no finished work", report, &observer{err: heldRead}, present, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			obs := map[string]handler.Observer{"deploy-role": tc.deploy, "ecr-push-role": tc.push, "audit-role": tc.audit}

			status, resp := serveBlock(t, blockCall{r: &blockResource{cloud: newFakeCloud()}, obs: obs, op: "validate", fields: map[string]any{"settling": true}, config: []func(*handler.Config){withManifest(roleBlockManifest)}})

			if status != http.StatusOK || !resp.Pending || resp.Redrive != tc.redrive || !carries(resp.LookAgainAt, tc.lookAgainAt) {
				t.Errorf("validate answered %d, pending %t, redrive %t, lookAgainAt %v; want a pending 200 with redrive %t, lookAgainAt %v", status, resp.Pending, resp.Redrive, resp.LookAgainAt, tc.redrive, tc.lookAgainAt)
			}
			if first := tc.deploy.(*observer).err.Error(); resp.StatusDetail != first {
				t.Errorf("validate says %q, want the first wait's %q", resp.StatusDetail, first)
			}
		})
	}
}

func TestDeclared_AValidateBeforeASubscribeAnswersTheFirstResourceItCannotReadAtOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		err    error
		status int
		detail string
	}{
		{"a refused read", handler.Refuse("no-access", "the token reads no role"), http.StatusBadRequest, "refused:no-access: the token reads no role"},
		{"a waiting read", heldRead, http.StatusOK, heldRead.Error()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			push, audit := fixed(contract.Observation{State: contract.Present}), fixed(contract.Observation{State: contract.Present})

			status, resp := serveRoleBlock(t, context.Background(), "validate", map[string]handler.Observer{"deploy-role": &observer{err: tc.err}, "ecr-push-role": push, "audit-role": audit})

			if status != tc.status || cmp.Or(resp.StatusDetail, resp.Error) != tc.detail {
				t.Errorf("validate answered %d, detail %q, error %q; want %d saying %q", status, resp.StatusDetail, resp.Error, tc.status, tc.detail)
			}
			if reads := len(push.calls()) + len(audit.calls()); reads != 0 {
				t.Errorf("validate read %d resources after the one it could not read, want none while its caller waits a few seconds only", reads)
			}
		})
	}
}

func githubToken(token string) map[string]any {
	return map[string]any{"secrets": map[string]any{"github": map[string]any{"token": token}}}
}

func TestDeclared_AValidateWhoseRequestEndsLogsItsElapsedTimeAndTheResourceItReachedAndNoSecret(t *testing.T) {
	const token = "ghp_ended-validate-leak-7c1f"
	for _, tc := range []struct {
		name, ending, resource, want string
		err                          error
	}{
		{name: "during the read of the one resource its request names", ending: "b", resource: "b", want: `at resource "b"`},
		{name: "during a read that fails", ending: "aws.ec2-instance", want: `at resource "aws.ec2-instance"`, err: errors.New("killed reading with " + token)},
		{name: "after one read, before the next", ending: "aws.vpc", want: `at resource "aws.ec2-instance"`},
		{name: "during the last read, which still answers", ending: "b", want: `at resource "b"`},
		{name: "before any resource", want: "before any resource"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureLog(t)
			ctx, cancel := context.WithCancel(t.Context())
			clock := &tickingClock{now: time.Now()}
			end := func() { clock.set(clock.Now().Add(5 * time.Second)); cancel() }
			obs := asObservers(blockObservers(standingCloud()))
			var block handler.Resource = convergingBlock{reportingBlock: reportingBlock{blockResource: &blockResource{}}, before: end, err: context.Canceled}
			if tc.ending != "" {
				block, obs[tc.ending] = &blockResource{}, cancellingObserver{Observer: &observer{obs: contract.Observation{State: contract.Present}, err: tc.err}, settledOn: contract.Present, cancel: end}
			}
			fields := githubToken(token)
			fields["subscriptionId"], fields["resource"], fields["checkId"] = "sub-"+token, tc.resource, "chk-"+token

			serveBlock(t, blockCall{ctx: ctx, r: block, obs: obs, op: "validate", fields: fields, config: []func(*handler.Config){func(c *handler.Config) { c.Now = clock.Now }}})

			want := "validate: subscription sub-[REDACTED]: the request ended after 5s " + tc.want + " resource=" + cmp.Or(tc.resource, "-") + " check=chk-[REDACTED]\n"
			if got := logs.String(); !strings.Contains(got, want) || strings.Contains(got, token) {
				t.Errorf("logs = %q; want them to carry %q and not the secret", got, want)
			}
		})
	}
}

func TestDeclared_AValidateAnsweredBeforeItsRequestEndsLogsNoEnding(t *testing.T) {
	logs := captureLog(t)

	serveBlock(t, blockCall{r: &blockResource{}, obs: asObservers(blockObservers(standingCloud())), op: "validate"})

	if got := logs.String(); strings.Contains(got, "the request ended") {
		t.Errorf("logs = %q; want no ending", got)
	}
}

func TestDeclared_AValidateAnswersAPlanAndRefusesOnABlockerCarryingEveryFindingScrubbed(t *testing.T) {
	const token = "ghp_finding-leak-0c4e2b19"
	plan := contract.Finding{Kind: contract.FindingPlan, Text: "adds the build workflow"}
	blocker := contract.Finding{Kind: contract.FindingBlocker, Text: "the Dockerfile names no port " + token, Fix: "add an EXPOSE line"}
	scrubbed := contract.Finding{Kind: contract.FindingBlocker, Text: "the Dockerfile names no port [REDACTED]", Fix: "add an EXPOSE line"}
	cases := []struct {
		label    string
		findings []contract.Finding
		status   int
		class    string
		want     []contract.Finding
	}{
		{"a plan finding answers present", []contract.Finding{plan}, http.StatusOK, "", []contract.Finding{plan}},
		{"a blocker answers as a refusal naming its fix", []contract.Finding{plan, blocker}, http.StatusBadRequest, handler.ClassBlocker, []contract.Finding{plan, scrubbed}},
		{"a finding of neither kind answers an error naming its kind", []contract.Finding{{Kind: "Blocker", Text: "no port"}}, http.StatusInternalServerError, "", nil},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			obs := asObservers(blockObservers(standingCloud()))
			obs["a"] = fixed(contract.Observation{State: contract.Present, Findings: tc.findings})

			status, resp := serveBlock(t, blockCall{r: &blockResource{}, obs: obs, op: "validate", fields: githubToken(token)})

			got := resp.Resources["a"].Observe
			if status != tc.status || handler.RefusedClass(resp.StatusDetail) != tc.class || got == nil || !reflect.DeepEqual(got.Findings, tc.want) {
				t.Fatalf("validate = %d %q %q, a observe %+v; want %d class %q carrying %+v", status, resp.StatusDetail, resp.Error, got, tc.status, tc.class, tc.want)
			}
			if tc.status == http.StatusInternalServerError && !strings.Contains(resp.Error, `"Blocker"`) {
				t.Errorf("error %q, want it to name the kind %q", resp.Error, "Blocker")
			}
			if tc.class != "" && (!strings.Contains(resp.StatusDetail, "add an EXPOSE line") || strings.Contains(resp.StatusDetail, token)) {
				t.Errorf("statusDetail %q, want the blocker's fix with the secret scrubbed", resp.StatusDetail)
			}
		})
	}
}

func TestDeclared_AValidateMissingItsAppOrABoundRequirementAnswersThatRefusalNamingWhy(t *testing.T) {
	const why = "the request names no app and binds no hetzner.kubernetes-cluster to place the slice on"
	for class, err := range map[string]error{"needs-app": handler.NeedsApp("%s", why), "unbound-requirement": handler.UnboundRequirement("%s", why)} {
		obs := asObservers(blockObservers(standingCloud()))
		obs["a"] = &observer{err: err}

		status, resp := serveBlock(t, blockCall{r: &blockResource{}, obs: obs, op: "validate"})

		if want := "refused:" + class + ": " + why; status != http.StatusBadRequest || resp.StatusDetail != want || handler.RefusedClass(resp.StatusDetail) != class {
			t.Errorf("validate = %d %q; want 400 %q, of class %s", status, resp.StatusDetail, want, class)
		}
	}
}

func TestDeclared_AValidateWithFindingsAnswersTheBytesTheReadmeShows(t *testing.T) {
	manifest := v1betaManifest("app-build", []string{"{ name: ci-workflows, type: github.workflow-file }"})
	serve := func(findings []contract.Finding) []byte {
		absent := fixed(contract.Observation{State: contract.Absent, Findings: findings})
		x := newHarness(t, &blockResource{}, withManifest(manifest), func(c *handler.Config) {
			c.Observers = map[string]handler.Observer{"ci-workflows": absent}
		})
		_, raw := x.post(map[string]any{"operation": "validate"})
		return raw
	}

	if got, want := string(serve(nil)), `{"outputs":null,"absent":true,"resources":{"ci-workflows":{"observe":{"state":"absent","type":"github.workflow-file"}}}}`; got != want {
		t.Errorf("a validate with no findings answers %s, want byte for byte %s", got, want)
	}

	raw := serve([]contract.Finding{
		{Kind: contract.FindingPlan, Text: "adds .github/workflows/build.yml, which builds the image from the Dockerfile at the repository root"},
		{Kind: contract.FindingBlocker, Text: "the Dockerfile names no port, so the host cannot route requests to the app", Fix: "add an EXPOSE line naming the port the app listens on"},
	})
	answersTheExample(t, raw, "validate-answer.json")
}

// answersTheExample fails t unless raw, indented, is byte for byte the README's example answer in examples/<example>.
func answersTheExample(t *testing.T, raw []byte, example string) {
	t.Helper()
	var indented bytes.Buffer
	if err := json.Indent(&indented, raw, "", "  "); err != nil {
		t.Fatalf("json.Indent(%s): %v", raw, err)
	}
	want, err := os.ReadFile("../examples/" + example)
	if err != nil {
		t.Fatalf("reading the answer the README shows: %v", err)
	}
	if indented.String()+"\n" != string(want) {
		t.Errorf("the validate answers\n%s\nbut examples/%s, which the README shows, holds\n%s", indented.String(), example, want)
	}
}

// readmeSettings is the settings entry examples/validate-settings-answer.json shows.
var readmeSettings = contract.Settings{File: "config/.env.dist", Branch: "main", Commit: "9fceb02d0ae598e95dc970b74767f19372d61af8", Found: true, Variables: []contract.Setting{
	{Name: "APP_KEY", Source: contract.SettingMissing, Secret: "app-key"},
	{Name: "MAIL_PASSWORD", Source: contract.SettingFromSecret, Secret: "mail-password"},
	{Name: "DB_PASSWORD", Source: contract.SettingFromBlock, Block: "docker-postgres"},
	{Name: "LOG_CHANNEL", Source: contract.SettingFromRepository},
	{Name: "FEATURE_FLAG_URL", Source: contract.SettingRunWithout},
}}

func TestDeclared_AValidateAnswersEachSettingItsObserverReadAndASubscribeAnswersNone(t *testing.T) {
	read := &readmeSettings
	for op, want := range map[string]*contract.Settings{"validate": read, "subscribe": nil} {
		t.Run(op, func(t *testing.T) {
			cloud := standingCloud()
			obs := asObservers(blockObservers(cloud))
			obs["a"] = fixed(contract.Observation{State: contract.Present, Settings: read})

			status, resp := serveBlock(t, blockCall{r: &blockResource{cloud: cloud}, obs: obs, op: op})

			got := resp.Resources["a"].Observe
			if status != http.StatusOK || got == nil || !reflect.DeepEqual(got.Settings, want) {
				t.Fatalf("%s = %d %q, a observe %+v; want 200 carrying settings %+v", op, status, resp.Error, got, want)
			}
		})
	}
}

func TestDeclared_AValidateRefusesASettingOfAnUnknownSourceOrHoldingASecretsValueWithoutNamingTheValue(t *testing.T) {
	const token = "ghp_setting-leak-7a3f9c21"
	cases := []struct {
		label   string
		setting contract.Setting
		names   string
	}{
		{"a source outside the set", contract.Setting{Name: "APP_KEY", Source: "environment"}, `"environment"`},
		{"a name equal to a secret's value", contract.Setting{Name: token, Source: contract.SettingMissing}, "secret"},
		{"a secret equal to a secret's value", contract.Setting{Name: "APP_KEY", Source: contract.SettingFromSecret, Secret: token}, "secret"},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			obs := asObservers(blockObservers(standingCloud()))
			obs["a"] = fixed(contract.Observation{State: contract.Present, Settings: &contract.Settings{File: ".env.example", Branch: "main", Found: true, Variables: []contract.Setting{tc.setting}}})

			status, resp := serveBlock(t, blockCall{r: &blockResource{}, obs: obs, op: "validate", fields: githubToken(token)})

			answer, err := json.Marshal(resp)
			if err != nil {
				t.Fatalf("json.Marshal(%+v): %v", resp, err)
			}
			if status != http.StatusInternalServerError || !strings.Contains(resp.Error, tc.names) {
				t.Fatalf("validate = %d %q; want 500 with an error naming %s", status, resp.Error, tc.names)
			}
			if strings.Contains(string(answer), token) {
				t.Errorf("answer %s; want no trace of the secret's value", answer)
			}
		})
	}
}

func TestDeclared_AValidateWithSettingsAnswersTheBytesTheReadmeShows(t *testing.T) {
	manifest := v1betaManifest("app-build", []string{"{ name: ci-workflows, type: github.workflow-file }"})
	absent := fixed(contract.Observation{State: contract.Absent, Settings: &readmeSettings})
	x := newHarness(t, &blockResource{}, withManifest(manifest), func(c *handler.Config) {
		c.Observers = map[string]handler.Observer{"ci-workflows": absent}
	})

	_, raw := x.post(map[string]any{"operation": "validate"})

	answersTheExample(t, raw, "validate-settings-answer.json")
}

const s3Snapshot = `{"version": 1, "types": [{"id": "aws.s3-bucket", "capability": "aws", "kind": "object-storage", "scope": "per-app",
	"stateful": true, "pricing": {"priced": true}, "category": "storage", "outputs": [], "version": 1,
	"observeSpec": {"find": {"tag": "mitstack:subscription", "identity": "bucket"}, "probe": {"reads": ["tags", "existence"], "maxReads": 4},
	"usable": ["existence"], "fullRead": {"cloudControl": "AWS::S3::Bucket"}}}]}`

var s3Manifest = v1betaManifest("s3-block", []string{"{ name: data, type: aws.s3-bucket }"})

type recordingAWS struct {
	t       *testing.T
	tags    map[string]string
	reads   []string
	err     error
	missing bool
	props   map[string]any
}

func (a *recordingAWS) Exists(context.Context, contract.Desired, string, string) (bool, error) {
	a.reads = append(a.reads, "Exists")
	return !a.missing, nil
}

func (a *recordingAWS) Tags(context.Context, contract.Desired, string, string) (map[string]string, bool, error) {
	a.reads = append(a.reads, "Tags")
	return a.tags, !a.missing, nil
}

func (a *recordingAWS) GetResource(_ context.Context, _ contract.Desired, _, id string) ([]byte, bool, error) {
	a.reads = append(a.reads, "GetResource")
	if a.err != nil || a.missing {
		return nil, false, a.err
	}
	doc := map[string]any{"BucketName": id, "Tags": []map[string]string{{"Key": "mitstack:subscription", "Value": a.tags["mitstack:subscription"]}}}
	maps.Copy(doc, a.props)
	raw, err := json.Marshal(doc)
	return raw, true, err
}

func (a *recordingAWS) ResourceARNs(context.Context, contract.Desired, string, string) ([]string, error) {
	a.reads = append(a.reads, "ResourceARNs")
	if a.missing {
		return nil, nil
	}
	return []string{"arn:aws:s3:::acme-data"}, nil
}

func (a *recordingAWS) probed(maxReads int) []string {
	a.t.Helper()
	reads := a.reads
	a.reads = nil
	if len(reads) > maxReads {
		a.t.Errorf("a probe made %d reads %q, above the type's maxReads of %d", len(reads), reads, maxReads)
	}
	return reads
}

type checkingBlock struct {
	*blockResource
	problem   string
	checked   []observe.FullRead
	amendment handler.KitReadAmendment
	amendErr  error
	scribble  map[string]string
	handed    []contract.State
}

func (b *checkingBlock) CheckFullRead(_ context.Context, r contract.ResourceRef, read observe.FullRead) (string, error) {
	b.checked = append(b.checked, read)
	return b.problem, nil
}

func (b *checkingBlock) AmendKitRead(_ context.Context, _ contract.ResourceRef, obs contract.Observation) (handler.KitReadAmendment, error) {
	b.handed = append(b.handed, obs.State)
	if obs.Outputs != nil {
		maps.Copy(obs.Outputs, b.scribble)
	}
	return b.amendment, b.amendErr
}

func kitObserved(t *testing.T, problem string) (*harness, *recordingAWS, *checkingBlock, *tickingClock) {
	t.Helper()
	aws := &recordingAWS{t: t, tags: map[string]string{"mitstack:subscription": "sub-1"}}
	block := &checkingBlock{blockResource: &blockResource{}, problem: problem}
	x, clock := kitObservedBy(t, s3Snapshot, s3Manifest, aws, block)
	return x, aws, block, clock
}

func kitObservedBy(t *testing.T, snapshot, manifest string, aws *recordingAWS, block *checkingBlock) (*harness, *tickingClock) {
	t.Helper()
	snap, err := contract.ParseTypeSnapshot([]byte(snapshot))
	if err != nil {
		t.Fatalf("ParseTypeSnapshot: %v", err)
	}
	clock := &tickingClock{now: time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)}
	x := newHarness(t, block, withManifest(manifest), func(c *handler.Config) {
		c.Observers = nil
		c.Types = snap
		c.KitObserver = observe.KitObserver{AWS: aws}
		c.Now = clock.Now
	})
	return x, clock
}

func (c *tickingClock) set(at time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = at
}

// healthCheck signs the validate at the clock's time, since the handler judges a request's age and its OBO token by that clock.
func healthCheck(t *testing.T, x *harness, clock *tickingClock) contract.Response {
	t.Helper()
	status, resp := validateAt(t, x, clock)
	if status != 200 {
		t.Fatalf("validate answered %d: %+v", status, resp)
	}
	return resp
}

func validateAt(t *testing.T, x *harness, clock *tickingClock, extra ...map[string]any) (int, contract.Response) {
	t.Helper()
	at := clock.Now()
	obo, err := webhook.MintOBO(x.s.Private, x.s.Kid, webhook.OBOClaims{Audience: x.audience, OrgID: "org-1", SubscriptionID: "sub-1"}, time.Hour, at)
	if err != nil {
		t.Fatal(err)
	}
	fields := map[string]any{"operation": "validate", "createdAt": at.Format(time.RFC3339Nano), "obo": obo, "recordedResources": map[string]any{
		"data": map[string]any{"type": "aws.s3-bucket", "identity": map[string]string{"bucket": "acme-data"}}}}
	for _, e := range extra {
		maps.Copy(fields, e)
	}
	return x.answer(fields)
}

func TestKitObserver_AHealthCheckIsAProbeWithinSixHoursOfAFullRead(t *testing.T) {
	x, aws, block, clock := kitObserved(t, "")
	logs := captureLog(t)
	start := clock.Now()
	cases := []struct {
		name   string
		at     time.Time
		reads  []string
		probe  bool
		hooked int
	}{
		{"a check with no recorded time is a full read that calls the hook", start, []string{"GetResource", "ResourceARNs"}, false, 1},
		{"a check within six hours of it is a probe", start.Add(6*time.Hour - time.Minute), []string{"Tags", "Exists"}, true, 1},
		{"a check six hours after the full read is a full read that calls the hook again", start.Add(6 * time.Hour), []string{"GetResource", "ResourceARNs"}, false, 2},
		{"a check just after that is a probe again", start.Add(6*time.Hour + time.Second), []string{"Tags", "Exists"}, true, 2},
	}
	for _, c := range cases {
		clock.set(c.at)

		resp := healthCheck(t, x, clock)

		var reads []string
		kind := "full read"
		if c.probe {
			reads, kind = aws.probed(4), "probe"
		} else {
			reads, aws.reads = aws.reads, nil
		}
		if !slices.Equal(reads, c.reads) {
			t.Errorf("%s: reads = %q, want %q", c.name, reads, c.reads)
		}
		if o := resp.Resources["data"].Observe; o == nil || o.State != contract.Present {
			t.Errorf("%s: observe = %+v, want present", c.name, o)
		}
		if len(block.checked) != c.hooked {
			t.Errorf("%s: the full-read hook ran %d times, want %d", c.name, len(block.checked), c.hooked)
		}
		if want := `observe: subscription sub-1 resource "data" aws.s3-bucket ` + kind + ": present\n"; strings.Count(logs.String(), "observe: ") != 1 || !strings.HasSuffix(logs.String(), want) {
			t.Errorf("%s: log = %q, want the one line %q", c.name, logs, want)
		}
		logs.Reset()
	}
	if len(block.checked) > 0 && (block.checked[0].Identifier != "acme-data" || !strings.Contains(string(block.checked[0].Properties), "acme-data")) {
		t.Errorf("the hook was handed %+v, want acme-data's Cloud Control document", block.checked[0])
	}
}

func TestKitObserver_AProblemTheFullReadHookFindsAnswersUnhealthy(t *testing.T) {
	x, _, _, clock := kitObserved(t, "versioning is suspended")
	logs := captureLog(t)

	resp := healthCheck(t, x, clock)

	if want := `aws.s3-bucket full read: unknown`; !strings.Contains(logs.String(), want) {
		t.Errorf("log = %q, want a line ending %q", logs, want)
	}

	o := resp.Resources["data"].Observe
	if o == nil || o.State != contract.Unknown || !strings.Contains(o.StatusDetail, "versioning is suspended") || !resp.Pending {
		t.Errorf("observe = %+v, pending %v; want unknown naming the hook's problem, and the check pending", o, resp.Pending)
	}
}

func TestKitObserver_ADeclaredResourceOfASpeccedTypeNeedsNoObserverButAnAPI(t *testing.T) {
	snap, err := contract.ParseTypeSnapshot([]byte(s3Snapshot))
	if err != nil {
		t.Fatal(err)
	}
	cfg := handler.Config{Resource: &blockResource{}, Manifest: []byte(s3Manifest), JWKSURL: "https://jwks.example/jwks.json", Types: snap}

	_, err = handler.New(cfg)

	if err == nil || !strings.Contains(err.Error(), "no AWS API") {
		t.Errorf("handler.New with no KitObserver.AWS = %v, want a refusal naming the missing AWS API", err)
	}
	cfg.KitObserver = observe.KitObserver{AWS: &recordingAWS{t: t}}
	if _, err := handler.New(cfg); err != nil {
		t.Errorf("handler.New with KitObserver.AWS and no Observers = %v, want it served", err)
	}
	cfg.Types, _ = contract.ParseTypeSnapshot([]byte(strings.Replace(s3Snapshot, `"usable": ["existence"], `, "", 1)))
	if _, err := handler.New(cfg); err == nil || !strings.Contains(err.Error(), "no usable read") {
		t.Errorf("handler.New over a spec naming no usable read = %v, want a refusal naming it", err)
	}
}

func TestKitObserver_AReadLogsFailedWhenItErrorsAndNoRequestSecret(t *testing.T) {
	x, aws, _, clock := kitObserved(t, "")
	logs := captureLog(t)
	aws.err = errors.New("cloud control is down")
	validateAt(t, x, clock)
	aws.err = nil

	validateAt(t, x, clock, map[string]any{"secretInputs": map[string]string{"token": "sub-1"}})

	for _, want := range []string{`observe: subscription sub-1 resource "data" aws.s3-bucket full read: failed`, `observe: subscription [REDACTED] resource "data" aws.s3-bucket full read: present`} {
		if !strings.Contains(logs.String(), want+"\n") {
			t.Errorf("log = %q, want the line %q", logs, want)
		}
	}
}

type convergingBlock struct {
	reportingBlock
	detail   string
	finished bool
	err      error
	before   func()
}

func (c convergingBlock) Converging(context.Context, contract.Desired) (string, bool, error) {
	if c.before != nil {
		c.before()
	}
	return c.detail, c.finished, c.err
}

func TestKitObserver_AValidateReadsNothingWhileTheBlocksWorkRunsAndAsksForTheSubscribeOnceItFinishes(t *testing.T) {
	snap, err := contract.ParseTypeSnapshot([]byte(s3Snapshot))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		block   convergingBlock
		status  int
		state   contract.State
		redrive bool
		reads   int
		detail  string
	}{
		{"while the work runs", convergingBlock{detail: "converging: the apply runs"}, 200, contract.Unknown, false, 0, "converging: the apply runs"},
		{"once the work finished unreported", convergingBlock{finished: true}, 200, contract.Unknown, true, 0, "has finished"},
		{"once the work failed", convergingBlock{err: errors.New("the apply failed")}, 500, "", false, 0, "the apply failed"},
		{"with no work in flight", convergingBlock{}, 200, contract.Present, false, 2, ""},
	} {
		aws := &recordingAWS{t: t, tags: map[string]string{"mitstack:subscription": "sub-1"}}
		clock := &tickingClock{now: time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)}
		tc.block.reportingBlock = reportingBlock{blockResource: &blockResource{}}
		x := newHarness(t, tc.block, withManifest(s3Manifest), func(c *handler.Config) {
			c.Observers, c.Types, c.KitObserver, c.Now = nil, snap, observe.KitObserver{AWS: aws}, clock.Now
		})

		status, resp := validateAt(t, x, clock)

		state, detail := contract.State(""), resp.Error
		if o := resp.Resources["data"].Observe; o != nil {
			state, detail = o.State, o.StatusDetail
			if o.Type != "aws.s3-bucket" || o.Identity["bucket"] != "acme-data" {
				t.Errorf("%s: observe %+v dropped the type or identity the request recorded", tc.name, o)
			}
		}
		if status != tc.status || state != tc.state || resp.Pending != (state == contract.Unknown) || resp.Redrive != tc.redrive || len(aws.reads) != tc.reads || !strings.Contains(detail, tc.detail) {
			t.Errorf("%s: %d, %s %q, pending %t, redrive %t after reads %q; want %d, %s naming %q, redrive %t after %d reads", tc.name, status, state, detail, resp.Pending, resp.Redrive, aws.reads, tc.status, tc.state, tc.detail, tc.redrive, tc.reads)
		}
	}
}
