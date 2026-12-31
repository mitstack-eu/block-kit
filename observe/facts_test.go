package observe_test

// A fact the platform does not hold, holds only older or holds in a shape its reader cannot use is a FactNotReadError and never an absence, and a cluster that states facts reads the same as one that sends them in a node report.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
	"github.com/mitstack-eu/block-kit/observe"
)

var _ handler.Observer = observe.FactReported{}

const factCluster = "sub-cluster"

// stated is a cluster's facts by name, answered as the platform answers them.
type stated map[string]contract.Fact

func (s stated) Fact(_ context.Context, ask observe.FactAsk) (contract.Fact, error) {
	fact, held := s[ask.Name]
	switch {
	case !held || ask.Source != factCluster:
		return fact, &observe.FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: observe.FactNeverStated}
	case fact.At.Before(ask.NotBefore):
		return fact, &observe.FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: observe.FactTooOld, At: fact.At}
	}
	return fact, nil
}

func notRead(err error) observe.FactReason {
	var missing *observe.FactNotReadError
	if !errors.As(err, &missing) {
		return ""
	}
	return missing.Reason
}

// recordedCluster is one cluster as its node report gives it, with a namespace of sub-1 and one Application it applied.
const recordedCluster = `{"madeAt":"2026-10-07T12:00:30Z",
 "subscriptionResources":[{"namespace":"","kind":"Namespace","name":"app-alpha","subscription":"sub-1"}],
 "subscriptionResourcesComplete":false,"subscriptionResourceKinds":["Namespace"],
 "argocd":{"applications":[{"name":"alpha","sync":"Synced","revision":"4f1c","resources":[
   {"group":"apps","kind":"Deployment","namespace":"app-alpha","name":"web","sync":"Synced","health":"Degraded","message":"it does not start"}]},
  {"name":"beta","sync":"OutOfSync","revision":null,"resources":[]}]}}`

// bothForms gives recordedCluster to the reader of the node reports and to the reader of the facts.
func bothForms(t *testing.T) (observe.NodeReported, observe.FactReported) {
	t.Helper()
	var body struct {
		MadeAt time.Time
		ArgoCD struct{ Applications []json.RawMessage }
	}
	if err := json.Unmarshal([]byte(recordedCluster), &body); err != nil {
		t.Fatal(err)
	}
	facts := stated{
		contract.FactSubscriptionObjects:          {Value: json.RawMessage(`{"names":["sub-1"],"complete":false,"kinds":["Namespace"]}`), At: body.MadeAt},
		contract.SubscriptionObjectsFact("sub-1"): {Value: json.RawMessage(recordedCluster), At: body.MadeAt},
	}
	for i, name := range []string{"alpha", "beta"} {
		facts[contract.AppliedObjectsFact(name)] = contract.Fact{Name: contract.AppliedObjectsFact(name), Value: body.ArgoCD.Applications[i], At: body.MadeAt}
	}
	reports := &fakeReports{reports: []observe.NodeReport{{ReceivedAt: verbAt.Add(time.Minute), Body: json.RawMessage(recordedCluster)}}}
	return observe.NodeReported{API: reports}, observe.FactReported{API: facts}
}

func clusterRef(identity map[string]string) contract.ResourceRef {
	r := refFor("kubernetes.object", identity)
	r.Desired.VerbAt = verbAt
	r.Identity["clusterSubscription"] = factCluster
	return r
}

