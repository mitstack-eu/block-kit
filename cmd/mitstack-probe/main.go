// Command mitstack-probe is the health check an app's container runs from a copy its host bind-mounts, so it needs no tool of the app's image: it exits 0 when its URL answers below 400, a redirect never followed, 2 on a usage it does not know, and 1 otherwise, and with -ca it trusts only the authority file named.
package main

import (
	"crypto/tls"
	"crypto/x509"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// answerTimeout stays below the five seconds a Docker host's health check allows, so the probe names a slow answer itself.
const answerTimeout = 4 * time.Second

const usage = `usage: mitstack-probe <url>
       mitstack-probe -ca <authority file> https://<address>/`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, answerTimeout))
}

func run(args []string, out io.Writer, timeout time.Duration) int {
	flags := flag.NewFlagSet("mitstack-probe", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	authority := flags.String("ca", "", "")
	if flags.Parse(args) != nil || flags.NArg() != 1 || (*authority != "" && !strings.HasPrefix(flags.Arg(0), "https://")) {
		fmt.Fprintln(out, usage)
		return 2
	}
	url := flags.Arg(0)
	transport := &http.Transport{DisableKeepAlives: true}
	if *authority != "" {
		roots, err := trusting(*authority)
		if err != nil {
			fmt.Fprintf(out, "GET %s: %v\n", url, err)
			return 1
		}
		transport.TLSClientConfig = &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	}
	client := &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(out, "GET %s: %v\n", url, err)
		return 1
	}
	resp.Body.Close()
	fmt.Fprintf(out, "GET %s answered %s\n", url, resp.Status)
	if resp.StatusCode >= http.StatusBadRequest {
		return 1
	}
	return 0
}

// trusting is the pool of the authority certificates in file, the only roots an app's certificate may chain to.
func trusting(file string) (*x509.CertPool, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading the authority file: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(raw) {
		return nil, fmt.Errorf("the authority file %s holds no PEM certificate", file)
	}
	return roots, nil
}
