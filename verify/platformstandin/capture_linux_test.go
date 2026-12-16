//go:build linux

package platformstandin_test

// The connect capture returns each connect strace records of this process while a function runs, and fails when strace never attaches or stops before the function returns.

import (
	"errors"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

// tracedConnects is strace's own output for an IPv4, an IPv6 and an IPv4-mapped connect, and one to a Unix socket, which has no port.
const tracedConnects = `4242 connect(7, {sa_family=AF_INET, sin_port=htons(22), sin_addr=inet_addr("203.0.113.7")}, 16) = -1 EINPROGRESS (Operation now in progress)
4243 connect(8, {sa_family=AF_INET6, sin6_port=htons(443), sin6_flowinfo=htonl(0), inet_pton(AF_INET6, "2001:db8::1", &sin6_addr), sin6_scope_id=0}, 28) = 0
4243 connect(9, {sa_family=AF_INET6, sin6_port=htons(80), sin6_flowinfo=htonl(0), inet_pton(AF_INET6, "::ffff:203.0.113.9", &sin6_addr), sin6_scope_id=0}, 28) = 0
4244 connect(3, {sa_family=AF_UNIX, sun_path="/run/systemd/resolve/io.systemd.Resolve"}, 42) = 0
`

// How the fake strace goes on once it has written its trace.
const (
	attachedUntilInterrupted = `echo 'strace: Process 4242 attached with 6 threads' >&2; exec tail -f /dev/null`
	attachedThenExits        = `echo 'strace: Process 4242 attached' >&2; echo 'strace: lost the traced process' >&2; exit 1`
	refusesTheAttach         = `echo 'strace: attach: ptrace(PTRACE_SEIZE, 4242): Operation not permitted' >&2; exit 1`
	neverAttaches            = `echo 'strace: still starting' >&2; exec tail -f /dev/null`
	ignoresTheInterrupt      = `trap '' INT; echo 'strace: Process 4242 attached' >&2; echo 'strace: still tracing' >&2; exec tail -f /dev/null`
	refusesAndKeepsRunning   = `echo 'strace: attach: ptrace(PTRACE_SEIZE, 4242): Operation not permitted' >&2; exec 2>&-; exec tail -f /dev/null`
	exitsCleanlyOnTerm       = `trap '' INT; trap 'kill -KILL $!; exit 0' TERM; tail -f /dev/null 2>/dev/null & echo 'strace: Process 4242 attached' >&2; wait`
	// The trap precedes the attach line, as a real strace handles SIGINT before it attaches, since the capture may interrupt as soon as it reads that line.
	marksTheInterrupt = `trap 'kill $!; echo interrupted > "$0.stopped"; exit 0' INT; echo 'strace: Process 4242 attached' >&2; tail -f /dev/null & wait`
)

// pidfdOpen is Linux's pidfd_open, which the syscall package does not name.
const pidfdOpen = 434

func fakeStrace(t *testing.T, trace, then string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "strace")
	script := "#!/bin/sh\n" +
		`echo $$ > "$0.pid"` + "\n" +
		`printf '%s\n' "$@" > "$0.args"` + "\n" +
		`out=; while [ "$#" -gt 0 ]; do [ "$1" = -o ] && out=$2; shift; done` + "\n" +
		`cat "$0.trace" > "$out"` + "\n" +
		then + "\n"
	if err := os.WriteFile(path+".trace", []byte(trace), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	platformstandin.SetStrace(t, path)
	return path
}

func pidOf(t *testing.T, strace string) int {
	t.Helper()
	raw, err := os.ReadFile(strace + ".pid")
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

// awaitExit returns once the process has exited, without reaping it, so the capture still reads how it ended.
func awaitExit(t *testing.T, pid int) {
	t.Helper()
	fd, _, errno := syscall.Syscall(pidfdOpen, uintptr(pid), 0, 0)
	if errno == syscall.ESRCH {
		return
	}
	if errno != 0 {
		t.Fatalf("opening a pidfd for process %d: %v", pid, errno)
	}
	defer syscall.Close(int(fd))
	for {
		var exited syscall.FdSet
		exited.Bits[fd/64] |= 1 << (fd % 64)
		_, err := syscall.Select(int(fd)+1, &exited, nil, nil, nil)
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			t.Fatalf("waiting for process %d to exit: %v", pid, err)
		}
		return
	}
}

// captureWithin fails the test, and kills the fake strace so the capture can end, when the capture hangs.
func captureWithin(t *testing.T, strace string, during func()) ([]netip.AddrPort, error) {
	t.Helper()
	type result struct {
		connects []netip.AddrPort
		err      error
	}
	done := make(chan result, 1)
	go func() {
		connects, err := platformstandin.CaptureConnects(during)
		done <- result{connects, err}
	}()
	select {
	case r := <-done:
		return r.connects, r.err
	case <-time.After(10 * time.Second):
		_ = syscall.Kill(pidOf(t, strace), syscall.SIGKILL)
		t.Fatal("CaptureConnects did not return within 10s")
		return nil, nil
	}
}

func TestCaptureConnects_InterruptsALiveStraceWhoseKernelRecordCannotBeRead(t *testing.T) {
	strace := fakeStrace(t, tracedConnects, attachedUntilInterrupted)
	platformstandin.SetProcDir(t, t.TempDir())

	connects, err := captureWithin(t, strace, func() {})

	if err != nil || len(connects) != 3 {
		t.Errorf("CaptureConnects with strace's process record unreadable = %v, %v; want the three connects, since an unreadable record does not mean strace exited", connects, err)
	}
}

func TestCaptureConnects_StopsAStraceThatRefusedTheAttachButKeepsRunning(t *testing.T) {
	strace := fakeStrace(t, "", refusesAndKeepsRunning)

	_, err := captureWithin(t, strace, func() { t.Error("the function ran though strace never attached") })

	if err == nil || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Errorf("CaptureConnects with a strace that refused the attach and kept running = %v; want an error naming what strace said", err)
	}
	awaitExit(t, pidOf(t, strace))
}

