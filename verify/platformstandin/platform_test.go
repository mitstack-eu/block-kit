package platformstandin_test

// The stand-in admits an enrolment only for the published digest, once, lists each report with the signature verdict the platform gives it, and answers a held read when the next report lands.

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

const (
	origin       = "https://203.0.113.7"
	readerToken  = "reader-token-of-this-test"
	subscription = "sub_standin"
	kid          = "server"
	// enrolmentToken's digest is the SHA-256 of the token, base32 without padding and lowercased, as a block publishes it.
	enrolmentToken  = "enrolment-token-of-this-test"
	enrolmentDigest = "juye3urfv2poty7knvjkqf6v6k6rx7naiiukfjeke3jor2onyqma"
	otherDigest     = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	// senderA and senderB are the addresses two made-up servers send their reports from.
	senderA = "198.51.100.10"
	senderB = "198.51.100.20"
)

var reportTokenRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

type answer struct {
	Status int
	Body   map[string]any
}

func call(t *testing.T, standIn http.Handler, method, path, bearer string, body []byte, proof string) answer {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(string(body)))
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if proof != "" {
		req.Header.Set(reportproof.Header, proof)
	}
	rec := httptest.NewRecorder()

	standIn.ServeHTTP(rec, req)

	var decoded map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
	return answer{Status: rec.Code, Body: decoded}
}

func published(t *testing.T, digest string) *platformstandin.Platform {
	t.Helper()
	standIn := platformstandin.New(origin, readerToken)
	got := call(t, standIn, http.MethodPut, platformstandin.PublishPath(subscription), readerToken, []byte(`{"enrolmentTokenSha256": "`+digest+`"}`), "")
	if got.Status != http.StatusNoContent {
		t.Fatalf("publishing the digest answered %d %v; want 204", got.Status, got.Body)
	}
	return standIn
}

func enrol(t *testing.T, standIn http.Handler, token string) answer {
	t.Helper()
	return call(t, standIn, http.MethodPost, "/v1/cluster-enrolments", token, []byte(`{"subscriptionId": "`+subscription+`"}`), "")
}

func enrolled(t *testing.T) (*platformstandin.Platform, string) {
	t.Helper()
	standIn := published(t, enrolmentDigest)
	got := enrol(t, standIn, enrolmentToken)
	token, _ := got.Body["reportToken"].(string)
	if got.Status != http.StatusOK || !reportTokenRe.MatchString(token) {
		t.Fatalf("enrolling answered %d %v; want 200 with a report token of 64 lowercase hex characters", got.Status, got.Body)
	}
	return standIn, token
}

