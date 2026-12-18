package kittest

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/mitstack-eu/block-kit/helpers/sender"
)

const (
	runMainSetting  = "KITTEST_RUN_MAIN"
	runMainValue    = "1"
	lookupsSetting  = "KITTEST_LOOKUPS_FILE"
	egressTestToken = "kittest-egress-token"
	tokenFileMode   = 0o600
)

var mainListenLimit = 10 * time.Second

// clearedSettings never pass from the test process to the block's, so each run names its own route out.
var clearedSettings = []string{
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy",
	egressnames.GuardAddressSetting, egressnames.TokenFileSetting, sender.TokenFileSetting,
}

// OperatorProcess says how AssertCallsOutThroughTheGuard runs a block's own main and makes it call out.
type OperatorProcess struct {
	ListenSetting string
	Manifest      []byte
	Env           []string
	CallOut       func(tb testing.TB, base string)
}

// RunMainWhenAsked runs main in place of the tests when AssertCallsOutThroughTheGuard started this test binary as the block's process.
func RunMainWhenAsked(main func()) {
	if os.Getenv(runMainSetting) != runMainValue {
		return
	}
	net.DefaultResolver = &net.Resolver{PreferGo: true, Dial: refuseLookup(os.Getenv(lookupsSetting))}
	main()
	os.Exit(0)
}

// refuseLookup fails each name main resolves itself, since a call through a proxy leaves the name to the proxy.
func refuseLookup(file string) func(context.Context, string, string) (net.Conn, error) {
	return func(context.Context, string, string) (net.Conn, error) {
		client, server := net.Pipe()
		go noteLookup(server, file)
		return client, nil
	}
}

func noteLookup(conn net.Conn, file string) {
	defer func() { _ = conn.Close() }()
	name := "a name whose query could not be read"
	if query, err := readQuery(conn); err == nil {
		if asked, err := questionName(query); err == nil {
			name = asked
		}
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, tokenFileMode)
	if err != nil {
		fmt.Fprintf(os.Stderr, "kittest: noting the lookup of %s: %v\n", name, err)
		return
	}
	defer func() { _ = f.Close() }()
	if _, err := fmt.Fprintln(f, name); err != nil {
		fmt.Fprintf(os.Stderr, "kittest: noting the lookup of %s: %v\n", name, err)
	}
}

// readQuery reads one query as Go's resolver writes it over a stream: its length in two bytes, then the query.
func readQuery(conn net.Conn) ([]byte, error) {
	var size [2]byte
	if _, err := io.ReadFull(conn, size[:]); err != nil {
		return nil, err
	}
	query := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(conn, query)
	return query, err
}

const (
	dnsHeaderSize  = 12
	dnsMaxLabelLen = 63
)

// questionName reads the name of a DNS query's first question, label by label after the 12-byte header (RFC 1035 section 4.1).
func questionName(query []byte) (string, error) {
	if len(query) < dnsHeaderSize || binary.BigEndian.Uint16(query[4:6]) == 0 {
		return "", errors.New("the query holds no question")
	}
	var labels []string
	for rest := query[dnsHeaderSize:]; ; {
		if len(rest) == 0 {
			return "", errors.New("the question's name has no end")
		}
		size := int(rest[0])
		if size == 0 {
			return strings.Join(labels, "."), nil
		}
		if size > dnsMaxLabelLen || size >= len(rest) {
			return "", fmt.Errorf("the question's name holds a label of %d bytes, past what the query or a label allows", size)
		}
		labels = append(labels, string(rest[1:1+size]))
		rest = rest[1+size:]
	}
}

type egressRoutes struct {
	guard, direct []EgressTunnel
	lookups       []string
	output        *namedOutput
}

