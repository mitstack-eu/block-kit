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
	facts := stated{contract.SubscriptionObjectsFact("sub-1"): {Name: contract.SubscriptionObjectsFact("sub-1"), Value: json.RawMessage(recordedCluster), At: body.MadeAt}}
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
	gone := map[string]string{"kind": "Namespace", "name": "app-gone"}
	report := &fakeReports{reports: []observe.NodeReport{{ReceivedAt: verbAt.Add(time.Minute), Body: json.RawMessage(recordedCluster)}}}
	statedFor := func(subscription string, after time.Duration, value string) stated {
		return stated{contract.SubscriptionObjectsFact(subscription): {Value: json.RawMessage(value), At: verbAt.Add(after)}}
	}
	statedAt := func(after time.Duration, value string) stated { return statedFor("sub-1", after, value) }
	for name, tc := range map[string]struct {
		facts    stated
		fallback observe.NodeReported
		want     contract.State
		detail   string
	}{
		"never stated":                       {stated{}, observe.NodeReported{}, contract.Unknown, "never stated"},
		"read before the verb":               {statedAt(-time.Second, recordedCluster), observe.NodeReported{API: report}, contract.Unknown, "older than"},
		"read at the very verb":              {statedAt(0, recordedCluster), observe.NodeReported{API: report}, contract.Unknown, "older than"},
		"a reading that failed":              {statedAt(time.Minute, `{"exitStatus":1,"stderr":"Unauthorized"}`), observe.NodeReported{API: report}, contract.Unknown, "cannot be read"},
		"no list of objects":                 {statedAt(time.Minute, `{"subscriptionResources":{"exitStatus":1},"subscriptionResourcesComplete":true}`), observe.NodeReported{API: report}, contract.Unknown, "could not list"},
		"never stated, but in a node report": {stated{}, observe.NodeReported{API: report}, contract.Absent, ""},
		"stated for another subscription":    {statedFor("sub-2", time.Minute, recordedCluster), observe.NodeReported{}, contract.Unknown, "never stated"},
		"stated as an empty list":            {statedAt(time.Minute, `{"subscriptionResources":[],"subscriptionResourcesComplete":true}`), observe.NodeReported{}, contract.Absent, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := observe.FactReported{API: tc.facts, Fallback: tc.fallback}.ObserveResource(t.Context(), clusterRef(gone))

			if got.State != tc.want || !strings.Contains(got.StatusDetail, tc.detail) || err != nil {
				t.Errorf("an object whose fact is %s observes as %+v, %v; want %s saying %q", name, got, err, tc.want, tc.detail)
			}
		})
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
	return observe.FactsClient{HTTPClient: reports.HTTPClient}, ctx
}

func TestFactsClient_TellsAFactNotHeldAndAnOlderOneFromAPlatformThatCannotAnswer(t *testing.T) {
	const older = "2026-10-07T11:00:00Z"
	for name, tc := range map[string]struct {
		status int
		body   string
		reason observe.FactReason
		at     string
	}{
		"never stated":               {404, `{"error":"none","code":"fact_not_found"}`, observe.FactNeverStated, ""},
		"only an older one":          {409, `{"error":"old","code":"fact_too_old","at":"` + older + `"}`, observe.FactTooOld, older},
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
