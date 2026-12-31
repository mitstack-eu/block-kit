package platformstandin_test

// The stand-in keeps the newest fact of each name, refuses a fact, a read and a changed key set as the platform does, and answers a block's observer from what it kept.

import (
	"crypto/ed25519"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/events"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/observe"
)

func fact(name, value, at string) string {
	return fmt.Sprintf(`{"name":%q,"value":%s,"at":%q}`, name, value, at)
}

// factRequest is a request of no message with facts, and with more members after them.
func factRequest(more string, facts ...string) string {
	return strings.Replace(stateRequest(at(0)), `"messages":[]`, `"messages":[],"facts":[`+strings.Join(facts, ",")+`]`+more, 1)
}

func (s sender) read(t *testing.T, query string) answer {
	t.Helper()
	return call(t, s.standIn, http.MethodGet, "/v1/subscriptions/"+subscription+"/source-facts?"+query, readerToken, nil, "")
}

func TestSourceFacts_ABlocksObserverReadsAClustersFreeRoomWithTheTimeItWasReadAt(t *testing.T) {
	s := newSender(t)
	served := httptest.NewTLSServer(s.standIn)
	t.Cleanup(served.Close)
	ctx := events.WithEnvelope(t.Context(), events.Envelope{Callback: &events.Callback{URL: served.URL + "/v1/webhooks/operator-events", Token: readerToken}})
	readAt := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond)
	s.say(t, factRequest("", fact(contract.FactNodes, `[{"name":"worker-1","freeMemory":"6Gi"}]`, readAt.Format(time.RFC3339Nano))))
	type node struct{ Name, FreeMemory string }

	free, readTime, err := observe.ReadFact[[]node](ctx, observe.FactsClient{HTTPClient: served.Client()}, observe.FactAsk{Source: subscription, Name: contract.FactNodes, NotBefore: readAt})

	if err != nil || !reflect.DeepEqual(free, []node{{"worker-1", "6Gi"}}) || !readTime.Equal(readAt) {
		t.Errorf("reading the cluster's free room gave %+v at %v, %v; want 6Gi on worker-1 at %v", free, readTime, err, readAt)
	}
}

func TestSourceFacts_AnObjectWhoseIndexArrivesARequestBeforeItsListIsUnknownUntilTheListIsThere(t *testing.T) {
	s := newSender(t)
	served := httptest.NewTLSServer(s.standIn)
	t.Cleanup(served.Close)
	ctx := events.WithEnvelope(t.Context(), events.Envelope{Callback: &events.Callback{URL: served.URL + "/v1/webhooks/operator-events", Token: readerToken}})
	observer := observe.FactReported{API: observe.FactsClient{HTTPClient: served.Client()}}
	ref := contract.ResourceRef{
		Desired:  contract.Desired{Identity: contract.Identity{SubscriptionID: boundApp}, VerbAt: time.Now().Add(-time.Minute)},
		Name:     "web",
		Identity: map[string]string{"clusterSubscription": subscription, "kind": "Namespace", "name": "app-shop"},
	}
	readAt := at(30 * time.Second)

	s.say(t, factRequest("", fact(contract.FactSubscriptionObjects, `{"names":["`+boundApp+`"],"complete":true}`, readAt)))
	between, betweenErr := observer.ObserveResource(ctx, ref)
	s.say(t, factRequest("", fact(contract.SubscriptionObjectsFact(boundApp), `{"subscriptionResources":[{"kind":"Namespace","name":"app-shop","subscription":"`+boundApp+`"}],"subscriptionResourcesComplete":true}`, readAt)))
	after, afterErr := observer.ObserveResource(ctx, ref)

	if between.State != contract.Unknown || betweenErr != nil {
		t.Errorf("with the index alone the object observes as %+v, %v; want it unknown", between, betweenErr)
	}
	if after.State != contract.Present || afterErr != nil {
		t.Errorf("with its list there too the object observes as %+v, %v; want it present", after, afterErr)
	}
}

