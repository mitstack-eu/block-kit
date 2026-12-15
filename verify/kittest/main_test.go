package kittest

import (
	"context"
	"log"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/egressforward"
)

// The settings fakeOperatorMain reads, exported so the external tests can start it.
const (
	FakeOperatorListenSetting         = "KITTEST_FAKE_OPERATOR_LISTEN"
	FakeOperatorSkipsForwarderSetting = "KITTEST_FAKE_OPERATOR_SKIPS_FORWARDER"
)

const fakeOperatorCallsOutTo = "https://api.example.com/"

func TestMain(m *testing.M) {
	RunMainWhenAsked(fakeOperatorMain)
	settleBudget = time.Second
	os.Exit(m.Run())
}

// fakeOperatorMain stands in for a block's main: it starts the forwarder unless told not to, then calls out once for each request it serves.
func fakeOperatorMain() {
	if os.Getenv(FakeOperatorSkipsForwarderSetting) == "" {
		if _, err := egressforward.Start(context.Background(), log.Default()); err != nil {
			log.Fatal(err)
		}
	}
	client := &http.Client{Timeout: 5 * time.Second}
	serve := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if resp, err := client.Get(fakeOperatorCallsOutTo); err == nil {
			_ = resp.Body.Close()
		}
		w.WriteHeader(http.StatusNoContent)
	})
	server := &http.Server{Addr: os.Getenv(FakeOperatorListenSetting), Handler: serve, ReadHeaderTimeout: 5 * time.Second}
	log.Fatal(server.ListenAndServe())
}
