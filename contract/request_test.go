package contract_test

import (
	"bytes"
	"encoding/json"
	"log"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/verify/kittest"
)

func TestDecodeRequest_DecodesEveryValidGoldenViaKittest(t *testing.T) {
	kittest.AssertDecodesEveryValidGolden(t, func(raw []byte) error {
		_, err := contract.DecodeRequest(raw)
		return err
	}, "operation", "nonce", "createdAt", "subscriptionId", "blockId", "orgId")
}

func strOf(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func intOf(m map[string]any, key string) int {
	n, _ := m[key].(float64)
	return int(n)
}

func strMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, e := range m {
		out[k], _ = e.(string)
	}
	return out
}

func strMaps(v any) map[string]map[string]string {
	m, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]map[string]string, len(m))
	for k, e := range m {
		out[k] = strMap(e)
	}
	return out
}

// requestFromGolden builds a Request from the golden's raw keys by hand, so a field that fails to reach the typed Request shows as a difference.
func requestFromGolden(m map[string]any) contract.Request {
	r := contract.Request{
		Operation: strOf(m, "operation"), SubscriptionID: strOf(m, "subscriptionId"), IdempotencyKey: strOf(m, "idempotencyKey"),
		BlockID: strOf(m, "blockId"), BlockVersion: strOf(m, "blockVersion"), OrgID: strOf(m, "orgId"), AppID: strOf(m, "appId"),
		OBO: strOf(m, "obo"), Nonce: strOf(m, "nonce"), AnswerWithin: intOf(m, "answerWithin"),
		Unit: strOf(m, "unit"), Replacing: m["replacing"] == true,
		Params: strMap(m["params"]), SecretInputs: strMap(m["secretInputs"]), AppSecrets: strMap(m["appSecrets"]),
		PriorOutputs: strMap(m["priorOutputs"]), Secrets: strMaps(m["secrets"]), Bindings: strMaps(m["bindings"]),
	}
	if h, ok := m["holder"].(map[string]any); ok {
		r.Holder = &contract.Holder{ID: strOf(h, "id"), Name: strOf(h, "name"), Purpose: strOf(h, "purpose")}
	}
	if instances, ok := m["instances"].(map[string]any); ok {
		r.Instances = map[string]contract.InstanceConfig{}
		for k, v := range instances {
			o, _ := v.(map[string]any)
			r.Instances[k] = contract.InstanceConfig{Name: strOf(o, "name"), Endpoint: strOf(o, "endpoint"), Config: strMap(o["config"])}
		}
	}
	if all, ok := m["bindingsAll"].(map[string]any); ok {
		r.BindingsAll = map[string][]map[string]string{}
		for k, v := range all {
			list, _ := v.([]any)
			r.BindingsAll[k] = []map[string]string{}
			for _, e := range list {
				r.BindingsAll[k] = append(r.BindingsAll[k], strMap(e))
			}
		}
	}
	if ci, ok := m["cloudIdentity"].(map[string]any); ok {
		r.CloudIdentity = &contract.CloudIdentity{Provider: strOf(ci, "provider"), RoleARN: strOf(ci, "roleArn"),
			WebIdentityToken: strOf(ci, "webIdentityToken"), AccountRef: strOf(ci, "accountRef")}
	}
	if abs, ok := m["absences"].(map[string]any); ok {
		r.Absences = map[string]contract.Absence{}
		for k, v := range abs {
			o, _ := v.(map[string]any)
			at, _ := time.Parse(time.RFC3339, strOf(o, "readAbsentAt"))
			r.Absences[k] = contract.Absence{Observer: strOf(o, "observer"), Resource: strOf(o, "resource"), ReadAbsentAt: at, ProvesAbsence: o["provesAbsence"] == true}
		}
	}
	if cb, ok := m["eventsCallback"].(map[string]any); ok {
		r.EventsCallback = &contract.EventsCallback{URL: strOf(cb, "url"), Token: strOf(cb, "token")}
	}
	if f, ok := m["filters"].(map[string]any); ok {
		since, _ := time.Parse(time.RFC3339, strOf(f, "since"))
		until, _ := time.Parse(time.RFC3339, strOf(f, "until"))
		limit, _ := f["limit"].(float64)
		common := contract.LogsFilters{Since: since, Until: until, Contains: strOf(f, "contains"), Limit: int(limit)}
		r.LogsFilters, _ = common.WithOwn(declaredFilters(), map[string]string{"namespace": strOf(f, "namespace"), "pod": strOf(f, "pod")})
	}
	r.CheckID = strOf(m, "checkId")
	messages, _ := m["stateMessages"].([]any)
	for _, v := range messages {
		o, _ := v.(map[string]any)
		at, _ := time.Parse(time.RFC3339, strOf(o, "at"))
		r.StateMessages = append(r.StateMessages, contract.StateMessage{Subscription: strOf(o, "subscription"), Resource: strOf(o, "resource"),
			State: contract.MessageState(strOf(o, "state")), Reason: strOf(o, "reason"), At: at, JudgedAgainst: strOf(o, "judgedAgainst")})
	}
	return r
}

func TestDecodeRequest_CarriesEveryGoldenFieldOntoTheRequest(t *testing.T) {
	valid, err := contract.ValidGoldens()
	if err != nil {
		t.Fatalf("contract.ValidGoldens(): %v", err)
	}
	for name, raw := range valid {
		t.Run(name, func(t *testing.T) {
			m := jsonObject(t, raw)
			wantCreated, err := time.Parse(time.RFC3339, strOf(m, "createdAt"))
			if err != nil {
				t.Fatalf("golden createdAt %q is not RFC 3339: %v", m["createdAt"], err)
			}

			got, err := contract.DecodeRequest(raw)

			if err != nil {
				t.Fatalf("DecodeRequest(%s): %v", name, err)
			}
			if !got.CreatedAt.Equal(wantCreated) {
				t.Errorf("CreatedAt = %v, want %v", got.CreatedAt, wantCreated)
			}
			got.CreatedAt = time.Time{}
			if want := requestFromGolden(m); !reflect.DeepEqual(got, want) {
				t.Errorf("DecodeRequest(%s) =\n%+v\nwant the golden's fields\n%+v", name, got, want)
			}
		})
	}
}

// The encodings live in a golden file because a field added later is optional, so it must leave every golden's encoding as pinned.
func TestDecodeRequest_EveryRequestGoldenDecodesOrIsRefusedExactlyAsPinned(t *testing.T) {
	refusals := map[string]string{
		"invalid-missing-nonce": `contract: envelope field "nonce" is required`,
		"invalid-unknown-verb":  `contract: envelope field "operation" must be one of subscribe, unsubscribe, upgrade, validate, issue, logs, log-values, verify-connection, lease, snapshot, restore, got "reticulate"`,
	}
	pinned, err := os.ReadFile("testdata/request-golden-encodings.json")
	if err != nil {
		t.Fatal(err)
	}
	var encodings map[string]json.RawMessage
	if err := json.Unmarshal(pinned, &encodings); err != nil {
		t.Fatalf("testdata/request-golden-encodings.json: %v", err)
	}
	valid, verr := contract.ValidGoldens()
	invalid, ierr := contract.InvalidGoldens()
	if verr != nil || ierr != nil {
		t.Fatalf("contract.ValidGoldens(), InvalidGoldens(): %v, %v", verr, ierr)
	}
	all := map[string][]byte{}
	for _, set := range []map[string][]byte{valid, invalid} {
		for name, raw := range set {
			all[name] = raw
			_, encoded := encodings[name]
			if _, refused := refusals[name]; !encoded && !refused {
				t.Errorf("request golden %q has no pinned outcome", name)
			}
		}
	}
	for _, name := range append(sortedKeys(encodings), sortedKeys(refusals)...) {
		t.Run(name, func(t *testing.T) {
			raw, ok := all[name]
			if !ok {
				t.Fatalf("request golden %q is gone, so its pinned outcome can no longer be compared", name)
			}

			req, err := contract.DecodeRequest(raw)

			if want, refused := refusals[name]; refused {
				if err == nil || err.Error() != want {
					t.Errorf("DecodeRequest(%s) error = %v, want %q", name, err, want)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeRequest(%s) refused with %q, want it decoded", name, err)
			}
			got, err := json.Marshal(req)
			var want bytes.Buffer
			if err == nil {
				err = json.Compact(&want, encodings[name])
			}
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want.Bytes()) {
				t.Errorf("%s decodes to a Request encoding as\n  %s\nwant\n  %s", name, got, want.Bytes())
			}
		})
	}
}