func newKey(t *testing.T) ed25519.PrivateKey {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func report(keySetKey ed25519.PrivateKey) []byte {
	return []byte(`{"checks":{"contract":"node-report/v1","names":[]},"jwks":` + string(reportproof.KeySet(kid, keySetKey.Public().(ed25519.PublicKey))) +
		`,"madeAt":"` + time.Now().UTC().Format(time.RFC3339) + `","state":{"ready":true}}`)
}

func send(t *testing.T, standIn http.Handler, reportToken string, body []byte, signer ed25519.PrivateKey) {
	t.Helper()
	proof := ""
	if signer != nil {
		proof = reportproof.Sign(signer, kid, body, origin, time.Now())
	}
	if got := call(t, standIn, http.MethodPost, "/v1/cluster-reports", reportToken, body, proof); got.Status != http.StatusNoContent {
		t.Fatalf("posting the report answered %d %v; want 204", got.Status, got.Body)
	}
}

type signature struct {
	Status        string `json:"status"`
	ProvesAbsence bool   `json:"provesAbsence"`
	Reason        string `json:"reason"`
}

type listed struct {
	EnrolledAt *time.Time `json:"enrolledAt"`
	Reports    []struct {
		ReceivedAt time.Time       `json:"receivedAt"`
		Body       json.RawMessage `json:"body"`
		Verdict    struct {
			ReportSignature signature `json:"reportSignature"`
		} `json:"verdict"`
	} `json:"reports"`
}

func nodeReports(t *testing.T, standIn http.Handler) listed {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/v1/subscriptions/"+subscription+"/node-reports", nil)
	req.Header.Set("Authorization", "Bearer "+readerToken)
	rec := httptest.NewRecorder()
	standIn.ServeHTTP(rec, req)
	var got listed
	if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil {
		t.Fatalf("reading the node reports answered %d %s; want 200 with the platform's list", rec.Code, rec.Body)
	}
	return got
}

func TestEnrolment_RefusesATokenWhoseDigestDiffersFromThePublishedOneWith401AndNoReportToken(t *testing.T) {
	standIn := published(t, otherDigest)

	got := enrol(t, standIn, enrolmentToken)

	if got.Status != http.StatusUnauthorized || got.Body["error"] != "enrolment refused" || got.Body["reportToken"] != nil {
		t.Errorf("enrolling with a token of another digest answered %d %v; want 401 enrolment refused and no report token", got.Status, got.Body)
	}
	if spent := nodeReports(t, standIn).EnrolledAt; spent != nil {
		t.Errorf("the node reports read enrolledAt %s after a refused enrolment; want null", spent)
	}
}

func TestEnrolment_RefusesASubscriptionWithNoPublishedDigestWith401(t *testing.T) {
	standIn := platformstandin.New(origin, readerToken)

	got := enrol(t, standIn, enrolmentToken)

	if got.Status != http.StatusUnauthorized || got.Body["error"] != "enrolment refused" {
		t.Errorf("enrolling for a subscription with no published digest answered %d %v; want 401 enrolment refused", got.Status, got.Body)
	}
}

func TestEnrolment_RefusesASecondEnrolmentWithTheSameTokenWith409(t *testing.T) {
	standIn, _ := enrolled(t)

	got := enrol(t, standIn, enrolmentToken)

	if got.Status != http.StatusConflict || got.Body["reportToken"] != nil {
		t.Errorf("enrolling again with a spent token answered %d %v; want 409 and no report token", got.Status, got.Body)
	}
	if nodeReports(t, standIn).EnrolledAt == nil {
		t.Error("the node reports read enrolledAt null after an enrolment; want when the token was spent")
	}
}

func TestEnrolment_RefusesABodyOver4KiBWith413AsThePlatformDoes(t *testing.T) {
	standIn := published(t, enrolmentDigest)
	body := []byte(`{"subscriptionId": "` + subscription + `", "padding": "` + strings.Repeat("x", 4<<10) + `"}`)

	got := call(t, standIn, http.MethodPost, "/v1/cluster-enrolments", enrolmentToken, body, "")

	if got.Status != http.StatusRequestEntityTooLarge || got.Body["reportToken"] != nil {
		t.Errorf("enrolling with a body over 4 KiB answered %d %v; want 413 and no report token", got.Status, got.Body)
	}
}

func TestReports_ListEachReportWithTheSignatureVerdictThePlatformGivesIt(t *testing.T) {
	first, other := newKey(t), newKey(t)
	cases := []struct {
		name   string
		send   func(t *testing.T, standIn http.Handler, reportToken string)
		want   string
		reason string
	}{
		{"a report whose proof a key of the key set it first reported signs is listed signed",
			func(t *testing.T, s http.Handler, tok string) { send(t, s, tok, report(first), first) }, "signed", ""},
		{"a report whose proof another key signs is listed refused with a reason",
			func(t *testing.T, s http.Handler, tok string) { send(t, s, tok, report(first), other) }, "refused", "not signed by a key in the recorded set"},
		{"a report with no proof from a server that has sent a signed one is listed refused",
			func(t *testing.T, s http.Handler, tok string) {
				send(t, s, tok, report(first), first)
				send(t, s, tok, report(first), nil)
			}, "refused", "has signed its reports before"},
		{"a first report with no proof is listed unsigned, as a cluster built before signing is",
			func(t *testing.T, s http.Handler, tok string) { send(t, s, tok, report(first), nil) }, "unsigned", "carries no " + reportproof.Header},
		{"a report carrying another key set with no proof of the change is judged against the pinned set and listed refused",
			func(t *testing.T, s http.Handler, tok string) {
				send(t, s, tok, report(first), first)
				send(t, s, tok, report(other), other)
			}, "refused", "not signed by a key in the recorded set"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			standIn, reportToken := enrolled(t)

			tc.send(t, standIn, reportToken)

			reports := nodeReports(t, standIn).Reports
			if len(reports) == 0 {
				t.Fatal("the node reports list no report")
			}
			got := reports[0].Verdict.ReportSignature
			if got.Status != tc.want || got.ProvesAbsence != (tc.want != "refused") || !strings.Contains(got.Reason, tc.reason) {
				t.Errorf("the newest report's reportSignature = %+v; want status %s, provesAbsence %t and a reason holding %q", got, tc.want, tc.want != "refused", tc.reason)
			}
		})
	}
}

