package egressforward

import (
	"testing"
	"time"
)

// SetDialTimeout bounds reaching the guard and its answer by limit until the test ends.
func SetDialTimeout(t *testing.T, limit time.Duration) {
	t.Helper()
	before := dialTimeout
	dialTimeout = limit
	t.Cleanup(func() { dialTimeout = before })
}