func TestDecodeRequest_RefusesAMalformedFieldNamingIt(t *testing.T) {
	identity := map[string]string{"groupId": "sg-0abc", "vpcId": "vpc-0abc"}
	without := func(key string) func(m map[string]any) {
		return func(m map[string]any) { delete(m["cloudIdentity"].(map[string]any), key) }
	}
	holderWith := func(key string, value any) func(m map[string]any) {
		return func(m map[string]any) {
			holder := map[string]any{"id": "hld_0001", "name": "price-list", "purpose": "workshop"}
			holder[key] = value
			m["holder"] = holder
		}
	}
	cases := []struct {
		label  string
		mutate func(m map[string]any)
		wants  []string
	}{
		{"a holder without an id", holderWith("id", nil), []string{`"holder.id"`}},
		{"a holder with an empty name", holderWith("name", ""), []string{`"holder.name"`}},
		{"a holder with an empty purpose", holderWith("purpose", ""), []string{`"holder.purpose"`}},
		{"a holder whose id is a number", holderWith("id", 7), []string{`"holder.id"`}},
		{"an empty holder, which is no missing one", func(m map[string]any) { m["holder"] = map[string]any{} }, []string{`"holder.id"`}},
		{"createdAt a number", func(m map[string]any) { m["createdAt"] = 12345 }, []string{"createdAt"}},
		{"createdAt a bool", func(m map[string]any) { m["createdAt"] = true }, []string{"createdAt"}},
		{"createdAt an object", func(m map[string]any) { m["createdAt"] = map[string]any{"x": 1} }, []string{"createdAt"}},
		{"createdAt not RFC 3339", func(m map[string]any) { m["createdAt"] = "not-a-timestamp" }, []string{"createdAt"}},
		{"settlesAt not a time", func(m map[string]any) { m["settlesAt"] = "yesterday" }, []string{`"settlesAt"`}},
		{"settlesAt a number", func(m map[string]any) { m["settlesAt"] = 1752613200 }, []string{`"settlesAt"`}},
		{"neverActive a string", func(m map[string]any) { m["neverActive"] = "true" }, []string{`"neverActive"`}},
		{"settling a string", func(m map[string]any) { m["settling"] = "true" }, []string{`"settling"`}},
		{"a check id a number", func(m map[string]any) { m["checkId"] = 7 }, []string{`"checkId"`}},
		{"state messages not a list", func(m map[string]any) { m["stateMessages"] = map[string]any{"resource": "web"} }, []string{`"stateMessages"`}},
		{"own secrets not strings", func(m map[string]any) { m["ownSecrets"] = map[string]any{"gatewayCaKey": 7} }, []string{`"ownSecrets`}},
		{"cloudIdentity without provider", without("provider"), []string{"cloudIdentity.provider"}},
		{"cloudIdentity without roleArn", without("roleArn"), []string{"cloudIdentity.roleArn"}},
		{"cloudIdentity without webIdentityToken", without("webIdentityToken"), []string{"cloudIdentity.webIdentityToken"}},
		{"a resource identity with no resource", func(m map[string]any) { m["resourceIdentity"] = identity },
			[]string{`"resourceIdentity"`, `"resource"`}},
		{"a resource identity with an empty resource", func(m map[string]any) { m["resource"] = ""; m["resourceIdentity"] = identity },
			[]string{`"resourceIdentity"`, `"resource"`}},
		{"a resource type with no resource", func(m map[string]any) { m["resourceType"] = "aws.ec2-instance" },
			[]string{`"resourceType"`, `"resource"`}},
		{"a resource type with an empty resource", func(m map[string]any) { m["resource"] = ""; m["resourceType"] = "aws.ec2-instance" },
			[]string{`"resourceType"`, `"resource"`}},
		{"an until filter a number", func(m map[string]any) { m["filters"] = map[string]any{"until": 1752613200} }, []string{`"filters.until"`}},
		{"answerWithin a string", func(m map[string]any) { m["answerWithin"] = "120" }, []string{"answerWithin"}},
		{"answerWithin below zero", func(m map[string]any) { m["answerWithin"] = -1 }, []string{`"answerWithin"`}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			raw := mutateSubscribeGolden(t, tc.mutate)

			_, err := contract.DecodeRequest(raw)

			requireErrorNaming(t, "DecodeRequest", err, tc.wants...)
		})
	}
}

func TestDecodeRequest_AStateMessageItCannotReadIsLoggedAndCostsNeitherTheRequestNorTheOtherMessages(t *testing.T) {
	read := map[string]any{"subscription": "sub_a1b2c3d4e5", "resource": "web", "state": "down", "reason": "exited with code 1", "at": "2026-07-15T21:14:58Z"}
	for name, unread := range map[string]any{
		"a time that is no time":    map[string]any{"resource": "database", "state": "down", "at": "yesterday"},
		"a reason that is a number": map[string]any{"resource": "database", "state": "down", "reason": 7, "at": "2026-07-15T21:14:58Z"},
		"no object":                 "down",
		"no subscription":           map[string]any{"resource": "database", "state": "down", "at": "2026-07-15T21:14:58Z"},
		"no resource":               map[string]any{"subscription": "sub_a1b2c3d4e5", "state": "down", "at": "2026-07-15T21:14:58Z"},
		"no state":                  map[string]any{"subscription": "sub_a1b2c3d4e5", "resource": "database", "at": "2026-07-15T21:14:58Z"},
		"no time":                   map[string]any{"subscription": "sub_a1b2c3d4e5", "resource": "database", "state": "down"},
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			log.SetOutput(&logged)
			defer log.SetOutput(os.Stderr)

			got, err := contract.DecodeRequest(mutateSubscribeGolden(t, func(m map[string]any) { m["stateMessages"] = []any{unread, read} }))

			if err != nil || len(got.StateMessages) != 1 || got.StateMessages[0].Resource != "web" || got.StateMessages[0].Reason != "exited with code 1" {
				t.Errorf("DecodeRequest = messages %+v, %v; want web's alone", got.StateMessages, err)
			}
			if !strings.Contains(logged.String(), "left out 1 of 2 state messages") || strings.Contains(logged.String(), "yesterday") {
				t.Errorf("logged %q, want how many messages were left out and none of their values", logged.String())
			}
		})
	}
}

func TestResourceRef_NewerMessageAnswersOnlyAMessageNewerThanTheObserversRead(t *testing.T) {
	at := time.Date(2026, 7, 15, 21, 0, 0, 0, time.UTC)
	message := &contract.StateMessage{Resource: "web", State: contract.StateDown, At: at}
	for _, tc := range []struct {
		name    string
		message *contract.StateMessage
		readAt  time.Time
		want    bool
	}{
		{"a message and no read", message, time.Time{}, true},
		{"a message newer than the read", message, at.Add(-time.Second), true},
		{"a message as old as the read", message, at, false},
		{"a message older than the read", message, at.Add(time.Second), false},
		{"no message and no read", nil, time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := contract.ResourceRef{Name: "web", StateMessage: tc.message}.NewerMessage(tc.readAt)

			if ok != tc.want || ok && got != *tc.message || !ok && got != (contract.StateMessage{}) {
				t.Errorf("NewerMessage(%v) = %+v, %t; want %t", tc.readAt, got, ok, tc.want)
			}
		})
	}
}

