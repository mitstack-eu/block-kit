// Package statesender, an optional helper, tells mitstack how a block's resources are doing: a consumer hands it the state of every resource, and it posts each change, a sign of life while nothing changes and now and then a complete list, and sends all states again after a request mitstack did not take.
package statesender

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/bounded"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

const (
	Route = "/v1/state-messages"
	// CallTimeout bounds the signing of one request, and then its call.
	CallTimeout = 20 * time.Second

	logPrefix = "state-sender: "
	// sentAtAhead is the code of the one refusal that says the sender's clock ran ahead of mitstack's.
	sentAtAhead = "sent_at_ahead"

	nextBySeconds = 12 * 60
	listSeconds   = 60 * 60
)

var defaultLimits = limits{
	MaxMessages: 10_000, MaxBodyBytes: 1 << 20, MaxNameChars: 200, MaxTextChars: 256,
	MaxFacts: 1000, MaxFactNames: 10_000, MaxFactBytes: 256 << 10, MaxFactsBytes: 64 << 20, MaxKeySetBytes: 16 << 10,
	SignOfLifeSeconds: 5 * 60, NextBySeconds: nextBySeconds, ListSeconds: listSeconds, SendGapSeconds: 2,
	FirstRetrySeconds: 30, LongestRetrySeconds: 5 * 60, LongestRetryAfterSeconds: 60 * 60,
	CallTimeoutSeconds: int(CallTimeout / time.Second),
	MaxAnswerBytes:     8 << 20, MaxLogLines: 20, MaxLogChars: 200,
}

//go:embed scripts/send-states.py
var script string

// Script is the script form, a Python program for a host that runs no Go, with the limits of the Go form filled in.
func Script() string {
	filled, err := json.Marshal(defaultLimits)
	if err != nil {
		panic(fmt.Sprintf("statesender: the limits are no JSON: %v", err))
	}
	return strings.Replace(script, "\nLIMITS = {}\n", "\nLIMITS = "+string(filled)+"\n", 1)
}

// Config is what a Sender needs to reach mitstack as one enrolled sender.
type Config struct {
	// Origin is mitstack's https origin, such as https://api.example.com.
	Origin string
	// Token returns the report token, and is asked before each request so a replaced token counts at once.
	Token func() (string, error)
	// Prove signs a request's exact body, as reportproof.Sign does.
	Prove func(ctx context.Context, body []byte) (string, error)
	// ProveKeySet signs a key set ReportKeySet took with the key mitstack holds for this sender until now, as reportproof.SignKeySet does, and is asked until mitstack takes the set; nil or an empty proof states the set without one, which mitstack takes only as the sender's first.
	ProveKeySet func(ctx context.Context, keySet []byte) (string, error)
	// TimeFile keeps the newest time mitstack may have stored, so a restart on a clock that was set back does not go behind it; empty keeps none.
	TimeFile string
	// Client makes the calls, and nil takes one of the sender's own; no redirect is followed.
	Client *http.Client
	// Logf writes one log line, which holds no token, proof or body, and nil takes log.Printf.
	Logf func(format string, args ...any)
}

type Sender struct {
	cfg    Config
	client http.Client
	wall   func() time.Time
	random func() float64
	wake   chan struct{}

	mu     sync.Mutex
	ledger ledger

	saidOfTimeFile, saidOfKeySetProof string
}

