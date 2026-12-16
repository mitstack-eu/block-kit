package platformstandin

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud"
)

const (
	// TokenVariable is the process environment variable Start reads the scratch Hetzner project's API token from.
	TokenVariable = "HCLOUD_SCRATCH_TOKEN"
	// RunLabel is the Hetzner label that names a run's server, SSH key and outbound cuts, the only ones Start replaces and Close deletes.
	RunLabel = "platform-standin-run"

	program      = "github.com/mitstack-eu/block-kit/cmd/platform-standin"
	remoteBinary = "/usr/local/bin/platform-standin"
	remoteState  = "/var/lib/platform-standin"
	unit         = "platform-standin"
	image        = "ubuntu-24.04"
	serverType   = "cx23"
	// startLimit bounds the wait for the server to boot, take the program and hold its certificate, which takes minutes.
	startLimit = 10 * time.Minute
	// closeLimit bounds each step of a close on its own, so a hung step leaves the next its time, within any earlier deadline of the caller's context.
	closeLimit = time.Minute
	sshAttempt = 15 * time.Second
	// publishLimit bounds a publish to a stand-in that answers in milliseconds, whatever context the caller passes.
	publishLimit = 30 * time.Second
	// cutLimit bounds making the firewall and waiting for Hetzner to apply it, which takes seconds, within any earlier deadline of the caller's context.
	cutLimit = 5 * time.Minute
)

// outboundICMPOnly cuts every connection a server opens, since Hetzner drops each outbound packet no outbound rule admits.
var outboundICMPOnly = []cloud.FirewallRule{{Direction: "out", Protocol: "icmp", DestinationIPs: []string{"0.0.0.0/0", "::/0"}}}

var stracePath = "strace"

// attachLimit and detachLimit bound strace's attach and its exit after the interrupt, each of which takes milliseconds.
var attachLimit, detachLimit = 30 * time.Second, 30 * time.Second

// locations are tried in order, each next one when Hetzner has no room for the server in the last.
var locations = []string{"nbg1", "fsn1", "hel1"}

var runShape = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)

// Config names one run of the stand-in on the scratch Hetzner project, whose label marks the run's server.
type Config struct {
	Run string
	// Getenv reads TokenVariable, and is os.Getenv when nil.
	Getenv func(string) string
	// HetznerEndpoint is the Cloud API, which only a test's fake sets.
	HetznerEndpoint string
	// Logf follows the start, and writes to standard error when nil.
	Logf func(string, ...any)

	deliver func(context.Context, host) error
}

// Scratch is a started stand-in: the platform at Origin, whose publish and node-reports routes open under Token.
type Scratch struct {
	Origin, Token string
	hetzner       *cloud.Client
	labels        map[string]string
	run           string
	cutLimit      time.Duration
	closeLimit    time.Duration
}

// ReportWait names the node report AwaitNodeReport returns: the subscription's first after the After sequence, from the
// From address when it is valid, so a test passes the last report's Sequence to wait for the next.
type ReportWait struct {
	SubscriptionID string
	After          int64
	From           netip.Addr
}

type host struct {
	address string
	signer  ssh.Signer
	hostKey ssh.PublicKey
	token   string
	logf    func(string, ...any)
}