func TestReports_RefusesAReportTokenTheStandInNeverIssuedWith401(t *testing.T) {
	standIn, _ := enrolled(t)
	key := newKey(t)

	got := call(t, standIn, http.MethodPost, "/v1/cluster-reports", strings.Repeat("0", 64), report(key), "")

	if got.Status != http.StatusUnauthorized || got.Body["error"] != "report token not recognised" {
		t.Errorf("a report under an unknown token answered %d %v; want 401 report token not recognised", got.Status, got.Body)
	}
}

func TestNodeReports_ListsTheNewestFirstAndRefusesAReaderWithoutTheStandInsToken(t *testing.T) {
	standIn, reportToken := enrolled(t)
	key := newKey(t)
	send(t, standIn, reportToken, report(key), key)
	newest := []byte(`{"jwks":` + string(reportproof.KeySet(kid, key.Public().(ed25519.PublicKey))) + `,"state":{"ready":false}}`)
	send(t, standIn, reportToken, newest, key)

	refused := call(t, standIn, http.MethodGet, "/v1/subscriptions/"+subscription+"/node-reports", "another-token", nil, "")
	reports := nodeReports(t, standIn).Reports

	if refused.Status != http.StatusUnauthorized {
		t.Errorf("a read under another token answered %d; want 401", refused.Status)
	}
	if len(reports) != 2 || !strings.Contains(string(reports[0].Body), `"ready":false`) {
		t.Errorf("the node reports = %+v; want both reports, the newest first", reports)
	}
}

func TestPublish_RefusesACallerWithoutTheStandInsTokenAndADigestOfAnotherShape(t *testing.T) {
	standIn := platformstandin.New(origin, readerToken)
	path := platformstandin.PublishPath(subscription)

	wrongToken := call(t, standIn, http.MethodPut, path, "another-token", []byte(`{"enrolmentTokenSha256": "`+enrolmentDigest+`"}`), "")
	wrongShape := call(t, standIn, http.MethodPut, path, readerToken, []byte(`{"enrolmentTokenSha256": "not-a-digest"}`), "")

	if wrongToken.Status != http.StatusUnauthorized || wrongShape.Status != http.StatusBadRequest {
		t.Errorf("publishing answered %d under another token and %d for a malformed digest; want 401 and 400", wrongToken.Status, wrongShape.Status)
	}
}

// numbered is an unsigned report whose n member tells it apart from the others a test sends.
func numbered(n int) []byte {
	return []byte(`{"n":` + strconv.Itoa(n) + `,"state":{"ready":true}}`)
}

func postFrom(standIn http.Handler, reportToken string, body []byte, remoteAddr string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/v1/cluster-reports", strings.NewReader(string(body)))
	req.RemoteAddr = remoteAddr
	req.Header.Set("Authorization", "Bearer "+reportToken)
	rec := httptest.NewRecorder()
	standIn.ServeHTTP(rec, req)
	return rec
}

func sendFrom(t *testing.T, standIn http.Handler, reportToken string, body []byte, address string) {
	t.Helper()
	if rec := postFrom(standIn, reportToken, body, address+":40000"); rec.Code != http.StatusNoContent {
		t.Fatalf("posting the report from %s answered %d %s; want 204", address, rec.Code, rec.Body)
	}
}

func TestReports_RefusesAReportWhoseSenderAddressCannotBeReadAndKeepsNone(t *testing.T) {
	standIn, reportToken := enrolled(t)

	rec := postFrom(standIn, reportToken, numbered(1), "pipe")

	if rec.Code != http.StatusInternalServerError {
		t.Errorf("posting a report whose sender address is %q answered %d %s; want 500, since no held read could name its server", "pipe", rec.Code, rec.Body)
	}
	if kept := nodeReports(t, standIn).Reports; len(kept) != 0 {
		t.Errorf("the stand-in kept %d reports; want none, so no report goes unattributed", len(kept))
	}
}

// held starts a read of the next report under query and returns where its answer arrives, so the test can send while it waits.
func held(ctx context.Context, standIn http.Handler, query string) <-chan answer {
	req := httptest.NewRequestWithContext(ctx, http.MethodGet, platformstandin.NextReportPath(subscription)+query, nil)
	req.Header.Set("Authorization", "Bearer "+readerToken)
	done := make(chan answer, 1)
	go func() {
		rec := httptest.NewRecorder()
		standIn.ServeHTTP(rec, req)
		var decoded map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &decoded)
		done <- answer{Status: rec.Code, Body: decoded}
	}()
	return done
}

func reportNumber(a answer) any {
	body, _ := a.Body["body"].(map[string]any)
	return body["n"]
}