// New returns a sender that goes on from the times in cfg.TimeFile, and fails on a file it cannot read as times.
func New(cfg Config) (*Sender, error) {
	at, err := url.Parse(cfg.Origin)
	if err != nil || at.Host == "" || cfg.Origin != "https://"+at.Host {
		return nil, errors.New("statesender: Origin is not an https origin such as https://api.example.com")
	}
	if cfg.Token == nil || cfg.Prove == nil {
		return nil, errors.New("statesender: Token and Prove are required")
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	kept, err := readTimes(cfg.TimeFile)
	if err != nil {
		return nil, err
	}
	// Two times of time.Now compare on the clock that stands still while the host sleeps, and Round(0) takes that clock off.
	wall := func() time.Time { return time.Now().Round(0) }
	s := &Sender{cfg: cfg, wall: wall, random: rand.Float64, wake: make(chan struct{}, 1), ledger: newLedger(kept)}
	if cfg.Client != nil {
		s.client = *cfg.Client
	}
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s, nil
}

// Report hands over the state of every resource the consumer judges, each time in full; At is the sender's to set, and a resource no longer listed is missing from the next complete list.
func (s *Sender) Report(states []contract.StateMessage) {
	s.handOver(func(l *ledger) []string { return l.take(states, s.wall()) })
}

// ReportFacts hands over every fact the consumer read, each time in full, with At as the time its reading began or zero for now; call it after every reading, also of values that did not change, since only that lets the sender say that they still hold. A fact no longer listed keeps its last value at mitstack until a reader finds it too old, so state a thing that is gone with an empty value. The first 10,000 names and 64 MiB of values of the list count, and the rest are logged and left out.
func (s *Sender) ReportFacts(facts []contract.Fact) {
	s.handOver(func(l *ledger) []string { return l.takeFacts(facts, s.wall(), time.Now()) })
}

// ReportKeySet hands over the public key set mitstack checks this sender's proofs against, which goes out when it changes and with every complete list; one that is no JSON object of at most 16 KiB is logged and left out.
func (s *Sender) ReportKeySet(keySet json.RawMessage) {
	s.handOver(func(l *ledger) []string { return l.takeKeySet(keySet) })
}

func (s *Sender) handOver(take func(*ledger) []string) {
	s.mu.Lock()
	lines := take(&s.ledger)
	s.mu.Unlock()
	s.log(lines)
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Run sends until ctx ends, and sends nothing before the first Report, not even facts or a key set; end it when the states can no longer be read, since its signs of life say they still hold.
func (s *Sender) Run(ctx context.Context) {
	for s.waitUntilDue(ctx) {
		s.send(ctx)
	}
	s.mu.Lock()
	lines := s.ledger.untaken()
	s.mu.Unlock()
	s.log(lines)
}

func (s *Sender) waitUntilDue(ctx context.Context) bool {
	for ctx.Err() == nil {
		s.mu.Lock()
		at, known := s.ledger.due()
		s.mu.Unlock()
		wait := time.Until(at)
		if known && wait <= 0 {
			return true
		}
		var due <-chan time.Time
		if known {
			due = time.After(wait)
		}
		select {
		case <-ctx.Done():
		case <-s.wake:
		case <-due:
		}
	}
	return false
}

func (s *Sender) send(ctx context.Context) {
	s.mu.Lock()
	unproven := s.ledger.unprovenKeySet(time.Now())
	s.mu.Unlock()
	proven := s.proveKeySet(ctx, unproven)
	s.mu.Lock()
	req, err := s.ledger.request(s.wall(), time.Now(), proven)
	kept := s.ledger.times
	s.mu.Unlock()
	s.log(req.lines)
	var got answer
	if err != nil {
		got = answer{unsent: true, problem: "the request could not be made (" + s.clean(err) + ")"}
	} else {
		s.keepTimes(kept)
		got = s.post(ctx, req)
	}
	s.mu.Lock()
	if ctx.Err() != nil && !got.taken {
		s.ledger.needList = true
		s.mu.Unlock()
		return
	}
	lines := s.ledger.settle(req, got, time.Now(), s.random())
	kept = s.ledger.times
	s.mu.Unlock()
	s.keepTimes(kept)
	s.log(lines)
}

// proveKeySet returns keySet with its proof, and without one when the prover fails, since the states and facts still go out.
func (s *Sender) proveKeySet(ctx context.Context, keySet json.RawMessage) provenKeySet {
	if keySet == nil || s.cfg.ProveKeySet == nil {
		return provenKeySet{keySet: keySet}
	}
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	proof, err := s.cfg.ProveKeySet(ctx, keySet)
	if err == nil && proof != "" && !fitsHeader(proof) {
		err = errors.New("the signer gave no proof")
	}
	said := ""
	if err != nil {
		said, proof = "the key set goes without a proof of its change ("+s.clean(err, proof)+")", ""
	}
	if said != "" && said != s.saidOfKeySetProof {
		s.log([]string{said})
	}
	s.saidOfKeySetProof = said
	return provenKeySet{keySet: keySet, proof: proof}
}

func (s *Sender) log(lines []string) {
	for _, line := range lines {
		s.cfg.Logf("%s", logPrefix+line)
	}
}

type answer struct {
	taken bool
	taking
	// unsent is whether the request never left the sender.
	unsent     bool
	status     int
	ahead      bool
	retryAfter time.Duration
	problem    string
}

// taking is what mitstack did not take of a request it took.
type taking struct {
	refused, refusedFacts             []refusal
	keySetRefused, factsHoldAtRefused string
	factsDropped                      int
}

type refusal struct {
	Index  int    `json:"index"`
	Reason string `json:"reason"`
}

// storedNothing is whether mitstack surely kept no time of the request.
func (a answer) storedNothing() bool {
	return a.unsent || a.status >= http.StatusBadRequest && a.status < http.StatusInternalServerError
}

// post signs and sends one request, and keeps the token, the proofs and the body out of what it returns.
func (s *Sender) post(ctx context.Context, sent request) answer {
	body := sent.body
	token, err := s.token()
	if err != nil {
		return answer{unsent: true, problem: "the report token could not be read (" + s.clean(err, token) + ")"}
	}
	proof, err := s.prove(ctx, body)
	if err != nil {
		return answer{unsent: true, problem: "the request could not be signed (" + s.clean(err, token, proof, string(body)) + ")"}
	}
	secrets := []string{token, proof, sent.keySet.proof, string(body)}
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Origin+Route, bytes.NewReader(body))
	if err != nil {
		return answer{unsent: true, problem: "the request could not be made (" + s.clean(err, secrets...) + ")"}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(reportproof.Header, proof)
	resp, err := s.client.Do(req)
	if err != nil {
		return answer{problem: "mitstack gave no answer (" + s.clean(err, secrets...) + ")"}
	}
	defer resp.Body.Close()
	return s.read(resp, secrets)
}

func (s *Sender) token() (string, error) {
	token, err := s.cfg.Token()
	token = strings.TrimSpace(token)
	if err == nil && !fitsHeader(token) {
		err = errors.New("it is no token")
	}
	return token, err
}

func fitsHeader(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r > '~' })
}