// Start replaces what a past start of the run left with a new server and SSH key, deleted again on failure, and returns once the stand-in there serves under a certificate this machine trusts.
func (c Config) Start(ctx context.Context) (*Scratch, error) {
	getenv := c.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	token := getenv(TokenVariable)
	if token == "" {
		return nil, fmt.Errorf("%s is not set, so the stand-in has no scratch Hetzner project to start on", TokenVariable)
	}
	if !runShape.MatchString(c.Run) {
		return nil, fmt.Errorf("run %q must be 1 to 32 lowercase letters, digits and inner hyphens, since it names a server", c.Run)
	}
	endpoint := c.HetznerEndpoint
	if endpoint == "" {
		endpoint = cloud.Endpoint
	}
	logf := c.Logf
	if logf == nil {
		logf = func(format string, args ...any) { fmt.Fprintf(os.Stderr, "platform stand-in: "+format+"\n", args...) }
	}
	deliver := c.deliver
	if deliver == nil {
		deliver = deliverOverSSH
	}
	s := &Scratch{hetzner: cloud.NewAt(endpoint, token), labels: map[string]string{RunLabel: c.Run}, run: c.Run, cutLimit: cutLimit, closeLimit: closeLimit}
	if err := s.Close(ctx); err != nil {
		return nil, fmt.Errorf("clearing what an earlier start of run %s left: %w", c.Run, err)
	}
	h, userData, err := newHost(logf)
	if err != nil {
		return nil, err
	}
	suffix := make([]byte, 4)
	if _, err := rand.Read(suffix); err != nil {
		return nil, err
	}
	name := "platform-standin-" + c.Run + "-" + hex.EncodeToString(suffix)
	key, err := s.hetzner.CreateSSHKey(ctx, cloud.SSHKeySpec{Name: name, Labels: s.labels,
		PublicKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(h.signer.PublicKey())))})
	if err != nil {
		return nil, errors.Join(fmt.Errorf("registering the run's SSH key: %w", err), s.closeAfterFailure(ctx))
	}
	server, err := s.createServer(ctx, name, key.ID, userData, logf)
	if err == nil && server.IPv4 == "" {
		err = fmt.Errorf("the server Hetzner made, %d, has no public IPv4 address", server.ID)
	}
	if err != nil {
		return nil, errors.Join(err, s.closeAfterFailure(ctx))
	}
	h.address = server.IPv4
	s.Origin, s.Token = "https://"+server.IPv4, h.token
	startCtx, cancel := context.WithTimeout(ctx, startLimit)
	defer cancel()
	if err := deliver(startCtx, h); err != nil {
		return nil, errors.Join(fmt.Errorf("starting the stand-in on %s: %w", server.IPv4, err), s.closeAfterFailure(ctx))
	}
	return s, nil
}

func (s *Scratch) closeAfterFailure(ctx context.Context) error {
	return s.Close(context.WithoutCancel(ctx))
}

// Close asks Hetzner to remove the run's outbound cuts from their servers and delete them, then the run's server and
// SSH key, and touches nothing without the run's label.
func (s *Scratch) Close(ctx context.Context) error {
	var errs []error
	for _, step := range []struct {
		what   string
		delete func(context.Context, map[string]string) error
	}{
		{"removing the run's outbound cut", s.hetzner.DeleteFirewalls},
		{"deleting the stand-in's server", s.hetzner.DeleteServers},
		{"deleting the run's SSH key", s.hetzner.DeleteSSHKeys},
	} {
		stepCtx, cancel := context.WithTimeout(ctx, s.closeLimit)
		if err := step.delete(stepCtx, s.labels); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", step.what, err))
		}
		cancel()
	}
	return errors.Join(errs...)
}

// Publish gives the stand-in a subscription's enrolment token digest, as a block's outputs give it to the platform.
func (s *Scratch) Publish(ctx context.Context, subscriptionID, digest string) error {
	body, err := json.Marshal(map[string]string{"enrolmentTokenSha256": digest})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.Origin+PublishPath(subscriptionID), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := (&http.Client{Timeout: publishLimit}).Do(req)
	if err != nil {
		return fmt.Errorf("publishing the enrolment digest: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNoContent {
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return fmt.Errorf("publishing the enrolment digest answered %d: %s", resp.StatusCode, bytes.TrimSpace(answer))
	}
	return nil
}

// AwaitNodeReport returns the report wait names, held at the stand-in until it lands, and sets no limit beyond ctx.
func (s *Scratch) AwaitNodeReport(ctx context.Context, wait ReportWait) (ReceivedReport, error) {
	query := url.Values{"after": {strconv.FormatInt(wait.After, 10)}}
	if wait.From.IsValid() {
		query.Set("from", wait.From.String())
	}
	address := s.Origin + NextReportPath(url.PathEscape(wait.SubscriptionID)) + "?" + query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return ReceivedReport{}, err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return ReceivedReport{}, fmt.Errorf("waiting for a node report of %s: %w", wait.SubscriptionID, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		answer, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
		return ReceivedReport{}, fmt.Errorf("waiting for a node report of %s answered %d: %s", wait.SubscriptionID, resp.StatusCode, bytes.TrimSpace(answer))
	}
	var report ReceivedReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		return ReceivedReport{}, fmt.Errorf("reading the node report of %s: %w", wait.SubscriptionID, err)
	}
	return report, nil
}

