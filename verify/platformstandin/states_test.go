package platformstandin_test

// The stand-in judges state messages as the platform does, one by one, and gives a test each request it took.

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

const boundApp = "sub_app"

// sender is an enrolled sender whose key set the stand-in holds and to which boundApp is bound.
type sender struct {
	standIn *platformstandin.Platform
	token   string
	key     ed25519.PrivateKey
}

func newSender(t *testing.T) sender {
	t.Helper()
	standIn, token := enrolled(t)
	s := sender{standIn: standIn, token: token, key: newKey(t)}
	send(t, standIn, token, report(s.key), s.key)
	if got := call(t, standIn, http.MethodPut, platformstandin.BindPath(subscription, boundApp), readerToken, nil, ""); got.Status != http.StatusNoContent {
		t.Fatalf("binding answered %d %v; want 204", got.Status, got.Body)
	}
	return s
}

func (s sender) say(t *testing.T, body string) answer {
	t.Helper()
	return call(t, s.standIn, http.MethodPost, "/v1/state-messages", s.token, []byte(body), reportproof.Sign(s.key, kid, []byte(body), origin, time.Now()))
}

func at(past time.Duration) string { return time.Now().Add(-past).UTC().Format(time.RFC3339Nano) }

func stateRequest(sentAt string, messages ...string) string {
	return `{"sentAt":"` + sentAt + `","nextBy":"` + at(-12*time.Minute) + `","messages":[` + strings.Join(messages, ",") + `]}`
}

func stateMessage(subscription, state, reason, at string) string {
	return fmt.Sprintf(`{"subscription":%q,"resource":"web","state":%q,"reason":%q,"at":%q}`, subscription, state, reason, at)
}

func TestStateMessages_CountsWhatIsNewWhatIsNotAndWhatIsRefused(t *testing.T) {
	s := newSender(t)
	first := s.say(t, stateRequest(at(time.Minute), stateMessage(boundApp, "down", "gone", at(2*time.Minute)), stateMessage(subscription, "ok", "", at(2*time.Minute)), stateMessage("sub_stranger", "ok", "", at(2*time.Minute))))

	second := s.say(t, stateRequest(at(0), stateMessage(boundApp, "down", "gone", at(0)), stateMessage(subscription, "degraded", "older", at(3*time.Minute))))

	refused, _ := json.Marshal(first.Body["refused"])
	want := `[{"index":2,"reason":"the subscription is neither the sender's own nor bound to it","resource":"web","subscription":"sub_stranger"}]`
	if first.Status != http.StatusOK || first.Body["stored"] != 2.0 || first.Body["unchanged"] != 0.0 || string(refused) != want {
		t.Errorf("two new messages and a stranger's answered %d %v; want 200 with 2 stored and refused %s", first.Status, first.Body, want)
	}
	if second.Status != http.StatusOK || second.Body["stored"] != 0.0 || second.Body["unchanged"] != 2.0 || len(second.Body["refused"].([]any)) != 0 {
		t.Errorf("a repeated state and an older one answered %d %v; want 200 with 2 unchanged", second.Status, second.Body)
	}
}

func TestStateMessages_RefusesOneMessageWithThePlatformsReason(t *testing.T) {
	s := newSender(t)
	now := at(0)
	for name, tc := range map[string]struct{ message, want string }{
		"a list for a message":     {`[]`, "the message is not an object of text fields"},
		"a number for a state":     {`{"subscription":"sub_app","resource":"web","state":1,"at":"` + now + `"}`, "the message is not an object of text fields"},
		"no resource":              {`{"subscription":"sub_app","state":"ok","at":"` + now + `"}`, "the subscription or the resource is not a name"},
		"a name of 201 characters": {stateMessage(strings.Repeat("s", 201), "ok", "", now), "the subscription or the resource is not a name"},
		"the state unknown":        {stateMessage(boundApp, "unknown", "who knows", now), "the state is not one of ok, degraded, down and changing"},
		"a blank reason":           {stateMessage(boundApp, "down", " ", now), "a state other than ok needs a reason"},
		"a reason of 257":          {stateMessage(boundApp, "down", strings.Repeat("é", 257), now), "the reason is over 256 characters"},
		"a line break in a reason": {stateMessage(boundApp, "down", "a\nb", now), "the reason holds a control character"},
		"a long judgedAgainst":     {strings.Replace(stateMessage(boundApp, "ok", "", now), `"at"`, `"judgedAgainst":"`+strings.Repeat("x", 257)+`","at"`, 1), "judgedAgainst is over 256 characters or holds a control character"},
		"an at that is no time":    {stateMessage(boundApp, "ok", "", "today"), "at is not a time in RFC 3339 form"},
		"an at two minutes ahead":  {stateMessage(boundApp, "ok", "", at(-2*time.Minute)), "at lies ahead of mitstack's clock"},
	} {
		t.Run(name, func(t *testing.T) {
			got := s.say(t, stateRequest(now, tc.message))

			refused, _ := got.Body["refused"].([]any)
			if got.Status != http.StatusOK || len(refused) != 1 || refused[0].(map[string]any)["reason"] != tc.want {
				t.Errorf("the message %.80s answered %d %v; want 200 with it refused as %q", tc.message, got.Status, got.Body, tc.want)
			}
		})
	}
}

