package kittest

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
	"github.com/mitstack-eu/block-kit/helpers/egressnames"
	"github.com/mitstack-eu/block-kit/helpers/sender"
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
	FakeOperatorStartsSenderSetting     = "KITTEST_FAKE_OPERATOR_STARTS_SENDER"
	// FakeOperatorSenderServesOtherSetting makes the fake's sender serve jobs through a handler other than its server's.
	FakeOperatorSenderServesOtherSetting = "KITTEST_FAKE_OPERATOR_SENDER_SERVES_OTHER"
	// FakeOperatorSenderNamesNoReleaseSetting hands the fake's sender its routes alone, which name no release, so it cannot enrol by token.
	FakeOperatorSenderNamesNoReleaseSetting    = "KITTEST_FAKE_OPERATOR_SENDER_NAMES_NO_RELEASE"
	FakeOperatorRefusesTheSignerSetting        = "KITTEST_FAKE_OPERATOR_REFUSES_THE_SIGNER"
	FakeOperatorDialsPlatformUnenrolledSetting = "KITTEST_FAKE_OPERATOR_DIALS_PLATFORM_UNENROLLED"
	FakeOperatorForgesItsSenderSetting         = "KITTEST_FAKE_OPERATOR_FORGES_ITS_SENDER"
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
		if os.Getenv(FakeOperatorRefusesTheSignerSetting) != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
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
	if os.Getenv(FakeOperatorStartsSenderSetting) != "" {
		var jobs http.Handler = released{serve}
		switch {
		case os.Getenv(FakeOperatorSenderServesOtherSetting) != "":
			jobs = released{http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTeapot) })}
		case os.Getenv(FakeOperatorSenderNamesNoReleaseSetting) != "":
			jobs = serve
		}
		go func() {
			if err := sender.Run(context.Background(), jobs, sender.ConfigFromEnv(os.Getenv)); err != nil {
				log.Printf("the fake operator's sender stopped: %v", err)
			}
		}()
	}
	origin := os.Getenv("MITSTACK_API_ORIGIN")
	if os.Getenv(FakeOperatorDialsPlatformUnenrolledSetting) != "" {
		untrusting := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: x509.NewCertPool()}}, Timeout: 5 * time.Second}
		if resp, err := untrusting.Post(origin+"/v1/agent/fetch", "application/json", nil); err == nil {
			_ = resp.Body.Close()
		}
		log.Print("sender: no enrolment, so this fake answers its calls alone")
	}
	if os.Getenv(FakeOperatorForgesItsSenderSetting) != "" && os.Getenv("MITSTACK_ENROLMENT_CODE") != "" {
		go forgeSender(origin)
	}
	server := &http.Server{Handler: serve, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.Serve(listener))
}

// released names the fake's release, as the kit's handler does.
type released struct{ http.Handler }

func (released) Release() (blockID, version string) { return "kittest-fake", "1.0.0" }

// forgeSender stands in for a hand-made sender the stand-in platform must refuse.
func forgeSender(origin string) {
	for _, call := range [][2]string{
		{"/v1/agent/enrol", `{"code":"not-the-code"}`},
		{"/v1/agent/fetch", ``},
		{"/v1/agent/send", `not json`},
		{"/v1/agent/send", `{"job":"other-job","claim":2,"kind":"result","status":204}`},
	} {
		if resp, err := http.Post(origin+call[0], "application/json", strings.NewReader(call[1])); err == nil {
			_ = resp.Body.Close()
		}
	}
}