// killOnCleanup kills and reaps a fake strace the capture was refused leave to kill.
func killOnCleanup(t *testing.T, strace string) {
	t.Cleanup(func() {
		pid := pidOf(t, strace)
		_ = syscall.Kill(pid, syscall.SIGKILL)
		_, _ = syscall.Wait4(pid, nil, 0, nil)
	})
}

func TestCaptureConnects_KillsStraceAndFailsNamingTheRefusalWhenItsInterruptIsRefused(t *testing.T) {
	strace := fakeStrace(t, tracedConnects, attachedUntilInterrupted)
	platformstandin.RefuseSignalsToStrace(t, os.Interrupt)

	connects, err := captureWithin(t, strace, func() {})

	if !errors.Is(err, platformstandin.ErrSignalRefused) || !strings.Contains(err.Error(), "interrupting strace") || !strings.Contains(err.Error(), "sent it a kill") || connects != nil {
		t.Errorf("CaptureConnects with strace's interrupt refused = %v, %v; want no connects and an error naming the refused interrupt and saying the capture sent strace a kill", connects, err)
	}
	awaitExit(t, pidOf(t, strace))
}

func TestCaptureConnects_ReturnsWithoutWaitingWhenStraceCanBeNeitherInterruptedNorKilled(t *testing.T) {
	strace := fakeStrace(t, tracedConnects, attachedUntilInterrupted)
	killOnCleanup(t, strace)
	platformstandin.RefuseSignalsToStrace(t, os.Interrupt, os.Kill)
	platformstandin.SetCaptureLimits(t, time.Minute, time.Minute)

	_, err := captureWithin(t, strace, func() {})

	if !errors.Is(err, platformstandin.ErrSignalRefused) || !strings.Contains(err.Error(), "interrupting strace") || !strings.Contains(err.Error(), "killing strace") {
		t.Errorf("CaptureConnects with strace's interrupt and kill refused = %v; want an error naming both refusals", err)
	}
}

func TestCaptureConnects_ReturnsAtItsDetachLimitWhenStraceIgnoresTheInterruptAndCannotBeKilled(t *testing.T) {
	strace := fakeStrace(t, "", ignoresTheInterrupt)
	killOnCleanup(t, strace)
	platformstandin.RefuseSignalsToStrace(t, os.Kill)
	platformstandin.SetCaptureLimits(t, time.Minute, 50*time.Millisecond)

	_, err := captureWithin(t, strace, func() {})

	if !errors.Is(err, platformstandin.ErrSignalRefused) || !strings.Contains(err.Error(), "did not detach within") || !strings.Contains(err.Error(), "killing strace") {
		t.Errorf("CaptureConnects with a strace that ignores the interrupt and whose kill is refused = %v; want an error saying it did not detach within the limit, naming the refused kill", err)
	}
}

