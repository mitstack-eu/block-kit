package guard

import (
	"testing"
	"time"
)

const FirstBackoff = firstBackoff

// SetFetchLimit bounds each fetch of the reach route by limit until the test ends.
func SetFetchLimit(t *testing.T, limit time.Duration) {
	t.Helper()
	before := fetchLimit
	fetchLimit = limit
	t.Cleanup(func() { fetchLimit = before })
}
