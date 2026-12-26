package kittest

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"io"
	"iter"
	"net/http"
	"sync/atomic"
)

// Stop is the transport of a first instance, which stops that instance at one of the calls it sends inside Between.
type Stop struct {
	inner              http.RoundTripper
	at                 int64
	carriedOut, cutOff bool
	calls              atomic.Int64
	ran, inside, lost  atomic.Bool
	hasStopped         atomic.Bool
	stopped, goOn      chan struct{}
}

// StopAtEachCall yields one Stop that never stops, and then four for each call the first instance sent inside that one's Between, before and after inner carries the call out and with the instance cut off or going on later; it panics when the first run sends no call inside Between, or a later one ends before the call it should stop at.
func StopAtEachCall(inner http.RoundTripper) iter.Seq[*Stop] {
	return func(yield func(*Stop) bool) {
		whole := newStop(inner, 0, 0)
		if !yield(whole) {
			return
		}
		if !whole.ran.Load() {
			panic("kittest: the run never called Between; put the whole scene of the two instances inside it")
		}
		calls := whole.calls.Load()
		if calls == 0 {
			panic("kittest: the first instance sent no call through its Stop; give the Stop to that instance's client as its transport, and run both through Between")
		}
		for way := range 4 {
			for at := range calls {
				s := newStop(inner, at+1, way)
				if !yield(s) {
					return
				}
				if !s.hasStopped.Load() {
					panic(fmt.Sprintf("kittest: the first instance ended before call %d of the %d it sent when nothing stopped it; give each run a new provider and new instances", s.at, calls))
				}
			}
		}
	}
}

// newStop stops at no call when at is 0.
func newStop(inner http.RoundTripper, at int64, way int) *Stop {
	return &Stop{inner: inner, at: at, carriedOut: way&2 != 0, cutOff: way&1 != 0}
}

// Between runs first until it stops or ends, then second to its end, and then lets first go on to its own end; a second Between on the same Stop panics.
func (s *Stop) Between(first, second func()) {
	if s.ran.Swap(true) {
		panic("kittest: a Stop runs one Between; put the whole scene of the two instances inside it")
	}
	// Made here, since a synctest bubble counts only a wait on its own channels as idle.
	s.stopped, s.goOn = make(chan struct{}), make(chan struct{})
	s.inside.Store(true)
	ended := make(chan struct{})
	go func() {
		defer close(ended)
		first()
	}()
	select {
	case <-s.stopped:
	case <-ended:
	}
	defer func() {
		close(s.goOn)
		<-ended
		s.inside.Store(false)
	}()
	second()
}

func (s *Stop) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.lost.Load() {
		return unsent(r, io.ErrUnexpectedEOF)
	}
	if ended := r.Context().Err(); ended != nil {
		return unsent(r, ended)
	}
	if !s.inside.Load() || s.calls.Add(1) != s.at {
		return s.inner.RoundTrip(r)
	}
	if !s.carriedOut {
		if s.stop(); s.cutOff {
			return unsent(r, io.ErrUnexpectedEOF)
		}
		resp, err := s.send(beyondRecall(r))
		return inTime(r, resp, err)
	}
	resp, err := s.send(r)
	if err == nil {
		readWhole(resp)
	}
	if s.stop(); s.cutOff {
		return nil, io.ErrUnexpectedEOF
	}
	return inTime(r, resp, err)
}

// send gives an answer without a body an empty one, as http.Client does, so it can be read and closed.
func (s *Stop) send(r *http.Request) (*http.Response, error) {
	resp, err := s.inner.RoundTrip(r)
	if err == nil && resp.Body == nil {
		resp.Body = http.NoBody
	}
	return resp, err
}

// readWhole takes the answer off the provider's hands before its instance stops, since a provider still writing it may keep the second instance waiting.
func readWhole(resp *http.Response) {
	read, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	resp.Body = io.NopCloser(io.MultiReader(bytes.NewReader(read), endOfRead{err}))
}

// endOfRead ends an answer as the provider's own did, with err or whole when err is nil.
type endOfRead struct{ err error }

func (e endOfRead) Read([]byte) (int, error) { return 0, cmp.Or(e.err, io.EOF) }

// inTime is the answer to r, or what ended r when its instance stopped waiting before the answer came.
func inTime(r *http.Request, resp *http.Response, err error) (*http.Response, error) {
	ended := r.Context().Err()
	if err != nil || ended == nil {
		return resp, err
	}
	_ = resp.Body.Close()
	return nil, ended
}

// beyondRecall is r without its deadline or its client's Timeout, which a copy of r would carry along, since neither takes back a call already sent.
func beyondRecall(r *http.Request) *http.Request {
	sent := http.Request{
		Method: r.Method, URL: r.URL, Host: r.Host, Header: r.Header, Trailer: r.Trailer, Close: r.Close,
		Body: r.Body, GetBody: r.GetBody, ContentLength: r.ContentLength, TransferEncoding: r.TransferEncoding,
	}
	return sent.WithContext(context.WithoutCancel(r.Context()))
}

func (s *Stop) stop() {
	s.lost.Store(s.cutOff)
	s.hasStopped.Store(true)
	close(s.stopped)
	<-s.goOn
}

func unsent(r *http.Request, why error) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	return nil, why
}

// CutOff is true when the instance sends the provider no further call once it has stopped.
func (s *Stop) CutOff() bool { return s.cutOff }

func (s *Stop) String() string {
	if s.at == 0 {
		return "not stopped"
	}
	when, then := "before", "going on later"
	if s.carriedOut {
		when = "after"
	}
	if s.cutOff {
		then = "cut off"
	}
	return fmt.Sprintf("stopped %s call %d is carried out, %s", when, s.at, then)
}
