package platformstandin

import "testing"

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
