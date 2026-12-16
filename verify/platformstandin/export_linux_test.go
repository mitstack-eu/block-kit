//go:build linux

package platformstandin

import "testing"

func SetStrace(t testing.TB, path string) {
	before := stracePath
	stracePath = path
	t.Cleanup(func() { stracePath = before })
}