func TestSourceFacts_AnswersTheNewestFactAndEachReadItRefusesWithThePlatformsCode(t *testing.T) {
	s := newSender(t)
	newest := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	s.say(t, factRequest("", fact("nodes", `1`, at(3*time.Minute)), fact("nodes", `{"free":2}`, newest), fact("nodes", `3`, at(2*time.Minute))))
	path := "/v1/subscriptions/" + subscription + "/source-facts?name=nodes"
	for name, tc := range map[string]struct {
		path, token string
		status      int
		want        map[string]any
	}{
		"the newest by its own time":       {path, readerToken, 200, map[string]any{"name": "nodes", "value": map[string]any{"free": 2.0}, "at": newest}},
		"one of the very time asked for":   {path + "&notBefore=" + newest, readerToken, 200, map[string]any{"name": "nodes", "value": map[string]any{"free": 2.0}, "at": newest}},
		"a newer one than there is":        {path + "&notBefore=" + at(0), readerToken, 409, map[string]any{"error": "the source's newest fact of this name is older than notBefore", "code": "fact_too_old", "at": newest}},
		"a name never stated":              {strings.Replace(path, "nodes", "runners", 1), readerToken, 404, map[string]any{"error": "mitstack holds no fact of this name from the source", "code": "fact_not_found"}},
		"another token":                    {path, "another", 401, map[string]any{"error": "source facts read refused"}},
		"a source the token does not read": {strings.Replace(path, subscription, "sub_none", 1), readerToken, 403, map[string]any{"error": "the token's subscription is not bound to this source"}},
		"no name":                          {strings.Replace(path, "nodes", "", 1), readerToken, 400, map[string]any{"error": "name must be 1 to 200 characters without control characters"}},
		"a notBefore that is no time":      {path + "&notBefore=today", readerToken, 400, map[string]any{"error": "notBefore must be a time in RFC 3339 form"}},
		"a query that cannot be decoded":   {path + "&notBefore=%zz", readerToken, 400, map[string]any{"error": "the query cannot be decoded"}},
	} {
		t.Run(name, func(t *testing.T) {
			got := call(t, s.standIn, http.MethodGet, tc.path, tc.token, nil, "")

			if got.Status != tc.status || !reflect.DeepEqual(got.Body, tc.want) {
				t.Errorf("GET %s answered %d %v; want %d %v", tc.path, got.Status, got.Body, tc.status, tc.want)
			}
		})
	}
}

func TestSourceFacts_ARefusedFactIsNamedAndTheOneBesideItCounts(t *testing.T) {
	const noObject, noName = "the fact is not an object with a text name, a value and a text at", "the name is not 1 to 200 characters without control characters"
	now := at(0)
	for name, tc := range map[string]struct{ fact, named, reason string }{
		"text and no object":          {`"pods"`, "", noObject},
		"a number for a name":         {`{"name":1,"value":1,"at":"` + now + `"}`, "", noObject},
		"a name over 200 characters":  {fact(strings.Repeat("é", 201), "1", now), "", noName},
		"no value":                    {`{"name":"pods","at":"` + now + `"}`, "pods", "the fact has no value"},
		"a value over 64 KiB":         {fact("pods", `"`+strings.Repeat("x", 64<<10)+`"`, now), "pods", "the value is over 64 KiB"},
		"a value that is no text":     {fact("pods", "\"\xff\"", now), "pods", "the value is not valid UTF-8"},
		"no time":                     {`{"name":"pods","value":1}`, "pods", "at is not a time in RFC 3339 form"},
		"a time two minutes too late": {fact("pods", "1", at(-2*time.Minute)), "pods", "at lies ahead of mitstack's clock"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)

			got := s.say(t, factRequest("", tc.fact, fact("runners", "12", now)))

			want := []any{map[string]any{"index": 0.0, "name": tc.named, "reason": tc.reason}}
			if got.Status != http.StatusOK || !reflect.DeepEqual(got.Body["refusedFacts"], want) {
				t.Errorf("the fact %.60s answered %d %v; want 200 with it refused as %v", tc.fact, got.Status, got.Body, want)
			}
			if beside := s.read(t, "name=runners"); beside.Body["value"] != 12.0 {
				t.Errorf("the fact beside the refused one reads as %d %v; want 12", beside.Status, beside.Body)
			}
		})
	}
}