func TestFactReported_AnswersWhatNodeReportedAnswersForTheSameCluster(t *testing.T) {
	byReport, byFacts := bothForms(t)
	for name, tc := range map[string]struct {
		identity map[string]string
		want     contract.State
		health   string
	}{
		"a labelled object it lists":               {map[string]string{"kind": "Namespace", "name": "app-alpha"}, contract.Present, observe.HealthUnknown},
		"one of a kind read whole, not listed":     {map[string]string{"kind": "Namespace", "name": "app-gone"}, contract.Absent, observe.HealthUnknown},
		"one of a kind not read whole, not listed": {map[string]string{"kind": "Secret", "name": "app-gone"}, contract.Unknown, observe.HealthUnknown},
		"an object an Application applied":         {map[string]string{"kind": "Deployment.apps", "namespace": "app-alpha", "name": "web", "argocdApplication": "alpha"}, contract.Present, "Degraded"},
		"one a Synced Application does not list":   {map[string]string{"kind": "Service", "name": "gone", "argocdApplication": "alpha"}, contract.Absent, observe.HealthUnknown},
		"one an unsynced Application lacks":        {map[string]string{"kind": "Service", "name": "gone", "argocdApplication": "beta"}, contract.Unknown, observe.HealthUnknown},
		"one of an Application nobody reports":     {map[string]string{"kind": "Service", "name": "gone", "argocdApplication": "gamma"}, contract.Unknown, observe.HealthUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			old, oldHealth, oldErr := byReport.ObserveHealth(t.Context(), clusterRef(tc.identity))
			got, health, err := byFacts.ObserveHealth(t.Context(), clusterRef(tc.identity))

			if old.State != tc.want || oldHealth.Status != tc.health || oldErr != nil {
				t.Fatalf("the node report reads %+v with %+v, %v; want %s with the health %s", old, oldHealth, oldErr, tc.want, tc.health)
			}
			if got.State != old.State || health != oldHealth || err != nil {
				t.Errorf("the facts read %+v with %+v, %v; want the node report's %s with %+v", got, health, err, old.State, oldHealth)
			}
		})
	}
	for _, app := range []string{"alpha", "beta", "gamma"} {
		old, oldWhy, _ := byReport.ArgoCDApplication(t.Context(), clusterRef(map[string]string{}).Desired, factCluster, app)
		got, why, err := byFacts.ArgoCDApplication(t.Context(), clusterRef(map[string]string{}).Desired, factCluster, app)

		if !reflect.DeepEqual(got, old) || (why == "") != (oldWhy == "") || err != nil {
			t.Errorf("the facts give the Application %s as %+v, %q, %v; want the node report's %+v, %q", app, got, why, err, old, oldWhy)
		}
	}
}