// CutOutbound applies a firewall of the run to the server that drops every connection it opens, which Close removes.
func (s *Scratch) CutOutbound(ctx context.Context, serverID int64) error {
	ctx, cancel := context.WithTimeout(ctx, s.cutLimit)
	defer cancel()
	id := strconv.FormatInt(serverID, 10)
	spec := cloud.FirewallSpec{Name: "standin-" + s.run + "-cut-" + id, Labels: s.labels, Rules: outboundICMPOnly, Servers: []int64{serverID}}
	if _, err := s.hetzner.CreateFirewall(ctx, spec); err != nil {
		return fmt.Errorf("cutting the outbound traffic of server %s: %w", id, err)
	}
	return nil
}

func (s *Scratch) createServer(ctx context.Context, name string, key int64, userData string, logf func(string, ...any)) (cloud.Server, error) {
	var errs []error
	for _, location := range locations {
		spec := cloud.ServerSpec{Name: name, ServerType: serverType, Image: image, Location: location, UserData: userData,
			SSHKeys: []int64{key}, Labels: s.labels}
		server, err := s.hetzner.CreateServer(ctx, spec)
		if err == nil {
			logf("made server %s at %s in %s", spec.Name, server.IPv4, location)
			return server, nil
		}
		errs = append(errs, err)
		if !cloud.NoCapacity(cloud.ErrorCode(err)) {
			break
		}
	}
	return cloud.Server{}, fmt.Errorf("making the stand-in's server: %w", errors.Join(errs...))
}

// newHost makes the client key the run registers with Hetzner for root, and the host key the server boots with and the
// client pins, so the first connection needs no trust on first use.
func newHost(logf func(string, ...any)) (host, string, error) {
	_, clientKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return host{}, "", err
	}
	hostPublic, hostKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return host{}, "", err
	}
	signer, err := ssh.NewSignerFromKey(clientKey)
	if err != nil {
		return host{}, "", err
	}
	pinned, err := ssh.NewPublicKey(hostPublic)
	if err != nil {
		return host{}, "", err
	}
	hostPEM, err := ssh.MarshalPrivateKey(hostKey, "")
	if err != nil {
		return host{}, "", err
	}
	token := make([]byte, 32)
	if _, err := rand.Read(token); err != nil {
		return host{}, "", err
	}
	config, err := json.Marshal(map[string]any{
		"ssh_pwauth": false, "disable_root": false, "ssh_deletekeys": true, "ssh_genkeytypes": []string{},
		"ssh_keys": map[string]string{
			"ed25519_private": string(pem.EncodeToMemory(hostPEM)),
			"ed25519_public":  strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pinned))),
		},
	})
	if err != nil {
		return host{}, "", err
	}
	h := host{signer: signer, hostKey: pinned, token: hex.EncodeToString(token), logf: logf}
	return h, "#cloud-config\n" + string(config) + "\n", nil
}

// deliverOverSSH returns only once the stand-in serves over a certificate this machine trusts, so a caller's first
// request fails on the stand-in and never on trust.
func deliverOverSSH(ctx context.Context, h host) error {
	binary, err := buildProgram(ctx)
	if err != nil {
		return err
	}
	defer os.RemoveAll(filepath.Dir(binary))
	client, err := dialSSH(ctx, h)
	if err != nil {
		return err
	}
	defer client.Close()
	// The SSH sessions take no context, so closing the connection is what ends a copy or start that stalls.
	stop := context.AfterFunc(ctx, func() { client.Close() })
	defer stop()
	program, err := os.Open(binary)
	if err != nil {
		return err
	}
	defer program.Close()
	steps := []struct {
		command string
		stdin   io.Reader
	}{
		{"install -d -m 700 " + remoteState + " && umask 077 && cat > " + remoteState + "/" + tokenFile, strings.NewReader(h.token)},
		{"cat > " + remoteBinary + " && chmod 755 " + remoteBinary, program},
		{"systemd-run --unit=" + unit + " " + remoteBinary + " -address " + h.address + " -state " + remoteState, nil},
	}
	for _, step := range steps {
		if err := runRemote(client, step.command, step.stdin); err != nil {
			return err
		}
	}
	h.logf("started the stand-in on %s; waiting for its certificate", h.address)
	if err := awaitServing(ctx, client, h.logf); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+h.address+"/", nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("reaching the stand-in over a trusted certificate: %w", err)
	}
	resp.Body.Close()
	h.logf("the stand-in serves at https://%s under a certificate this machine trusts", h.address)
	return nil
}

