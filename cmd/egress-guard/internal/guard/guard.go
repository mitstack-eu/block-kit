// Package guard is the egress guard: a Smokescreen proxy that opens a copy's tunnel only to an exact host the copy's block may reach, as the reach route's held set names it.
package guard

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/sirupsen/logrus"
	"github.com/stripe/goproxy"
	"github.com/stripe/smokescreen/pkg/smokescreen"
	acl "github.com/stripe/smokescreen/pkg/smokescreen/acl/v1"
	"github.com/stripe/smokescreen/pkg/smokescreen/conntrack"
)

// Host is one host a block may reach, as the reach route answers it.
type Host struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

// Block is one block's hosts and the account its copies' tokens name.
type Block struct {
	Block   string `json:"block"`
	Subject string `json:"subject,omitempty"`
	Hosts   []Host `json:"hosts"`
}

// Job is one answer of the reach route: the set's version, the key set that signs copies' tokens, and every block's hosts.
type Job struct {
	Version string          `json:"version"`
	Keys    json.RawMessage `json:"keys"`
	Blocks  []Block         `json:"blocks"`
}

// Options are the guard's settings; a nil function takes the system's resolver or dialler.
type Options struct {
	// DenyRanges are CIDR ranges no tunnel reaches, beside Smokescreen's own private and loopback ranges, such as the cluster's pod and service ranges.
	DenyRanges []string
	LookupIP   func(ctx context.Context, host string) ([]net.IP, error)
	Dial       func(ctx context.Context, network, address string) (net.Conn, error)
	Log        io.Writer
	// HelloTimeout bounds how long a tunnel waits for the copy's TLS hello; zero takes helloLimit.
	HelloTimeout time.Duration
	// MaxSetAge is how long after the reach route last answered the guard still serves the set it holds.
	MaxSetAge time.Duration
	// Now reads the clock a set's age is measured by; nil takes the system clock.
	Now func() time.Time
}

const helloLimit = 10 * time.Second

// Guard holds the set it last applied and the Smokescreen proxy that enforces it.
type Guard struct {
	held         atomic.Pointer[heldSet]
	applyMu      sync.Mutex
	tracker      *conntrack.Tracker
	proxy        http.Handler
	log          *logrus.Logger
	dial         func(ctx context.Context, network, address string) (net.Conn, error)
	helloTimeout time.Duration
	maxSetAge    time.Duration
	now          func() time.Time
}

type hostPort struct {
	host string
	port int
}

type heldSet struct {
	version  string
	keys     []byte
	blockOf  map[string]string
	reaches  map[string]map[hostPort]bool
	answered time.Time
}

// New builds a guard that refuses every tunnel until its first Apply.
func New(opts Options) (*Guard, error) {
	for _, setting := range []string{"HTTPS_PROXY", "https_proxy"} {
		if os.Getenv(setting) != "" {
			return nil, fmt.Errorf("%s is set, and Smokescreen would send tunnels through it past the guard's checks; unset it for the guard", setting)
		}
	}
	if opts.MaxSetAge <= fetchLimit {
		return nil, fmt.Errorf("the set's maximum age is %s, and it must be longer than the %s a held fetch of the reach route may last, "+
			"since the guard learns the set is unchanged only when that fetch ends", opts.MaxSetAge, fetchLimit)
	}
	logger := logrus.New()
	logger.SetFormatter(&logrus.JSONFormatter{TimestampFormat: time.RFC3339Nano})
	if opts.Log != nil {
		logger.SetOutput(opts.Log)
	}
	g := &Guard{log: logger, dial: opts.Dial, helloTimeout: cmp.Or(opts.HelloTimeout, helloLimit), maxSetAge: opts.MaxSetAge, now: opts.Now}
	if g.dial == nil {
		g.dial = (&net.Dialer{}).DialContext
	}
	if g.now == nil {
		g.now = time.Now
	}
	lookupIP := opts.LookupIP
	if lookupIP == nil {
		lookupIP = func(ctx context.Context, host string) ([]net.IP, error) {
			return net.DefaultResolver.LookupIP(ctx, "ip", host)
		}
	}
	config := smokescreen.NewConfig()
	config.Log = logger
	config.Resolver = resolver{lookupIP: lookupIP}
	if err := config.SetDenyRanges(opts.DenyRanges); err != nil {
		return nil, fmt.Errorf("reading the deny ranges: %w", err)
	}
	config.EgressACL = decider{g}
	config.RoleFromRequest = g.roleFromRequest
	config.ProxyDialTimeout = g.dialGated
	config.ShuttingDown.Store(false)
	g.tracker = conntrack.NewTracker(config.IdleTimeout, config.MetricsClient, logger, config.ShuttingDown, nil)
	config.ConnTracker = g.tracker
	if err := config.InitializeSelfConnectionDetection(); err != nil {
		return nil, err
	}
	proxy := smokescreen.BuildProxy(config)
	proxy.Logger = g.ErrorLog("goproxy")
	g.proxy = proxy
	return g, nil
}

