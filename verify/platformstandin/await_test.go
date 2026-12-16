package platformstandin_test

// A test's wait for a node report returns the stand-in's next report from the named server, and fails when its context ends or the stand-in refuses it.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

type awaited struct {
	report platformstandin.ReceivedReport
	err    error
}

func serving(t *testing.T, standIn *platformstandin.Platform, token string) *platformstandin.Scratch {
	t.Helper()
	srv := httptest.NewServer(standIn)
	t.Cleanup(srv.Close)
	return &platformstandin.Scratch{Origin: srv.URL, Token: token}
}

func awaitInBackground(scratch *platformstandin.Scratch, wait platformstandin.ReportWait) <-chan awaited {
	done := make(chan awaited, 1)
	go func() {
		report, err := scratch.AwaitNodeReport(context.Background(), wait)
		done <- awaited{report, err}
	}()
	return done
}

func number(t *testing.T, r platformstandin.ReceivedReport) int {
	t.Helper()
	var body struct{ N int }
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatalf("the awaited report's body %s does not decode: %v", r.Body, err)
	}
	return body.N
}

func TestAwaitNodeReport_ReturnsTheNamedServersFirstReportAndThenItsNextOnceItLands(t *testing.T) {
	standIn, reportToken := enrolled(t)
	scratch := serving(t, standIn, readerToken)
	sendFrom(t, standIn, reportToken, numbered(1), senderB)
	sendFrom(t, standIn, reportToken, numbered(2), senderA)
	fromA := platformstandin.ReportWait{SubscriptionID: subscription, From: netip.MustParseAddr(senderA)}

	first, err := scratch.AwaitNodeReport(context.Background(), fromA)
	if err != nil {
		t.Fatalf("AwaitNodeReport from %s = %v", senderA, err)
	}
	fromA.After = first.Sequence
	next := awaitInBackground(scratch, fromA)
	sendFrom(t, standIn, reportToken, numbered(3), senderB)
	sendFrom(t, standIn, reportToken, numbered(4), senderA)
	got := <-next

	if number(t, first) != 2 || first.Sequence != 2 || first.From != netip.MustParseAddr(senderA) || first.ReceivedAt.IsZero() {
		t.Errorf("the first wait from %s returned report %d, sequence %d, from %s, received at %s; want report 2, sequence 2, from %s, with its receipt time",
			senderA, number(t, first), first.Sequence, first.From, first.ReceivedAt, senderA)
	}
	if got.err != nil || number(t, got.report) != 4 || got.report.Sequence != 4 {
		t.Errorf("the wait after sequence %d returned report %+v, %v; want report 4, sequence 4", fromA.After, got.report, got.err)
	}
}

func TestAwaitNodeReport_ReturnsTheContextsErrorWhenItEndsBeforeAReport(t *testing.T) {
	standIn, _ := enrolled(t)
	scratch := serving(t, standIn, readerToken)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := scratch.AwaitNodeReport(ctx, platformstandin.ReportWait{SubscriptionID: subscription})

	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), subscription) {
		t.Errorf("AwaitNodeReport under an ended context = %v; want context.Canceled, naming subscription %s", err, subscription)
	}
}

func TestAwaitNodeReport_FailsNamingTheStatusWhenTheStandInRefusesTheWait(t *testing.T) {
	standIn, _ := enrolled(t)
	scratch := serving(t, standIn, "another-token")

	_, err := scratch.AwaitNodeReport(context.Background(), platformstandin.ReportWait{SubscriptionID: subscription})

	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "the stand-in's token is required") {
		t.Errorf("AwaitNodeReport under another token = %v; want an error naming 401 and the stand-in's refusal", err)
	}
}