// buildProgram builds the stand-in's program in the caller's module, for the server's Linux on amd64, with the go command
// go test puts first on the test's PATH.
func buildProgram(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "platform-standin-")
	if err != nil {
		return "", err
	}
	binary := filepath.Join(dir, "platform-standin")
	build := exec.CommandContext(ctx, "go", "build", "-o", binary, program)
	build.Env = append(os.Environ(), "GOOS=linux", "GOARCH=amd64", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		os.RemoveAll(dir)
		return "", fmt.Errorf("building %s: %w: %s", program, err, bytes.TrimSpace(out))
	}
	return binary, nil
}

// dialSSH retries while the server boots, since nothing tells this machine when its SSH daemon listens.
func dialSSH(ctx context.Context, h host) (*ssh.Client, error) {
	config := &ssh.ClientConfig{
		User: "root", Auth: []ssh.AuthMethod{ssh.PublicKeys(h.signer)}, HostKeyCallback: ssh.FixedHostKey(h.hostKey),
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519},
	}
	address := net.JoinHostPort(h.address, "22")
	for retries := 0; ; retries++ {
		client, err := dialSSHOnce(ctx, address, config)
		if err == nil {
			return client, nil
		}
		select {
		case <-ctx.Done():
			return nil, fmt.Errorf("connecting to %s over SSH: %w", address, errors.Join(err, ctx.Err()))
		case <-time.After(cloud.PollBackoff(retries)):
		}
	}
}

// dialSSHOnce bounds the handshake as well as the connect, since ssh.Dial's timeout covers the connect alone.
func dialSSHOnce(ctx context.Context, address string, config *ssh.ClientConfig) (*ssh.Client, error) {
	attempt, cancel := context.WithTimeout(ctx, sshAttempt)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(attempt, "tcp", address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(attempt, func() { conn.Close() })
	c, chans, reqs, err := ssh.NewClientConn(conn, address, config)
	if !stop() {
		if err == nil {
			c.Close()
		}
		return nil, errors.Join(err, fmt.Errorf("the SSH handshake with %s took longer than %s", address, sshAttempt))
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return ssh.NewClient(c, chans, reqs), nil
}

func runRemote(client *ssh.Client, command string, stdin io.Reader) error {
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	session.Stdin = stdin
	if out, err := session.CombinedOutput(command); err != nil {
		return fmt.Errorf("running %q on the server: %w: %s", strings.Fields(command)[0], err, bytes.TrimSpace(out))
	}
	return nil
}

// awaitServing follows the stand-in's log until it says it serves or stopped, for as long as ctx allows.
func awaitServing(ctx context.Context, client *ssh.Client, logf func(string, ...any)) error {
	session, err := client.NewSession()
	if err != nil {
		return err
	}
	defer session.Close()
	stdout, err := session.StdoutPipe()
	if err != nil {
		return err
	}
	if err := session.Start("journalctl -u " + unit + " -f -n all -o cat --no-pager"); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { session.Close() })
	defer stop()
	lines := bufio.NewScanner(stdout)
	for lines.Scan() {
		line := lines.Text()
		logf("server: %s", line)
		switch {
		case strings.Contains(line, ServingLine):
			return nil
		case strings.Contains(line, StoppedLine):
			return errors.New(line)
		}
	}
	return fmt.Errorf("the stand-in's log ended before it served: %w", errors.Join(lines.Err(), ctx.Err()))
}