// AssertCallsOutThroughTheGuard runs the block's main with the egress guard's settings and without them, and fails unless every call out it can see takes the route each run names to a host spec.reaches admits.
func AssertCallsOutThroughTheGuard(tb testing.TB, p OperatorProcess) {
	tb.Helper()
	if os.Getenv(runMainSetting) == runMainValue {
		tb.Fatal("the check runs inside the block's process it started; call kittest.RunMainWhenAsked(main) first in TestMain")
	}
	if len(p.Manifest) == 0 {
		tb.Fatal("OperatorProcess.Manifest is empty; pass the block's manifest so each call out is held against spec.reaches")
	}
	if p.ListenSetting == "" || p.CallOut == nil {
		tb.Fatal("OperatorProcess needs ListenSetting, the setting main reads its listen address from, and CallOut, the request that makes it call out")
	}
	dir, err := os.MkdirTemp("", "kittest-egress-")
	if err != nil {
		tb.Fatalf("making a folder for the guard's token: %v", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	tokenFile := filepath.Join(dir, "token")
	if err := os.WriteFile(tokenFile, []byte(egressTestToken), tokenFileMode); err != nil {
		tb.Fatalf("writing the guard's token: %v", err)
	}
	tb.Logf("this check sees each name main looks up through Go's default resolver and each call that reaches HTTPS_PROXY or the guard. "+
		"It cannot see a call main dials to an address literal, or a name main looks up through a resolver of its own; "+
		"on a cluster, the network rule of a namespace labelled %s=%s stops those", egressnames.GuardOnlyNamespaceLabel, egressnames.GuardOnlyNamespaceValue)

	guarded, err := callsOut(tb, p, filepath.Join(dir, "guarded-lookups"), func(guard string) []string {
		return []string{egressnames.GuardAddressSetting + "=" + guard, egressnames.TokenFileSetting + "=" + tokenFile}
	})
	if err != nil {
		tb.Fatalf("with a guard named: %v", err)
	}
	checkGuarded(tb, guarded)
	checkProcess(tb, p.Manifest, "with a guard named", guarded)

	unguarded, err := callsOut(tb, p, filepath.Join(dir, "unguarded-lookups"), func(string) []string { return nil })
	if err != nil {
		tb.Fatalf("with no guard named: %v", err)
	}
	checkUnguarded(tb, unguarded)
	checkProcess(tb, p.Manifest, "with no guard named", unguarded)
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
		if tunnel.ProxyAuthorization != egressnames.GuardAuthorizationPrefix+egressTestToken {
			tb.Errorf("with a guard named, the tunnel to %s reached the guard without the token its settings name", tunnel.Target)
		}
	}
}

func checkUnguarded(tb testing.TB, routes egressRoutes) {
	tb.Helper()
	if len(routes.direct) == 0 {
		tb.Error("with no guard named, no call out went through HTTPS_PROXY")
	}
	for _, tunnel := range routes.direct {
		if tunnel.ProxyAuthorization != "" {
			tb.Errorf("with no guard named, the tunnel to %s carried a Proxy-Authorization meant for a guard", tunnel.Target)
		}
	}
}

func checkProcess(tb testing.TB, manifest []byte, run string, routes egressRoutes) {
	tb.Helper()
	for _, problem := range routes.output.leaks() {
		tb.Errorf("%s, %s; log no token", run, problem)
	}
	tb.Logf("%s, the block's main wrote: %s", run, routes.output)
	if len(routes.lookups) > 0 {
		tb.Errorf("%s, main looked up %v itself, so those calls went past every proxy", run, routes.lookups)
	}
	check, err := CheckReaches(manifest, append(targetsOf(routes.guard), targetsOf(routes.direct)...))
	if err != nil {
		tb.Errorf("%s: %v", run, err)
		return
	}
	for _, problem := range unlistedProblems(check) {
		tb.Errorf("%s, spec.reaches check: %s", run, problem)
	}
}

func targetsOf(tunnels []EgressTunnel) []string {
	var targets []string
	for _, tunnel := range tunnels {
		targets = append(targets, tunnel.Target)
	}
	return targets
}

// callsOut runs main with guardSettings for a stand-in guard and HTTPS_PROXY at a second recorder, and reports which of the two each call out reached.
func callsOut(tb testing.TB, p OperatorProcess, lookupsFile string, guardSettings func(guardAddress string) []string) (egressRoutes, error) {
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
	settings = append(settings, p.ListenSetting+"="+addr, "HTTPS_PROXY="+direct.ProxyURL(),
		runMainSetting+"="+runMainValue, lookupsSetting+"="+lookupsFile)
	process, err := startMain(addr, settings)
	if err != nil {
		return egressRoutes{}, err
	}
	defer process.stop()
	p.CallOut(tb, "http://"+addr)
	process.stop()
	lookups, err := readLookups(lookupsFile)
	return egressRoutes{guard: guard.Tunnels(), direct: direct.Tunnels(), lookups: lookups, output: process.output}, err
}

func readLookups(file string) ([]string, error) {
	raw, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the names the block's main looked up: %w", err)
	}
	names := strings.Fields(string(raw))
	slices.Sort(names)
	return slices.Compact(names), nil
}

