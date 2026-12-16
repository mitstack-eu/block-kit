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
	"sync"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

// dialTimeout bounds reaching the guard and reading its answer to a tunnel request.
var dialTimeout = 10 * time.Second

// Start points the copy's own HTTPS_PROXY and https_proxy at a loopback forwarder and drops its NO_PROXY and ALL_PROXY in any case when its settings name a guard, and a copy calls it before any call out, since Go's standard client reads its proxy settings once.
func Start(ctx context.Context, logger *log.Logger) (string, error) {
	guard := os.Getenv(egressnames.GuardAddressSetting)
	if guard == "" {
		logger.Printf("%s names no egress guard, so the copy calls out directly", egressnames.GuardAddressSetting)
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
	if err := pointProcessAt(proxy); err != nil {
		_ = server.Close()
		return "", fmt.Errorf("pointing every https proxy setting at the egress forwarder: %w", err)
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
		reason := oneLine(err.Error())
		f.logger.Printf("egress forwarder refused the tunnel to %s: %s", r.Host, reason)
		_, _ = fmt.Fprintf(client, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", http.StatusBadGateway, reason)
		return
	}
	defer guard.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
		f.logger.Printf("egress forwarder could not answer the tunnel to %s: %v", r.Host, err)
		return
	}
	f.relay(r.Host, client, buffered.Reader, guard, guardReader)
}

// open reads the token afresh, since the kubelet renews the file in place, and asks the guard for a tunnel to target with it.
func (f *forwarder) open(ctx context.Context, target string) (net.Conn, *bufio.Reader, error) {
	raw, err := os.ReadFile(f.tokenFile)
	if err != nil {
		return nil, nil, fmt.Errorf("the token file %s that %s names cannot be read: %w", f.tokenFile, egressnames.TokenFileSetting, err)
	}
	token := strings.TrimSpace(string(raw))
	if token == "" {
		return nil, nil, fmt.Errorf("the token file %s that %s names holds no token", f.tokenFile, egressnames.TokenFileSetting)
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(dialCtx, "tcp", f.guard)
	if err != nil {
		return nil, nil, fmt.Errorf("the egress guard at %s cannot be reached: %w", f.guard, err)
	}
	stop := context.AfterFunc(dialCtx, func() { _ = conn.Close() })
	connect := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: target}, Host: target,
		Header: http.Header{"Proxy-Authorization": {egressnames.GuardAuthorizationPrefix + token}}}
	reader := bufio.NewReader(conn)
	resp, err := asked(connect, conn, reader)
	stop()
	if err != nil {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("the egress guard at %s gave no answer for %s: %w", f.guard, target, err)
	}
	if resp.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, nil, fmt.Errorf("the egress guard refused %s with %s %s", target, resp.Status, resp.Header.Get("X-Smokescreen-Error"))
	}
	return conn, reader, nil
}

func asked(connect *http.Request, conn net.Conn, reader *bufio.Reader) (*http.Response, error) {
	if err := connect.Write(conn); err != nil {
		return nil, err
	}
	resp, err := http.ReadResponse(reader, connect)
	if err != nil {
		return nil, err
	}
	return resp, resp.Body.Close()
}

func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

// relay copies both ways until one side ends, logging why it ended unless that side simply closed.
func (f *forwarder) relay(target string, client net.Conn, fromClient io.Reader, guard net.Conn, fromGuard io.Reader) {
	ended := make(chan error, 2)
	var copies sync.WaitGroup
	copies.Go(func() { _, err := io.Copy(guard, fromClient); ended <- err })
	copies.Go(func() { _, err := io.Copy(client, fromGuard); ended <- err })
	if err := <-ended; err != nil {
		f.logger.Printf("egress forwarder's tunnel to %s broke: %v", target, err)
	}
	_ = client.Close()
	_ = guard.Close()
	// The first copy to stop says why the tunnel ended; the other stops at the latest at the closes above, so its error is left unread.
	copies.Wait()
}