// ErrorLog writes each line a library logs into the guard's JSON log under source, since such a library writes to the error output by default.
func (g *Guard) ErrorLog(source string) *log.Logger { return log.New(logLines{g.log, source}, "", 0) }

type logLines struct {
	log    *logrus.Logger
	source string
}

func (w logLines) Write(p []byte) (int, error) {
	w.log.WithField("source", w.source).Warn(strings.TrimSpace(string(p)))
	return len(p), nil
}

func (g *Guard) Handler() http.Handler { return g.proxy }

// Apply makes job the held set, dropping and logging each entry that is not an exact name, and closes every open tunnel the new set no longer admits.
func (g *Guard) Apply(job Job) {
	g.applyMu.Lock()
	defer g.applyMu.Unlock()
	next := g.build(job)
	g.held.Store(next)
	closed := 0
	g.tracker.Range(func(key, _ any) bool {
		ic, ok := key.(*conntrack.InstrumentedConn)
		if !ok {
			return true
		}
		host, port, err := splitHostPort(ic.OutboundHost)
		if err != nil || !next.admits(ic.Role, host, port) {
			if err := ic.Close(); err != nil {
				g.log.WithFields(logrus.Fields{"version": next.version, "role": ic.Role, "host": ic.OutboundHost, "error": err.Error()}).Error("egress guard could not close a tunnel the set no longer admits")
				return true
			}
			closed++
		}
		return true
	})
	g.log.WithFields(logrus.Fields{"version": next.version, "blocks": len(next.reaches), "tunnels_closed": closed}).Info("egress guard applied a set")
}

// confirm marks the held set as answered now, since the reach route repeated its version.
func (g *Guard) confirm() {
	g.applyMu.Lock()
	defer g.applyMu.Unlock()
	held := g.held.Load()
	if held == nil {
		return
	}
	next := *held
	next.answered = g.now()
	g.held.Store(&next)
}

// current returns the held set, or why no tunnel may use it once the route's newest answer is older than the maximum age.
func (g *Guard) current() (*heldSet, error) {
	set := g.held.Load()
	if set == nil {
		return nil, nil
	}
	if age := g.now().Sub(set.answered); age > g.maxSetAge {
		return nil, fmt.Errorf("the guard's set is %s old, past its maximum age of %s, so it may hold a removed host or a rotated key", age, g.maxSetAge)
	}
	return set, nil
}

func (g *Guard) build(job Job) *heldSet {
	set := &heldSet{version: job.Version, keys: job.Keys, blockOf: map[string]string{}, reaches: map[string]map[hostPort]bool{}, answered: g.now()}
	if err := reportproof.CheckKeySet(job.Keys); err != nil {
		g.drop(job.Version, "", "", err.Error())
	}
	shared := map[string]bool{}
	for _, b := range job.Blocks {
		if err := egressnames.CheckBlockID(b.Block); err != nil {
			g.drop(job.Version, b.Block, "", err.Error())
			continue
		}
		hosts := set.reaches[b.Block]
		if hosts == nil {
			hosts = map[hostPort]bool{}
			set.reaches[b.Block] = hosts
		}
		for _, h := range b.Hosts {
			if !contract.IsReachHost(h.Host, h.Port) {
				g.drop(job.Version, b.Block, fmt.Sprintf("%s:%d", h.Host, h.Port), noExactHost)
				continue
			}
			hosts[hostPort{h.Host, h.Port}] = true
		}
		if b.Subject == "" {
			continue
		}
		if other, taken := set.blockOf[b.Subject]; taken && other != b.Block {
			shared[b.Subject] = true
		}
		set.blockOf[b.Subject] = b.Block
	}
	for subject := range shared {
		delete(set.blockOf, subject)
		g.drop(job.Version, "", "", "the account "+subject+" is named by more than one block, so no copy of it is admitted")
	}
	return set
}

func (g *Guard) drop(version, block, host, reason string) {
	g.log.WithFields(logrus.Fields{"version": version, "block": block, "host": host, "reason": reason}).Warn("egress guard dropped an entry of the set")
}

const noExactHost = "the manifest rule admits no such exact host and port"

func (s *heldSet) admits(block, host string, port int) bool {
	return s != nil && s.reaches[block][hostPort{host, port}]
}