func freeLoopbackAddress() (string, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("finding a free loopback port for the block's main: %w", err)
	}
	addr := listener.Addr().String()
	return addr, listener.Close()
}

// namedOutput keeps what main writes, closes named once that holds the address main was told to listen on, and wakes a waiter on wrote at each write.
type namedOutput struct {
	mu      sync.Mutex
	text    strings.Builder
	address string
	named   chan struct{}
	wrote   chan struct{}
}

func (o *namedOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.text.Write(p)
	if o.address != "" && strings.Contains(o.text.String(), o.address) {
		close(o.named)
		o.address = ""
	}
	select {
	case o.wrote <- struct{}{}:
	default:
	}
	return len(p), nil
}

var guardToken = guarded{label: "the egress guard's token", value: egressTestToken}

// String is the one way main's output reaches a log or an error, so the stand-in guard's token is always held back.
func (o *namedOutput) String() string {
	return strings.ReplaceAll(o.raw(), guardToken.value, "[the egress guard's token]")
}

func (o *namedOutput) raw() string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.text.String()
}

func (o *namedOutput) leaks() []string {
	return leaks("main's output", o.raw(), []guarded{guardToken})
}

type mainProcess struct {
	output *namedOutput
	stop   func()
}

// startMain starts this test binary as the block's process and returns once main has written addr, the signal that it listens there.
func startMain(addr string, settings []string) (mainProcess, error) {
	output := &namedOutput{address: addr, named: make(chan struct{}), wrote: make(chan struct{}, 1)}
	cmd := exec.Command(os.Args[0])
	cmd.Env = settingsOver(os.Environ(), settings)
	cmd.Stdout, cmd.Stderr = output, output
	// A child main started keeps the output pipes open past main's exit, so Wait stops waiting on them after a second.
	cmd.WaitDelay = time.Second
	if err := cmd.Start(); err != nil {
		return mainProcess{}, fmt.Errorf("starting the block's main: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	var once sync.Once
	process := mainProcess{output: output, stop: func() { once.Do(func() { _ = cmd.Process.Kill(); <-exited }) }}
	limit := time.NewTimer(mainListenLimit)
	defer limit.Stop()
	select {
	case <-output.named:
	case <-exited:
		return mainProcess{}, fmt.Errorf("the block's main ended before it wrote the address %s it listens on, writing: %s", addr, output.String())
	case <-limit.C:
		process.stop()
		return mainProcess{}, fmt.Errorf("the block's main did not write the address %s it listens on within %s; log it once main listens there. It wrote: %s",
			addr, mainListenLimit, output.String())
	}
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		process.stop()
		return mainProcess{}, fmt.Errorf("the block's main wrote the address %s before it listened there; log it once main listens: %w", addr, err)
	}
	_ = conn.Close()
	return process, nil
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
