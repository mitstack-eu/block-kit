// The sender meets the platform's stand-in, a mitstack that stays silent and a server that answers wrong, and never logs a token, a proof or a body.
package statesender_test

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base32"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost/dockerhosttest"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/helpers/statesender"
	"github.com/mitstack-eu/block-kit/observe"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

const (
	origin       = "https://mitstack.test"
	readerToken  = "reader-token-of-this-test"
	reportToken  = "abababababababababababababababababababababababababababababababab"
	subscription = "sub_host"
	bound        = "sub_app"
	kid          = "host"
)

type sent struct {
	SentAt      time.Time               `json:"sentAt"`
	NextBy      time.Time               `json:"nextBy"`
	Complete    bool                    `json:"complete"`
	Messages    []contract.StateMessage `json:"messages"`
	FactsHoldAt time.Time               `json:"factsHoldAt"`
}

func decode(t *testing.T, body []byte) sent {
	t.Helper()
	var got sent
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("the request %.200s is not a JSON object: %v", body, err)
	}
	return got
}

// mitstack is the stand-in with an enrolled sender, whose key and report token the test holds.
type mitstack struct {
	*platformstandin.Platform
	origin, token string
	key           ed25519.PrivateKey
}

func (m mitstack) call(t *testing.T, method, path, bearer string, body []byte, want int) []byte {
	t.Helper()
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	if method == http.MethodPost {
		req.Header.Set(reportproof.Header, reportproof.Sign(m.key, kid, body, m.origin, time.Now()))
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	if rec.Code != want {
		t.Fatalf("%s %s answered %d %s; want %d", method, path, rec.Code, rec.Body, want)
	}
	return rec.Body.Bytes()
}

func enrolled(t *testing.T, origin string) mitstack {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	m := mitstack{Platform: platformstandin.New(origin, readerToken), origin: origin, key: key}
	digest := sha256.Sum256([]byte("enrolment-token"))
	published := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(digest[:]))
	m.call(t, http.MethodPut, platformstandin.PublishPath(subscription), readerToken, []byte(`{"enrolmentTokenSha256":"`+published+`"}`), http.StatusNoContent)
	m.call(t, http.MethodPut, platformstandin.BindPath(subscription, bound), readerToken, nil, http.StatusNoContent)
	var answer struct {
		ReportToken string `json:"reportToken"`
	}
	if err := json.Unmarshal(m.call(t, http.MethodPost, "/v1/cluster-enrolments", "enrolment-token", []byte(`{"subscriptionId":"`+subscription+`"}`), http.StatusOK), &answer); err != nil {
		t.Fatal(err)
	}
	m.token = answer.ReportToken
	report := `{"jwks":` + string(reportproof.KeySet(kid, key.Public().(ed25519.PublicKey))) + `}`
	m.call(t, http.MethodPost, "/v1/cluster-reports", m.token, []byte(report), http.StatusNoContent)
	return m
}

func (m mitstack) sender(t *testing.T, transport http.RoundTripper, log *[]string) *statesender.Sender {
	t.Helper()
	return newSender(t, statesender.Config{Origin: m.origin, Client: &http.Client{Transport: transport},
		Token: func() (string, error) { return m.token, nil },
		Prove: func(_ context.Context, body []byte) (string, error) {
			return reportproof.Sign(m.key, kid, body, m.origin, time.Now()), nil
		}}, log)
}

func newSender(t *testing.T, cfg statesender.Config, log *[]string) *statesender.Sender {
	t.Helper()
	cfg.Origin = cmp.Or(cfg.Origin, origin)
	if cfg.Token == nil {
		cfg.Token = func() (string, error) { return reportToken, nil }
	}
	if cfg.Prove == nil {
		cfg.Prove = func(context.Context, []byte) (string, error) { return "a-proof-sentinel-of-the-sender", nil }
	}
	cfg.Logf = func(format string, args ...any) { *log = append(*log, fmt.Sprintf(format, args...)) }
	sender, err := statesender.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return sender
}

// exchange is one request with the stand-in's answer to it.
type exchange struct {
	sent
	bytes  int
	status int
	answer string
}

func (m mitstack) taking(t *testing.T, exchanges *[]exchange) roundTrip {
	return func(r *http.Request) (*http.Response, error) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		r.Body = io.NopCloser(bytes.NewReader(body))
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, r)
		*exchanges = append(*exchanges, exchange{sent: decode(t, body), bytes: len(body), status: rec.Code, answer: rec.Body.String()})
		return rec.Result(), nil
	}
}

func resources(n int) []contract.StateMessage {
	states := make([]contract.StateMessage, n)
	for i := range states {
		states[i] = contract.StateMessage{Subscription: bound, Resource: fmt.Sprintf("r%04d", i), State: contract.StateOK}
	}
	return states
}

