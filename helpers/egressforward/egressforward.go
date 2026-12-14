// Package egressforward, an optional helper, runs a copy's loopback forwarder, which opens each of the copy's tunnels out at the egress guard its settings name, carrying the copy's current token.
package egressforward

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

const dialTimeout = 10 * time.Second

// Start serves the forwarder on a loopback address and points HTTPS_PROXY at it when the copy's settings name a guard, returning its URL, or returns "" and starts nothing when they name none.
// Go's standard client reads HTTPS_PROXY once, at its first proxied call, so a copy calls Start before any call out.
func Start(ctx context.Context, logger *log.Logger) (string, error) {
	guard := os.Getenv(egressnames.GuardAddressSetting)
	if guard == "" {
		return "", nil
	}
	if _, _, err := net.SplitHostPort(guard); err != nil {
		return "", fmt.Errorf("%s names %q, which is no host:port: %w", egressnames.GuardAddressSetting, guard, err)
	}
	tokenFile := os.Getenv(egressnames.TokenFileSetting)
	if tokenFile == "" {
		return "", fmt.Errorf("%s names a guard but %s names no token file, so no tunnel could carry the copy's token", egressnames.GuardAddressSetting, egressnames.TokenFileSetting)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", fmt.Errorf("listening on the loopback address for the egress forwarder: %w", err)
	}
	f := &forwarder{guard: guard, tokenFile: tokenFile, logger: logger}
	server := &http.Server{Handler: f, ReadHeaderTimeout: dialTimeout, ErrorLog: logger}
	go func() {
		if err := server.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Printf("egress forwarder stopped serving: %v", err)
		}
	}()
	context.AfterFunc(ctx, func() { _ = server.Close() })
	proxy := (&url.URL{Scheme: "http", Host: listener.Addr().String()}).String()
	if err := os.Setenv("HTTPS_PROXY", proxy); err != nil {
		_ = server.Close()
		return "", fmt.Errorf("pointing HTTPS_PROXY at the egress forwarder: %w", err)
	}
	return proxy, nil
}

type forwarder struct {
	guard     string
	tokenFile string
	logger    *log.Logger
}

func (f *forwarder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodConnect {
		http.Error(w, "the egress forwarder carries CONNECT alone, since HTTPS_PROXY sends it only https calls", http.StatusMethodNotAllowed)
		return
	}
	hijacker, ok := w.(http.Hijacker)
	if !ok {
		http.Error(w, "the egress forwarder cannot take over this connection", http.StatusInternalServerError)
		return
	}
	client, buffered, err := hijacker.Hijack()
	if err != nil {
		f.logger.Printf("egress forwarder could not take over the tunnel to %s: %v", r.Host, err)
		return
	}
	defer client.Close()
	guard, guardReader, err := f.open(r.Context(), r.Host)
	if err != nil {
		f.logger.Printf("egress forwarder refused the tunnel to %s: %v", r.Host, err)
		answer(client, http.StatusBadGateway, err.Error())
		return
	}
	defer guard.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		f.logger.Printf("egress forwarder could not answer the tunnel to %s: %v", r.Host, err)
		return
	}
	relay(client, buffered.Reader, guard, guardReader)
}

// open reads the token afresh, since the kubelet renews the file in place, and asks the guard for a tunnel to target with it.
func (f *forwarder) open(ctx context.Context, target string) (net.Conn, *bufio.Reader, error) {
	raw, err := os.ReadFile(f.tokenFile)
	token := strings.TrimSpace(string(raw))
	if err != nil || token == "" {
		return nil, nil, fmt.Errorf("the token file %s names holds no token", egressnames.TokenFileSetting)
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", f.guard)
	if err != nil {
		return nil, nil, fmt.Errorf("the egress guard at %s cannot be reached", f.guard)
	}
	_ = conn.SetDeadline(time.Now().Add(dialTimeout))
	connect := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target,
		Header: http.Header{"Proxy-Authorization": {"Bearer " + token}}}
	reader := bufio.NewReader(conn)
	if err := connect.Write(conn); err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("the egress guard at %s could not be asked for %s", f.guard, target)
	}
	resp, err := http.ReadResponse(reader, connect)
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("the egress guard at %s gave no answer for %s", f.guard, target)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("the egress guard refused %s with %s %s", target, resp.Status, oneLine(resp.Header.Get("X-Smokescreen-Error")))
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, reader, nil
}

// answer writes the status line itself, since Go's client reports a refused CONNECT by its reason phrase alone.
func answer(client net.Conn, status int, reason string) {
	_, _ = fmt.Fprintf(client, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", status, oneLine(reason))
}

func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func relay(client net.Conn, fromClient io.Reader, guard net.Conn, fromGuard io.Reader) {
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(guard, fromClient); done <- struct{}{} }()
	go func() { _, _ = io.Copy(client, fromGuard); done <- struct{}{} }()
	<-done
	_ = client.Close()
	_ = guard.Close()
	<-done
}
