package kittest

import (
	"bytes"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

const (
	runMainSetting  = "KITTEST_RUN_MAIN"
	runMainValue    = "1"
	egressTestToken = "kittest-egress-token"
	mainListenLimit = 10 * time.Second
	mainListenProbe = 20 * time.Millisecond
	tokenFileMode   = 0o600
)

// clearedSettings never pass from the test process to the block's, so each run names its own route out.
var clearedSettings = []string{"HTTPS_PROXY", "https_proxy", "NO_PROXY", "no_proxy", egressnames.GuardAddressSetting, egressnames.TokenFileSetting}

// OperatorProcess says how AssertCallsOutThroughTheGuard runs a block's own main and makes it call out.
type OperatorProcess struct {
	// ListenSetting names the setting main reads its listen address from, such as LISTEN_ADDR.
	ListenSetting string
	// Env holds every further setting main needs, each as NAME=value.
	Env []string
	// CallOut sends the process serving at base, such as http://127.0.0.1:8080, a request that makes it call out, and
	// returns once the process has answered.
	CallOut func(tb testing.TB, base string)
}

// RunMainWhenAsked runs main in place of the tests when AssertCallsOutThroughTheGuard started this test binary as the
// block's own process, so TestMain calls it before anything else.
func RunMainWhenAsked(main func()) {
	if os.Getenv(runMainSetting) != runMainValue {
		return
	}
	main()
	os.Exit(0)
}

type egressRoutes struct {
	guard, direct []EgressTunnel
}

// AssertCallsOutThroughTheGuard runs the block's main twice from this test binary, whose TestMain must call
// RunMainWhenAsked. With the egress guard's settings named, every call out must reach the guard carrying the copy's
// token. With none named, the calls must go out through HTTPS_PROXY as before, carrying no token.
func AssertCallsOutThroughTheGuard(tb testing.TB, p OperatorProcess) {
	tb.Helper()
	tokenDir, err := os.MkdirTemp("", "kittest-egress-")
	if err != nil {
		tb.Fatalf("making a folder for the copy's token: %v", err)
	}
	defer func() { _ = os.RemoveAll(tokenDir) }()
	tokenFile := filepath.Join(tokenDir, "token")
	if err := os.WriteFile(tokenFile, []byte(egressTestToken), tokenFileMode); err != nil {
		tb.Fatalf("writing the copy's token: %v", err)
	}

	guarded, err := callsOut(tb, p, func(guard string) []string {
		return []string{egressnames.GuardAddressSetting + "=" + guard, egressnames.TokenFileSetting + "=" + tokenFile}
	})
	if err != nil {
		tb.Fatalf("with a guard named: %v", err)
	}
	checkGuarded(tb, guarded)

	unguarded, err := callsOut(tb, p, func(string) []string { return nil })
	if err != nil {
		tb.Fatalf("with no guard named: %v", err)
	}
	checkUnguarded(tb, unguarded)
}

func checkGuarded(tb testing.TB, routes egressRoutes) {
	tb.Helper()
	if len(routes.guard) == 0 {
		tb.Errorf("with a guard named, no call out reached the guard, and the calls to %v went out through HTTPS_PROXY; "+
			"call egressforward.Start in main before any call out", targetsOf(routes.direct))
	}
	if len(routes.guard) > 0 && len(routes.direct) > 0 {
		tb.Errorf("with a guard named, the calls to %v went out through HTTPS_PROXY past the guard", targetsOf(routes.direct))
	}
	for _, tunnel := range routes.guard {
		if tunnel.ProxyAuthorization != "Bearer "+egressTestToken {
			tb.Errorf("with a guard named, the tunnel to %s reached the guard without the copy's token", tunnel.Target)
		}
	}
}

func checkUnguarded(tb testing.TB, routes egressRoutes) {
	tb.Helper()
	if len(routes.direct) == 0 {
		tb.Error("with no guard named, no call out went through HTTPS_PROXY, where it went before the guard")
	}
	for _, tunnel := range routes.direct {
		if tunnel.ProxyAuthorization != "" {
			tb.Errorf("with no guard named, the tunnel to %s carried a Proxy-Authorization meant for a guard", tunnel.Target)
		}
	}
}

func targetsOf(tunnels []EgressTunnel) []string {
	var targets []string
	for _, tunnel := range tunnels {
		targets = append(targets, tunnel.Target)
	}
	return targets
}

// callsOut runs main with the settings guardSettings gives for a stand-in guard, and HTTPS_PROXY at a stand-in for the
// route out a copy takes without one, then reports which of the two each call out reached.
func callsOut(tb testing.TB, p OperatorProcess, guardSettings func(guardAddress string) []string) (egressRoutes, error) {
	tb.Helper()
	guard, err := StartEgressRecorder(nil)
	if err != nil {
		return egressRoutes{}, err
	}
	defer func() { _ = guard.Close() }()
	direct, err := StartEgressRecorder(nil)
	if err != nil {
		return egressRoutes{}, err
	}
	defer func() { _ = direct.Close() }()
	addr, err := freeLoopbackAddress()
	if err != nil {
		return egressRoutes{}, err
	}
	settings := append(slices.Clone(p.Env), guardSettings(guard.Address())...)
	settings = append(settings, p.ListenSetting+"="+addr, "HTTPS_PROXY="+direct.ProxyURL(), runMainSetting+"="+runMainValue)
	stop, err := startMain(addr, settings)
	if err != nil {
		return egressRoutes{}, err
	}
	defer stop()
	p.CallOut(tb, "http://"+addr)
	return egressRoutes{guard: guard.Tunnels(), direct: direct.Tunnels()}, nil
}

func freeLoopbackAddress() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("finding a free loopback port for the block's main: %w", err)
	}
	addr := listener.Addr().String()
	return addr, listener.Close()
}

// startMain starts this test binary as the block's process and returns once it listens on addr, with the stop that
// ends it.
func startMain(addr string, settings []string) (func(), error) {
	var output bytes.Buffer
	cmd := exec.Command(os.Args[0])
	cmd.Env = settingsOver(os.Environ(), settings)
	cmd.Stdout, cmd.Stderr = &output, &output
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("starting the block's main: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	stop := func() { _ = cmd.Process.Kill(); <-exited }
	deadline := time.NewTimer(mainListenLimit)
	defer deadline.Stop()
	probe := time.NewTicker(mainListenProbe)
	defer probe.Stop()
	for {
		if conn, err := net.DialTimeout("tcp", addr, mainListenProbe); err == nil {
			_ = conn.Close()
			return stop, nil
		}
		select {
		case <-exited:
			return nil, fmt.Errorf("the block's main ended before it listened on %s, writing: %s", addr, output.String())
		case <-deadline.C:
			stop()
			return nil, fmt.Errorf("the block's main did not listen on %s within %s, writing: %s", addr, mainListenLimit, output.String())
		case <-probe.C:
		}
	}
}

// settingsOver drops from environ every setting the block's process gets afresh, then adds settings.
func settingsOver(environ, settings []string) []string {
	replaced := slices.Clone(clearedSettings)
	for _, setting := range settings {
		name, _, _ := strings.Cut(setting, "=")
		replaced = append(replaced, name)
	}
	kept := slices.DeleteFunc(slices.Clone(environ), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return slices.Contains(replaced, name)
	})
	return append(kept, settings...)
}