func TestSender_SendsOneRequestWithOneMessageWhenOneOfTenResourcesChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		go sender.Run(t.Context())
		sender.Report(resources(10))
		pass(time.Minute)
		changed := resources(10)
		changed[3].State, changed[3].Reason = contract.StateDown, "It does not run"

		sender.Report(changed)
		pass(time.Minute)

		if len(got) != 2 || len(got[1].Messages) != 1 || got[1].status != http.StatusOK {
			t.Fatalf("one change of ten gave the exchanges %+v; want the complete list and then one request with one message", got)
		}
		want := changed[3]
		want.At = got[1].Messages[0].At
		if got[1].Messages[0] != want || got[1].Complete {
			t.Errorf("the change was sent as %+v, complete %v; want %+v in a request that is not complete", got[1].Messages[0], got[1].Complete, want)
		}
		if len(log) != 0 {
			t.Errorf("the sender logged %q; want nothing", log)
		}
	})
}

func TestSender_TenMessagesWithOneRefusedCountAsNineAndLogTheOneWithItsReason(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		states := resources(10)
		states[4].Subscription = "sub_stranger"

		go sender.Run(t.Context())
		sender.Report(states)
		pass(time.Minute)

		if len(got) != 1 || !strings.Contains(got[0].answer, `"stored":9`) {
			t.Fatalf("ten messages with one refused gave %+v; want one request with nine stored", got)
		}
		want := []string{"state-sender: mitstack refused sub_stranger/r0004 (the subscription is neither the sender's own nor bound to it)"}
		if !slices.Equal(log, want) {
			t.Errorf("the sender logged %q; want %q", log, want)
		}
	})
}

func TestSender_SendsThreeHundredResourcesAtStartInOneCompleteRequest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		states := resources(300)
		for i := range states {
			states[i].State, states[i].Reason = contract.StateDown, strings.Repeat("x", 300)
		}

		go sender.Run(t.Context())
		sender.Report(states)
		pass(time.Minute)

		if len(got) != 1 || !got[0].Complete || len(got[0].Messages) != 300 || got[0].bytes > 1<<20 || !strings.Contains(got[0].answer, `"stored":300`) {
			t.Errorf("300 resources gave %d requests, the first complete %v with %d messages in %d bytes, answered %.80s; want one complete request within 1 MiB, all stored",
				len(got), got[0].Complete, len(got[0].Messages), got[0].bytes, got[0].answer)
		}
	})
}

func TestSender_WithMoreFactNamesThanMitstackKeepsStatesTheFirstOnesOfItsListAndLogsTheRest(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		name := func(i int) string { return fmt.Sprintf("n%05d", 10_002-i) }
		facts := make([]contract.Fact, 10_002)
		for i := range facts {
			facts[i] = contract.Fact{Name: name(i), Value: json.RawMessage("[]")}
		}

		go sender.Run(t.Context())
		sender.ReportFacts(facts)
		sender.Report(nil)
		pass(2 * time.Hour)

		for i, want := range map[int]int{0: http.StatusOK, 9999: http.StatusOK, 10_000: http.StatusNotFound, 10_001: http.StatusNotFound} {
			m.fact(t, name(i), want)
		}
		want := []string{"state-sender: facts left out, since mitstack keeps 10000 names and 67108864 bytes of values of one sender: 2, from n00002 on"}
		if !slices.Equal(log, want) {
			t.Errorf("10,002 facts logged %q; want %q", log, want)
		}
	})
}

func (m mitstack) fact(t *testing.T, name string, want int) contract.Fact {
	t.Helper()
	var held contract.Fact
	if err := json.Unmarshal(m.call(t, http.MethodGet, "/v1/subscriptions/"+subscription+"/source-facts?name="+name, readerToken, nil, want), &held); err != nil {
		t.Fatal(err)
	}
	return held
}

func TestSender_StatesValuesOfTheLargestLengthWithoutHoldingBackTheFactBehindThem(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		largest := json.RawMessage(`"` + strings.Repeat(`\n`, 128<<10-1) + `"`)
		facts := []contract.Fact{{Name: "small", Value: json.RawMessage("12")}}
		for i := range 5 {
			facts = append(facts, contract.Fact{Name: fmt.Sprintf("large-%d", i), Value: largest})
		}

		go sender.Run(t.Context())
		sender.ReportFacts(facts)
		sender.Report(nil)
		pass(time.Minute)

		for _, fact := range facts {
			if held := m.fact(t, fact.Name, http.StatusOK); !bytes.Equal(held.Value, fact.Value) {
				t.Errorf("mitstack holds %s as %d bytes; want the %d it was reported with", fact.Name, len(held.Value), len(fact.Value))
			}
		}
		for i, e := range got {
			if e.bytes > 1<<20 || e.status != http.StatusOK {
				t.Errorf("request %d has %d bytes and got %d; want at most 1 MiB, taken", i, e.bytes, e.status)
			}
		}
		if len(log) != 0 {
			t.Errorf("the sender logged %q; want nothing", log)
		}
	})
}

