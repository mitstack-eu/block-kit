// Package platformstandin is a stand-in for the platform's cluster enrolment, report, node-reports, state-messages and source-facts routes, judged with the same proof check, which a block's scratch test starts on a scratch Hetzner server in place of the platform.
package platformstandin

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/reportproof"
)

// The platform's bounds and answers, which a block's sender must meet at the stand-in as it does at the platform.
const (
	enrolmentBodyLimit = 4 << 10
	reportBodyLimit    = 256 << 10
	publishBodyLimit   = 4 << 10
	keySetBytes        = 16 << 10
	keySetMaxKeys      = 16
	reportsKept        = 50

	keySetProofMember = "jwksProof"
	madeAtMember      = "madeAt"

	enrolmentRefused   = "enrolment refused"
	reportTokenRefused = "report token not recognised"

	signed   = "signed"
	unsigned = "unsigned"
	refused  = "refused"
)

var digestShape = regexp.MustCompile(`^[a-z2-7]{52}$`)

// PublishPath is where a test publishes a subscription's enrolment token digest, as a block's outputs publish it to the platform.
func PublishPath(subscriptionID string) string {
	return "/stand-in/v1/subscriptions/" + subscriptionID + "/enrolment-digest"
}

// NextReportPath is where a test waits for a subscription's next node report, as Scratch.AwaitNodeReport does.
func NextReportPath(subscriptionID string) string {
	return "/stand-in/v1/subscriptions/" + subscriptionID + "/next-node-report"
}

// Platform answers the platform's routes for the subscriptions a test publishes, holding everything in memory.
type Platform struct {
	origin, token string
	mux           *http.ServeMux

	mu           sync.Mutex
	subs         map[string]*subscription
	reportTokens map[string]string
	// arrived closes when a report or a request of state messages lands, waking every held read, and is replaced by a fresh channel.
	arrived chan struct{}
}

type subscription struct {
	digest     string
	spent      map[string]bool
	enrolledAt *time.Time
	keySet     json.RawMessage
	signed     bool
	reports    []nodeReport
	received   int64
	states     senderStates
}

type nodeReport struct {
	ReceivedAt time.Time       `json:"receivedAt"`
	Body       json.RawMessage `json:"body"`
	Verdict    verdict         `json:"verdict"`
	sequence   int64
	from       netip.Addr
}

// ReceivedReport is a node report as the stand-in received it: Sequence counts the subscription's reports from 1, and
// From is the address the server sent it from.
type ReceivedReport struct {
	Sequence   int64           `json:"sequence"`
	From       netip.Addr      `json:"from"`
	ReceivedAt time.Time       `json:"receivedAt"`
	Body       json.RawMessage `json:"body"`
	Verdict    json.RawMessage `json:"verdict"`
}

// reportWait is the report a held read takes: the first after the after sequence, from the from address when it is valid.
type reportWait struct {
	after int64
	from  netip.Addr
}

type verdict struct {
	ReportSignature signature `json:"reportSignature"`
}

type signature struct {
	Status        string `json:"status"`
	ProvesAbsence bool   `json:"provesAbsence"`
	Reason        string `json:"reason,omitempty"`
}

// New serves as the platform at origin, which a report proof must name as its audience, and token opens its publish and read routes.
func New(origin, token string) *Platform {
	p := &Platform{origin: origin, token: token, mux: http.NewServeMux(), subs: map[string]*subscription{}, reportTokens: map[string]string{},
		arrived: make(chan struct{})}
	p.mux.HandleFunc("POST /v1/cluster-enrolments", p.enrol)
	p.mux.HandleFunc("POST /v1/cluster-reports", p.report)
	p.mux.HandleFunc("POST /v1/state-messages", p.stateMessages)
	p.mux.HandleFunc("GET /v1/subscriptions/{id}/node-reports", p.nodeReports)
	p.mux.HandleFunc("GET /v1/subscriptions/{id}/source-facts", p.sourceFacts)
	p.mux.HandleFunc("PUT "+PublishPath("{id}"), p.publish)
	p.mux.HandleFunc("GET "+NextReportPath("{id}"), p.nextReport)
	p.mux.HandleFunc("PUT "+BindPath("{id}", "{bound}"), p.bind)
	p.mux.HandleFunc("GET "+NextStateRequestPath("{id}"), p.nextStateRequest)
	return p
}

