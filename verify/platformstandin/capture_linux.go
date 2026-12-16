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
)

var (
	onAttach = func(*straceRun) {}
	procDir  = "/proc"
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
	// The deferred stop detaches strace when during ends its goroutine, as t.Fatal does.
	defer c.stop()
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
	cmd *exec.Cmd
	// stderr is read only once exited has been received, which is after the copy into it ends.
	stderr bytes.Buffer
	exited chan error
	once   sync.Once
	err    error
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
		_ = c.cmd.Process.Kill()
		return nil, errors.Join(fmt.Errorf("letting strace attach to this process: %w", errno), c.cmd.Wait())
	}
	_, err = io.WriteString(stdin, "go\n")
	stdin.Close()
	if err != nil {
		_ = c.cmd.Process.Kill()
		return nil, errors.Join(fmt.Errorf("telling strace to attach: %w", err), c.cmd.Wait())
	}
	stderr := bufio.NewReader(pipe)
	answered := make(chan attachAnswer, 1)
	go func() { answered <- awaitAttached(stderr) }()
	select {
	case answer := <-answered:
		if !answer.attached {
			_ = c.cmd.Process.Kill()
			return nil, fmt.Errorf("strace ended before it attached, and the capture needs %s installed and leave to trace this process: %s: %w",
				stracePath, strings.Join(answer.said, "; "), cmp.Or(errors.Join(answer.err, c.cmd.Wait()), errors.New("it exited cleanly")))
		}
	case <-time.After(attachLimit):
		_ = c.cmd.Process.Kill()
		answer := <-answered
		_ = c.cmd.Wait()
		return nil, fmt.Errorf("strace did not attach within %s, so the capture killed it: %s", attachLimit, strings.Join(answer.said, "; "))
	}
	go func() {
		_, _ = io.Copy(&c.stderr, stderr)
		c.exited <- c.cmd.Wait()
	}()
	return c, nil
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

// detach interrupts strace, which detaches and exits on SIGINT, and fails on any exit it sees before sending that interrupt; a SIGINT from another process in the instant before its own still reads as a clean stop.
func (c *straceRun) detach() error {
	if c.exitedAlready() {
		exit, _ := c.reaped()
		return c.endedEarly(exit)
	}
	if err := c.cmd.Process.Signal(os.Interrupt); err != nil {
		if errors.Is(err, os.ErrProcessDone) {
			err = nil
		} else {
			_ = c.cmd.Process.Kill()
			err = fmt.Errorf("interrupting strace: %w", err)
		}
		exit, _ := c.reaped()
		return c.endedEarly(errors.Join(err, exit))
	}
	exit, inTime := c.reaped()
	switch {
	case !inTime:
		return fmt.Errorf("strace did not detach within %s of the interrupt, so the capture killed it: %s", detachLimit, bytes.TrimSpace(c.stderr.Bytes()))
	case interrupted(exit):
		return nil
	default:
		return c.endedEarly(exit)
	}
}

// reaped returns strace's exit, and kills strace when that takes longer than detachLimit.
func (c *straceRun) reaped() (exit error, inTime bool) {
	select {
	case exit := <-c.exited:
		return exit, true
	case <-time.After(detachLimit):
		_ = c.cmd.Process.Kill()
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
		cmp.Or(err, errors.New("it exited cleanly")), bytes.TrimSpace(c.stderr.Bytes()))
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