func TestSender_LetsARemovalEndWithinOneBeatOnAHostThatReadsItsVolumesBeforeItsAgent(t *testing.T) {
	host := dockerhosttest.New(t, dockerhosttest.Repo, dockerhosttest.Sub, "org-wiki", "org-wiki")
	wiki := dockerhost.WebContainer{Block: "org-wiki", Resource: "wiki", Kind: "wiki", Image: "example.org/wiki:1.4@sha256:0f9e",
		Port: 8080, DataDir: "/srv/pages", DiskBytes: 5 << 30, Facts: host, GitHub: host.GitHub}
	desired := contract.Desired{
		Identity: contract.Identity{SubscriptionID: "sub_wiki", BlockID: "org-wiki", OrgID: "org_0123456789ab"},
		Params:   map[string]string{"appName": "notes"},
		Secrets:  map[string]map[string]string{"github": {"token": dockerhosttest.Token, "owner": dockerhosttest.Owner}},
		Bindings: map[string]map[string]string{"host": dockerhosttest.Requirements()["host"]["hetzner.docker-host"]},
	}
	ask := dockerhost.WebContainerAsk{Hostname: "notes.apps.example.org", CPUMillis: 500, MemoryBytes: 1 << 29}
	if _, err := wiki.Land(t.Context(), desired, ask); err != nil {
		t.Fatal(err)
	}
	read := map[string]json.RawMessage{}
	for _, name := range []string{contract.FactVolumes, contract.FactAgent} {
		fact, err := host.Fact(t.Context(), observe.FactAsk{Source: dockerhosttest.Sub, Name: name})
		if err != nil {
			t.Fatal(err)
		}
		read[name] = fact.Value
	}
	var started, aBeatLater dockerhosttest.Facts
	var ended time.Time
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		held := func() dockerhosttest.Facts {
			return dockerhosttest.Facts{contract.FactVolumes: m.fact(t, contract.FactVolumes, http.StatusOK), contract.FactAgent: m.fact(t, contract.FactAgent, http.StatusOK)}
		}
		round := func() {
			volumesRead := time.Now()
			pass(5 * time.Second)
			sender.ReportFacts([]contract.Fact{{Name: contract.FactVolumes, Value: read[contract.FactVolumes], At: volumesRead}, {Name: contract.FactAgent, Value: read[contract.FactAgent], At: time.Now()}})
			pass(25 * time.Second)
		}

		go sender.Run(t.Context())
		sender.Report(nil)
		round()
		started = held()
		for range 11 {
			round()
		}
		aBeatLater, ended = held(), time.Now()
	})
	wiki.Now = func() time.Time { return ended }

	wiki.Facts = started
	early := wiki.Remove(t.Context(), desired)
	wiki.Facts = aBeatLater
	late := wiki.Remove(t.Context(), desired)

	var waiting *handler.Waiting
	if !errors.As(early, &waiting) || late != nil || len(host.Under("notes")) != 0 {
		t.Errorf("Remove = %v at the start and %v a beat later, leaving %d files; want a wait and then nothing left", early, late, len(host.Under("notes")))
	}
}

func TestSender_SplitsAListTooLargeForOneRequestAndCallsNoPartComplete(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)
		states := resources(1500)
		for i := range states {
			states[i] = contract.StateMessage{Subscription: bound, Resource: fmt.Sprintf("%04d", i) + strings.Repeat("😀", 196),
				State: contract.StateDown, Reason: strings.Repeat("😀", 256), JudgedAgainst: strings.Repeat("😀", 256)}
		}

		go sender.Run(t.Context())
		sender.Report(states)
		pass(time.Minute)

		arrived := map[string]bool{}
		for i, e := range got {
			if e.status != http.StatusOK || e.Complete || e.bytes > 1<<20 || !strings.Contains(e.answer, `"refused":[]`) {
				t.Errorf("request %d has %d bytes, is complete %v and got %d %.80s; want one the stand-in takes whole, not complete", i, e.bytes, e.Complete, e.status, e.answer)
			}
			for _, m := range e.Messages {
				arrived[m.Resource] = true
			}
		}
		if len(arrived) != 1500 {
			t.Errorf("%d of 1500 resources arrived", len(arrived))
		}
		if len(log) != 1 || !strings.Contains(log[0], "do not fit one request") {
			t.Errorf("the sender logged %q; want one line that says the list does not fit", log)
		}
	})
}

