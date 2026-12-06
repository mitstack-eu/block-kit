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
       mitstack-cert days-left <authority dir> <certificate dir>`

const (
	exitDone        = 0
	exitFailed      = 1
	exitUsage       = 2
	argsOfAuthority = 2
	argsOfDaysLeft  = 3
	argsOfIssue     = 4
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, time.Now))
}

// run prints only a result on out, so a shell reading the day count never reads a failure as one.
func run(args []string, out, errOut io.Writer, now func() time.Time) int {
	switch {
	case len(args) == argsOfAuthority && args[0] == "authority":
		return ensureAuthority(out, errOut, args[1], now())
	case len(args) == argsOfIssue && args[0] == "issue":
		return issue(out, errOut, args[1], args[2], args[3], now())
	case len(args) == argsOfDaysLeft && args[0] == "days-left":
		return daysLeft(out, errOut, args[1], args[2], now())
	}
	fmt.Fprintln(errOut, usage)
	return exitUsage
}

func ensureAuthority(out, errOut io.Writer, dir string, now time.Time) int {
	made, err := hostca.EnsureAuthority(dir, now)
	if err != nil {
		return failed(errOut, err)
	}
	if made {
		fmt.Fprintf(out, "made the authority in %s\n", dir)
	} else {
		fmt.Fprintf(out, "kept the authority in %s\n", dir)
	}
	return exitDone
}

func issue(out, errOut io.Writer, authorityDir, name, certDir string, now time.Time) int {
	if err := hostca.Issue(authorityDir, name, certDir, now); err != nil {
		return failed(errOut, err)
	}
	fmt.Fprintf(out, "issued %s for %s and 127.0.0.1\n", filepath.Join(certDir, hostca.CertFile), name)
	return exitDone
}

func daysLeft(out, errOut io.Writer, authorityDir, certDir string, now time.Time) int {
	days, err := hostca.DaysLeft(authorityDir, certDir, now)
	if err != nil {
		return failed(errOut, err)
	}
	fmt.Fprintln(out, days)
	return exitDone
}

func failed(errOut io.Writer, err error) int {
	fmt.Fprintf(errOut, "mitstack-cert: %v\n", err)
	return exitFailed
}