func TestDecodeRequest_CarriesWhatTheRequestNamesOntoDesired(t *testing.T) {
	const settles = "2026-07-15T20:00:00Z"
	settlesAt, _ := time.Parse(time.RFC3339, settles)
	identity := map[string]string{"groupId": "sg-0abc", "vpcId": "vpc-0abc"}
	recorded := map[string]contract.RecordedResource{
		"aws.ec2-instance": {Type: "aws.ec2-instance", Identity: map[string]string{"instanceId": "i-0abc"}},
		"app-container":    {Type: "hetzner.server-container", Identity: map[string]string{"serverId": "4711", "container": "app"}},
		"database":         {Type: "aws.ec2-postgres-database", Identity: map[string]string{"instanceId": "i-0abc"}, State: contract.Absent},
	}
	requirementTypes := map[string]string{"host": "hetzner.server", "github.repository": "github.repository"}
	cases := []struct {
		label  string
		mutate func(m map[string]any)
		check  func(t *testing.T, req contract.Request, d contract.Desired)
	}{
		{"an unmodified golden decodes", func(map[string]any) {}, func(t *testing.T, req contract.Request, d contract.Desired) {}},
		{"a property the contract does not declare changes nothing", func(m map[string]any) {
			m["undeclared"] = map[string]any{"id": "b1", "branch": "main"}
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			wantField(t, "DecodeRequest", req, decodeGolden(t, "subscribe"))
		}},
		{"a check id is decoded", func(m map[string]any) { m["operation"], m["checkId"] = "validate", "chk-1" },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				wantField(t, "CheckID", req.CheckID, "chk-1")
			}},
		{"a named resource is decoded", func(m map[string]any) { m["operation"] = "validate"; m["resource"] = "firewall" },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				wantField(t, "Resource", req.Resource, "firewall")
			}},
		{"a named resource reaches Desired", func(m map[string]any) { m["operation"] = "validate"; m["resource"] = "firewall" },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				wantField(t, "Desired().Resource", d.Resource, "firewall")
			}},
		{"a named resource's stored identity reaches Desired", func(m map[string]any) {
			m["operation"], m["resource"], m["resourceIdentity"] = "validate", "firewall", identity
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			wantField(t, "ResourceIdentity", req.ResourceIdentity, identity)
			wantField(t, "Desired().Resource", d.Resource, "firewall")
			wantField(t, "Desired().ResourceIdentity", d.ResourceIdentity, identity)
		}},
		{"a named resource's type reaches Desired", func(m map[string]any) {
			m["operation"], m["resource"], m["resourceType"] = "validate", "app-container", "hetzner.server-container"
			m["resourceIdentity"] = map[string]any{"serverId": "4711"}
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			wantField(t, "ResourceType", req.ResourceType, "hetzner.server-container")
			wantField(t, "Desired() resource, type", []string{d.Resource, d.ResourceType}, []string{"app-container", "hetzner.server-container"})
		}},
		{"a named resource's unsubscribing marker reaches Desired", func(m map[string]any) {
			m["operation"], m["resource"], m["resourceUnsubscribing"] = "validate", "firewall", true
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			wantField(t, "ResourceUnsubscribing, Desired().ResourceUnsubscribing", []bool{req.ResourceUnsubscribing, d.ResourceUnsubscribing}, []bool{true, true})
		}},
		{"the resources a confirmed replacement names reach Desired", func(m map[string]any) {
			m["operation"], m["replacing"], m["replace"] = "upgrade", true, []any{"node-fsn1", "node-nbg1"}
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			want := []string{"node-fsn1", "node-nbg1"}
			wantField(t, "Replace", req.Replace, want)
			wantField(t, "Desired().Replace", d.Replace, want)
		}},
		{"the app's delete marker reaches Desired", func(m map[string]any) {
			m["operation"], m["appDeleting"] = "unsubscribe", true
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			wantField(t, "AppDeleting, Desired().AppDeleting", []bool{req.AppDeleting, d.AppDeleting}, []bool{true, true})
		}},
		{"recorded resources and requirement types reach Desired, at the request's time", func(m map[string]any) {
			m["operation"], m["recordedResources"], m["requirementTypes"] = "unsubscribe", recorded, requirementTypes
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			wantField(t, "RecordedResources", req.RecordedResources, recorded)
			wantField(t, "RequirementTypes", req.RequirementTypes, requirementTypes)
			wantField(t, "Desired().RecordedResources", d.RecordedResources, recorded)
			wantField(t, "Desired().RequirementTypes", d.RequirementTypes, requirementTypes)
			if d.VerbAt.IsZero() || !d.VerbAt.Equal(req.CreatedAt) {
				t.Errorf("Desired().VerbAt = %v, want the request's createdAt %v", d.VerbAt, req.CreatedAt)
			}
		}},
		{"a validate without settlesAt settles at its createdAt", func(m map[string]any) { m["operation"] = "validate" },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				if d.VerbAt.IsZero() || !d.VerbAt.Equal(req.CreatedAt) {
					t.Errorf("Desired().VerbAt = %v, want createdAt %v", d.VerbAt, req.CreatedAt)
				}
			}},
		{"a subscription the engine proved never active reaches Desired as never active", func(m map[string]any) { m["neverActive"] = true },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				wantField(t, "NeverActive, Desired().NeverActive", []bool{req.NeverActive, d.NeverActive}, []bool{true, true})
			}},
		{"a subscription's own secrets reach Desired under their exact names", func(m map[string]any) {
			m["operation"], m["ownSecrets"] = "upgrade", map[string]any{"gatewayCaKey": "own-secret-not-a-real-key"}
		}, func(t *testing.T, req contract.Request, d contract.Desired) {
			want := map[string]string{"gatewayCaKey": "own-secret-not-a-real-key"}
			wantField(t, "OwnSecrets, Desired().OwnSecrets", []map[string]string{req.OwnSecrets, d.OwnSecrets}, []map[string]string{want, want})
		}},
		{"a validate the engine marks as settling a verb is decoded as settling", func(m map[string]any) { m["operation"], m["settling"] = "validate", true },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				wantField(t, "Settling", req.Settling, true)
			}},
		{"a validate without the marker settles no verb", func(m map[string]any) { m["operation"], m["settlesAt"] = "validate", settles },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				wantField(t, "Settling", req.Settling, false)
			}},
		{"a validate settles at its settlesAt", func(m map[string]any) { m["operation"], m["settlesAt"] = "validate", settles },
			func(t *testing.T, req contract.Request, d contract.Desired) {
				if !d.VerbAt.Equal(settlesAt) {
					t.Errorf("Desired().VerbAt = %v, want settlesAt %v rather than createdAt %v", d.VerbAt, settlesAt, req.CreatedAt)
				}
			}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			raw := mutateSubscribeGolden(t, tc.mutate)

			req, err := contract.DecodeRequest(raw)

			if err != nil {
				t.Fatalf("DecodeRequest: %v", err)
			}
			d := req.Desired()
			if d.SubscriptionID != req.SubscriptionID || !reflect.DeepEqual(d.Params, req.Params) {
				t.Errorf("Desired() lost the subscription or params: %+v", d)
			}
			tc.check(t, req, d)
		})
	}
}

func TestRequestDesired_IsReadOnlyOnlyOnAValidateThatSettlesNoVerb(t *testing.T) {
	for _, tc := range []struct {
		label    string
		req      contract.Request
		readOnly bool
	}{
		{"a validate without the settling marker", contract.Request{Operation: "validate"}, true},
		{"a validate naming one resource without the marker", contract.Request{Operation: "validate", Resource: "firewall"}, true},
		{"the validate that settles a verb", contract.Request{Operation: "validate", Settling: true}, false},
		{"a subscribe", contract.Request{Operation: "subscribe"}, false},
		{"an upgrade", contract.Request{Operation: "upgrade"}, false},
		{"an unsubscribe", contract.Request{Operation: "unsubscribe"}, false},
		{"a validate naming one resource that carries settling", contract.Request{Operation: "validate", Resource: "firewall", Settling: true}, true},
		{"a subscribe that carries settling", contract.Request{Operation: "subscribe", Settling: true}, false},
		{"an unsubscribe that carries settling", contract.Request{Operation: "unsubscribe", Settling: true}, false},
		{"a snapshot", contract.Request{Operation: contract.OperationSnapshot}, false},
		{"a restore", contract.Request{Operation: contract.OperationRestore}, false},
		{"a snapshot that carries settling", contract.Request{Operation: contract.OperationSnapshot, Settling: true}, false},
		{"a restore that carries settling", contract.Request{Operation: contract.OperationRestore, Settling: true}, false},
	} {
		t.Run(tc.label, func(t *testing.T) {
			wantField(t, "Desired().ReadOnly", tc.req.Desired().ReadOnly, tc.readOnly)
		})
	}
}

