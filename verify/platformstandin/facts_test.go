package platformstandin_test

// The stand-in keeps the newest fact of each name, refuses a fact, a read and a changed key set as the platform does, and answers a block's observer from what it kept.

import (
	"crypto/ed25519"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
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
func factRequest(more string, facts ...string) string { return factRequestSent(at(0), more, facts...) }

func factRequestSent(sentAt, more string, facts ...string) string {
	return strings.Replace(stateRequest(sentAt), `"messages":[]`, `"messages":[],"facts":[`+strings.Join(facts, ",")+`]`+more, 1)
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
		"the newest by its own time":       {path, readerToken, 200, map[string]any{"name": "nodes", "value": map[string]any{"free": 2.0}, "at": newest, "holdsAt": newest}},
		"one of the very time asked for":   {path + "&notBefore=" + newest, readerToken, 200, map[string]any{"name": "nodes", "value": map[string]any{"free": 2.0}, "at": newest, "holdsAt": newest}},
		"a newer one than there is":        {path + "&notBefore=" + at(0), readerToken, 409, map[string]any{"error": "the source's newest fact of this name is older than notBefore", "code": "fact_too_old", "at": newest, "holdsAt": newest}},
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

func TestSourceFacts_ARefusedFactIsNamedItsOlderValueIsNotVouchedForAndTheOneBesideItCounts(t *testing.T) {
	const noObject, noName = "the fact is not an object with a text name, a value and a text at", "the name is not 1 to 200 characters without control characters"
	const olderValue = "a fact of this request is refused, so mitstack may hold an older value of it"
	now, read := at(0), time.Now().Add(-time.Hour).UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	for name, tc := range map[string]struct{ fact, named, reason string }{
		"text and no object":          {`"pods"`, "", noObject},
		"a number for a name":         {`{"name":1,"value":1,"at":"` + now + `"}`, "", noObject},
		"a name over 200 characters":  {fact(strings.Repeat("é", 201), "1", now), "", noName},
		"no value":                    {`{"name":"pods","at":"` + now + `"}`, "pods", "the fact has no value"},
		"a value over 256 KiB":        {fact("pods", `"`+strings.Repeat("x", 256<<10-1)+`"`, now), "pods", "the value is over 256 KiB"},
		"a value that is no text":     {fact("pods", "\"\xff\"", now), "pods", "the value is not valid UTF-8"},
		"no time":                     {`{"name":"pods","value":1}`, "pods", "at is not a time in RFC 3339 form"},
		"a time two minutes too late": {fact("pods", "1", at(-2*time.Minute)), "pods", "at lies ahead of mitstack's clock"},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			s.say(t, factRequest(`,"complete":true`, fact("pods", "1", read)))

			got := s.say(t, factRequest(`,"factsHoldAt":"`+now+`"`, tc.fact, fact("runners", "12", now)))

			want := []any{map[string]any{"index": 0.0, "name": tc.named, "reason": tc.reason}}
			if got.Status != http.StatusOK || !reflect.DeepEqual(got.Body["refusedFacts"], want) || got.Body["factsHoldAtRefused"] != olderValue {
				t.Errorf("the fact %.60s answered %d %v; want 200 with it refused as %v and factsHoldAt as %q", tc.fact, got.Status, got.Body, want, olderValue)
			}
			if older := s.read(t, "name=pods"); older.Body["holdsAt"] != read {
				t.Errorf("the older value of a refused fact reads as %d %v; want it to hold at %s", older.Status, older.Body, read)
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

func TestSourceFacts_ATimeASenderVouchesForCountsForWhatItStatedBeforeItAndSinceTheListItWasGivenFor(t *testing.T) {
	const complete = `,"complete":true`
	s := newSender(t)
	read, held, later, last := at(10*time.Minute), at(5*time.Minute), at(time.Minute), at(30*time.Second)
	holds := func(at string) string { return `,"factsHoldAt":"` + at + `"` }
	sent := func(secondsAgo int, more string, facts ...string) string {
		return factRequestSent(at(time.Duration(secondsAgo)*time.Second), more, facts...)
	}
	for _, step := range []struct {
		request string
		refused any
		want    map[string]string
	}{
		{sent(20, holds(held), fact("nodes", "1", read)), "the sender has sent no complete list yet", map[string]string{"nodes": read}},
		{sent(19, complete, fact("left-out", "1", read), fact("nodes", "1", read)), nil, nil},
		{sent(18, complete, fact("nodes", "1", read)), nil, nil},
		{sent(17, "", fact("in-a-second-request", "1", read)), nil, nil},
		{sent(16, holds(held), fact("beside-the-time", "1", read)), nil, map[string]string{"left-out": read, "nodes": held, "in-a-second-request": held, "beside-the-time": read}},
		{sent(15, holds(at(7*time.Minute))), "factsHoldAt is before the time the sender vouched for last", map[string]string{"nodes": held, "beside-the-time": read}},
		{sent(14, holds(later)), nil, map[string]string{"left-out": read, "nodes": later, "beside-the-time": later}},
		{sent(13, complete+holds(last)), "a request that starts a complete list vouches for no fact", map[string]string{"nodes": later}},
		{sent(14, holds(last)), "the request was not sent after the sender's newest complete list", map[string]string{"nodes": later}},
		{sent(60, complete), nil, map[string]string{"nodes": later}},
		{sent(12, holds(last)), "vouching waits for the sender's next complete list", map[string]string{"nodes": later}},
		{sent(11, complete, fact("pods", "1", read)), nil, nil},
		{sent(10, holds(last)), nil, map[string]string{"nodes": read, "pods": last}},
	} {
		if got := s.say(t, step.request); got.Status != http.StatusOK || got.Body["factsHoldAtRefused"] != step.refused {
			t.Fatalf("%s answered %d %v; want 200 with factsHoldAt refused as %v", step.request, got.Status, got.Body, step.refused)
		}
		for name, want := range step.want {
			got := s.read(t, "name="+name)

			text, _ := got.Body["holdsAt"].(string)
			holdsAt, _ := time.Parse(time.RFC3339, text)
			if wanted, _ := time.Parse(time.RFC3339, want); !holdsAt.Equal(wanted.Truncate(time.Microsecond)) {
				t.Errorf("after %s the fact %s reads as %d %v; want it to hold at %s", step.request, name, got.Status, got.Body, want)
			}
		}
	}
}

func TestSourceFacts_AVouchedTimeThePlatformCannotUseIsRefusedAloneAndMovesNothing(t *testing.T) {
	const noTime = "factsHoldAt is not a time in RFC 3339 form"
	for name, tc := range map[string]struct {
		stated  string
		refused any
	}{
		"two minutes ahead of the platform's clock": {`"` + at(-2*time.Minute) + `"`, "factsHoldAt lies ahead of mitstack's clock"},
		"text that is no time":                      {`"yesterday"`, noTime},
		"a number":                                  {`12`, noTime},
		"null, which states none":                   {`null`, nil},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			read := time.Now().Add(-time.Minute).UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
			s.say(t, factRequest(`,"complete":true`, fact("nodes", "1", read)))

			got := s.say(t, factRequest(`,"factsHoldAt":`+tc.stated, fact("pods", "3", read)))

			if got.Status != http.StatusOK || got.Body["factsHoldAtRefused"] != tc.refused || got.Body["refusedFacts"] != nil {
				t.Errorf("factsHoldAt %s answered %d %v; want 200 with it alone refused as %v", tc.stated, got.Status, got.Body, tc.refused)
			}
			if nodes, pods := s.read(t, "name=nodes"), s.read(t, "name=pods"); nodes.Body["holdsAt"] != read || pods.Body["value"] != 3.0 {
				t.Errorf("then nodes reads as %v and pods as %v; want nodes held at %s and pods stored", nodes.Body, pods.Body, read)
			}
		})
	}
}

func TestSourceFacts_PastTenThousandNamesOr64MiBOfValuesTheOneStatedLongestAgoLeavesAndTheAnswerCountsIt(t *testing.T) {
	for name, tc := range map[string]struct {
		facts, inOne int
		value        string
	}{
		"10,001 names":          {10_001, 1000, "1"},
		"257 values of 256 KiB": {257, 3, `"` + strings.Repeat("x", 256<<10-2) + `"`},
	} {
		t.Run(name, func(t *testing.T) {
			s := newSender(t)
			facts := make([]string, tc.facts)
			for i := range facts {
				facts[i] = fact(fmt.Sprintf("fact-%d", i), tc.value, at(time.Minute))
			}

			s.say(t, factRequest("", facts[0]))
			var dropped []any
			for batch := range slices.Chunk(facts[1:], tc.inOne) {
				got := s.say(t, factRequest("", batch...))
				if got.Status != http.StatusOK || got.Body["refusedFacts"] != nil {
					t.Fatalf("%d facts answered %d %v; want 200 with none refused", len(batch), got.Status, got.Body)
				}
				if got.Body["factsDropped"] != nil {
					dropped = append(dropped, got.Body["factsDropped"])
				}
			}

			if !reflect.DeepEqual(dropped, []any{1.0}) {
				t.Errorf("the answers counted %v facts dropped; want 1 in one of them", dropped)
			}
			if first, second := s.read(t, "name=fact-0"), s.read(t, "name=fact-1"); first.Status != http.StatusNotFound || second.Status != http.StatusOK {
				t.Errorf("the first fact answers %d and the second %d; want 404 and 200", first.Status, second.Status)
			}
		})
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
