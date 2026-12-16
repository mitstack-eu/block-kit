//go:build linux

package platformstandin

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// prSetPtracer is Linux's PR_SET_PTRACER, which lets the named process attach to this one under Yama's ptrace scope 1.
const prSetPtracer = 0x59616d61

var (
	connectTo = regexp.MustCompile(`sin6?_port=htons\((\d+)\)[^}]*?"([0-9A-Fa-f.:]+)"`)
	ipConnect = regexp.MustCompile(`connect\(\d+, \{sa_family=AF_INET6?,`)
	// traceLine is each line strace -f -e trace=connect -e signal=none writes: a connect, finished or not, the rest of one, or a process's exit or signal.
	traceLine = regexp.MustCompile(`^(\d+ +)?(connect\(\d+, (\{sa_family=|NULL|0x[0-9a-f]+)|<\.\.\. connect resumed>|\+\+\+ .* \+\+\+$|--- .* ---$)`)
)

var (
	onAttach     = func(*straceRun) {}
	procDir      = "/proc"
	signalStrace = func(p *os.Process, sig os.Signal) error { return p.Signal(sig) }
)

// CaptureConnects runs during with strace attached to this process and returns the address and port of every connect(2) any of its threads or children made meanwhile.
func CaptureConnects(during func()) ([]netip.AddrPort, error) {
	dir, err := os.MkdirTemp("", "connect-capture-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	trace := filepath.Join(dir, "connect.trace")
	c, err := attachStrace(trace)
	if err != nil {
		return nil, err
	}
	onAttach(c)
	// The deferred stop detaches strace when during ends its goroutine, as t.Fatal does, when no caller receives its error.
	defer func() { _ = c.stop() }()
	during()
	if err := c.stop(); err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(trace)
	if err != nil {
		return nil, fmt.Errorf("reading strace's record: %w", err)
	}
	return parseConnects(raw)
}

type straceRun struct {
	cmd    *exec.Cmd
	stderr lockedBuffer
	exited chan error
	once   sync.Once
	err    error
}

// lockedBuffer lets the capture read what strace said while strace still runs, as it does after a refused kill.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) said() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return bytes.TrimSpace(slices.Clone(b.buf.Bytes()))
}

type attachAnswer struct {
	attached bool
	said     []string
	err      error
}

// attachStrace returns once strace says it attached, and its shell becomes strace only after this process lets it trace.
func attachStrace(trace string) (*straceRun, error) {
	c := &straceRun{exited: make(chan error, 1)}
	c.cmd = exec.Command("sh", "-c", `read -r go && exec "$0" -f -e trace=connect -e signal=none -o "$1" -p "$2"`,
		stracePath, trace, strconv.Itoa(os.Getpid()))
	stdin, err := c.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	pipe, err := c.cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	if err := c.cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the connect capture: %w", err)
	}
	if _, _, errno := syscall.RawSyscall(syscall.SYS_PRCTL, prSetPtracer, uintptr(c.cmd.Process.Pid), 0); errno != 0 {
		return nil, errors.Join(fmt.Errorf("letting strace attach to this process: %w", errno), c.killAndWait())
	}
	_, err = io.WriteString(stdin, "go\n")
	stdin.Close()
	if err != nil {
		return nil, errors.Join(fmt.Errorf("telling strace to attach: %w", err), c.killAndWait())
	}
	stderr := bufio.NewReader(pipe)
	answered := make(chan attachAnswer, 1)
	go func() { answered <- awaitAttached(stderr) }()
	select {
	case answer := <-answered:
		if !answer.attached {
			return nil, fmt.Errorf("strace ended before it attached, and the capture needs %s installed and leave to trace this process: %s: %w",
				stracePath, strings.Join(answer.said, "; "), cmp.Or(errors.Join(answer.err, c.killAndWait()), errors.New("it exited cleanly")))
		}
	case <-time.After(attachLimit):
		if err := c.kill(); err != nil {
			return nil, fmt.Errorf("strace did not attach within %s: %w", attachLimit, err)
		}
		answer := <-answered
		_ = c.cmd.Wait()
		return nil, fmt.Errorf("strace did not attach within %s, so the capture killed it: %s", attachLimit, strings.Join(answer.said, "; "))
	}
	go func() {
		if _, err := io.Copy(&c.stderr, stderr); err != nil {
			fmt.Fprintf(&c.stderr, "\nreading what strace said failed: %v", err)
		}
		c.exited <- c.cmd.Wait()
	}()
	return c, nil
}

// kill fails on a kill that did not reach strace, after which no caller waits, since strace may then never exit.
func (c *straceRun) kill() error {
	if err := signalStrace(c.cmd.Process, os.Kill); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("killing strace: %w", err)
	}
	return nil
}