func (p *Platform) ServeHTTP(w http.ResponseWriter, r *http.Request) { p.mux.ServeHTTP(w, r) }

func answer(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func refuse(w http.ResponseWriter, status int, message string) {
	answer(w, status, map[string]string{"error": message})
}

func bearer(r *http.Request) string {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	return token
}

func (p *Platform) holdsToken(r *http.Request) bool {
	return subtle.ConstantTimeCompare([]byte(bearer(r)), []byte(p.token)) == 1
}

func (p *Platform) publish(w http.ResponseWriter, r *http.Request) {
	if !p.holdsToken(r) {
		refuse(w, http.StatusUnauthorized, "the stand-in's token is required")
		return
	}
	var in struct {
		Digest string `json:"enrolmentTokenSha256"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, publishBodyLimit)).Decode(&in); err != nil || !digestShape.MatchString(in.Digest) {
		refuse(w, http.StatusBadRequest, "enrolmentTokenSha256 must be the unpadded lowercase base32 SHA-256 of the enrolment token")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[r.PathValue("id")]
	if sub == nil {
		sub = &subscription{spent: map[string]bool{}, states: newSenderStates()}
		p.subs[r.PathValue("id")] = sub
	}
	sub.digest = in.Digest
	w.WriteHeader(http.StatusNoContent)
}

func enrolmentDigest(token string) string {
	sum := sha256.Sum256([]byte(token))
	return strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
}

func hexSHA256(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (p *Platform) enrol(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)
	var in struct {
		SubscriptionID string `json:"subscriptionId"`
	}
	err := json.NewDecoder(http.MaxBytesReader(w, r.Body, enrolmentBodyLimit)).Decode(&in)
	if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
		refuse(w, http.StatusRequestEntityTooLarge, "enrolment body is over 4 KiB")
		return
	}
	if err != nil || in.SubscriptionID == "" {
		refuse(w, http.StatusBadRequest, "the enrolment body must be a JSON object with subscriptionId")
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[in.SubscriptionID]
	if token == "" || sub == nil || subtle.ConstantTimeCompare([]byte(enrolmentDigest(token)), []byte(sub.digest)) != 1 {
		refuse(w, http.StatusUnauthorized, enrolmentRefused)
		return
	}
	if sub.spent[sub.digest] {
		refuse(w, http.StatusConflict, "the enrolment token is already spent")
		return
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		refuse(w, http.StatusInternalServerError, "could not generate the report token")
		return
	}
	reportToken := hex.EncodeToString(raw)
	sub.spent[sub.digest] = true
	now := time.Now().UTC()
	sub.enrolledAt = &now
	p.reportTokens[hexSHA256(reportToken)] = in.SubscriptionID
	answer(w, http.StatusOK, map[string]string{"reportToken": reportToken})
}

func (p *Platform) report(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	subID, ok := p.reportTokens[hexSHA256(bearer(r))]
	p.mu.Unlock()
	if !ok {
		refuse(w, http.StatusUnauthorized, reportTokenRefused)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, reportBodyLimit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			refuse(w, http.StatusRequestEntityTooLarge, "report body is over 256 KiB")
			return
		}
		refuse(w, http.StatusBadRequest, "could not read the report body")
		return
	}
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		refuse(w, http.StatusBadRequest, "the report must be a JSON object")
		return
	}
	from, err := senderAddress(r)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "the stand-in could not read the address the report came from")
		return
	}
	now := time.Now().UTC()
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[subID]
	keySet, pin := judgeKeySetChange(sub.keySet, raw)
	sig := p.judgeProof(sub, r.Header.Get(reportproof.Header), raw, keySet, now)
	dropped := []string{keySetProofMember}
	if !sig.ProvesAbsence {
		dropped = append(dropped, madeAtMember)
	}
	stored, err := withoutMembers(raw, dropped...)
	if err != nil {
		refuse(w, http.StatusBadRequest, "the report must be a JSON object")
		return
	}
	if pin {
		sub.keySet = keySet
	}
	if sig.Status == signed {
		sub.signed = true
	}
	sub.received++
	kept := nodeReport{ReceivedAt: now, Body: stored, Verdict: verdict{ReportSignature: sig}, sequence: sub.received, from: from}
	sub.reports = append([]nodeReport{kept}, sub.reports...)
	if len(sub.reports) > reportsKept {
		sub.reports = sub.reports[:reportsKept]
	}
	close(p.arrived)
	p.arrived = make(chan struct{})
	w.WriteHeader(http.StatusNoContent)
}

// senderAddress is the address a report came from, which names its server, since the stand-in serves with no proxy in front.
func senderAddress(r *http.Request) (netip.Addr, error) {
	address, err := netip.ParseAddrPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, err
	}
	return address.Addr().Unmap(), nil
}

func readReportWait(query url.Values) (reportWait, error) {
	var wait reportWait
	if query.Has("after") {
		after, err := strconv.ParseInt(query.Get("after"), 10, 64)
		if err != nil || after < 0 {
			return wait, errors.New("after must be a whole number of 0 or more, the sequence of the last report seen")
		}
		wait.after = after
	}
	if query.Has("from") {
		from, err := netip.ParseAddr(query.Get("from"))
		if err != nil {
			return wait, errors.New("from must be an IP address, the address the server sends its reports from")
		}
		wait.from = from.Unmap()
	}
	return wait, nil
}

// firstAfter looks through the reports from the oldest kept, since they are held newest first.
func (s *subscription) firstAfter(wait reportWait) (nodeReport, bool) {
	for i := len(s.reports) - 1; i >= 0; i-- {
		r := s.reports[i]
		if r.sequence > wait.after && (!wait.from.IsValid() || r.from == wait.from) {
			return r, true
		}
	}
	return nodeReport{}, false
}

// lookUp returns the report wait takes, or the channel that closes when the next report lands, and false for an unknown subscription.
func (p *Platform) lookUp(subscriptionID string, wait reportWait) (report nodeReport, found bool, arrived <-chan struct{}, known bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[subscriptionID]
	if sub == nil {
		return nodeReport{}, false, nil, false
	}
	report, found = sub.firstAfter(wait)
	return report, found, p.arrived, true
}

// nextReport holds the request until the report it asks for lands or the request ends, and sets no limit of its own.
func (p *Platform) nextReport(w http.ResponseWriter, r *http.Request) {
	if !p.holdsToken(r) {
		refuse(w, http.StatusUnauthorized, "the stand-in's token is required")
		return
	}
	wait, err := readReportWait(r.URL.Query())
	if err != nil {
		refuse(w, http.StatusBadRequest, err.Error())
		return
	}
	for {
		report, found, arrived, known := p.lookUp(r.PathValue("id"), wait)
		switch {
		case !known:
			refuse(w, http.StatusNotFound, "subscription not found")
			return
		case found:
			answerReceived(w, report)
			return
		}
		select {
		case <-arrived:
		case <-r.Context().Done():
			refuse(w, http.StatusServiceUnavailable, "the request ended before a report arrived")
			return
		}
	}
}

func answerReceived(w http.ResponseWriter, r nodeReport) {
	judged, err := json.Marshal(r.Verdict)
	if err != nil {
		refuse(w, http.StatusInternalServerError, "could not encode the report's verdict")
		return
	}
	answer(w, http.StatusOK, ReceivedReport{Sequence: r.sequence, From: r.from, ReceivedAt: r.ReceivedAt, Body: r.Body, Verdict: judged})
}

// judgeKeySetChange keeps the first key set a report pins against any later one, even one a pinned key's jwksProof signs,
// which the platform takes, since a block's sender keeps one key for its life.
func judgeKeySetChange(pinned json.RawMessage, report []byte) (json.RawMessage, bool) {
	reported, ok := reportedKeySet(report)
	if !ok || pinned != nil {
		return pinned, false
	}
	return reported, true
}

// judgeProof gives the platform's reportSignature for a report checked against keySet, the set pinned once this report is kept.
func (p *Platform) judgeProof(sub *subscription, proof string, report []byte, keySet json.RawMessage, now time.Time) signature {
	if proof == "" {
		if sub.signed {
			return signature{Status: refused, Reason: "it carries no " + reportproof.Header + ", and the cluster has signed its reports before"}
		}
		return signature{Status: unsigned, ProvesAbsence: true,
			Reason: "it carries no " + reportproof.Header + "; until the cluster first signs a report, its unsigned reports prove absence"}
	}
	if keySet == nil {
		return signature{Status: refused, Reason: "no key set is recorded for the cluster to check its " + reportproof.Header + " against"}
	}
	if err := reportproof.Verify(proof, report, keySet, p.origin, now); err != nil {
		return signature{Status: refused, Reason: err.Error()}
	}
	return signature{Status: signed, ProvesAbsence: true}
}

// reportedKeySet returns jwks only when it is a bounded public key set, read into maps since encoding/json matches struct
// fields in any letter case.
func reportedKeySet(report []byte) (json.RawMessage, bool) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(report, &members); err != nil {
		return nil, false
	}
	keySet := bytes.TrimSpace(members["jwks"])
	return json.RawMessage(keySet), isPublicKeySet(keySet)
}

func isPublicKeySet(keySet []byte) bool {
	if len(keySet) == 0 || len(keySet) > keySetBytes || keySet[0] != '{' {
		return false
	}
	var set map[string]json.RawMessage
	if err := json.Unmarshal(keySet, &set); err != nil {
		return false
	}
	var keys []map[string]json.RawMessage
	if err := json.Unmarshal(set["keys"], &keys); err != nil || len(keys) == 0 || len(keys) > keySetMaxKeys {
		return false
	}
	return !slices.ContainsFunc(keys, func(key map[string]json.RawMessage) bool { return !isPublicJWK(key) })
}

func isPublicJWK(key map[string]json.RawMessage) bool {
	for _, member := range []string{"kid", "kty"} {
		var s string
		if err := json.Unmarshal(key[member], &s); err != nil || s == "" {
			return false
		}
	}
	for _, private := range []string{"d", "p", "q", "dp", "dq", "qi", "oth", "k"} {
		if _, ok := key[private]; ok {
			return false
		}
	}
	return true
}

// withoutMembers drops names in any letter case, as encoding/json matches them.
func withoutMembers(report []byte, names ...string) ([]byte, error) {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(report, &members); err != nil {
		return nil, err
	}
	held := false
	for member := range members {
		for _, name := range names {
			if strings.EqualFold(member, name) {
				delete(members, member)
				held = true
			}
		}
	}
	if !held {
		return report, nil
	}
	return json.Marshal(members)
}

func (p *Platform) nodeReports(w http.ResponseWriter, r *http.Request) {
	if !p.holdsToken(r) {
		refuse(w, http.StatusUnauthorized, "the stand-in's token is required")
		return
	}
	limit := reportsKept
	if query := r.URL.Query(); query.Has("limit") {
		n, err := strconv.Atoi(query.Get("limit"))
		if err != nil || n < 1 || n > reportsKept {
			refuse(w, http.StatusBadRequest, "limit must be a whole number from 1 to "+strconv.Itoa(reportsKept))
			return
		}
		limit = n
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	sub := p.subs[r.PathValue("id")]
	if sub == nil {
		refuse(w, http.StatusNotFound, "subscription not found")
		return
	}
	reports := sub.reports[:min(limit, len(sub.reports))]
	answer(w, http.StatusOK, map[string]any{"reports": append([]nodeReport{}, reports...), "enrolledAt": sub.enrolledAt})
}
