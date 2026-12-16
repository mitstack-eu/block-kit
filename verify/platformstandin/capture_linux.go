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
)

// prSetPtracer is Linux's PR_SET_PTRACER, which lets the named process attach to this one under Yama's ptrace scope 1.
const prSetPtracer = 0x59616d61

var connectTo = regexp.MustCompile(`sin6?_port=htons\((\d+)\)[^}]*?"([0-9A-Fa-f.:]+)"`)

var onAttach = func(*straceRun) {}

// CaptureConnects runs during with strace attached to this process and returns the address and port of every connect(2)
// any of its threads or children made meanwhile, whether or not the connection opened. It fails when strace never
// attaches, which leaves during unrun, or when strace exits before during returns, since part of the run went unrecorded.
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
	cmd    *exec.Cmd
	stderr bytes.Buffer
	exited chan error
	once   sync.Once
	err    error
}

// attachStrace returns once strace says it attached; its shell waits for this process's leave to be traced before it
// becomes strace, so the attach never races the leave.
func attachStrace(trace string) (*straceRun, error) {
	c := &straceRun{exited: make(chan error, 1)}
	c.cmd = exec.Command("sh", "-c", `read -r go && exec "$0" -f -e trace=connect -e signal=none -o "$1" -p "$2"`,
		stracePath, trace, strconv.Itoa(os.Getpid()))
	stdin, err := c.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := c.cmd.StderrPipe()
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
	var said []string
	lines := bufio.NewScanner(stderr)
	for lines.Scan() {
		if strings.Contains(lines.Text(), "attached") {
			go func() {
				_, _ = io.Copy(&c.stderr, stderr)
				c.exited <- c.cmd.Wait()
			}()
			return c, nil
		}
		said = append(said, lines.Text())
	}
	return nil, fmt.Errorf("strace ended before it attached, and the capture needs %s installed and leave to trace this process: %s: %w",
		stracePath, strings.Join(said, "; "), cmp.Or(errors.Join(lines.Err(), c.cmd.Wait()), errors.New("it exited cleanly")))
}

// stop interrupts strace, which detaches and exits on SIGINT, and fails when it had already exited any other way.
func (c *straceRun) stop() error {
	c.once.Do(func() {
		var err error
		select {
		case err = <-c.exited:
		default:
			if signalErr := c.cmd.Process.Signal(os.Interrupt); signalErr != nil {
				err = signalErr
			}
			err = cmp.Or(err, <-c.exited)
		}
		if interrupted(err) {
			return
		}
		c.err = fmt.Errorf("strace exited before the run ended, so part of the run went unrecorded: %w\n%s",
			cmp.Or(err, errors.New("it exited cleanly")), bytes.TrimSpace(c.stderr.Bytes()))
	})
	return c.err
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
	var connects []netip.AddrPort
	for _, m := range connectTo.FindAllSubmatch(raw, -1) {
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
