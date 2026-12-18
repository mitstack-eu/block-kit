package kittest_test

// AssertFetchesJobsOnlyOnceEnrolled passes a main that starts its sender on its own routes, and fails one that starts none, serves jobs elsewhere or cannot enrol by token.

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

func fetchingFakeOperator(t *testing.T, env ...string) kittest.FetchingProcess {
	return kittest.FetchingProcess{
		ListenSetting: kittest.FakeOperatorListenSetting,
		Env:           env,
		Signer:        kittest.NewSigner(t, "kid-fetch", 3),
		Operation:     "subscribe",
		Body:          []byte(`{"operation":"subscribe"}`),
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_PassesAMainThatStartsItsSenderOnItsOwnRoutesAndReturnsTheHookAnswer(t *testing.T) {
	var status int
	rec := runAndCollect(func(tb testing.TB) {
		status, _ = kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t, kittest.FakeOperatorStartsSenderSetting+"=1"))
	})

	if rec.failed || status != http.StatusNoContent {
		t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a main that starts its sender failed %v, logging %q, and returned %d; want a pass returning the fake's 204",
			rec.failed, strings.Join(rec.logs, "\n"), status)
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_RefusesAProcessMissingItsListenSettingOrSigner(t *testing.T) {
	noListen := fetchingFakeOperator(t, kittest.FakeOperatorStartsSenderSetting+"=1")
	noListen.ListenSetting = ""
	noSigner := fetchingFakeOperator(t, kittest.FakeOperatorStartsSenderSetting+"=1")
	noSigner.Signer = nil
	for name, process := range map[string]kittest.FetchingProcess{"ListenSetting": noListen, "Signer": noSigner} {
		rec := runAndCollect(func(tb testing.TB) { kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, process) })

		if logged := strings.Join(rec.logs, "\n"); !rec.failed || !strings.Contains(logged, name) {
			t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a process with no %s failed %v, logging %q; want it refused naming %s", name, rec.failed, logged, name)
		}
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_FailsAMainThatStartsNoSender(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "starts no sender") {
		t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a main that starts no sender failed %v, logging %q; want it failed saying main starts no sender", rec.failed, logged)
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_FailsAMainWhoseSenderServesJobsThroughAnotherHandler(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t, kittest.FakeOperatorStartsSenderSetting+"=1", kittest.FakeOperatorSenderServesOtherSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "the job's result was 418") {
		t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a main whose sender answers jobs 418 failed %v, logging %q; want it failed naming the 418 result", rec.failed, logged)
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_FailsAMainWhoseSenderIsHandedRoutesThatNameNoReleaseSoCannotEnrolByItsClustersToken(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t, kittest.FakeOperatorStartsSenderSetting+"=1", kittest.FakeOperatorSenderNamesNoReleaseSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	if !rec.failed || !strings.Contains(logged, "given its cluster's token") || !strings.Contains(logged, "names its release") {
		t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a main whose sender names no release failed %v, logging %q; want it failed on the token run, quoting the sender's need for a release", rec.failed, logged)
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_FailsAMainThatDoesNotTrustTheSigner(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t, kittest.FakeOperatorStartsSenderSetting+"=1", kittest.FakeOperatorRefusesTheSignerSetting+"=1"))
	})

	if logged := strings.Join(rec.logs, "\n"); !rec.failed || !strings.Contains(logged, "does not trust Signer") {
		t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a main whose /hook answers 401 failed %v, logging %q; want it failed saying main does not trust Signer", rec.failed, logged)
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_FailsAMainThatOpensAConnectionToThePlatformWithNoEnrolment(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t, kittest.FakeOperatorDialsPlatformUnenrolledSetting+"=1"))
	})

	if logged := strings.Join(rec.logs, "\n"); !rec.failed || !strings.Contains(logged, "with no enrolment opened 1 connection") {
		t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a main that dials the platform and fails its handshake failed %v, logging %q; want it failed counting the connection",
			rec.failed, logged)
	}
}

func TestAssertFetchesJobsOnlyOnceEnrolled_FailsASenderThatEnrolsWrongCallsWithNoTokenOrAnswersAnotherJob(t *testing.T) {
	rec := runAndCollect(func(tb testing.TB) {
		kittest.AssertFetchesJobsOnlyOnceEnrolled(tb, fetchingFakeOperator(t, kittest.FakeOperatorForgesItsSenderSetting+"=1"))
	})

	logged := strings.Join(rec.logs, "\n")
	for _, want := range []string{`enrolment code "not-the-code"`, "/v1/agent/fetch with no bearer token", "/v1/agent/send with no bearer token",
		`a message it could not read: "not json"`, `named job "other-job" claim 2`} {
		if !rec.failed || !strings.Contains(logged, want) {
			t.Errorf("AssertFetchesJobsOnlyOnceEnrolled on a forged sender failed %v, logging %q; want it failed naming %s", rec.failed, logged, want)
		}
	}
}
