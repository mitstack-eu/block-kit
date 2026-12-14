// Command egress-guard is the proxy every operator copy calls out through: it follows its subscription's reach route and opens a tunnel only to an exact host the calling copy's block may reach.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/mitstack-eu/block-kit/cmd/egress-guard/internal/guard"
)

const shutdownGrace = 10 * time.Second

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "egress-guard:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	flags := flag.NewFlagSet("egress-guard", flag.ContinueOnError)
	origin := flags.String("origin", "", "the https origin of the platform's reach route")
	subscription := flags.String("subscription", "", "the subscription whose reach set the guard follows")
	tokenFile := flags.String("token-file", "", "the file holding the guard's bearer token for the reach route")
	caller := flags.String("caller", "", "the name the guard gives the reach route, such as its pod's name")
	listen := flags.String("listen", ":4750", "the address the proxy serves on")
	deny := flags.String("deny", "", "comma-separated CIDR ranges no tunnel reaches, such as the cluster's pod and service ranges")
	if err := flags.Parse(args); err != nil {
		return err
	}
	for _, required := range []struct{ name, value string }{{"-origin", *origin}, {"-subscription", *subscription}, {"-token-file", *tokenFile}} {
		if required.value == "" {
			return fmt.Errorf("%s is required, since the guard admits nothing without the set its reach route serves", required.name)
		}
	}
	var denyRanges []string
	if *deny != "" {
		denyRanges = strings.Split(*deny, ",")
	}
	g, err := guard.New(guard.Options{DenyRanges: denyRanges, Log: os.Stdout})
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	listener, err := net.Listen("tcp", *listen)
	if err != nil {
		return fmt.Errorf("listening on %s: %w", *listen, err)
	}
	server := &http.Server{Handler: g.Handler(), ReadHeaderTimeout: 10 * time.Second}
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()
	followed := make(chan error, 1)
	go func() {
		followed <- g.Follow(ctx, guard.ReachRoute{Origin: *origin, Subscription: *subscription, Caller: *caller, TokenFile: *tokenFile})
	}()
	var cause error
	select {
	case <-ctx.Done():
	case err := <-served:
		cause = fmt.Errorf("the proxy stopped serving: %w", err)
	case err := <-followed:
		cause = fmt.Errorf("the guard stopped following its reach route: %w", err)
	}
	stop()
	shutdown, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil && !errors.Is(err, http.ErrServerClosed) {
		cause = errors.Join(cause, fmt.Errorf("shutting the proxy down: %w", err))
	}
	return cause
}