func TestSender_SendsOneCompleteListOnceMitstackAnswersAfterAnHourOfSilence(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		silentUntil := time.Now().Add(time.Hour + time.Minute)
		lost := 0
		sender := m.sender(t, roundTrip(func(r *http.Request) (*http.Response, error) {
			if since := time.Until(silentUntil); since > 0 && since < time.Hour {
				lost++
				return nil, errors.New("no route to host")
			}
			return m.taking(t, &got).RoundTrip(r)
		}), &log)
		go sender.Run(t.Context())
		states := resources(3)
		for minute := range 62 {
			states[minute%3].JudgedAgainst = strconv.Itoa(minute)
			sender.Report(states)
			pass(time.Minute)
		}
		pass(4 * time.Minute)

		var after []exchange
		for _, e := range got {
			if e.SentAt.After(silentUntil) {
				after = append(after, e)
			}
		}
		if len(after) != 1 || !after[0].Complete || len(after[0].Messages) != 3 {
			t.Fatalf("after an hour of silence mitstack got %+v; want one complete list of three", after)
		}
		for i, message := range after[0].Messages {
			if message.JudgedAgainst != states[i].JudgedAgainst {
				t.Errorf("the list gives %s judged against %s; want its newest, %s", message.Resource, message.JudgedAgainst, states[i].JudgedAgainst)
			}
		}
		if lost < 12 || lost > 20 || len(log) != lost+1 {
			t.Errorf("an hour of silence gave %d tries and %d log lines; want a try about every five minutes, a line for each and one for the return", lost, len(log))
		}
	})
}

func TestSender_SendsAChangeReportedWhileACallIsUnderWay(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		release := make(chan struct{})
		sender := m.sender(t, roundTrip(func(r *http.Request) (*http.Response, error) {
			<-release
			return m.taking(t, &got).RoundTrip(r)
		}), &log)
		go sender.Run(t.Context())
		states := resources(2)
		sender.Report(states)
		synctest.Wait()

		states[1].State, states[1].Reason = contract.StateDown, "It does not run"
		sender.Report(states)
		close(release)
		pass(time.Minute)

		if len(got) != 2 || len(got[1].Messages) != 1 || got[1].Messages[0].State != contract.StateDown {
			t.Errorf("a change during a call gave %+v; want the list and then the change alone", got)
		}
	})
}

func TestSender_VouchesForNoFactThatChangedWhileACallWasUnderWayUntilMitstackTookTheChange(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		release := make(chan struct{})
		sender := m.sender(t, roundTrip(func(r *http.Request) (*http.Response, error) {
			<-release
			return m.taking(t, &got).RoundTrip(r)
		}), &log)
		facts := []contract.Fact{{Name: "agent", Value: json.RawMessage("1")}, {Name: "volumes", Value: json.RawMessage("[]")}}
		go sender.Run(t.Context())
		sender.ReportFacts(facts)
		sender.Report(nil)
		pass(10 * time.Second)

		facts[0].Value = json.RawMessage("2")
		sender.ReportFacts(facts)
		changed := time.Now()
		close(release)
		pass(6 * time.Minute)

		if len(got) != 3 || !got[1].FactsHoldAt.IsZero() || !got[2].FactsHoldAt.Equal(changed) {
			t.Errorf("a fact changed during a call gave %+v; want the change without factsHoldAt and then a beat with it at %v", got, changed)
		}
	})
}

// echo repeats everything of a request that no log line may hold.
func echo(r *http.Request) string {
	body, _ := io.ReadAll(r.Body)
	return r.Header.Get("Authorization") + " " + r.Header.Get(reportproof.Header) + " " + string(body)
}

