package platformstandin_test

// A certificate order names the step that ends it, and names the limit when the limit passed while Let's Encrypt was retried.

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

func TestCertificateStep_NamesTheElapsedLimitWhenTheDeadlinePassesWhileACallIsRetried(t *testing.T) {
	lastAnswer := errors.New("429 urn:ietf:params:acme:error:rateLimited")

	err := platformstandin.CertificateStep(context.Background(), 20*time.Millisecond, "ordering a certificate", func(ctx context.Context) error {
		<-ctx.Done()
		return lastAnswer
	})

	if !errors.Is(err, lastAnswer) || !strings.Contains(err.Error(), `"ordering a certificate" after 20ms`) {
		t.Errorf("a step whose limit passed during retries = %v; want the step, \"after 20ms\" and Let's Encrypt's last answer", err)
	}
}

func TestCertificateStep_NamesNoLimitWhenACallFailsBeforeIt(t *testing.T) {
	refused := errors.New("400 urn:ietf:params:acme:error:malformed")

	err := platformstandin.CertificateStep(context.Background(), time.Minute, "registering the ACME account", func(context.Context) error {
		return refused
	})

	if !errors.Is(err, refused) || !strings.Contains(err.Error(), `"registering the ACME account"`) || strings.Contains(err.Error(), " after ") {
		t.Errorf("a step refused before its limit = %v; want the step and the refusal, with no limit named", err)
	}
}