var requestGoldenBehaviours = []struct {
	behaviour string
	check     func(t *testing.T, req contract.Request)
}{
	{"names no resource on the request or Desired", func(t *testing.T, req contract.Request) {
		wantField(t, "Resource, Desired().Resource", []string{req.Resource, req.Desired().Resource}, []string{"", ""})
	}},
	{"names no check", func(t *testing.T, req contract.Request) { wantField(t, "CheckID", req.CheckID, "") }},
	{"names no holder, so an operator can tell that none was sent", func(t *testing.T, req contract.Request) {
		if req.Holder != nil || req.Desired().Holder != nil {
			t.Errorf("Holder, Desired().Holder = %+v, %+v; want nil", req.Holder, req.Desired().Holder)
		}
	}},
	{"decodes no resource identity", func(t *testing.T, req contract.Request) {
		if req.ResourceIdentity != nil || req.Desired().ResourceIdentity != nil {
			t.Errorf("ResourceIdentity, Desired().ResourceIdentity = %v, %v; want nil", req.ResourceIdentity, req.Desired().ResourceIdentity)
		}
	}},
	{"decodes no resource type, recorded resources or requirement types", func(t *testing.T, req contract.Request) {
		if req.ResourceType != "" || req.RecordedResources != nil || req.RequirementTypes != nil {
			t.Errorf("resourceType %q, recordedResources %v, requirementTypes %v; want none", req.ResourceType, req.RecordedResources, req.RequirementTypes)
		}
	}},
	{"reads as a subscription that may have been active, on the request and Desired", func(t *testing.T, req contract.Request) {
		wantField(t, "NeverActive, Desired().NeverActive", []bool{req.NeverActive, req.Desired().NeverActive}, []bool{false, false})
	}},
	{"hands Identity the request's identity fields", func(t *testing.T, req contract.Request) {
		wantField(t, "Identity()", req.Identity(), identityOf(req))
	}},
	{"embeds that Identity in Desired, promoting its instances", func(t *testing.T, req contract.Request) {
		d := req.Desired()
		wantField(t, "Desired().Identity", d.Identity, identityOf(req))
		wantField(t, "Desired().Instances", d.Instances, req.Instances)
	}},
	{"carries no own secrets, on the request or Desired", func(t *testing.T, req contract.Request) {
		if req.OwnSecrets != nil || req.Desired().OwnSecrets != nil {
			t.Errorf("OwnSecrets, Desired().OwnSecrets = %v, %v; want nil", req.OwnSecrets, req.Desired().OwnSecrets)
		}
	}},
	{"hands Desired the request's params and secret inputs", func(t *testing.T, req contract.Request) {
		d := req.Desired()
		wantField(t, "Desired() params, secret inputs", []any{d.Params, d.SecretInputs}, []any{req.Params, req.SecretInputs})
	}},
}

func identityOf(req contract.Request) contract.Identity {
	return contract.Identity{SubscriptionID: req.SubscriptionID, BlockID: req.BlockID, BlockVersion: req.BlockVersion,
		OrgID: req.OrgID, AppID: req.AppID, Instances: req.Instances, PriorOutputs: req.PriorOutputs, CloudIdentity: req.CloudIdentity}
}

func TestRequest_EveryValidGoldenDecodesToItsIdentityAndDesired(t *testing.T) {
	for _, name := range []string{"subscribe", "unsubscribe", "upgrade", "validate"} {
		for _, tc := range requestGoldenBehaviours {
			t.Run(name+"/"+tc.behaviour, func(t *testing.T) {
				req := decodeGolden(t, name)
				if len(req.Instances) == 0 {
					t.Fatalf("the %s golden carries no instances, so this proves nothing about what Identity carries", name)
				}

				tc.check(t, req)
			})
		}
	}
}

func TestRequest_IdentityCarriesWhatEachGoldenHoldsForItsResource(t *testing.T) {
	cases := []struct {
		label, golden string
		got           func(r contract.Request) any
		want          any
	}{
		{"subscribe carries no prior outputs", "subscribe", func(r contract.Request) any { return len(r.Identity().PriorOutputs) }, 0},
		{"subscribe carries its cloud identity", "subscribe", func(r contract.Request) any { return r.Identity().CloudIdentity != nil }, true},
		{"unsubscribe carries its prior outputs", "unsubscribe",
			func(r contract.Request) any { return r.Identity().PriorOutputs["instanceId"] }, "i-0a1b2c3d4e5f67890"},
		{"Desired carries unsubscribe's prior outputs", "unsubscribe",
			func(r contract.Request) any { return r.Desired().PriorOutputs["instanceId"] }, "i-0a1b2c3d4e5f67890"},
		{"unsubscribe carries its instance region", "unsubscribe",
			func(r contract.Request) any { return r.Identity().Instances["aws"].Config["region"] }, "eu-west-1"},
		{"Desired carries subscribe's instance region", "subscribe",
			func(r contract.Request) any { return r.Desired().Instances["aws"].Config["region"] }, "eu-west-1"},
		{"Desired carries unsubscribe's instance region", "unsubscribe",
			func(r contract.Request) any { return r.Desired().Instances["aws"].Config["region"] }, "eu-west-1"},
		{"Desired carries a logs request's binding", "logs",
			func(r contract.Request) any { return r.Desired().Bindings["docker-host"]["subscriptionId"] }, "sub_h0st5e1f2a"},
		{"Desired carries every binding of a logs request's requirement", "logs",
			func(r contract.Request) any { return len(r.Desired().BindingsAll["docker-host"]) }, 1},
		{"a logs request carries the events callback", "logs",
			func(r contract.Request) any { return r.EventsCallback.URL }, "https://api.mitstack.dev/v1/webhooks/operator-events"},
		{"Desired carries a logs request's namespace filter", "logs",
			func(r contract.Request) any { return r.Desired().LogsFilters.Own()["namespace"] }, "app-shop"},
		{"Desired carries a logs request's pod filter", "logs",
			func(r contract.Request) any { return r.Desired().LogsFilters.Own()["pod"] }, "web-7d9"},
		{"Desired carries a logs request's window", "logs",
			func(r contract.Request) any {
				f := r.Desired().LogsFilters
				return f.Since.Format(time.RFC3339) + " to " + f.Until.Format(time.RFC3339)
			}, "2026-07-15T21:10:06Z to 2026-07-15T21:15:00Z"},
		{"Desired carries a logs request's text filter as written", "logs",
			func(r contract.Request) any { return r.Desired().LogsFilters.Contains }, `timeout "db"`},
		{"Desired carries a logs request's line limit", "logs",
			func(r contract.Request) any { return r.Desired().LogsFilters.Limit }, 200},
		{"subscribe's Desired carries no logs filters", "subscribe",
			func(r contract.Request) any { return r.Desired().LogsFilters == contract.LogsFilters{} }, true},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			req := decodeGolden(t, tc.golden)

			got := tc.got(req)

			wantField(t, tc.label, got, tc.want)
		})
	}
}