func TestSender_LogsAFailedSendInOneLineWithoutATokenAProofOrABody(t *testing.T) {
	const proof = "a-proof-sentinel-of-the-sender"
	answered := func(status int, header http.Header, body string) *http.Response {
		return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}
	}
	for name, tc := range map[string]struct {
		cfg  statesender.Config
		send roundTrip
		want string
		// after is when the line is due.
		after time.Duration
	}{
		"a refusal that repeats the request": {send: func(r *http.Request) (*http.Response, error) {
			said, _ := json.Marshal(map[string]string{"error": "denied\n" + echo(r)})
			return answered(http.StatusForbidden, http.Header{}, string(said)), nil
		}, want: "mitstack answered 403 (denied Bearer [REDACTED] [REDACTED] [REDACTED])"},
		"a transport error that repeats the request": {send: func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("refused " + echo(r))
		}, want: "mitstack gave no answer (refused Bearer [REDACTED] [REDACTED] [REDACTED])"},
		"a redirect, which is not followed": {send: func(*http.Request) (*http.Response, error) {
			return answered(http.StatusFound, http.Header{"Location": {"https://elsewhere.test/"}}, ""), nil
		}, want: "mitstack answered 302"},
		"a 200 that is not mitstack's": {send: func(*http.Request) (*http.Response, error) {
			return answered(http.StatusOK, http.Header{}, "<html>"+reportToken), nil
		}, want: "mitstack answered 200 with a body that is not its own"},
		"a call without an end": {send: func(r *http.Request) (*http.Response, error) {
			<-r.Context().Done()
			return nil, r.Context().Err()
		}, want: "mitstack gave no answer (context deadline exceeded)", after: statesender.CallTimeout},
		"a token that cannot be read": {cfg: statesender.Config{Token: func() (string, error) { return "", errors.New("no such file") }},
			want: "the report token could not be read (no such file)"},
		"a token of two lines": {cfg: statesender.Config{Token: func() (string, error) { return reportToken + "\nmore", nil }},
			want: "the report token could not be read (it is no token)"},
		"a signer that repeats the body": {cfg: statesender.Config{Prove: func(_ context.Context, body []byte) (string, error) {
			return "", fmt.Errorf("cannot sign %s with %s", body, reportToken)
		}}, want: "the request could not be signed (cannot sign [REDACTED] with [REDACTED])"},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var log []string
				calls := 0
				tc.cfg.Client = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.URL.Host != "mitstack.test" {
						t.Errorf("the sender called %s", r.URL.Host)
					}
					return tc.send(r)
				})}
				sender := newSender(t, tc.cfg, &log)

				go sender.Run(t.Context())
				sender.Report(resources(1))
				pass(tc.after + time.Second)

				if len(log) != 1 || !strings.HasPrefix(log[0], "state-sender: "+tc.want+", so all states go again in ") {
					t.Fatalf("the sender logged %q; want one line that says %q", log, tc.want)
				}
				for _, secret := range []string{reportToken, proof, `"messages"`} {
					if strings.Contains(log[0], secret) {
						t.Errorf("the line %q holds %q", log[0], secret)
					}
				}
				if tc.send != nil && calls != 1 {
					t.Errorf("the sender made %d calls in the first second; want 1", calls)
				}
			})
		})
	}
}

func TestSender_SendsATokenWithoutTheNewlineItsFileEndsIn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		transport := m.taking(t, &got)
		m.token += "\n"
		sender := m.sender(t, transport, &log)

		go sender.Run(t.Context())
		sender.Report(resources(1))
		pass(time.Minute)

		if len(got) != 1 || got[0].status != http.StatusOK || len(log) != 0 {
			t.Errorf("a token that ends in a newline gave %+v and logged %q; want one request answered with 200", got, log)
		}
	})
}

func TestSender_KeepsSendingWhenItsTimeFileCannotBeWrittenAndSaysSoOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := newSender(t, statesender.Config{Client: &http.Client{Transport: m.taking(t, &got)}, TimeFile: filepath.Join(t.TempDir(), "gone", "newest-time"),
			Token: func() (string, error) { return m.token, nil },
			Prove: func(_ context.Context, body []byte) (string, error) {
				return reportproof.Sign(m.key, kid, body, origin, time.Now()), nil
			}}, &log)

		go sender.Run(t.Context())
		sender.Report(resources(1))
		pass(11 * time.Minute)

		if len(got) != 3 || len(log) != 1 || !strings.HasPrefix(log[0], "state-sender: the newest time sent could not be kept (") {
			t.Errorf("a time file nobody can write gave %d requests and the lines %q; want 3 requests and one line", len(got), log)
		}
	})
}

func TestSender_SendsNoTextThatIsNotUTF8(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var got []exchange
		var log []string
		m := enrolled(t, origin)
		sender := m.sender(t, m.taking(t, &got), &log)

		go sender.Run(t.Context())
		sender.Report([]contract.StateMessage{{Subscription: bound, Resource: "web", State: contract.StateDown, Reason: "a\xffb"},
			{Subscription: bound, Resource: "db\xff", State: contract.StateOK}})
		pass(time.Minute)

		if len(got) != 1 || len(got[0].Messages) != 1 || got[0].Messages[0].Reason != "a\ufffdb" {
			t.Errorf("texts that are not UTF-8 gave %+v; want web alone, its reason with a replacement character", got)
		}
		if len(log) != 1 || !strings.Contains(log[0], "the entry \"sub_app/db\ufffd\" is left out") {
			t.Errorf("the sender logged %q; want one line for the resource left out", log)
		}
	})
}

// A time of time.Now is compared on the clock that stands still while the host sleeps, unless its reading of that clock is taken off.
func TestNew_ReadsTheWallClockWithoutTheClockThatStandsStillInAPause(t *testing.T) {
	var log []string

	if at := newSender(t, statesender.Config{}, &log).Wall(); at != at.Round(0) {
		t.Errorf("the sender reads its wall clock as %v; want it without a reading of the other clock", at)
	}
}

