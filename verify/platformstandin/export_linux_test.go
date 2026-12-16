package platformstandin

import (
	"errors"
	"os"
	"slices"
	"testing"
)

func SetProcDir(t testing.TB, dir string) {
	before := procDir
	procDir = dir
	t.Cleanup(func() { procDir = before })
}

func AwaitReapedStrace(t testing.TB) (await func()) {
	var run *straceRun
	before := onAttach
	onAttach = func(c *straceRun) { run = c }
	t.Cleanup(func() { onAttach = before })
	return func() {
		exit := <-run.exited
		run.exited <- exit
	}
}

var ErrSignalRefused = errors.New("the test refused this signal")

func SetSignalStrace(t testing.TB, signal func(p *os.Process, sig os.Signal) error) {
	before := signalStrace
	signalStrace = signal
	t.Cleanup(func() { signalStrace = before })
}

func RefuseSignalsToStrace(t testing.TB, refused ...os.Signal) {
	before := signalStrace
	signalStrace = func(p *os.Process, sig os.Signal) error {
		if slices.Contains(refused, sig) {
			return ErrSignalRefused
		}
		return before(p, sig)
	}
	t.Cleanup(func() { signalStrace = before })
}