func TestFactReported_AFactThatIsMissingTooOldOrUnreadableIsUnknownAndNeverAbsent(t *testing.T) {
	const (
		listed   = `{"names":["sub-1","sub-2"],"complete":true}`
		unlisted = `{"names":["sub-2"],"complete":true}`
		holding  = `{"subscriptionResources":[{"kind":"Namespace","name":"app-gone","subscription":"sub-1"}],"subscriptionResourcesComplete":true}`
		empty    = `{"subscriptionResources":[],"subscriptionResourcesComplete":true}`
		failed   = `{"exitStatus":1,"stderr":"Unauthorized"}`
	)
	gone := map[string]string{"kind": "Namespace", "name": "app-gone"}
	report := &fakeReports{reports: []observe.NodeReport{{ReceivedAt: verbAt.Add(time.Minute), Body: json.RawMessage(recordedCluster)}}}
	reported, nobody := observe.NodeReported{API: report}, observe.NodeReported{}
	never := contract.Fact{}
	at := func(seconds int, value string) contract.Fact {
		return contract.Fact{Value: json.RawMessage(value), At: verbAt.Add(time.Duration(seconds) * time.Second)}
	}
	for name, tc := range map[string]struct {
		index, own contract.Fact
		fallback   observe.NodeReported
		want       contract.State
		detail     string
	}{
		"no index and no fact":                          {never, never, nobody, contract.Unknown, "never stated"},
		"no index and no fact, but a node report":       {never, never, reported, contract.Absent, ""},
		"listed, with the object":                       {at(60, listed), at(60, holding), nobody, contract.Present, ""},
		"listed, with an empty list":                    {at(60, listed), at(60, empty), nobody, contract.Absent, ""},
		"listed by a newer index, with the object":      {at(90, listed), at(60, holding), nobody, contract.Present, ""},
		"listed by a newer index, with an empty list":   {at(90, listed), at(60, empty), nobody, contract.Absent, ""},
		"listed, its own fact still to come":            {at(60, listed), never, reported, contract.Unknown, "not stated yet"},
		"listed, its own fact from before the verb":     {at(60, listed), at(-1, holding), reported, contract.Unknown, "older than"},
		"listed, its own fact from the very verb":       {at(60, listed), at(0, holding), reported, contract.Unknown, "older than"},
		"listed, its own fact a failed reading":         {at(60, listed), at(60, failed), reported, contract.Unknown, "cannot be read"},
		"listed, its own fact without a list":           {at(60, listed), at(60, `{"subscriptionResources":{"exitStatus":1},"subscriptionResourcesComplete":true}`), reported, contract.Unknown, "could not list"},
		"not listed":                                    {at(60, unlisted), never, nobody, contract.Absent, ""},
		"not listed since its own fact was read":        {at(90, unlisted), at(60, holding), nobody, contract.Absent, ""},
		"not listed before its own fact was read":       {at(60, unlisted), at(90, holding), nobody, contract.Present, ""},
		"not listed in the very round of its own fact":  {at(60, unlisted), at(60, holding), nobody, contract.Present, ""},
		"not listed before a failed reading of its own": {at(60, unlisted), at(90, failed), nobody, contract.Unknown, "cannot be read"},
		"not listed, its kind read whole":               {at(60, `{"names":[],"kinds":["Namespace"]}`), never, nobody, contract.Absent, ""},
		"not listed, its kind not read whole":           {at(60, `{"names":[],"kinds":["Secret"]}`), never, reported, contract.Unknown, `"Namespace"`},
		"an index from before the verb":                 {at(-1, unlisted), never, reported, contract.Unknown, "older than"},
		"an index from the very verb":                   {at(0, unlisted), never, reported, contract.Unknown, "older than"},
		"an old index, its own fact read since":         {at(-1, listed), at(60, empty), nobody, contract.Absent, ""},
		"an index of null":                              {at(60, `null`), never, reported, contract.Unknown, "cannot be read"},
		"an index without names":                        {at(60, `{"complete":true}`), never, reported, contract.Unknown, "cannot be read"},
		"an index whose reading failed":                 {at(60, failed), never, reported, contract.Unknown, "cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			facts := stated{}
			for fact, held := range map[string]contract.Fact{contract.FactSubscriptionObjects: tc.index, contract.SubscriptionObjectsFact("sub-1"): tc.own} {
				if held.Value != nil {
					facts[fact] = held
				}
			}

			got, err := observe.FactReported{API: facts, Fallback: tc.fallback}.ObserveResource(t.Context(), clusterRef(gone))

			if got.State != tc.want || !strings.Contains(got.StatusDetail, tc.detail) || err != nil {
				t.Errorf("an object with %s observes as %+v, %v; want %s saying %q", name, got, err, tc.want, tc.detail)
			}
		})
	}
}

func TestReadIndexed_GivesTheValueOfAThingItsIndexNamesAndTellsOfOneThatIsGone(t *testing.T) {
	facts := stated{
		contract.FactDatabases:              {Value: json.RawMessage(`{"names":["app-alpha"],"complete":true}`), At: verbAt},
		contract.DatabasesFact("app-alpha"): {Value: json.RawMessage(`["orders"]`), At: verbAt},
	}
	for namespace, want := range map[string]observe.IndexedFact[[]string]{
		"app-alpha": {Value: []string{"orders"}, At: verbAt},
		"app-gone":  {Gone: true, At: verbAt},
	} {
		got, err := observe.ReadIndexed[[]string](t.Context(), facts, observe.IndexedAsk{Source: factCluster, Index: contract.FactDatabases, Name: namespace, NotBefore: verbAt})

		if !reflect.DeepEqual(got, want) || err != nil {
			t.Errorf("the databases of %s read as %+v, %v; want %+v", namespace, got, err, want)
		}
	}
}