func (c *straceRun) killAndWait() error {
	if err := c.kill(); err != nil {
		return err
	}
	return c.cmd.Wait()
}

func awaitAttached(stderr *bufio.Reader) attachAnswer {
	var said []string
	for {
		line, err := stderr.ReadString('\n')
		if strings.Contains(line, "attached") {
			return attachAnswer{attached: true}
		}
		if line = strings.TrimSpace(line); line != "" {
			said = append(said, line)
		}
		if errors.Is(err, io.EOF) {
			return attachAnswer{said: said}
		}
		if err != nil {
			return attachAnswer{said: said, err: err}
		}
	}
}

func (c *straceRun) stop() error {
	c.once.Do(func() { c.err = c.detach() })
	return c.err
}

// detach interrupts strace, which detaches and exits on SIGINT, and fails on any exit it sees before sending that interrupt; an interrupt from another process that strace has not finished exiting on when detach checks still reads as detach's own.
func (c *straceRun) detach() error {
	if c.exitedAlready() {
		exit, _ := c.reaped()
		return c.endedEarly(exit)
	}
	err := signalStrace(c.cmd.Process, os.Interrupt)
	switch {
	case errors.Is(err, os.ErrProcessDone):
		exit, _ := c.reaped()
		return c.endedEarly(exit)
	case err != nil:
		if killErr := c.kill(); killErr != nil {
			return fmt.Errorf("interrupting strace: %w", errors.Join(err, killErr))
		}
		exit, _ := c.reaped()
		return fmt.Errorf("interrupting strace: %w, so the capture sent it a kill: %w\n%s", err, cmp.Or(exit, errors.New("it had exited cleanly")), c.stderr.said())
	}
	exit, inTime := c.reaped()
	switch {
	case !inTime:
		return fmt.Errorf("strace did not detach within %s of the interrupt: %w\n%s", detachLimit, cmp.Or(exit, errors.New("it then exited cleanly")), c.stderr.said())
	case interrupted(exit):
		return nil
	default:
		return c.endedEarly(exit)
	}
}

// reaped returns strace's exit, killing strace when that takes longer than detachLimit, and returns a failed kill at once as the exit.
func (c *straceRun) reaped() (exit error, inTime bool) {
	select {
	case exit := <-c.exited:
		return exit, true
	case <-time.After(detachLimit):
		if err := c.kill(); err != nil {
			return err, false
		}
		return <-c.exited, false
	}
}

// exitedAlready reads the kernel's record as well as exited, since cmd.Wait reaps an exit some time after it happens.
func (c *straceRun) exitedAlready() bool {
	if len(c.exited) > 0 {
		return true
	}
	stat, err := os.ReadFile(filepath.Join(procDir, strconv.Itoa(c.cmd.Process.Pid), "stat"))
	if err != nil {
		return false
	}
	fields := bytes.Fields(stat[bytes.LastIndexByte(stat, ')')+1:])
	return len(fields) > 0 && (fields[0][0] == 'Z' || fields[0][0] == 'X')
}

func (c *straceRun) endedEarly(err error) error {
	return fmt.Errorf("strace exited before the run ended, so part of the run went unrecorded: %w\n%s",
		cmp.Or(err, errors.New("it exited cleanly")), c.stderr.said())
}

func interrupted(err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	status, ok := exit.Sys().(syscall.WaitStatus)
	return ok && status.Signaled() && status.Signal() == syscall.SIGINT
}

func parseConnects(raw []byte) ([]netip.AddrPort, error) {
	for line := range bytes.Lines(raw) {
		if line = bytes.TrimSpace(line); len(line) > 0 && !traceLine.Match(line) {
			return nil, fmt.Errorf("strace recorded a line the capture does not recognise, so strace's format may have changed: %q", line)
		}
	}
	matches := connectTo.FindAllSubmatch(raw, -1)
	if recorded := len(ipConnect.FindAll(raw, -1)); recorded != len(matches) {
		return nil, fmt.Errorf("strace recorded %d connects to an IP address and the capture read %d, so the others could not be read", recorded, len(matches))
	}
	var connects []netip.AddrPort
	for _, m := range matches {
		address, err := netip.ParseAddr(string(m[2]))
		if err != nil {
			return nil, fmt.Errorf("strace recorded a connect to %q, which does not parse: %w", m[2], err)
		}
		port, err := strconv.ParseUint(string(m[1]), 10, 16)
		if err != nil {
			return nil, fmt.Errorf("strace recorded a connect to port %q, which does not parse: %w", m[1], err)
		}
		connects = append(connects, netip.AddrPortFrom(address.Unmap(), uint16(port)))
	}
	return connects, nil
}
