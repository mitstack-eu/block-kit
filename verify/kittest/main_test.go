package kittest

import (
	"context"
	"log"
	"net"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
)

// The settings fakeOperatorMain reads, exported so the external tests can start it.
const (
	FakeOperatorListenSetting          = "KITTEST_FAKE_OPERATOR_LISTEN"
	FakeOperatorSkipsForwarderSetting  = "KITTEST_FAKE_OPERATOR_SKIPS_FORWARDER"
	FakeOperatorNamesNoAddressSetting  = "KITTEST_FAKE_OPERATOR_NAMES_NO_ADDRESS"
	FakeOperatorAlsoDialsItselfSetting = "KITTEST_FAKE_OPERATOR_ALSO_DIALS_ITSELF"
)

// The setting that marks the process AssertCallsOutThroughTheGuard started, exported so the external tests can set it.
const (
	RunMainSetting = runMainSetting
	RunMainValue   = runMainValue
)

const fakeOperatorCallsOutTo = "https://api.example.com/"

func TestMain(m *testing.M) {
	RunMainWhenAsked(fakeOperatorMain)
	settleBudget = time.Second
	mainListenLimit = 2 * time.Second
	os.Exit(m.Run())
}

// fakeOperatorMain stands in for a block's main, which the egress tests run as a separate process.
func fakeOperatorMain() {
	if os.Getenv(FakeOperatorSkipsForwarderSetting) == "" {
		if _, err := egressforward.Start(context.Background(), log.Default()); err != nil {
			log.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	itself := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if resp, err := client.Get(fakeOperatorCallsOutTo); err == nil {
			_ = resp.Body.Close()
		}
		if os.Getenv(FakeOperatorAlsoDialsItselfSetting) != "" {
			if resp, err := itself.Get(fakeOperatorCallsOutTo); err == nil {
				_ = resp.Body.Close()
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	addr := os.Getenv(FakeOperatorListenSetting)
	listener, err := net.Listen("tcp", addr)
	if err != nil {
		log.Fatal(err)
	}
	if os.Getenv(FakeOperatorNamesNoAddressSetting) == "" {
		log.Printf("fake operator listening on %s", addr)
	}
	server := &http.Server{Handler: serve, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.Serve(listener))
}