func TestReadFact_GivesAValueItsReaderCannotUseItsOwnReason(t *testing.T) {
	type room struct{ FreeMemory string }
	for value, want := range map[string]observe.FactReason{
		`{"freeMemory":"6Gi"}`: "",
		`{}`:                   "",
		`null`:                 observe.FactUnreadable,
		`["6Gi"]`:              observe.FactUnreadable,
		`{"exitStatus":1,"stderr":"no such file"}`: observe.FactUnreadable,
	} {
		facts := stated{"capacity": {Value: json.RawMessage(value), At: verbAt}}

		got, readAt, err := observe.ReadFact[room](t.Context(), facts, observe.FactAsk{Source: factCluster, Name: "capacity"})

		if notRead(err) != want || (err == nil) != (want == "") || err == nil && !readAt.Equal(verbAt) {
			t.Errorf("reading %s gave %+v at %v, %v; want the reason %q", value, got, readAt, err, want)
		}
	}
}

func factsClient(t *testing.T, handle http.HandlerFunc) (observe.FactsClient, context.Context) {
	reports, ctx := clientOf(t, handle)
	return observe.FactsClient(reports), ctx
}

func TestFactsClient_TellsAFactNotHeldAndAnOlderOneFromAPlatformThatCannotAnswer(t *testing.T) {
	const older, heldUntil = "2026-10-07T11:00:00Z", "2026-10-07T11:30:00Z"
	for name, tc := range map[string]struct {
		status int
		body   string
		reason observe.FactReason
		at     string
	}{
		"never stated":               {404, `{"error":"none","code":"fact_not_found"}`, observe.FactNeverStated, ""},
		"only an older one":          {409, `{"error":"old","code":"fact_too_old","at":"` + older + `"}`, observe.FactTooOld, older},
		"one that held for longer":   {409, `{"error":"old","code":"fact_too_old","at":"` + older + `","holdsAt":"` + heldUntil + `"}`, observe.FactTooOld, heldUntil},
		"a route it does not have":   {404, `404 page not found`, "", ""},
		"a source it does not read":  {403, `{"error":"the token's subscription is not bound to this source"}`, "", ""},
		"a platform that is failing": {500, `{}`, "", ""},
		"an answer without a value":  {200, `{"name":"nodes"}`, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			client, ctx := factsClient(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})

			_, err := client.Fact(ctx, observe.FactAsk{Source: factCluster, Name: contract.FactNodes})

			if err == nil || notRead(err) != tc.reason || strings.Contains(err.Error(), callbackToken) {
				t.Fatalf("an answer of %d %s gave %v; want an error of the reason %q that carries no token", tc.status, tc.body, err, tc.reason)
			}
			var missing *observe.FactNotReadError
			if errors.As(err, &missing) && tc.at != "" && missing.At.Format(time.RFC3339) != tc.at {
				t.Errorf("an older fact is named with the time %v; want %s", missing.At, tc.at)
			}
		})
	}
}