func TestStateMessages_RefusesAWholeRequestAsThePlatformDoes(t *testing.T) {
	s := newSender(t)
	unreported, unreportedToken := enrolled(t)
	good := stateRequest(at(0))
	proof := func(body string) string { return reportproof.Sign(s.key, kid, []byte(body), origin, time.Now()) }
	ahead := stateRequest(at(-2 * time.Minute))
	many := stateRequest(at(0), strings.Repeat("1,", 10_000)+"1")
	shape := `the body must be a JSON object with "sentAt", "nextBy" and an array "messages", and "complete" true or false and "facts" an array if they are there`
	for name, tc := range map[string]struct {
		standIn           http.Handler
		token, body, sign string
		status            int
		want              string
		code              any
	}{
		"an unknown token":           {s.standIn, "another", good, proof(good), 401, "report token not recognised", nil},
		"a proof of another body":    {s.standIn, s.token, good, proof("{}"), 401, "the request needs a valid Mitstack-Report-Proof of its body", nil},
		"no proof":                   {s.standIn, s.token, good, "", 401, "the request needs a valid Mitstack-Report-Proof of its body", nil},
		"no key set reported yet":    {unreported, unreportedToken, good, proof(good), 503, "no key set recorded to check the signature against", nil},
		"a body over 1 MiB":          {s.standIn, s.token, strings.Repeat(" ", 1<<20) + good, "", 413, "state messages body is over 1 MiB", nil},
		"no messages":                {s.standIn, s.token, `{}`, proof(`{}`), 400, shape, nil},
		"10,001 messages":            {s.standIn, s.token, many, proof(many), 400, "one request holds at most 10000 messages", nil},
		"a sentAt two minutes ahead": {s.standIn, s.token, ahead, proof(ahead), 400, "sentAt lies ahead of mitstack's clock", "sent_at_ahead"},
	} {
		t.Run(name, func(t *testing.T) {
			got := call(t, tc.standIn, http.MethodPost, "/v1/state-messages", tc.token, []byte(tc.body), tc.sign)

			if got.Status != tc.status || got.Body["error"] != tc.want || got.Body["code"] != tc.code {
				t.Errorf("the request answered %d %v; want %d with the error %q and the code %v", got.Status, got.Body, tc.status, tc.want, tc.code)
			}
		})
	}
	for name, times := range map[string][2]string{
		"a sentAt that is no time": {"today", at(0)}, "a nextBy before sentAt": {at(0), at(time.Minute)},
	} {
		t.Run(name, func(t *testing.T) {
			got := s.say(t, `{"sentAt":"`+times[0]+`","nextBy":"`+times[1]+`","messages":[]}`)

			if got.Status != http.StatusBadRequest || got.Body["code"] != nil {
				t.Errorf("sentAt %s and nextBy %s answered %d %v; want 400 without a code", times[0], times[1], got.Status, got.Body)
			}
		})
	}
}

func TestStateMessages_AsksForThirtySecondsWhileNoKeySetIsReported(t *testing.T) {
	standIn, token := enrolled(t)
	req := httptest.NewRequest(http.MethodPost, "/v1/state-messages", strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()

	standIn.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") != "30" {
		t.Errorf("a sender that has reported no key set got %d with Retry-After %q; want 503 with 30", rec.Code, rec.Header().Get("Retry-After"))
	}
}

func TestNextStateRequest_HoldsUntilTheNextTakenRequestAndGivesItsExactBodyAndRefusals(t *testing.T) {
	s := newSender(t)
	refused, first, second := `{}`, stateRequest(at(time.Minute)), stateRequest(at(0), stateMessage("sub_stranger", "ok", "", at(0)))
	s.say(t, refused)
	s.say(t, first)
	held := make(chan *httptest.ResponseRecorder)
	go func() {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, platformstandin.NextStateRequestPath(subscription)+"?after=1", nil)
		req.Header.Set("Authorization", "Bearer "+readerToken)
		rec := httptest.NewRecorder()
		s.standIn.ServeHTTP(rec, req)
		held <- rec
	}()

	s.say(t, second)
	rec := <-held

	var got platformstandin.ReceivedStateRequest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || got.Sequence != 2 || string(got.Body) != second {
		t.Errorf("waiting past request 1 answered %d %s; want request 2 with the body %s", rec.Code, rec.Body, second)
	}
	if len(got.Refused) != 1 || got.Refused[0].Subscription != "sub_stranger" {
		t.Errorf("a request with a stranger's message was kept with the refusals %+v; want that one", got.Refused)
	}
}

func TestNextStateRequest_And_Bind_AnswerWhatTheyCannotServe(t *testing.T) {
	s := newSender(t)
	ended, end := context.WithCancel(t.Context())
	end()
	for name, tc := range map[string]struct {
		method, path, token string
		want                int
	}{
		"a reader without the stand-in's token":        {http.MethodGet, platformstandin.NextStateRequestPath(subscription), "another", 401},
		"a binder without the stand-in's token":        {http.MethodPut, platformstandin.BindPath(subscription, boundApp), "another", 401},
		"an after that is no whole number":             {http.MethodGet, platformstandin.NextStateRequestPath(subscription) + "?after=x", readerToken, 400},
		"a wait on a subscription nobody published":    {http.MethodGet, platformstandin.NextStateRequestPath("sub_none"), readerToken, 404},
		"a binding to a subscription nobody published": {http.MethodPut, platformstandin.BindPath("sub_none", boundApp), readerToken, 404},
		"a wait that ends first":                       {http.MethodGet, platformstandin.NextStateRequestPath(subscription), readerToken, 503},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(ended, tc.method, tc.path, nil)
			req.Header.Set("Authorization", "Bearer "+tc.token)
			rec := httptest.NewRecorder()

			s.standIn.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Errorf("%s %s answered %s %s; want %d", tc.method, tc.path, strconv.Itoa(rec.Code), rec.Body, tc.want)
			}
		})
	}
}
