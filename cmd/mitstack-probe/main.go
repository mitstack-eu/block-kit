// Command mitstack-probe is the health check an app's container runs from a copy its host bind-mounts, so it needs no tool of the app's image: it exits 0 when its URL answers below 400, a redirect never followed, 2 on a usage it does not know, and 1 otherwise, with -ca it trusts only the authority file named, and with -min-days it also fails a certificate with fewer whole days left.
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
       mitstack-probe [-ca <authority file>] [-min-days <days>] https://<address>/`

const day = 24 * time.Hour

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, answerTimeout, time.Now()))
}

// run probes the one URL args name, judging the certificate it is served at now, and prints one line saying how it answered.
func run(args []string, out io.Writer, timeout time.Duration, now time.Time) int {
	flags := flag.NewFlagSet("mitstack-probe", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	authority := flags.String("ca", "", "")
	minDays := flags.Int("min-days", 0, "")
	if flags.Parse(args) != nil || !knownUsage(flags, *authority, *minDays) {
		fmt.Fprintln(out, usage)
		return 2
	}
	url := flags.Arg(0)
	client, err := newClient(url, *authority, timeout, now)
	if err != nil {
		fmt.Fprintf(out, "GET %s: %v\n", url, err)
		return 1
	}
	resp, err := client.Get(url)
	if err != nil {
		fmt.Fprintf(out, "GET %s: %v\n", url, err)
		return 1
	}
	resp.Body.Close()
	if *minDays == 0 {
		fmt.Fprintf(out, "GET %s answered %s\n", url, resp.Status)
		return statusExit(resp.StatusCode)
	}
	left := daysLeft(resp.TLS.PeerCertificates[0], now)
	if left < *minDays {
		fmt.Fprintf(out, "GET %s answered %s, and its certificate has %d days left, fewer than %d\n", url, resp.Status, left, *minDays)
		return 1
	}
	fmt.Fprintf(out, "GET %s answered %s, and its certificate has %d days left\n", url, resp.Status, left)
	return statusExit(resp.StatusCode)
}

// newClient follows no redirect and, for an https URL, judges the certificate at now, trusting only authority when it is named.
func newClient(url, authority string, timeout time.Duration, now time.Time) (*http.Client, error) {
	transport := &http.Transport{DisableKeepAlives: true}
	if strings.HasPrefix(url, "https://") {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12, Time: func() time.Time { return now }}
	}
	if authority != "" {
		roots, err := trusting(authority)
		if err != nil {
			return nil, err
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	return &http.Client{
		Timeout:       timeout,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// knownUsage holds for one URL, which is https when an authority or a smallest number of days is named, and -min-days
// unset or a whole number of days above zero.
func knownUsage(flags *flag.FlagSet, authority string, minDays int) bool {
	minDaysSet := false
	flags.Visit(func(f *flag.Flag) { minDaysSet = minDaysSet || f.Name == "min-days" })
	switch {
	case flags.NArg() != 1:
		return false
	case minDaysSet && minDays < 1:
		return false
	case (authority != "" || minDaysSet) && !strings.HasPrefix(flags.Arg(0), "https://"):
		return false
	}
	return true
}

// daysLeft is the whole days before cert ends; the handshake judged cert at now, so it has not ended.
func daysLeft(cert *x509.Certificate, now time.Time) int {
	return int(cert.NotAfter.Sub(now) / day)
}

func statusExit(status int) int {
	if status >= http.StatusBadRequest {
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
