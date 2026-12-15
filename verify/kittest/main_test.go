package kittest

import (
	"context"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
)

// The settings fakeOperatorMain reads, exported so the external tests can start it.
const (
	FakeOperatorListenSetting           = "KITTEST_FAKE_OPERATOR_LISTEN"
	FakeOperatorSkipsForwarderSetting   = "KITTEST_FAKE_OPERATOR_SKIPS_FORWARDER"
	FakeOperatorNamesNoAddressSetting   = "KITTEST_FAKE_OPERATOR_NAMES_NO_ADDRESS"
	FakeOperatorAlsoDialsItselfSetting  = "KITTEST_FAKE_OPERATOR_ALSO_DIALS_ITSELF"
	FakeOperatorAlsoCallsAddressSetting = "KITTEST_FAKE_OPERATOR_ALSO_CALLS_ADDRESS"
	FakeOperatorReadsProxyEarlySetting  = "KITTEST_FAKE_OPERATOR_READS_PROXY_EARLY"
	FakeOperatorLogsTokenSetting        = "KITTEST_FAKE_OPERATOR_LOGS_TOKEN"
	FakeOperatorLogsTokenAtStartSetting = "KITTEST_FAKE_OPERATOR_LOGS_TOKEN_AT_START"
	FakeOperatorExitsAtStartSetting     = "KITTEST_FAKE_OPERATOR_EXITS_AT_START"
)

// The setting that marks the process AssertCallsOutThroughTheGuard started, and the token it hands the stand-in guard, exported for the external tests.
const (
	RunMainSetting  = runMainSetting
	RunMainValue    = runMainValue
	EgressTestToken = egressTestToken
)

const fakeOperatorCallsOutTo = "https://api.example.com/"

// This initializer stands in for a package-level initializer that calls out, and so reads the proxy setting, before main starts the forwarder.
var _ = func() bool {
	if os.Getenv(FakeOperatorReadsProxyEarlySetting) == "" {
		return false
	}
	_, _ = http.ProxyFromEnvironment(&http.Request{URL: &url.URL{Scheme: "https", Host: "api.example.com"}})
	return true
}()

func TestMain(m *testing.M) {
	RunMainWhenAsked(fakeOperatorMain)
	settleBudget = time.Second
	mainListenLimit = 2 * time.Second
	os.Exit(m.Run())
}

// fakeOperatorMain stands in for a block's main, which the egress tests run as a separate process.
func fakeOperatorMain() {
	if file := os.Getenv(egressnames.TokenFileSetting); file != "" && os.Getenv(FakeOperatorLogsTokenAtStartSetting) != "" {
		if token, err := os.ReadFile(file); err == nil {
			log.Printf("starting with token %s", token)
		}
	}
	if os.Getenv(FakeOperatorExitsAtStartSetting) != "" {
		os.Exit(1)
	}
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
		if address := os.Getenv(FakeOperatorAlsoCallsAddressSetting); address != "" {
			if resp, err := itself.Get(address); err == nil {
				_ = resp.Body.Close()
			}
		}
		if file := os.Getenv(egressnames.TokenFileSetting); file != "" && os.Getenv(FakeOperatorLogsTokenSetting) != "" {
			if token, err := os.ReadFile(file); err == nil {
				log.Printf("calling out with token %s", token)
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