func splitHostPort(hostport string) (string, int, error) {
	host, portText, err := net.SplitHostPort(hostport)
	if err != nil {
		return "", 0, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return "", 0, err
	}
	return strings.ToLower(host), port, nil
}

// roleFromRequest returns the block of the copy whose token the request carries; Smokescreen logs a returned error, so none holds the token.
func (g *Guard) roleFromRequest(req *http.Request) (string, error) {
	set := g.held.Load()
	if set == nil {
		return "", errors.New("the guard holds no set yet")
	}
	token, found := strings.CutPrefix(req.Header.Get("Proxy-Authorization"), "Bearer ")
	if !found || token == "" {
		return "", errors.New("the request carries no bearer token in Proxy-Authorization")
	}
	subject, err := reportproof.VerifySubject(token, set.keys, egressnames.GuardAudience, time.Now())
	if err != nil {
		return "", err
	}
	block, mapped := set.blockOf[subject]
	if !mapped {
		return "", fmt.Errorf("the token's account %s is mapped to no block of the set", subject)
	}
	return block, nil
}

type decider struct{ g *Guard }

func (d decider) Decide(args acl.DecideArgs) (acl.Decision, error) {
	deny := func(reason string) (acl.Decision, error) {
		return acl.Decision{Result: acl.Deny, Reason: reason}, nil
	}
	switch {
	case args.Req == nil || args.Req.Method != http.MethodConnect:
		return deny("the guard opens CONNECT tunnels alone")
	case args.ConnectProxyHost != "":
		return deny("the guard names no onward proxy")
	}
	host, port, err := splitHostPort(args.Req.Host)
	if err != nil {
		return deny("the request names no host and port")
	}
	set, err := d.g.current()
	switch {
	case err != nil:
		return deny(err.Error())
	case !set.admits(args.Service, host, port):
		return deny("the block reaches no such exact host and port")
	}
	return acl.Decision{Result: acl.Allow, Reason: "an exact host of the block"}, nil
}

type resolver struct {
	lookupIP func(ctx context.Context, host string) ([]net.IP, error)
}

func (r resolver) LookupPort(ctx context.Context, network, service string) (int, error) {
	return net.DefaultResolver.LookupPort(ctx, network, service)
}

func (r resolver) LookupIP(ctx context.Context, network, host string) ([]net.IP, error) {
	ips, err := r.lookupIP(ctx, host)
	if err != nil || network == "ip" {
		return ips, err
	}
	var kept []net.IP
	for _, ip := range ips {
		if (ip.To4() != nil) == (network == "ip4") {
			kept = append(kept, ip)
		}
	}
	return kept, nil
}

// dialGated dials the address Smokescreen resolved and checked, and holds the copy's bytes until its TLS hello names the tunnel's host.
func (g *Guard) dialGated(ctx context.Context, network, address string, timeout time.Duration) (net.Conn, error) {
	pctx, ok := ctx.Value(goproxy.ProxyContextKey).(*goproxy.ProxyCtx)
	if !ok {
		return nil, errors.New("the dial carries no proxy context, so its tunnel's host is unknown")
	}
	sctx, ok := pctx.UserData.(*smokescreen.SmokescreenContext)
	if !ok || sctx.Decision == nil {
		return nil, errors.New("the dial carries no Smokescreen decision, so its tunnel's host is unknown")
	}
	host, port, err := splitHostPort(sctx.Decision.OutboundHost)
	if err != nil {
		return nil, fmt.Errorf("the tunnel's host %q cannot be read: %w", sctx.Decision.OutboundHost, err)
	}
	dialCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	conn, err := g.dial(dialCtx, network, address)
	if err != nil {
		return nil, err
	}
	gate := &helloGate{Conn: conn, check: func(hello helloInfo) error {
		return g.checkHello(sctx.Decision.Role, host, port, hello)
	}, log: g.log.WithFields(logrus.Fields{"role": sctx.Decision.Role, "host": host, "port": port})}
	gate.expiry = time.AfterFunc(g.helloTimeout, gate.expire)
	return gate, nil
}

const encryptedClientHello = 0xfe0d

func (g *Guard) checkHello(block, host string, port int, hello helloInfo) error {
	switch {
	case hello.encrypted:
		return errors.New("the hello carries an encrypted client hello, so its server name cannot be read")
	case hello.serverName != host:
		return fmt.Errorf("the hello names the server %q, not the tunnel's host", hello.serverName)
	}
	set, err := g.current()
	switch {
	case err != nil:
		return err
	case !set.admits(block, host, port):
		return errors.New("the set no longer admits the tunnel's host")
	}
	return nil
}
