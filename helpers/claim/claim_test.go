// A clean-up outlives its call, and never the claim on the job it cleans up after.
package claim_test

import (
	"context"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/helpers/claim"
)

func TestCleanUp_GoesOnAfterItsCallEndedAndStopsWhenTheClaimDoes(t *testing.T) {
	job, lose := context.WithCancel(context.Background())
	call, endCall := context.WithCancel(claim.With(job))

	cleanUp, cancel := claim.CleanUp(call, time.Hour)
	defer cancel()
	endCall()

	if err := cleanUp.Err(); err != nil {
		t.Fatalf("the clean-up ended with its call (%v), want it to go on while the claim holds", err)
	}
	lose()
	<-cleanUp.Done()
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
