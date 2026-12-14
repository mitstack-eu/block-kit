package egressforward

import (
	"testing"
	"time"
)

func SetDialTimeout(t *testing.T, limit time.Duration) {
	t.Helper()
	before := dialTimeout
	dialTimeout = limit
	t.Cleanup(func() { dialTimeout = before })
}