func TestDecodeRequest_HandsAnOperatorTheHolderInEveryOperationWithAPurposeItDoesNotKnowAsSent(t *testing.T) {
	want := contract.Holder{ID: "hld_0001", Name: "price-list", Purpose: "workshop"}
	cases := []struct {
		operation, golden string
		needs             map[string]any
	}{
		{"subscribe", "subscribe", nil},
		{"unsubscribe", "unsubscribe", nil},
		{"upgrade", "upgrade", nil},
		{"validate", "validate", nil},
		{"logs", "logs", nil},
		{"log-values", "logs", map[string]any{"logValues": "node"}},
		{"issue", "subscribe", map[string]any{"issueAppId": "app_webapp02"}},
		{"lease", "subscribe", map[string]any{"resource": "bucket", "leaseId": "lease_0001", "caller": map[string]any{"subscriptionId": "sub_host"}}},
		{"snapshot", "snapshot", nil},
		{"restore", "restore", nil},
	}
	for _, tc := range cases {
		t.Run(tc.operation, func(t *testing.T) {
			raw := mutateGolden(t, tc.golden, func(m map[string]any) {
				maps.Copy(m, tc.needs)
				m["operation"], m["holder"] = tc.operation, map[string]any{"id": want.ID, "name": want.Name, "purpose": want.Purpose}
			})

			req, err := contract.DecodeRequest(raw)

			if err != nil {
				t.Fatalf("DecodeRequest(%s with a holder): %v", tc.operation, err)
			}
			if got := req.Desired().Holder; got == nil || *got != want {
				t.Errorf("%s: Desired().Holder = %+v, want %+v", tc.operation, got, want)
			}
		})
	}
}

func TestRequest_NoInstancesLeavesTheMapNil(t *testing.T) {
	req := contract.Request{Operation: "unsubscribe", SubscriptionID: "sub-1", BlockID: "block-1", OrgID: "org-1"}

	id, d := req.Identity(), req.Desired()

	if id.Instances != nil || d.Instances != nil {
		t.Errorf("Identity().Instances, Desired().Instances = %v, %v; want nil when the request carries none", id.Instances, d.Instances)
	}
	if got := id.Instances["aws"].Config["region"]; got != "" {
		t.Errorf("Identity().Instances[aws].Config[region] = %q, want an empty string", got)
	}
}

func TestRequestMarshal_EncodesEachResourceFieldUnderItsWireNameOnlyWhenSet(t *testing.T) {
	blockLevel := contract.Request{
		Resource:          "aws.ec2-instance",
		ResourceType:      "aws.ec2-instance",
		RecordedResources: map[string]contract.RecordedResource{"aws.vpc": {Type: "aws.vpc", Identity: map[string]string{"vpcId": "vpc-0abc"}}},
		RequirementTypes:  map[string]string{"host": "aws.ec2-instance"},
	}
	cases := []struct {
		label string
		req   contract.Request
		key   string
		want  any
	}{
		{"a resource identity", contract.Request{Resource: "firewall", ResourceIdentity: map[string]string{"groupId": "sg-0abc"}},
			"resourceIdentity", map[string]any{"groupId": "sg-0abc"}},
		{"a resource type", blockLevel, "resourceType", "aws.ec2-instance"},
		{"recorded resources", blockLevel, "recordedResources",
			map[string]any{"aws.vpc": map[string]any{"type": "aws.vpc", "identity": map[string]any{"vpcId": "vpc-0abc"}}}},
		{"requirement types", blockLevel, "requirementTypes", map[string]any{"host": "aws.ec2-instance"}},
		{"a recorded resource's state, when the engine recorded it absent", contract.Request{RecordedResources: map[string]contract.RecordedResource{
			"database": {Type: "aws.ec2-postgres-database", State: contract.Absent}}}, "recordedResources",
			map[string]any{"database": map[string]any{"type": "aws.ec2-postgres-database", "state": "absent"}}},
		{"never active, when the engine proved it", contract.Request{NeverActive: true}, "neverActive", true},
		{"own secrets", contract.Request{OwnSecrets: map[string]string{"gatewayCaKey": "own-secret-not-a-real-key"}},
			"ownSecrets", map[string]any{"gatewayCaKey": "own-secret-not-a-real-key"}},
		{"a holder", contract.Request{Holder: &contract.Holder{ID: "hld_0001", Name: "price-list", Purpose: "workshop"}},
			"holder", map[string]any{"id": "hld_0001", "name": "price-list", "purpose": "workshop"}},
		{"no holder key when none is sent", contract.Request{}, "holder", nil},
		{"no own secrets key when the subscription keeps none", contract.Request{}, "ownSecrets", nil},
		{"a resource's unsubscribing marker", contract.Request{Resource: "firewall", ResourceUnsubscribing: true}, "resourceUnsubscribing", true},
		{"a check id", contract.Request{Operation: "validate", CheckID: "chk-1"}, "checkId", "chk-1"},
		{"no state messages key when the platform holds none", contract.Request{Operation: "validate"}, "stateMessages", nil},
		{"no check id key when unset", contract.Request{Operation: "validate"}, "checkId", nil},
		{"no unsubscribing marker when unset", contract.Request{}, "resourceUnsubscribing", nil},
		{"the resources a confirmed replacement names", contract.Request{Operation: "upgrade", Replacing: true, Replace: []string{"node-fsn1"}}, "replace", []any{"node-fsn1"}},
		{"no replace key on an upgrade that replaces nothing", contract.Request{Operation: "upgrade"}, "replace", nil},
		{"the app's delete marker", contract.Request{Operation: "unsubscribe", AppDeleting: true}, "appDeleting", true},
		{"no app's delete marker outside an app's delete", contract.Request{Operation: "unsubscribe"}, "appDeleting", nil},
		{"no resource type when unset", contract.Request{}, "resourceType", nil},
		{"no never-active key when it may have been active", contract.Request{}, "neverActive", nil},
		{"the settling marker, on the validate that settles a verb", contract.Request{Operation: "validate", Settling: true}, "settling", true},
		{"no settling key on a validate that settles no verb", contract.Request{Operation: "validate"}, "settling", nil},
		{"no recorded resources when unset", contract.Request{}, "recordedResources", nil},
		{"no requirement types when unset", contract.Request{}, "requirementTypes", nil},
		{"no resource key at all for a validate naming no resource", contract.Request{Operation: "validate"}, "resource", nil},
		{"the logs filters a request sets", contract.Request{Operation: "logs", LogsFilters: contract.LogsFilters{Node: "cp-1", Limit: 200}},
			"filters", map[string]any{"node": "cp-1", "limit": float64(200)}},
		{"no filters key on a logs request that sets none", contract.Request{Operation: "logs"}, "filters", nil},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			got := marshalObject(t, tc.req)

			if tc.want == nil {
				for key := range got {
					if strings.HasPrefix(key, tc.key) {
						t.Errorf("json.Marshal(%+v) carries key %q, want no key starting %q", tc.req, key, tc.key)
					}
				}
				return
			}
			wantField(t, "encoded "+tc.key, got[tc.key], tc.want)
		})
	}
}

func dependsOnResource(t *testing.T, doc map[string]any, field string) {
	t.Helper()
	dependent := schemaAt(t, doc, doc, "dependentRequired")
	if needs, _ := dependent[field].([]any); !reflect.DeepEqual(needs, []any{"resource"}) {
		t.Errorf(`dependentRequired.%s = %v, want ["resource"]`, field, dependent[field])
	}
}

func objectOfStrings(t *testing.T, doc, node map[string]any, what string) {
	t.Helper()
	if !hasType(node, "object") {
		t.Fatalf("%s type = %v, want object", what, schemaTypes(node))
	}
	if values := schemaAt(t, doc, node, "additionalProperties"); !hasType(values, "string") {
		t.Errorf("%s values type = %v, want string", what, schemaTypes(values))
	}
}