func TestNew_RefusesAConfigItCannotSendWith(t *testing.T) {
	broken := filepath.Join(t.TempDir(), "newest-time")
	if err := os.WriteFile(broken, []byte("yesterday"), 0o600); err != nil {
		t.Fatal(err)
	}
	token := func() (string, error) { return reportToken, nil }
	prove := func(context.Context, []byte) (string, error) { return "", nil }
	for name, tc := range map[string]struct {
		cfg  statesender.Config
		want string
	}{
		"an origin without https":         {statesender.Config{Origin: "http://mitstack.test", Token: token, Prove: prove}, "https origin"},
		"an origin with a path":           {statesender.Config{Origin: origin + "/v1", Token: token, Prove: prove}, "https origin"},
		"an origin with a password":       {statesender.Config{Origin: "https://a:b@mitstack.test", Token: token, Prove: prove}, "https origin"},
		"no token":                        {statesender.Config{Origin: origin, Prove: prove}, "Token"},
		"no signer":                       {statesender.Config{Origin: origin, Token: token}, "Prove"},
		"a time file that holds no time":  {statesender.Config{Origin: origin, Token: token, Prove: prove, TimeFile: broken}, "newest-time"},
		"a time file that is a directory": {statesender.Config{Origin: origin, Token: token, Prove: prove, TimeFile: t.TempDir()}, "directory"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := statesender.New(tc.cfg)

			if err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), "a:b") {
				t.Errorf("New gave the error %v; want one that names %q and no password", err, tc.want)
			}
		})
	}
}

// script runs the script form as a host does, against a server whose certificate it trusts.
type script struct {
	stdin  io.WriteCloser
	stderr *bufio.Scanner
	cmd    *exec.Cmd
}

func keyFile(t *testing.T, key ed25519.PrivateKey) string {
	t.Helper()
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
}

// startScript starts the script with files, by name, beside the ones it makes itself; old.pem is the key a changed key set is proven with.
func startScript(t *testing.T, server *httptest.Server, key ed25519.PrivateKey, files map[string]string) script {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for name, content := range map[string][]byte{
		"sign.sh":     []byte(reportproof.SignScript),
		"key.pem":     []byte(keyFile(t, key)),
		"trusted.pem": pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}),
	} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, "python3", "-I", writeScript(t), "--origin", server.URL, "--token-file", filepath.Join(dir, "token"),
		"--key-file", filepath.Join(dir, "key.pem"), "--kid", kid, "--sign", filepath.Join(dir, "sign.sh"), "--time-file", filepath.Join(dir, "newest-time"),
		"--old-key-file", filepath.Join(dir, "old.pem"), "--old-kid", kid)
	// A proxy that nothing answers at fails every call that would go through it.
	cmd.Env = append(os.Environ(), "SSL_CERT_FILE="+filepath.Join(dir, "trusted.pem"), "HTTPS_PROXY=http://127.0.0.1:1")
	stdin, err1 := cmd.StdinPipe()
	stderr, err2 := cmd.StderrPipe()
	if err := errors.Join(err1, err2, cmd.Start()); err != nil {
		t.Fatal(err)
	}
	return script{stdin: stdin, stderr: bufio.NewScanner(stderr), cmd: cmd}
}

func (s script) say(t *testing.T, line string) {
	t.Helper()
	if _, err := io.WriteString(s.stdin, line+"\n"); err != nil {
		t.Fatal(err)
	}
}

// end closes the script's input and returns what it still logged and how it ended.
func (s script) end(t *testing.T) ([]string, error) {
	t.Helper()
	_ = s.stdin.Close()
	var lines []string
	for s.stderr.Scan() {
		lines = append(lines, s.stderr.Text())
	}
	return lines, s.cmd.Wait()
}

func (m mitstack) next(t *testing.T, after int) sent {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, platformstandin.NextStateRequestPath(subscription)+"?after="+strconv.Itoa(after), nil)
	req.Header.Set("Authorization", "Bearer "+readerToken)
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, req)
	var received platformstandin.ReceivedStateRequest
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &received) != nil || received.Sequence != int64(after)+1 {
		t.Fatalf("waiting for state request %d answered %d %s", after+1, rec.Code, rec.Body)
	}
	return decode(t, received.Body)
}

