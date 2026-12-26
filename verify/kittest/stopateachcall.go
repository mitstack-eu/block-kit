package kittest

import (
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
	stopped, goOn      chan struct{}
}

// StopAtEachCall yields one Stop for each call the first instance sends inside Between, before and after inner carries that call out, and with that instance then cut off or going on later; it panics when the first instance sends no call through the Stop.
func StopAtEachCall(inner http.RoundTripper) iter.Seq[*Stop] {
	return func(yield func(*Stop) bool) {
		for way := range 4 {
			for at := int64(1); ; at++ {
				s := &Stop{inner: inner, at: at, carriedOut: way&2 != 0, cutOff: way&1 != 0, stopped: make(chan struct{}), goOn: make(chan struct{})}
				if !yield(s) {
					return
				}
				if s.calls.Load() == 0 {
					panic("kittest: the first instance sent no call through its Stop; give the Stop to that instance's client as its transport, and run both through Between")
				}
				if s.calls.Load() < at {
					break
				}
			}
		}
	}
}

// Between runs first until it stops or ends, then second to its end, and then lets first go on to its own end; a second Between on the same Stop panics.
func (s *Stop) Between(first, second func()) {
	if s.ran.Swap(true) {
		panic("kittest: a Stop runs one Between; put the whole scene of the two instances inside it")
	}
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

// RoundTrip carries the call out unless the instance is cut off, and stops at the one call inside Between that s names.
func (s *Stop) RoundTrip(r *http.Request) (*http.Response, error) {
	if s.lost.Load() {
		return cutOff(r)
	}
	if !s.inside.Load() || s.calls.Add(1) != s.at {
		return s.inner.RoundTrip(r)
	}
	if !s.carriedOut {
		if s.stop(); s.cutOff {
			return cutOff(r)
		}
		return s.inner.RoundTrip(r)
	}
	resp, err := s.inner.RoundTrip(r)
	if s.stop(); s.cutOff {
		if err == nil {
			_ = resp.Body.Close()
		}
		return nil, io.ErrUnexpectedEOF
	}
	return resp, err
}

func (s *Stop) stop() {
	s.lost.Store(s.cutOff)
	close(s.stopped)
	<-s.goOn
}

func cutOff(r *http.Request) (*http.Response, error) {
	if r.Body != nil {
		_ = r.Body.Close()
	}
	return nil, io.ErrUnexpectedEOF
}

// CutOff is true when the instance sends the provider no further call once it has stopped.
func (s *Stop) CutOff() bool { return s.cutOff }

func (s *Stop) String() string {
	when, then := "before", "going on later"
	if s.carriedOut {
		when = "after"
	}
	if s.cutOff {
		then = "cut off"
	}
	return fmt.Sprintf("stopped %s call %d is carried out, %s", when, s.at, then)
}