func TestEnvelopeSchema_DeclaresEachOptionalRequestFieldByItsShape(t *testing.T) {
	doc := jsonObject(t, contract.EnvelopeSchema)
	cases := []struct {
		field string
		check func(t *testing.T, prop map[string]any)
	}{
		{"resource", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "string") {
				t.Errorf("properties.resource type = %v, want string", schemaTypes(prop))
			}
		}},
		{"resourceIdentity", func(t *testing.T, prop map[string]any) {
			objectOfStrings(t, doc, prop, "properties.resourceIdentity")
			dependsOnResource(t, doc, "resourceIdentity")
		}},
		{"resourceType", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "string") {
				t.Errorf("properties.resourceType = %v, want a string", prop)
			}
			dependsOnResource(t, doc, "resourceType")
		}},
		{"recordedResources", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "object") {
				t.Fatalf("properties.recordedResources = %v, want an object", prop)
			}
			entry := schemaAt(t, doc, prop, "additionalProperties", "properties")
			if ty, _ := entry["type"].(map[string]any); !hasType(ty, "string") {
				t.Errorf("a recorded resource's type = %v, want a string", entry["type"])
			}
			identity, _ := entry["identity"].(map[string]any)
			objectOfStrings(t, doc, identity, "a recorded resource's identity")
			state, _ := entry["state"].(map[string]any)
			if !hasType(state, "string") || !reflect.DeepEqual(state["enum"], []any{"absent"}) {
				t.Errorf("a recorded resource's state = %v, want a string whose one value is absent", entry["state"])
			}
		}},
		{"requirementTypes", func(t *testing.T, prop map[string]any) {
			objectOfStrings(t, doc, prop, "properties.requirementTypes")
		}},
		{"absences", func(t *testing.T, prop map[string]any) {
			schemaAt(t, doc, prop, "additionalProperties", "properties", "provesAbsence")
		}},
		{"settlesAt", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "string") || prop["format"] != "date-time" {
				t.Errorf("properties.settlesAt = %v, want a string of format date-time", prop)
			}
		}},
		{"neverActive", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "boolean") {
				t.Errorf("properties.neverActive type = %v, want boolean", schemaTypes(prop))
			}
		}},
		{"resourceUnsubscribing", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "boolean") {
				t.Errorf("properties.resourceUnsubscribing type = %v, want boolean", schemaTypes(prop))
			}
		}},
		{"appDeleting", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "boolean") {
				t.Errorf("properties.appDeleting type = %v, want boolean", schemaTypes(prop))
			}
		}},
		{"settling", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "boolean") {
				t.Errorf("properties.settling type = %v, want boolean", schemaTypes(prop))
			}
		}},
		{"ownSecrets", func(t *testing.T, prop map[string]any) {
			objectOfStrings(t, doc, prop, "properties.ownSecrets")
		}},
		{"holder", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "object") || !reflect.DeepEqual(sortedStrings(prop["required"]), []string{"id", "name", "purpose"}) {
				t.Errorf("properties.holder = %v, want an object requiring id, name and purpose", prop)
			}
			for _, field := range []string{"id", "name", "purpose"} {
				if f := schemaAt(t, doc, prop, "properties", field); !hasType(f, "string") || f["minLength"] != float64(1) || f["enum"] != nil {
					t.Errorf("properties.holder.%s = %v, want a non-empty string free of any list of values", field, f)
				}
			}
		}},
		{"checkId", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "string") {
				t.Errorf("properties.checkId type = %v, want string", schemaTypes(prop))
			}
		}},
		{"stateMessages", func(t *testing.T, prop map[string]any) {
			item := schemaAt(t, doc, prop, "items")
			if !hasType(prop, "array") || !hasType(item, "object") || !reflect.DeepEqual(sortedStrings(item["required"]), []string{"at", "resource", "state", "subscription"}) {
				t.Errorf("properties.stateMessages = %v, want an array of objects requiring subscription, resource, state and at", prop)
			}
			for _, field := range []string{"subscription", "resource", "state", "reason", "at", "judgedAgainst"} {
				if f := schemaAt(t, doc, item, "properties", field); !hasType(f, "string") || f["enum"] != nil {
					t.Errorf("a state message's %s = %v, want a string free of any list of values", field, f)
				}
			}
		}},
		{"leaseId", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "string") {
				t.Errorf("properties.leaseId type = %v, want string", schemaTypes(prop))
			}
		}},
		{"want", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "object") {
				t.Errorf("properties.want type = %v, want object", schemaTypes(prop))
			}
		}},
		{"purpose", func(t *testing.T, prop map[string]any) {
			if enum, _ := prop["enum"].([]any); !hasType(prop, "string") || !slices.Equal(enum, []any{contract.LeasePurposeLogs}) {
				t.Errorf("properties.purpose = %v, want a string whose enum lists %q alone", prop, contract.LeasePurposeLogs)
			}
		}},
		{"retire", func(t *testing.T, prop map[string]any) {
			if items := schemaAt(t, doc, prop, "items"); !hasType(prop, "array") || !hasType(items, "string") {
				t.Errorf("properties.retire = %v, want an array of strings", prop)
			}
		}},
		{"unit", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "string") {
				t.Errorf("properties.unit type = %v, want string", schemaTypes(prop))
			}
		}},
		{"replacing", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "boolean") {
				t.Errorf("properties.replacing type = %v, want boolean", schemaTypes(prop))
			}
		}},
		{"replace", func(t *testing.T, prop map[string]any) {
			if items := schemaAt(t, doc, prop, "items"); !hasType(prop, "array") || !hasType(items, "string") {
				t.Errorf("properties.replace = %v, want an array of strings", prop)
			}
		}},
		{"filters", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "object") {
				t.Fatalf("properties.filters type = %v, want object", schemaTypes(prop))
			}
			for field, want := range map[string]string{"node": "string", "service": "string", "since": "string", "until": "string", "contains": "string", "limit": "integer"} {
				if f := schemaAt(t, doc, prop, "properties", field); !hasType(f, want) {
					t.Errorf("properties.filters.%s type = %v, want %s", field, schemaTypes(f), want)
				}
			}
			for _, field := range []string{"since", "until"} {
				if f := schemaAt(t, doc, prop, "properties", field); f["format"] != "date-time" {
					t.Errorf("properties.filters.%s format = %v, want date-time", field, f["format"])
				}
			}
		}},
		{"answerWithin", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "integer") || prop["minimum"] != float64(1) {
				t.Errorf("properties.answerWithin = %v, want an integer of minimum 1", prop)
			}
		}},
		{"caller", func(t *testing.T, prop map[string]any) {
			if !hasType(prop, "object") {
				t.Fatalf("properties.caller type = %v, want object", schemaTypes(prop))
			}
			if sub := schemaAt(t, doc, prop, "properties", "subscriptionId"); !hasType(sub, "string") {
				t.Errorf("properties.caller.subscriptionId type = %v, want string", schemaTypes(sub))
			}
			placed := schemaAt(t, doc, prop, "properties", "placed")
			entry := schemaAt(t, doc, placed, "items", "properties")
			for _, field := range []string{"app", "blockId", "subscriptionId"} {
				if f := schemaAt(t, doc, entry, field); !hasType(f, "string") {
					t.Errorf("properties.caller.placed[].%s type = %v, want string", field, schemaTypes(f))
				}
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.field, func(t *testing.T) {
			prop := schemaAt(t, doc, doc, "properties", tc.field)

			if slices.Contains(sortedStrings(doc["required"]), tc.field) {
				t.Errorf("envelope.schema.json requires %q, but a request without it must stay valid", tc.field)
			}
			tc.check(t, prop)
		})
	}
}

func TestEnvelopeSchema_IsVersion2_0_0(t *testing.T) {
	doc := jsonObject(t, contract.EnvelopeSchema)

	if doc["version"] != "2.0.0" {
		t.Errorf("envelope.schema.json version = %v, want 2.0.0", doc["version"])
	}
}

func TestEnvelopeSchema_ListsTheSnapshotAndRestoreOperations(t *testing.T) {
	doc := jsonObject(t, contract.EnvelopeSchema)
	operation, _ := doc["properties"].(map[string]any)["operation"].(map[string]any)
	enum, _ := operation["enum"].([]any)

	for _, op := range []string{"snapshot", "restore"} {
		if !slices.Contains(enum, any(op)) {
			t.Errorf("envelope.schema.json operation enum = %v, want it to list %q", operation["enum"], op)
		}
	}
}

func TestEnvelopeSchema_ListsTheLeaseOperation(t *testing.T) {
	doc := jsonObject(t, contract.EnvelopeSchema)
	operation, _ := doc["properties"].(map[string]any)["operation"].(map[string]any)

	if enum, _ := operation["enum"].([]any); !slices.Contains(enum, any("lease")) {
		t.Errorf("envelope.schema.json operation enum = %v, want it to list \"lease\"", operation["enum"])
	}
}

