// Command platform-standin serves the platform's cluster enrolment, report and node-reports routes on a scratch server, which platformstandin.Config.Start copies there and starts.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"

	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

const usage = "usage: platform-standin -address <this server's public IPv4> -state <directory holding the token file>"

func main() {
	os.Exit(run(context.Background(), os.Args[1:], os.Stderr))
}

func run(ctx context.Context, args []string, stderr io.Writer) int {
	flags := flag.NewFlagSet("platform-standin", flag.ContinueOnError)
	flags.SetOutput(stderr)
	address := flags.String("address", "", "this server's public IPv4 address, which its certificate names")
	state := flags.String("state", "", "the directory holding the token file and the certificate")
	if err := flags.Parse(args); err != nil {
		return 2
	}
	ip, err := netip.ParseAddr(*address)
	if err != nil || !ip.Is4() || *state == "" {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	logf := func(format string, args ...any) { fmt.Fprintf(stderr, format+"\n", args...) }
	err = platformstandin.Serve(ctx, ip, *state, logf)
	logf("%s: %v", platformstandin.StoppedLine, err)
	return 1
}
