package claim_test

import (
	"context"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/claim"
)

func TestCleanUp_GoesOnAfterItsCallEndedAndStopsWhenTheClaimDoes(t *testing.T) {
	job, lose := context.WithCancel(context.Background())
	type key struct{}
	call, endCall := context.WithCancel(context.WithValue(claim.With(job), key{}, "the call's"))

	cleanUp, cancel := claim.CleanUp(call, time.Hour)
	defer cancel()
	step, endStep := context.WithTimeout(cleanUp, time.Minute)
	defer endStep()
	endCall()

	if step.Err() != nil || step.Value(key{}) != "the call's" {
		t.Fatalf("a step of the clean-up reads ended (%v) and the value %v, want it to go on with the call's values while the claim holds", step.Err(), step.Value(key{}))
	}
	lose()
	if cleanUp.Err() == nil || step.Err() == nil {
		t.Errorf("as the claim ended the clean-up reads %v and a step of it %v, want no moment in which either may start another call", cleanUp.Err(), step.Err())
	}
	late, cancelLate := claim.CleanUp(call, time.Hour)
	defer cancelLate()
	if late.Err() == nil {
		t.Error("a clean-up begun after the claim ended may go on, want it ended from the start")
	}
}

func TestCleanUp_OfACallThatHoldsNoClaimEndsAtItsLimitAlone(t *testing.T) {
	call, endCall := context.WithCancel(context.Background())
	endCall()

	cleanUp, cancel := claim.CleanUp(call, time.Hour)
	defer cancel()

	if deadline, ok := cleanUp.Deadline(); cleanUp.Err() != nil || !ok || time.Until(deadline) > time.Hour {
		t.Errorf("the clean-up reads %v with the deadline %v, want it running for an hour at most", cleanUp.Err(), deadline)
	}
}