func TestEnvelopeSchema_RequiresLogValuesOnALogValuesRequest(t *testing.T) {
	doc := jsonObject(t, contract.EnvelopeSchema)
	rules, _ := doc["allOf"].([]any)

	for _, rule := range rules {
		rule, _ := rule.(map[string]any)
		condition, _ := json.Marshal(rule["if"])
		then, _ := rule["then"].(map[string]any)
		required, _ := then["required"].([]any)
		if strings.Contains(string(condition), `"const":"log-values"`) && slices.Contains(required, any("logValues")) {
			return
		}
	}
	t.Errorf("envelope.schema.json allOf = %v, want a rule requiring logValues when the operation is log-values, as DecodeRequest does", rules)
}

func TestEnvelopeSchema_ListsTheLogsOperation(t *testing.T) {
	doc := jsonObject(t, contract.EnvelopeSchema)
	operation, _ := doc["properties"].(map[string]any)["operation"].(map[string]any)

	if enum, _ := operation["enum"].([]any); !slices.Contains(enum, any("logs")) {
		t.Errorf("envelope.schema.json operation enum = %v, want it to list \"logs\"", operation["enum"])
	}
}

func TestDesired_AttestedAbsentCountsOnlyAWholeAttestationOfThatBindingsSubscription(t *testing.T) {
	whole := contract.Absence{Observer: "o", Resource: "r", ReadAbsentAt: time.Unix(1, 0), ProvesAbsence: true}
	for name, tc := range map[string]struct {
		sub string
		a   contract.Absence
	}{
		"a whole attestation":                                {"sub_host", whole},
		"a whole attestation of a host bound by bindingsAll": {"sub_all", whole},
		"another subscription":                               {"sub_other", whole},
		"no proof":                                           {"sub_host", contract.Absence{Observer: "o", Resource: "r", ReadAbsentAt: time.Unix(1, 0)}},
		"no observer":                                        {"sub_host", contract.Absence{Resource: "r", ReadAbsentAt: time.Unix(1, 0), ProvesAbsence: true}},
		"no resource":                                        {"sub_host", contract.Absence{Observer: "o", ReadAbsentAt: time.Unix(1, 0), ProvesAbsence: true}},
		"no time":                                            {"sub_host", contract.Absence{Observer: "o", Resource: "r", ProvesAbsence: true}},
	} {
		t.Run(name, func(t *testing.T) {
			req := contract.Request{Bindings: map[string]map[string]string{"host": {"subscriptionId": "sub_host"}}, BindingsAll: map[string][]map[string]string{"host": {{"subscriptionId": "sub_all"}}}, Absences: map[string]contract.Absence{"host": tc.a}}

			got, ok := req.Desired().AttestedAbsent(tc.sub)

			if want := tc.a == whole && tc.sub != "sub_other"; ok != want || (ok && got != whole) {
				t.Errorf("AttestedAbsent(%q) = %v, %v; want found %v", tc.sub, got, ok, want)
			}
		})
	}
}

func leaseBody(t *testing.T, mutate func(m map[string]any)) []byte {
	t.Helper()
	m := map[string]any{
		"operation": "lease", "subscriptionId": "sub_provider", "blockId": "hcloud-docker-host", "orgId": "org_acme",
		"nonce": "n0nce-lease-0001", "createdAt": "2026-07-15T21:15:06Z",
		"resource": "hetzner.backup-bucket", "leaseId": "lease_0001",
		"want":   map[string]any{"signals": "metrics,logs"},
		"retire": []string{"tok_old_1", "tok_old_2"},
		"caller": map[string]any{"subscriptionId": "sub_host", "placed": []map[string]any{
			{"app": "shop", "blockId": "docker-mariadb", "subscriptionId": "sub_db"},
			{"app": "shop", "blockId": "docker-app-slice", "subscriptionId": "sub_slice"},
		}},
	}
	if mutate != nil {
		mutate(m)
	}
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal(lease body): %v", err)
	}
	return raw
}

func TestDecodeRequest_ReadsALeaseNamingItsResourceItsCallerAndWhatItWants(t *testing.T) {
	raw := leaseBody(t, nil)

	req, err := contract.DecodeRequest(raw)

	if err != nil {
		t.Fatalf("DecodeRequest(lease): %v", err)
	}
	want := contract.LeaseRequest{
		ID: "lease_0001", Resource: "hetzner.backup-bucket", Want: json.RawMessage(`{"signals":"metrics,logs"}`), Retire: []string{"tok_old_1", "tok_old_2"},
		Caller: contract.LeaseCaller{SubscriptionID: "sub_host", Placed: []contract.Placed{
			{App: "shop", BlockID: "docker-mariadb", SubscriptionID: "sub_db"},
			{App: "shop", BlockID: "docker-app-slice", SubscriptionID: "sub_slice"},
		}},
	}
	if got := req.Lease(); !reflect.DeepEqual(got, want) {
		t.Errorf("DecodeRequest(lease).Lease() =\n%+v\nwant\n%+v", got, want)
	}
	if req.Operation != contract.OperationLease {
		t.Errorf("operation = %q, want %q", req.Operation, contract.OperationLease)
	}
}

func TestDecodeRequest_ReadsTheLogsPurposeTheEngineSetsOnALease(t *testing.T) {
	raw := leaseBody(t, func(m map[string]any) { m["purpose"] = "logs" })

	req, err := contract.DecodeRequest(raw)

	if err != nil {
		t.Fatalf("DecodeRequest(a lease for the logs purpose): %v", err)
	}
	if got := req.Lease().Purpose; got != contract.LeasePurposeLogs {
		t.Errorf("DecodeRequest(a lease for the logs purpose).Lease().Purpose = %q, want %q", got, contract.LeasePurposeLogs)
	}
}

func TestDecodeRequest_LeavesThePurposeEmptyOnALeaseThatNamesNone(t *testing.T) {
	req, err := contract.DecodeRequest(leaseBody(t, nil))

	if err != nil {
		t.Fatalf("DecodeRequest(lease): %v", err)
	}
	if got := req.Lease().Purpose; got != "" {
		t.Errorf("DecodeRequest(a lease naming no purpose).Lease().Purpose = %q, want empty", got)
	}
}

func TestDecodeRequest_KeepsAPurposeInsideWantOutOfTheLeasesPurpose(t *testing.T) {
	raw := leaseBody(t, func(m map[string]any) {
		m["want"] = map[string]any{"signals": "logs", "access": "read", "purpose": "logs"}
	})

	req, err := contract.DecodeRequest(raw)

	if err != nil {
		t.Fatalf("DecodeRequest(a lease whose want names a purpose): %v", err)
	}
	if got := req.Lease().Purpose; got != "" {
		t.Errorf("DecodeRequest(a lease whose want alone names a purpose).Lease().Purpose = %q, want empty, since the caller writes want", got)
	}
}

func TestDecodeRequest_AcceptsALeaseThatOnlyRetiresCredentials(t *testing.T) {
	raw := leaseBody(t, func(m map[string]any) { delete(m, "leaseId"); delete(m, "want"); delete(m, "caller") })

	req, err := contract.DecodeRequest(raw)

	if err != nil {
		t.Fatalf("DecodeRequest(a lease with retire alone): %v", err)
	}
	if got := req.Lease(); got.ID != "" || !slices.Equal(got.Retire, []string{"tok_old_1", "tok_old_2"}) {
		t.Errorf("Lease() = %+v, want no id and the two credentials to retire", got)
	}
}