func TestNextNodeReport_AHeldReadAnswersWithTheReportThatLandsWithItsSequenceSenderAndVerdict(t *testing.T) {
	standIn, reportToken := enrolled(t)

	answered := held(context.Background(), standIn, "")
	sendFrom(t, standIn, reportToken, numbered(1), senderA)
	got := <-answered

	verdict, _ := got.Body["verdict"].(map[string]any)
	signature, _ := verdict["reportSignature"].(map[string]any)
	if got.Status != http.StatusOK || got.Body["sequence"] != float64(1) || got.Body["from"] != senderA || reportNumber(got) != float64(1) {
		t.Errorf("the held read answered %d %v; want 200 with report 1, sequence 1, from %s", got.Status, got.Body, senderA)
	}
	if signature["status"] != "unsigned" {
		t.Errorf("the held read's verdict = %v; want the reportSignature the node reports list, unsigned", verdict)
	}
}

func TestNextNodeReport_AnswersTheFirstReportAfterTheGivenSequenceFromTheNamedSender(t *testing.T) {
	standIn, reportToken := enrolled(t)
	sendFrom(t, standIn, reportToken, numbered(1), senderA)
	sendFrom(t, standIn, reportToken, numbered(2), senderB)
	sendFrom(t, standIn, reportToken, numbered(3), senderA)
	cases := []struct {
		name  string
		query string
		want  float64
	}{
		{"a read after nothing answers the first report the stand-in holds, so a report that landed before the read is not missed", "", 1},
		{"a read after sequence 1 answers report 2", "?after=1", 2},
		{"a read from one sender skips another sender's reports", "?from=" + senderA + "&after=1", 3},
		{"a read from the second sender answers its one report", "?from=" + senderB, 2},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := call(t, standIn, http.MethodGet, platformstandin.NextReportPath(subscription)+tc.query, readerToken, nil, "")

			if got.Status != http.StatusOK || got.Body["sequence"] != tc.want || reportNumber(got) != tc.want {
				t.Errorf("GET next-node-report%s answered %d %v; want 200 with report %v", tc.query, got.Status, got.Body, tc.want)
			}
		})
	}
}

func TestNextNodeReport_AHeldReadFromOneSenderLetsAnotherSendersReportPassAndAnswersItsOwn(t *testing.T) {
	standIn, reportToken := enrolled(t)

	answered := held(context.Background(), standIn, "?from="+senderB)
	sendFrom(t, standIn, reportToken, numbered(1), senderA)
	sendFrom(t, standIn, reportToken, numbered(2), senderB)
	got := <-answered

	if got.Status != http.StatusOK || got.Body["from"] != senderB || reportNumber(got) != float64(2) {
		t.Errorf("the held read from %s answered %d %v; want 200 with report 2 from %s", senderB, got.Status, got.Body, senderB)
	}
}

func TestNextNodeReport_AHeldReadWhoseRequestEndsBeforeAnyReportAnswers503WithNoReport(t *testing.T) {
	standIn, _ := enrolled(t)
	ctx, cancel := context.WithCancel(context.Background())

	answered := held(ctx, standIn, "")
	cancel()
	got := <-answered

	if got.Status != http.StatusServiceUnavailable || got.Body["body"] != nil {
		t.Errorf("a held read whose request ended answered %d %v; want 503 and no report", got.Status, got.Body)
	}
}

func TestNextNodeReport_RefusesAReaderWithoutTheTokenAMalformedQueryAndAnUnknownSubscription(t *testing.T) {
	standIn, _ := enrolled(t)
	cases := []struct {
		name   string
		path   string
		bearer string
		want   int
	}{
		{"a reader without the stand-in's token gets 401", platformstandin.NextReportPath(subscription), "another-token", http.StatusUnauthorized},
		{"an after that is not a whole number gets 400", platformstandin.NextReportPath(subscription) + "?after=first", readerToken, http.StatusBadRequest},
		{"a negative after gets 400", platformstandin.NextReportPath(subscription) + "?after=-1", readerToken, http.StatusBadRequest},
		{"a from that is not an address gets 400", platformstandin.NextReportPath(subscription) + "?from=server-a", readerToken, http.StatusBadRequest},
		{"a subscription nobody published gets 404 at once instead of a wait for a report that cannot come", platformstandin.NextReportPath("sub_unpublished"), readerToken, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := call(t, standIn, http.MethodGet, tc.path, tc.bearer, nil, "")

			if got.Status != tc.want || got.Body["body"] != nil {
				t.Errorf("GET %s answered %d %v; want %d and no report", tc.path, got.Status, got.Body, tc.want)
			}
		})
	}
}