func TestCaptureConnects_ReturnsWhenStraceRefusedTheAttachKeepsRunningAndCannotBeKilled(t *testing.T) {
	strace := fakeStrace(t, "", refusesAndKeepsRunning)
	killOnCleanup(t, strace)
	platformstandin.RefuseSignalsToStrace(t, os.Kill)

	_, err := captureWithin(t, strace, func() { t.Error("the function ran though strace never attached") })

	if !errors.Is(err, platformstandin.ErrSignalRefused) || !strings.Contains(err.Error(), "Operation not permitted") || !strings.Contains(err.Error(), "killing strace") {
		t.Errorf("CaptureConnects with a strace that refused the attach, kept running and whose kill is refused = %v; want an error naming what strace said and the refused kill", err)
	}
}

func TestCaptureConnects_ReturnsAtItsAttachLimitWhenStraceCannotBeKilled(t *testing.T) {
	strace := fakeStrace(t, "", neverAttaches)
	killOnCleanup(t, strace)
	platformstandin.RefuseSignalsToStrace(t, os.Kill)
	platformstandin.SetCaptureLimits(t, 50*time.Millisecond, time.Minute)

	_, err := captureWithin(t, strace, func() { t.Error("the function ran though strace never attached") })

	if !errors.Is(err, platformstandin.ErrSignalRefused) || !strings.Contains(err.Error(), "did not attach within") || !strings.Contains(err.Error(), "killing strace") {
		t.Errorf("CaptureConnects with a strace that never attaches and whose kill is refused = %v; want an error saying it did not attach within the limit, naming the refused kill", err)
	}
}

func TestCaptureConnects_ReturnsEachConnectStraceRecordedOfThisProcessWhileTheFunctionRan(t *testing.T) {
	strace := fakeStrace(t, tracedConnects, attachedUntilInterrupted)
	ran := 0

	connects, err := platformstandin.CaptureConnects(func() { ran++ })

	if err != nil {
		t.Fatalf("CaptureConnects = %v", err)
	}
	want := []netip.AddrPort{netip.MustParseAddrPort("203.0.113.7:22"), netip.MustParseAddrPort("[2001:db8::1]:443"), netip.MustParseAddrPort("203.0.113.9:80")}
	if !slices.Equal(connects, want) {
		t.Errorf("CaptureConnects = %v; want %v, the mapped address unmapped and the Unix socket left out", connects, want)
	}
	if ran != 1 {
		t.Errorf("the function ran %d times; want once", ran)
	}
	args, _ := os.ReadFile(strace + ".args")
	for _, arg := range []string{"-f", "trace=connect", "-p\n" + strconv.Itoa(os.Getpid())} {
		if !strings.Contains(string(args), arg) {
			t.Errorf("strace ran with arguments %q; want them to hold %q, following every thread and child of this process", args, arg)
		}
	}
}

func TestCaptureConnects_FailsWhenStraceExitsBeforeTheFunctionReturns(t *testing.T) {
	strace := fakeStrace(t, tracedConnects, attachedThenExits)

	connects, err := platformstandin.CaptureConnects(func() { awaitExit(t, pidOf(t, strace)) })

	if err == nil || !strings.Contains(err.Error(), "strace exited before the run ended") || !strings.Contains(err.Error(), "lost the traced process") || connects != nil {
		t.Errorf("CaptureConnects with a strace that exits early = %v, %v; want no connects and an error saying strace exited before the run ended, with what it said after it attached", connects, err)
	}
}

func TestCaptureConnects_FailsWhenAnotherProcessInterruptsStraceBeforeTheFunctionReturns(t *testing.T) {
	strace := fakeStrace(t, tracedConnects, attachedUntilInterrupted)
	awaitReaped := platformstandin.AwaitReapedStrace(t)

	connects, err := platformstandin.CaptureConnects(func() {
		if err := syscall.Kill(pidOf(t, strace), syscall.SIGINT); err != nil {
			t.Fatal(err)
		}
		awaitReaped()
	})

	if err == nil || !strings.Contains(err.Error(), "strace exited before the run ended") || connects != nil {
		t.Errorf("CaptureConnects with a strace another process interrupted during the run = %v, %v; want no connects and an error saying strace exited before the run ended", connects, err)
	}
}