func (s *Sender) prove(ctx context.Context, body []byte) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	proof, err := s.cfg.Prove(ctx, body)
	if err == nil && !fitsHeader(proof) {
		err = errors.New("the signer gave no proof")
	}
	return proof, err
}

func (s *Sender) read(resp *http.Response, secrets []string) answer {
	raw, err := bounded.Read(resp, "POST "+Route, int64(defaultLimits.MaxAnswerBytes))
	if resp.StatusCode == http.StatusOK {
		return s.readTaken(raw, err, secrets)
	}
	got := answer{status: resp.StatusCode, retryAfter: s.retryAfter(resp.Header.Get("Retry-After")),
		problem: fmt.Sprintf("mitstack answered %d", resp.StatusCode)}
	var said struct {
		Error string `json:"error"`
		Code  string `json:"code"`
	}
	if err != nil || json.Unmarshal(raw, &said) != nil {
		return got
	}
	got.ahead = resp.StatusCode == http.StatusBadRequest && said.Code == sentAtAhead
	if text := s.clean(errors.New(said.Error), secrets...); text != "" {
		got.problem += " (" + text + ")"
	}
	return got
}

func (s *Sender) readTaken(raw []byte, err error, secrets []string) answer {
	if err != nil {
		return answer{problem: "mitstack answered 200 but its answer could not be read (" + s.clean(err, secrets...) + ")"}
	}
	var said struct {
		Refused            *[]refusal `json:"refused"`
		RefusedFacts       []refusal  `json:"refusedFacts"`
		FactsDropped       int        `json:"factsDropped"`
		KeySetRefused      string     `json:"keySetRefused"`
		FactsHoldAtRefused string     `json:"factsHoldAtRefused"`
	}
	if json.Unmarshal(raw, &said) != nil || said.Refused == nil {
		return answer{problem: "mitstack answered 200 with a body that is not its own"}
	}
	for _, refused := range [][]refusal{*said.Refused, said.RefusedFacts} {
		for i := range refused {
			refused[i].Reason = s.clean(errors.New(refused[i].Reason), secrets...)
		}
	}
	return answer{taken: true, taking: taking{refused: *said.Refused, refusedFacts: said.RefusedFacts, factsDropped: said.FactsDropped,
		keySetRefused:      s.clean(errors.New(said.KeySetRefused), secrets...),
		factsHoldAtRefused: s.clean(errors.New(said.FactsHoldAtRefused), secrets...)}}
}

// clean is err as text for a log line, without secrets and without the method and address an HTTP client puts before its error.
func (s *Sender) clean(err error, secrets ...string) string {
	var call *url.Error
	if errors.As(err, &call) {
		err = call.Err
	}
	return oneLine(safe.Scrub(err.Error(), secrets...), defaultLimits.MaxLogChars)
}

// retryAfter is the wait a Retry-After of seconds or of an HTTP date asks for, at most the longest one honoured, and 0 for one that asks for none.
func (s *Sender) retryAfter(header string) time.Duration {
	longest := seconds(defaultLimits.LongestRetryAfterSeconds)
	if header != "" && strings.Trim(header, "0123456789") == "" {
		asked, err := strconv.Atoi(header)
		if err != nil || asked > defaultLimits.LongestRetryAfterSeconds {
			return longest
		}
		return seconds(asked)
	}
	at, err := http.ParseTime(header)
	if err != nil {
		return 0
	}
	return min(max(at.Sub(s.wall()), 0), longest)
}

// keepTimes writes the time file, and logs a failure once until it changes, since the states still go out.
func (s *Sender) keepTimes(kept times) {
	if s.cfg.TimeFile == "" {
		return
	}
	said := ""
	if err := writeTimes(s.cfg.TimeFile, kept); err != nil {
		said = "the newest time sent could not be kept (" + s.clean(err) + ")"
	}
	if said != "" && said != s.saidOfTimeFile {
		s.log([]string{said})
	}
	s.saidOfTimeFile = said
}
