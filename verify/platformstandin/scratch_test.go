//go:build scratch

package platformstandin_test

// On the scratch Hetzner account, the stand-in serves over a trusted certificate, lists a signed report as signed, and its close deletes its own server and SSH key alone.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud"
	"github.com/mitstack-eu/block-kit/helpers/reportproof"
	"github.com/mitstack-eu/block-kit/verify/platformstandin"
)

func TestScratch_StandInListsASignedReportAsSignedAndCloseDeletesOnlyItsServerAndKey(t *testing.T) {
	token := os.Getenv(platformstandin.TokenVariable)
	if token == "" {
		t.Fatalf("%s is not set in the environment", platformstandin.TokenVariable)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	before, keysBefore := projectResources(ctx, t, token, "servers", ""), projectResources(ctx, t, token, "ssh_keys", "")
	cfg := platformstandin.Config{Run: "scratch-" + hex.EncodeToString(randomBytes(t, 4)), Getenv: os.Getenv}

	standIn, err := cfg.Start(ctx)
	if err != nil {
		t.Fatalf("Start = %v", err)
	}
	t.Logf("the stand-in serves at %s", standIn.Origin)
	enrolment := hex.EncodeToString(randomBytes(t, 32))
	sum := sha256.Sum256([]byte(enrolment))
	digest := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(sum[:]))
	if err := standIn.Publish(ctx, subscription, digest); err != nil {
		t.Fatalf("Publish = %v", err)
	}
	reportToken := enrolOverHTTPS(ctx, t, standIn.Origin, enrolment)
	key := newKey(t)
	body := report(key)
	post(ctx, t, standIn.Origin+"/v1/cluster-reports", reportToken, body, reportproof.Sign(key, kid, body, standIn.Origin, time.Now()), http.StatusNoContent)
	verdict := newestVerdict(ctx, t, standIn)
	closeErr := standIn.Close(ctx)
	after, keysAfter := projectResources(ctx, t, token, "servers", ""), projectResources(ctx, t, token, "ssh_keys", "")

	if verdict.Status != "signed" || !verdict.ProvesAbsence {
		t.Errorf("the newest report's reportSignature = %+v; want signed, proving absence", verdict)
	}
	t.Logf("the newest report's reportSignature = %+v", verdict)
	if closeErr != nil {
		t.Errorf("Close = %v", closeErr)
	}
	goneOnlyUnderOtherLabels(t, "server", before, after, cfg.Run)
	goneOnlyUnderOtherLabels(t, "SSH key", keysBefore, keysAfter, cfg.Run)
	if runKeys := projectResources(ctx, t, token, "ssh_keys", platformstandin.RunLabel+"="+cfg.Run); len(runKeys) != 0 {
		t.Errorf("the run's SSH keys %v are still held after Close; want them deleted", runKeys)
	}
	ours, err := cloud.New(token).Servers(ctx, map[string]string{platformstandin.RunLabel: cfg.Run})
	if err != nil {
		t.Fatalf("listing the run's servers = %v", err)
	}
	for _, s := range ours {
		if s.Status != "deleting" {
			t.Errorf("the run's server %d is %s after Close; want it gone or deleting", s.ID, s.Status)
		}
	}
	t.Logf("%d servers and %d SSH keys were in the project before the run and %d and %d after; the run's own servers left: %d", len(before), len(keysBefore), len(after), len(keysAfter), len(ours))
}

func randomBytes(t *testing.T, n int) []byte {
	t.Helper()
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

type resource struct {
	Name   string
	Labels map[string]string
}

// goneOnlyUnderOtherLabels lets a resource another session deleted during the run go, so long as labels that are not the run's mark it.
func goneOnlyUnderOtherLabels(t *testing.T, kind string, before, after map[int64]resource, run string) {
	t.Helper()
	for id, r := range before {
		if _, ok := after[id]; ok {
			continue
		}
		if len(r.Labels) == 0 || r.Labels[platformstandin.RunLabel] == run {
			t.Errorf("%s %d (%s) with labels %v, which the run did not make, is gone; only one another run or block labelled may go", kind, id, r.Name, r.Labels)
			continue
		}
		t.Logf("%s %d (%s) with labels %v went during the run, deleted by its own owner", kind, id, r.Name, r.Labels)
	}
}

// projectResources lists the resources of kind that selector matches, every one when it is empty, read straight from Hetzner since
// the capability refuses a list with no labels.
func projectResources(ctx context.Context, t *testing.T, token, kind, selector string) map[int64]resource {
	t.Helper()
	query := url.Values{"per_page": {"50"}}
	if selector != "" {
		query.Set("label_selector", selector)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, cloud.Endpoint+"/"+kind+"?"+query.Encode(), nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("listing the project's %s = %v", kind, err)
	}
	defer resp.Body.Close()
	var page map[string]json.RawMessage
	var items []struct {
		ID     int64             `json:"id"`
		Name   string            `json:"name"`
		Labels map[string]string `json:"labels"`
	}
	var meta struct {
		Pagination struct {
			TotalEntries int `json:"total_entries"`
		} `json:"pagination"`
	}
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&page) != nil ||
		json.Unmarshal(page[kind], &items) != nil || json.Unmarshal(page["meta"], &meta) != nil {
		t.Fatalf("listing the project's %s answered %d", kind, resp.StatusCode)
	}
	if meta.Pagination.TotalEntries > len(items) {
		t.Fatalf("the project holds %d %s, more than one page; this check reads one page", meta.Pagination.TotalEntries, kind)
	}
	out := map[int64]resource{}
	for _, item := range items {
		out[item.ID] = resource{Name: item.Name, Labels: item.Labels}
	}
	return out
}

func post(ctx context.Context, t *testing.T, target, bearer string, body []byte, proof string, want int) []byte {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+bearer)
	req.Header.Set("Content-Type", "application/json")
	if proof != "" {
		req.Header.Set(reportproof.Header, proof)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s = %v", target, err)
	}
	defer resp.Body.Close()
	var answer bytes.Buffer
	_, _ = answer.ReadFrom(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("POST %s answered %d %s; want %d", target, resp.StatusCode, answer.String(), want)
	}
	return answer.Bytes()
}

func enrolOverHTTPS(ctx context.Context, t *testing.T, origin, enrolment string) string {
	t.Helper()
	answer := post(ctx, t, origin+"/v1/cluster-enrolments", enrolment, []byte(`{"subscriptionId": "`+subscription+`"}`), "", http.StatusOK)
	var got struct {
		ReportToken string `json:"reportToken"`
	}
	if json.Unmarshal(answer, &got) != nil || !reportTokenRe.MatchString(got.ReportToken) {
		t.Fatalf("the enrolment answered %s; want a report token", answer)
	}
	return got.ReportToken
}

func newestVerdict(ctx context.Context, t *testing.T, standIn *platformstandin.Scratch) signature {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, standIn.Origin+"/v1/subscriptions/"+subscription+"/node-reports?limit=1", nil)
	req.Header.Set("Authorization", "Bearer "+standIn.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("reading the node reports = %v", err)
	}
	defer resp.Body.Close()
	var got listed
	if resp.StatusCode != http.StatusOK || json.NewDecoder(resp.Body).Decode(&got) != nil || len(got.Reports) == 0 {
		t.Fatalf("reading the node reports answered %d with %d reports; want 200 with one", resp.StatusCode, len(got.Reports))
	}
	return got.Reports[0].Verdict.ReportSignature
}