func TestReadFact_GivesTheTimeUntilWhichItsSourceSaidTheFactHolds(t *testing.T) {
	const readAt, heldUntil = "2026-10-07T12:00:30Z", "2026-10-07T12:05:00Z"
	for name, tc := range map[string]struct {
		more, value, want string
		reason            observe.FactReason
	}{
		"held since it was read":                    {`,"holdsAt":"` + heldUntil + `"`, `[]`, heldUntil, ""},
		"not held past its reading":                 {`,"holdsAt":"` + readAt + `"`, `[]`, readAt, ""},
		"from a platform that states no such time":  {``, `[]`, readAt, ""},
		"a reading that failed and holds as failed": {`,"holdsAt":"` + heldUntil + `"`, `null`, heldUntil, observe.FactUnreadable},
	} {
		t.Run(name, func(t *testing.T) {
			client, ctx := factsClient(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"name":"volumes","value":` + tc.value + `,"at":"` + readAt + `"` + tc.more + `}`))
			})

			_, at, err := observe.ReadFact[[]string](ctx, client, observe.FactAsk{Source: factCluster, Name: contract.FactVolumes})

			var missing *observe.FactNotReadError
			if errors.As(err, &missing) {
				at = missing.At
			}
			if notRead(err) != tc.reason || at.Format(time.RFC3339) != tc.want {
				t.Errorf("reading it gave the time %v, %v; want %s with the reason %q", at, err, tc.want, tc.reason)
			}
		})
	}
}

func TestReadIndexed_AThingItsSourceStoppedListingIsGoneHoweverLongItHeldBefore(t *testing.T) {
	for name, tc := range map[string]struct {
		index, own string
		gone       bool
	}{
		"its index changed after it last held": {`"at":"2026-10-07T12:06:00Z","holdsAt":"2026-10-07T12:20:00Z"`, `"at":"2026-10-07T12:00:30Z","holdsAt":"2026-10-07T12:05:00Z"`, true},
		"both hold until the same reading":     {`"at":"2026-10-07T12:00:30Z","holdsAt":"2026-10-07T12:20:00Z"`, `"at":"2026-10-07T12:06:00Z","holdsAt":"2026-10-07T12:20:00Z"`, false},
	} {
		t.Run(name, func(t *testing.T) {
			client, ctx := factsClient(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Query().Get("name") == contract.FactPods {
					_, _ = w.Write([]byte(`{"name":"pods","value":{"names":[],"complete":true},` + tc.index + `}`))
					return
				}
				_, _ = w.Write([]byte(`{"name":"pods/app-alpha","value":["web"],` + tc.own + `}`))
			})

			got, err := observe.ReadIndexed[[]string](ctx, client, observe.IndexedAsk{Source: factCluster, Index: contract.FactPods, Name: "app-alpha"})

			if got.Gone != tc.gone || err != nil || got.At.Format(time.TimeOnly) != "12:20:00" {
				t.Errorf("its pods read as %+v, %v; want gone %v at 12:20:00", got, err, tc.gone)
			}
		})
	}
}

func TestFactsClient_ReadsAValueOfTheLargestLengthWhoseAnswerEscapesEveryCharacter(t *testing.T) {
	text := strings.Repeat("<", 256<<10-2)
	client, ctx := factsClient(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"name":"nodes","value":"` + strings.ReplaceAll(text, "<", `\u003c`) + `","at":"2026-10-07T12:00:30Z"}`))
	})

	got, _, err := observe.ReadFact[string](ctx, client, observe.FactAsk{Source: factCluster, Name: contract.FactNodes})

	if got != text || err != nil {
		t.Errorf("a value of 256 KiB reads as %d bytes, %v; want its %d", len(got), err, len(text))
	}
}

func TestFactsClient_AsksForTheNameAndTheOldestTimeWithTheCallbacksTokenOnceInASnapshot(t *testing.T) {
	var asked []string
	client, ctx := factsClient(t, func(w http.ResponseWriter, r *http.Request) {
		asked = append(asked, r.Header.Get("Authorization")+" "+r.URL.Path+" "+r.URL.Query().Encode())
		_, _ = w.Write([]byte(`{"name":"pods/app-alpha","value":[],"at":"2026-10-07T12:00:30Z"}`))
	})
	ask := observe.FactAsk{Source: factCluster, Name: contract.PodsFact("app-alpha"), NotBefore: verbAt}
	snapshot := reqcache.Snapshot(ctx)

	first, err := client.Fact(snapshot, ask)
	second, again := client.Fact(snapshot, ask)

	want := contract.Fact{Name: "pods/app-alpha", Value: json.RawMessage(`[]`), At: verbAt.Add(30 * time.Second)}
	if !reflect.DeepEqual(first, want) || !reflect.DeepEqual(second, want) || err != nil || again != nil {
		t.Errorf("Fact = %+v, %v and then %+v, %v; want %+v twice", first, err, second, again, want)
	}
	query := url.Values{"name": {"pods/app-alpha"}, "notBefore": {"2026-10-07T12:00:00Z"}}.Encode()
	if one := []string{"Bearer " + callbackToken + " /v1/subscriptions/" + factCluster + "/source-facts " + query}; !reflect.DeepEqual(asked, one) {
		t.Errorf("reading one fact twice in a snapshot asked %q; want %q", asked, one)
	}
}
