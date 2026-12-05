// Command mitstack-cert is the program a Docker host copies out of the kit's tools image to keep its own certificate authority, issue each app a certificate from it and tell how many days a certificate has left.
package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/hostca"
)

const usage = `usage: mitstack-cert authority <authority dir>
       mitstack-cert issue <authority dir> <container name> <certificate dir>
       mitstack-cert days-left <certificate file>`

const (
	exitDone    = 0
	exitFailed  = 1
	exitUsage   = 2
	argsOfOne   = 2
	argsOfIssue = 4
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, time.Now))
}

func run(args []string, out io.Writer, now func() time.Time) int {
	switch {
	case len(args) == argsOfOne && args[0] == "authority":
		return ensureAuthority(out, args[1], now())
	case len(args) == argsOfIssue && args[0] == "issue":
		return issue(out, args[1], args[2], args[3], now())
	case len(args) == argsOfOne && args[0] == "days-left":
		return daysLeft(out, args[1], now())
	}
	fmt.Fprintln(out, usage)
	return exitUsage
}

func ensureAuthority(out io.Writer, dir string, now time.Time) int {
	made, err := hostca.EnsureAuthority(dir, now)
	if err != nil {
		return failed(out, err)
	}
	if made {
		fmt.Fprintf(out, "made the authority in %s\n", dir)
	} else {
		fmt.Fprintf(out, "kept the authority in %s\n", dir)
	}
	return exitDone
}

func issue(out io.Writer, authorityDir, name, certDir string, now time.Time) int {
	if err := hostca.Issue(authorityDir, name, certDir, now); err != nil {
		return failed(out, err)
	}
	fmt.Fprintf(out, "issued %s for %s and 127.0.0.1\n", filepath.Join(certDir, hostca.CertFile), name)
	return exitDone
}

func daysLeft(out io.Writer, certFile string, now time.Time) int {
	days, err := hostca.DaysLeft(certFile, now)
	if err != nil {
		return failed(out, err)
	}
	fmt.Fprintln(out, days)
	return exitDone
}

func failed(out io.Writer, err error) int {
	fmt.Fprintf(out, "mitstack-cert: %v\n", err)
	return exitFailed
}