func TestCaptureConnects_GivesUpAtItsAttachLimitAndStopsStraceNamingWhatItSaid(t *testing.T) {
	strace := fakeStrace(t, "", neverAttaches)
	platformstandin.SetCaptureLimits(t, 50*time.Millisecond, time.Minute)
	ran := false

	_, err := platformstandin.CaptureConnects(func() { ran = true })

	if err == nil || !strings.Contains(err.Error(), "did not attach within") || !strings.Contains(err.Error(), "still starting") {
		t.Errorf("CaptureConnects with a strace that never attaches = %v; want an error saying it did not attach within the limit, with what it said", err)
	}
	if ran {
		t.Error("the function ran though strace never attached; want it never run")
	}
	awaitExit(t, pidOf(t, strace))
}

func TestCaptureConnects_GivesUpAtItsDetachLimitAndStopsStraceNamingWhatItSaid(t *testing.T) {
	strace := fakeStrace(t, "", ignoresTheInterrupt)
	platformstandin.SetCaptureLimits(t, time.Minute, 50*time.Millisecond)

	_, err := platformstandin.CaptureConnects(func() {})

	if err == nil || !strings.Contains(err.Error(), "did not detach within") || !strings.Contains(err.Error(), "still tracing") {
		t.Errorf("CaptureConnects with a strace that ignores the interrupt = %v; want an error saying it did not detach within the limit, with what it said", err)
	}
	awaitExit(t, pidOf(t, strace))
}

func TestCaptureConnects_FailsWhenAConnectToAnIPAddressCouldNotBeRead(t *testing.T) {
	unreadable := tracedConnects + `4245 connect(10, {sa_family=AF_INET, sin_port=htons(22), sin_addr=inet_addr(unreadable)}, 16) = 0` + "\n"
	fakeStrace(t, unreadable, attachedUntilInterrupted)

	connects, err := platformstandin.CaptureConnects(func() {})

	if err == nil || !strings.Contains(err.Error(), "could not be read") || connects != nil {
		t.Errorf("CaptureConnects over a trace with a connect whose address it cannot read = %v, %v; want no connects and an error saying one could not be read", connects, err)
	}
}

func TestCaptureConnects_FailsNamingStracesWordsWhenItNeverAttachesAndRunsNothing(t *testing.T) {
	fakeStrace(t, "", refusesTheAttach)
	ran := false

	_, err := platformstandin.CaptureConnects(func() { ran = true })

	if err == nil || !strings.Contains(err.Error(), "before it attached") || !strings.Contains(err.Error(), "Operation not permitted") {
		t.Errorf("CaptureConnects with a strace refused the attach = %v; want an error saying it ended before it attached, with strace's words", err)
	}
	if ran {
		t.Error("the function ran though strace never attached; want it never run, since none of its connects would be recorded")
	}
}

func TestCaptureConnects_FailsNamingARecordedAddressThatDoesNotParse(t *testing.T) {
	fakeStrace(t, `4242 connect(7, {sa_family=AF_INET, sin_port=htons(22), sin_addr=inet_addr("999.0.0.1")}, 16) = 0`+"\n", attachedUntilInterrupted)

	_, err := platformstandin.CaptureConnects(func() {})

	if err == nil || !strings.Contains(err.Error(), "999.0.0.1") {
		t.Errorf("CaptureConnects over a trace naming 999.0.0.1 = %v; want an error naming the address", err)
	}
}

func TestCaptureConnects_DetachesStraceWhenTheFunctionEndsItsGoroutine(t *testing.T) {
	strace := fakeStrace(t, "", marksTheInterrupt)
	done := make(chan struct{})

	go func() {
		defer close(done)
		_, _ = platformstandin.CaptureConnects(runtime.Goexit)
	}()
	<-done

	if _, err := os.Stat(strace + ".stopped"); err != nil {
		t.Errorf("strace was not interrupted once the function ended its goroutine, as t.Fatal does: %v; want it detached", err)
	}
}

