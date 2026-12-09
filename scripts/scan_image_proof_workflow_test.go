package scripts_test

// scan-image-proof.yml's scan step passes only when scan-image.sh accepts each finding the row lists as accepted in the provider and refuses it nowhere, refuses each one it lists as refused there for a fixed version or a newest release the exception no longer covers and accepts it nowhere, whatever else the scan finds, and records the scan in the step summary.

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const (
	proofBinary    = "var/cache/tofu-plugins/registry.opentofu.org/scaleway/scaleway/2.92.1/linux_amd64/terraform-provider-scaleway_v2.92.1"
	accepted       = "accepted GO-2026-5932 in " + proofBinary + ": its Go function table names 324"
	refusedXNet    = "refused CVE-2026-78661 in " + proofBinary + ": golang.org/x/net v0.61.0 has a fix in 0.62.0"
	refusedStdlib  = "refused CVE-2026-97054 in " + proofBinary + ": stdlib v1.27.3 has a fix in 1.26.11, 1.27.4"
	refusedUnknown = "refused CVE-2026-97048 in " + proofBinary + ": stdlib v1.27.3 has a fix in 1.26.12, 1.27.5"
	refusedGO      = "refused GO-2026-5932 in " + proofBinary + ": registry.opentofu.org/scaleway/scaleway 2.94.1 requires golang.org/x/crypto v0.59.0, at or above the fix v0.58.1, so the exception no longer covers v0.58.0; move the block to registry.opentofu.org/scaleway/scaleway 2.94.1"
	noCrypto       = "refused GO-2026-5932 in " + proofBinary + ": registry.opentofu.org/scaleway/scaleway 2.95.0 requires no golang.org/x/crypto, so the exception no longer covers v0.58.0; move the block to registry.opentofu.org/scaleway/scaleway 2.95.0"
)

func TestScanImageProof_PassesOnlyWhenTheScanAcceptsAndRefusesAsTheRowListsWhateverElseItFinds(t *testing.T) {
	step, err := kittest.ReadWorkflowScript([]byte(readFile(t, "../.github/workflows/scan-image-proof.yml")), "real-provider", "Scan the image, expecting each listed finding accepted or refused")
	if err != nil {
		t.Fatal(err)
	}
	const listAccepted, listRefused = "GO-2026-5932", "CVE-2026-78661 CVE-2026-97054"
	all := strings.Join([]string{accepted, refusedXNet, refusedStdlib}, "\n")
	cases := []struct {
		name                               string
		scanExit                           int
		listAccepted, listRefused, scanOut string
		pass                               bool
	}{
		{"a scan exiting 1 that accepts and refuses as the row lists passes", 1, listAccepted, listRefused, all, true},
		{"a scan that also refuses a newly published advisory the row does not list passes", 1, listAccepted, listRefused, all + "\n" + refusedUnknown, true},
		{"a scan exiting 0 that accepts each finding listed as accepted, with nothing listed as refused, passes", 0, listAccepted, "", accepted, true},
		{"a scan that never accepts a finding listed as accepted fails", 1, listAccepted, listRefused, refusedXNet + "\n" + refusedStdlib, false},
		{"a scan that refuses a finding listed as accepted anywhere fails", 1, listAccepted, listRefused, all + "\nrefused GO-2026-5932 in usr/local/bin/operator: the exception covers only", false},
		{"a scan that never refuses a finding listed as refused, only quoting that line inside another, fails", 1, listAccepted, listRefused, accepted + "\n" + refusedStdlib + "\nnote: " + refusedXNet, false},
		{"a scan that refuses a finding listed as refused because the provider's newest release is on the fix passes", 1, "", "GO-2026-5932", refusedGO, true},
		{"a scan that refuses a finding listed as refused because the provider's newest release needs no x/crypto passes", 1, "", "GO-2026-5932", noCrypto, true},
		{"a scan that refuses a finding listed as refused for a reason that is no verdict, as a failed read gives, fails", 1, "", "GO-2026-5932", "refused GO-2026-5932 in " + proofBinary + ": its Go function table could not be read", false},
		{"a scan that accepts a finding listed as refused fails", 1, listAccepted, listRefused, all + "\naccepted CVE-2026-97054 in " + proofBinary + ": a stand-in reason", false},
		{"a scan that ends before judging any finding fails", 2, listAccepted, listRefused, "trivy: image not found", false},
		{"a row listing no finding fails, since it would prove nothing", 1, "", "", all, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir, temp, summary := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "summary.md")
			writeFile(t, filepath.Join(dir, "scripts", "scan-image.sh"), "printf '%s\\n' \"$STUB_OUT\"\nexit \"$STUB_EXIT\"\n")

			got := kittest.RunWorkflowScript(t, step, kittest.ScriptRun{
				Tools: []string{"bash", "tee", "cat", "grep"},
				Dir:   dir,
				Env: map[string]string{"PROVIDER": "scaleway/scaleway", "VERSION": "2.92.1",
					"ACCEPTED": c.listAccepted, "REFUSED": c.listRefused,
					"RUNNER_TEMP": temp, "GITHUB_STEP_SUMMARY": summary, "STUB_OUT": c.scanOut, "STUB_EXIT": strconv.Itoa(c.scanExit)},
			})

			if (got.ExitCode == 0) != c.pass {
				t.Errorf("step exit = %d, want it to pass: %v\nstdout:\n%s\nstderr:\n%s", got.ExitCode, c.pass, got.Stdout, got.Stderr)
			}
			if raw, err := os.ReadFile(summary); err != nil || !strings.Contains(string(raw), c.scanOut) {
				t.Errorf("step summary = %q (err %v); want it to hold the scan's output", raw, err)
			}
		})
	}
}

func TestScanImageProof_EachRowExpectsOnlyTheFindingsInItsAcceptedAndRefusedLists(t *testing.T) {
	rows := listItems(templateFields(t, "scan-image-proof.yml"), "jobs.real-provider.strategy.matrix.include")
	if len(rows) == 0 {
		t.Fatal("scan-image-proof.yml lists no matrix row; want one per provider release the scan is proven on")
	}

	for _, row := range rows {
		if exit, ok := row["exit"]; ok {
			t.Errorf("row %s %s expects exit %q; want no exit expectation, so an advisory the row does not list cannot fail it", row["provider"], row["version"], exit)
		}
		for _, list := range []string{"accepted", "refused"} {
			if _, ok := row[list]; !ok {
				t.Errorf("row %s %s has no %s list; want both lists, each naming the findings the row proves", row["provider"], row["version"], list)
			}
		}
	}
}