func TestScript_SendsSignedStatesTheStandInTakesUntilItsInputEnds(t *testing.T) {
	var m mitstack
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.ServeHTTP(w, r) }))
	t.Cleanup(server.Close)
	m = enrolled(t, server.URL)
	run := startScript(t, server, m.key, map[string]string{"token": m.token + "\n"})

	run.say(t, `[{"subscription":"sub_app","resource":"web","state":"ok"},{"subscription":"sub_host","resource":"disk","state":"degraded","reason":"\ud800 91 % full"}]`)
	first := m.next(t, 0)
	run.say(t, `[{"subscription":"sub_app","resource":"web","state":"down","reason":"It does not run"},{"subscription":"sub_host","resource":"disk","state":"degraded","reason":"\ud800 91 % full"}]`)
	second := m.next(t, 1)
	log, err := run.end(t)

	if !first.Complete || len(first.Messages) != 2 || first.Messages[1].Reason != "\ufffd 91 % full" {
		t.Errorf("the script's first request is %+v; want a complete list of two, the lone surrogate replaced", first)
	}
	if second.Complete || len(second.Messages) != 1 || second.Messages[0].State != contract.StateDown || !second.SentAt.After(first.SentAt) {
		t.Errorf("the script's second request is %+v; want the one change, sent later than %s", second, first.SentAt)
	}
	if err != nil || len(log) != 0 {
		t.Errorf("the script ended with %v and logged %q; want exit 0 and nothing", err, log)
	}
}

func TestBothForms_MoveTheSenderToANewKeyThatStatesFactsOnceTheOldOneProvesIt(t *testing.T) {
	const free = `{"free":6.50,"node":"worker-1"}`
	_, next, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keySet := reportproof.KeySet(kid, next.Public().(ed25519.PublicKey))
	for form, state := range map[string]func(*testing.T, mitstack, *httptest.Server){
		"go": func(t *testing.T, m mitstack, server *httptest.Server) {
			moved := m
			moved.key = next
			sender := newSender(t, statesender.Config{Origin: m.origin, Client: server.Client(), Token: func() (string, error) { return m.token, nil },
				Prove: func(_ context.Context, body []byte) (string, error) {
					return reportproof.Sign(next, kid, body, m.origin, time.Now()), nil
				},
				ProveKeySet: func(_ context.Context, set []byte) (string, error) {
					return reportproof.SignKeySet(m.key, kid, set, m.origin, time.Now())
				}}, &[]string{})
			sender.ReportKeySet(keySet)
			sender.ReportFacts([]contract.Fact{{Name: contract.FactNodes, Value: json.RawMessage(free)}})
			sender.Report(nil)
			go sender.Run(t.Context())
		},
		"script": func(t *testing.T, m mitstack, server *httptest.Server) {
			run := startScript(t, server, next, map[string]string{"token": m.token, "old.pem": keyFile(t, m.key)})
			run.say(t, `{"states":[],"facts":[{"name":"nodes","value":`+free+`}],"keySet":`+string(keySet)+`}`)
		},
	} {
		t.Run(form, func(t *testing.T) {
			var m mitstack
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.ServeHTTP(w, r) }))
			t.Cleanup(server.Close)
			m = enrolled(t, server.URL)

			state(t, m, server)
			m.next(t, 0)

			read := m.call(t, http.MethodGet, "/v1/subscriptions/"+subscription+"/source-facts?name=nodes", readerToken, nil, http.StatusOK)
			if !strings.Contains(string(read), `"value":`+free) {
				t.Errorf("the fact a sender stated with its new key reads as %s; want %s", read, free)
			}
		})
	}
}

func TestScript_StatesAFactWithoutATimeItCanReadAsNullAndKeepsSending(t *testing.T) {
	for name, at := range map[string]string{
		"a word":              `"today"`,
		"a number":            `1799571600`,
		"a day no month has":  `"2027-02-30T09:00:00Z"`,
		"a time of no zone":   `"2027-01-10T09:00:00"`,
		"a zone no clock has": `"2027-01-10T09:00:00+24:00"`,
		"a time before 1970":  `"1969-12-31T23:59:59Z"`,
	} {
		t.Run(name, func(t *testing.T) {
			var m mitstack
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { m.ServeHTTP(w, r) }))
			t.Cleanup(server.Close)
			m = enrolled(t, server.URL)
			run := startScript(t, server, m.key, map[string]string{"token": m.token})

			run.say(t, `{"states":[{"subscription":"sub_app","resource":"web","state":"ok"}],"facts":[{"name":"agent","value":{"exitCode":0},"at":`+at+`}]}`)
			first := m.next(t, 0)
			log, err := run.end(t)

			read := m.call(t, http.MethodGet, "/v1/subscriptions/"+subscription+"/source-facts?name=agent", readerToken, nil, http.StatusOK)
			if len(first.Messages) != 1 || !strings.Contains(string(read), `"value":null`) {
				t.Errorf("the script sent %d states and the fact reads as %s; want the one state and null", len(first.Messages), read)
			}
			want := []string{"state-sender: the fact agent is stated as null, since its time is no RFC 3339 time from 1970 on"}
			if err != nil || !slices.Equal(log, want) {
				t.Errorf("the script ended with %v and logged %q; want exit 0 and %q", err, log, want)
			}
		})
	}
}