func TestSourceFacts_FactsThatAreNoListOrTooManyRefuseTheRequestWhole(t *testing.T) {
	s := newSender(t)
	many := make([]string, 1001)
	for i := range many {
		many[i] = fact(fmt.Sprintf("fact-%d", i), "1", at(0))
	}
	for name, tc := range map[string]struct{ body, want string }{
		"an object":  {strings.Replace(factRequest(""), `"facts":[]`, `"facts":{}`, 1), `an array "messages", and "complete" true or false and "facts" an array if they are there`},
		"1001 facts": {factRequest("", many...), "one request holds at most 1000 facts"},
	} {
		got := s.say(t, tc.body)

		if text, _ := got.Body["error"].(string); got.Status != http.StatusBadRequest || !strings.HasSuffix(text, tc.want) {
			t.Errorf("%s answered %d %v; want 400 ending in %q", name, got.Status, got.Body, tc.want)
		}
	}
}

func TestStateMessages_ASenderChangesItsKeyOnlyWithAProofByTheOldOne(t *testing.T) {
	next := newKey(t)
	set := string(reportproof.KeySet(kid, next.Public().(ed25519.PublicKey)))
	proofBy := func(key ed25519.PrivateKey) string {
		proof, err := reportproof.SignKeySet(key, kid, []byte(set), origin, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		return `,"jwksProof":"` + proof + `"`
	}
	const badSet = "keySet is not a set of 1 to 16 public keys, each with a kid and a kty, of at most 16 KiB"
	for name, tc := range map[string]struct {
		set     string
		proof   func(old ed25519.PrivateKey) string
		refused string
	}{
		"with the old key's proof": {set, proofBy, ""},
		"without a proof":          {set, func(ed25519.PrivateKey) string { return "" }, "it carries no jwksProof"},
		"with the new key's proof": {set, func(ed25519.PrivateKey) string { return proofBy(next) }, "its jwksProof is not a token signed by a key in the published set"},
		"to a private key":         {strings.Replace(set, `"x":`, `"d":"c2VjcmV0","x":`, 1), proofBy, badSet},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			body := factRequest(`,"keySet":`+tc.set+tc.proof(s.key), fact("nodes", "1", at(0)))
			moved := sender{s.standIn, s.token, next}

			byNew := moved.say(t, body)
			byOld := s.say(t, body)

			if tc.refused == "" && (byNew.Status != http.StatusOK || byNew.Body["keySetRefused"] != nil || byOld.Status != http.StatusUnauthorized) {
				t.Errorf("a proven change answered the new key %d %v and then the old one %d; want 200 without a refusal, then 401", byNew.Status, byNew.Body, byOld.Status)
			}
			want := "the request needs a valid Mitstack-Report-Proof of its body, and the key set it states is refused: " + tc.refused
			if tc.refused != "" && (byNew.Status != http.StatusUnauthorized || byNew.Body["error"] != want || byOld.Status != http.StatusOK || byOld.Body["keySetRefused"] != tc.refused) {
				t.Errorf("a refused change answered the new key %d %v and the old one %d %v; want 401 %q and 200 with the refusal", byNew.Status, byNew.Body, byOld.Status, byOld.Body, want)
			}
		})
	}
}

func TestStateMessages_ASendersFirstKeySetIsPinnedOnceItsOwnKeySignsAWholeRequest(t *testing.T) {
	standIn, token := enrolled(t)
	first := sender{standIn, token, newKey(t)}
	keySet := `,"keySet":` + string(reportproof.KeySet(kid, first.key.Public().(ed25519.PublicKey)))
	noTime := strings.Replace(factRequest(keySet), `"sentAt"`, `"sentBy"`, 1)
	another := sender{standIn, token, newKey(t)}

	unfit := first.say(t, noTime)
	stranger := another.say(t, factRequest(keySet))
	silent := first.say(t, factRequest(""))
	pinned := first.say(t, factRequest(keySet))
	again := first.say(t, factRequest(""))

	got := []int{unfit.Status, stranger.Status, silent.Status, pinned.Status, again.Status}
	if want := []int{400, 401, 503, 200, 200}; !reflect.DeepEqual(got, want) {
		t.Errorf("a request without a time, one by a stranger's key, one without a set, the first whole one and the next answered %v; want %v", got, want)
	}
}