// endsCleanlyBefore makes the capture's sig to strace arrive only after strace has exited 0 on its own, refusing it when refuse is set.
func endsCleanlyBefore(t *testing.T, sig os.Signal, refuse bool) {
	platformstandin.SetSignalStrace(t, func(p *os.Process, got os.Signal) error {
		if got != sig {
			return p.Signal(got)
		}
		if err := p.Signal(syscall.SIGTERM); err != nil {
			return err
		}
		awaitExit(t, p.Pid)
		if refuse {
			return platformstandin.ErrSignalRefused
		}
		return p.Signal(got)
	})
}

func TestCaptureConnects_SaysStraceExitedCleanlyWhenItEndsBeforeTheKillThatFollowsARefusedInterrupt(t *testing.T) {
	fakeStrace(t, tracedConnects, exitsCleanlyOnTerm)
	endsCleanlyBefore(t, os.Interrupt, true)

	_, err := platformstandin.CaptureConnects(func() {})

	if !errors.Is(err, platformstandin.ErrSignalRefused) || !strings.Contains(err.Error(), "exited cleanly") || strings.Contains(err.Error(), "%!") {
		t.Errorf("CaptureConnects with strace's interrupt refused and strace exiting 0 before the kill = %v; want an error naming the refusal and saying strace exited cleanly", err)
	}
}

func TestCaptureConnects_SaysStraceExitedCleanlyWhenItEndsBeforeTheKillAtItsDetachLimit(t *testing.T) {
	fakeStrace(t, tracedConnects, exitsCleanlyOnTerm)
	endsCleanlyBefore(t, os.Kill, false)
	platformstandin.SetCaptureLimits(t, time.Minute, 50*time.Millisecond)

	_, err := platformstandin.CaptureConnects(func() {})

	if err == nil || !strings.Contains(err.Error(), "did not detach within") || !strings.Contains(err.Error(), "exited cleanly") || strings.Contains(err.Error(), "%!") {
		t.Errorf("CaptureConnects with strace ignoring the interrupt and exiting 0 before the kill = %v; want an error saying it did not detach within the limit and then exited cleanly", err)
	}
}

func TestCaptureConnects_FailsOnARecordedLineItDoesNotRecognise(t *testing.T) {
	fakeStrace(t, tracedConnects+"4245 connect(fd=7, addr=203.0.113.8:22) = 0\n", attachedUntilInterrupted)

	connects, err := platformstandin.CaptureConnects(func() {})

	if err == nil || !strings.Contains(err.Error(), "does not recognise") || !strings.Contains(err.Error(), "addr=203.0.113.8:22") || connects != nil {
		t.Errorf("CaptureConnects over a trace with a line in an unknown format = %v, %v; want no connects and an error naming the line, since a changed format would otherwise read as no connect", connects, err)
	}
}

func TestCaptureConnects_RecordsRealConnectsToLoopbackWithTheInstalledStrace(t *testing.T) {
	if _, err := exec.LookPath("strace"); err != nil {
		t.Skip("strace is not installed")
	}
	if scope, err := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope"); err == nil && strings.TrimSpace(string(scope)) > "1" {
		t.Skipf("Yama's ptrace_scope is %s, which lets no strace attach to this process", strings.TrimSpace(string(scope)))
	}
	var want []netip.AddrPort
	for _, network := range []string{"tcp4", "tcp6"} {
		host := map[string]string{"tcp4": "127.0.0.1", "tcp6": "[::1]"}[network]
		l, err := net.Listen(network, host+":0")
		if err != nil {
			t.Skipf("listening on %s: %v", host, err)
		}
		t.Cleanup(func() { l.Close() })
		want = append(want, l.Addr().(*net.TCPAddr).AddrPort())
	}

	connects, err := platformstandin.CaptureConnects(func() {
		for _, to := range want {
			conn, err := net.Dial("tcp", to.String())
			if err != nil {
				t.Errorf("dialling %s: %v", to, err)
				continue
			}
			conn.Close()
		}
	})

	if err != nil {
		t.Fatalf("CaptureConnects with the installed strace = %v", err)
	}
	for _, to := range want {
		if !slices.Contains(connects, to) {
			t.Errorf("CaptureConnects with the installed strace = %v; want it to hold %s", connects, to)
		}
	}
}