// untaken is how the script ends when its input does while it still has states to send.
const untaken = "state-sender: the sender ends with states mitstack did not take"

func TestScript_LogsARefusalInOneLineWithoutATokenAProofOrABodyAndFollowsNoRedirect(t *testing.T) {
	for name, tc := range map[string]struct {
		status int
		// length is what the answer says of its own size, when it says so.
		length string
		want   string
	}{
		"a refusal that repeats the request": {http.StatusForbidden, "", "mitstack answered 403 (denied Bearer [REDACTED] [REDACTED] [REDACTED])"},
		"a redirect":                         {http.StatusFound, "", "mitstack answered 302 (denied Bearer [REDACTED] [REDACTED] [REDACTED])"},
		"an answer cut off":                  {http.StatusOK, "100000", "mitstack gave no answer (the answer broke off)"},
	} {
		t.Run(name, func(t *testing.T) {
			calls := make(chan string, 10)
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls <- r.Method + " " + r.URL.Path
				said := map[string]string{"error": "denied\n" + echo(r)}
				w.Header().Set("Location", "/elsewhere")
				if tc.length != "" {
					w.Header().Set("Content-Length", tc.length)
				}
				w.WriteHeader(tc.status)
				_ = json.NewEncoder(w).Encode(said)
			}))
			t.Cleanup(server.Close)
			_, key, _ := ed25519.GenerateKey(rand.Reader)
			run := startScript(t, server, key, map[string]string{"token": reportToken})

			run.say(t, `[]`)
			run.stderr.Scan()
			line := run.stderr.Text()
			rest, _ := run.end(t)

			if !strings.HasPrefix(line, "state-sender: "+tc.want+", so all states go again in ") || !slices.Equal(rest, []string{untaken}) {
				t.Errorf("the script logged %q and then %q; want one line that says %q before its last", line, rest, tc.want)
			}
			if got := run.cmd.ProcessState.ExitCode(); got != 1 {
				t.Errorf("the script ended with %d; want 1", got)
			}
			if len(calls) != 1 {
				t.Errorf("the script made %d calls; want 1", len(calls))
			}
		})
	}
}

func TestScript_SaysWhichOfItsFilesItCannotUseWithoutRepeatingWhatItHolds(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		want  string
		rest  []string
	}{
		"a time file without a time": {map[string]string{"token": reportToken, "newest-time": "file-sentinel"}, "the time file cannot be used, so the sender stops: ", nil},
		"a token of two lines":       {map[string]string{"token": "file-sentinel\nmore"}, "the report token could not be read (its file holds no token), so all states go again in ", []string{untaken}},
		"no token file":              {nil, "the report token could not be read (No such file or directory), so all states go again in ", []string{untaken}},
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.NotFoundHandler())
			t.Cleanup(server.Close)
			_, key, _ := ed25519.GenerateKey(rand.Reader)
			run := startScript(t, server, key, tc.files)

			// The script may have ended already, which its exit status then says.
			_, _ = io.WriteString(run.stdin, "[]\n")
			log, _ := run.end(t)

			if len(log) == 0 || !strings.HasPrefix(log[0], "state-sender: "+tc.want) || strings.Contains(log[0], "file-sentinel") || !slices.Equal(log[1:], tc.rest) {
				t.Errorf("the script logged %q; want a line that says %q, then %q", log, tc.want, tc.rest)
			}
			if got := run.cmd.ProcessState.ExitCode(); got != 1 {
				t.Errorf("the script ended with %d; want 1", got)
			}
		})
	}
}

func TestScript_EndsWithoutRepeatingAnInputLineThatIsNoList(t *testing.T) {
	for name, line := range map[string]string{
		"a line that is not JSON":  `password-sentinel`,
		"an object":                `{"states":"password-sentinel"}`,
		"an entry that is text":    `["password-sentinel"]`,
		"a state that is a number": `[{"subscription":"sub_app","resource":"password-sentinel","state":1}]`,
		"a fact that is text":      `{"facts":["password-sentinel"]}`,
		"a value Go cannot read":   `{"facts":[{"name":"password-sentinel","value":NaN}]}`,
		"a key set that is text":   `{"keySet":"password-sentinel"}`,
	} {
		t.Run(name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.NotFoundHandler())
			t.Cleanup(server.Close)
			_, key, _ := ed25519.GenerateKey(rand.Reader)
			run := startScript(t, server, key, map[string]string{"token": reportToken})

			run.say(t, line)
			log, err := run.end(t)

			var exit *exec.ExitError
			want := []string{"state-sender: a line of the input is no JSON list of states, so the sender stops"}
			if !errors.As(err, &exit) || exit.ExitCode() != 2 || !slices.Equal(log, want) {
				t.Errorf("the input %s ended the script with %v and the lines %q; want exit 2 and %q", line, err, log, want)
			}
		})
	}
}