func TestDecodeRequest_RefusesALeaseMissingWhatItNeeds(t *testing.T) {
	cases := []struct {
		label  string
		mutate func(m map[string]any)
		wants  []string
	}{
		{"no resource", func(m map[string]any) { delete(m, "resource") }, []string{`"resource"`}},
		{"an empty resource", func(m map[string]any) { m["resource"] = "" }, []string{`"resource"`}},
		{"neither a lease id nor credentials to retire", func(m map[string]any) { delete(m, "leaseId"); delete(m, "retire") }, []string{`"leaseId"`, `"retire"`}},
		{"a credential to retire named by an empty handle", func(m map[string]any) { m["retire"] = []string{"tok_old_1", ""} }, []string{`"retire"`}},
		{"a lease id and no caller", func(m map[string]any) { delete(m, "caller") }, []string{`"caller.subscriptionId"`}},
		{"a caller naming no subscription", func(m map[string]any) { m["caller"] = map[string]any{"placed": []any{}} }, []string{`"caller.subscriptionId"`}},
		{"want that is not an object", func(m map[string]any) { m["want"] = "metrics" }, []string{`"want"`}},
		{"retire that is not a list", func(m map[string]any) { m["retire"] = "tok_old_1" }, []string{`"retire"`}},
		{"a purpose the contract does not name", func(m map[string]any) { m["purpose"] = "admin" }, []string{`"purpose"`, `"admin"`}},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			_, err := contract.DecodeRequest(leaseBody(t, tc.mutate))

			requireErrorNaming(t, "DecodeRequest(lease)", err, tc.wants...)
		})
	}
}

func TestDecodeRequest_RefusesARequestWhoseOperationIsRun(t *testing.T) {
	m := jsonObject(t, kittest.Golden(t, "subscribe"))
	m["operation"], m["runId"], m["command"] = "run", "run_4c1e9a7f2b3d", "php bin/add-user.php alice@example.com"
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatalf("json.Marshal(run body): %v", err)
	}

	_, err = contract.DecodeRequest(raw)

	requireErrorNaming(t, "DecodeRequest(run)", err, `"operation"`, `got "run"`)
}

func TestDecodeRequest_ReadsTheUnitAndTheReplacementMarkerOfASnapshotAndARestore(t *testing.T) {
	cases := []struct {
		golden       string
		wantHandover string
	}{
		{"snapshot", ""},
		{"restore", "hnd_0001"},
	}
	for _, tc := range cases {
		t.Run(tc.golden, func(t *testing.T) {
			req := decodeGolden(t, tc.golden)

			if req.Operation != tc.golden || req.Unit != "app-data" || !req.Replacing {
				t.Errorf("the %s golden decodes to operation %q, unit %q, replacing %v; want %q, \"app-data\", true", tc.golden, req.Operation, req.Unit, req.Replacing, tc.golden)
			}
			if got := req.PriorOutputs[contract.HandoverOutputKey("app-data")]; got != tc.wantHandover {
				t.Errorf("the %s golden carries the handover %q under priorOutputs[%q]; want %q", tc.golden, got, contract.HandoverOutputKey("app-data"), tc.wantHandover)
			}
			if d := req.Desired(); d.Replacing != req.Replacing {
				t.Errorf("Desired().Replacing = %v for a request sent during a replacement, want %v", d.Replacing, req.Replacing)
			}
		})
	}
}

func TestDecodeRequest_ARequestOutsideAReplacementCarriesNoMarker(t *testing.T) {
	req := decodeGolden(t, "upgrade")

	if req.Replacing || req.Desired().Replacing {
		t.Errorf("the upgrade golden sent outside a replacement decodes with replacing set: request %v, desired %v", req.Replacing, req.Desired().Replacing)
	}
}

func TestDecodeRequest_RefusesASnapshotOrARestoreNamingNoUnit(t *testing.T) {
	for _, operation := range []string{contract.OperationSnapshot, contract.OperationRestore} {
		for label, unit := range map[string]any{"no unit": nil, "an empty unit": ""} {
			t.Run(operation+" with "+label, func(t *testing.T) {
				raw := mutateGolden(t, operation, func(m map[string]any) {
					if unit == nil {
						delete(m, "unit")
						return
					}
					m["unit"] = unit
				})

				_, err := contract.DecodeRequest(raw)

				requireErrorNaming(t, "DecodeRequest("+operation+")", err, `"unit"`)
			})
		}
	}
}

func TestHandoverOutputKey_NamesTheUnitItHandsOver(t *testing.T) {
	for unit, want := range map[string]string{"app-data": "handover.app-data", "vault": "handover.vault"} {
		if got := contract.HandoverOutputKey(unit); got != want {
			t.Errorf("HandoverOutputKey(%q) = %q, want %q", unit, got, want)
		}
	}
}

func TestRequest_SecretValuesKeepsEachSecretApartByWhereTheRequestCarriesIt(t *testing.T) {
	req := contract.Request{
		Secrets:           map[string]map[string]string{"github": {"token": "ghs-token", "owner": "acme-co", "unset": ""}, "db": {"password": "db-password"}},
		SecretInputs:      map[string]string{"apiKey": "input-key"},
		AppSecrets:        map[string]string{"APP_KEY": "app-key", "APP_URL": ""},
		OwnSecrets:        map[string]string{"caKey": "own-ca-key"},
		EnteredCredential: map[string]string{"token": "entered-token"},
		OBO:               "obo-token",
		EventsCallback:    &contract.EventsCallback{URL: "https://events.example", Token: "events-token"},
	}

	fromRequest, fromDesired := req.SecretValues(), req.Desired().SecretValues()

	want := contract.SecretValues{
		Connections: []string{"acme-co", "db-password", "ghs-token"}, SecretInputs: []string{"input-key"}, AppSecrets: []string{"app-key"},
		OwnSecrets: []string{"own-ca-key"}, Credentials: []string{"entered-token", "events-token", "obo-token"},
	}
	if !reflect.DeepEqual(fromRequest, want) {
		t.Errorf("Request.SecretValues() = %+v\nwant %+v, each part sorted and no empty value", fromRequest, want)
	}
	if want.Credentials = nil; !reflect.DeepEqual(fromDesired, want) {
		t.Errorf("Desired.SecretValues() = %+v\nwant %+v, every part but the request's own credentials", fromDesired, want)
	}
	if all := fromRequest.All(); !slices.Equal(all, slices.Concat(want.Connections, want.SecretInputs, want.AppSecrets, want.OwnSecrets, []string{"entered-token", "events-token", "obo-token"})) {
		t.Errorf("All() = %q, want every part's values", all)
	}
}

func TestRequest_CallLimitIsAnswerWithinOrTheContractsLimitForItsVerb(t *testing.T) {
	cases := []struct {
		label        string
		operation    string
		answerWithin int
		want         time.Duration
	}{
		{"a subscribe carrying answerWithin 90 has 90 seconds", "subscribe", 90, 90 * time.Second},
		{"an unsubscribe carrying answerWithin 600 has 600 seconds", "unsubscribe", 600, 10 * time.Minute},
		{"a subscribe without answerWithin has the verb limit", "subscribe", 0, contract.VerbTimeout},
		{"an upgrade without answerWithin has the verb limit", "upgrade", 0, contract.VerbTimeout},
		{"a validate without answerWithin has the verb limit", "validate", 0, contract.VerbTimeout},
		{"an unsubscribe without answerWithin has the unsubscribe limit", "unsubscribe", 0, contract.UnsubscribeTimeout},
	}
	for _, tc := range cases {
		t.Run(tc.label, func(t *testing.T) {
			req := contract.Request{Operation: tc.operation, AnswerWithin: tc.answerWithin}

			got := req.CallLimit()

			if got != tc.want {
				t.Errorf("Request{Operation: %q, AnswerWithin: %d}.CallLimit() = %v; want %v", tc.operation, tc.answerWithin, got, tc.want)
			}
		})
	}
}

func TestContract_HoldsThePlatformsCallLimitsAndTheAnswerMargin(t *testing.T) {
	limits := map[string]time.Duration{"verb": contract.VerbTimeout, "unsubscribe": contract.UnsubscribeTimeout, "margin": contract.AnswerMargin}

	want := map[string]time.Duration{"verb": 2 * time.Minute, "unsubscribe": 10 * time.Minute, "margin": 15 * time.Second}

	if !reflect.DeepEqual(limits, want) {
		t.Errorf("contract limits = %v; want %v", limits, want)
	}
}
