package cloudtest_test

// The fake answers a malformed request as Hetzner does, and fails the test on a request it does not model rather than answering it wrongly.

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/hetzner/cloud/cloudtest"
)

const token = "token-for-the-fake"

type recordingT struct {
	testing.TB
	mu     sync.Mutex
	failed []string
}

func (r *recordingT) Helper() {}

func (r *recordingT) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = append(r.failed, fmt.Sprintf(format, args...))
}

func (r *recordingT) failures() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.failed...)
}

func newRecordedFake(t *testing.T) (*cloudtest.Fake, *recordingT) {
	rec := &recordingT{TB: t}
	return cloudtest.New(rec, token), rec
}

func call(t *testing.T, f *cloudtest.Fake, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, f.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	var answer struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(raw, &answer)
	return resp.StatusCode, answer.Error.Code
}

var unmatchableTerms = []string{"tier!=blue", "!tier", "tier in (blue,green)", "tier==blue", "tier"}

func TestHeld_FailsTheTestOnASelectorTermTheFakeCannotMatch(t *testing.T) {
	for _, term := range unmatchableTerms {
		t.Run(term, func(t *testing.T) {
			f, rec := newRecordedFake(t)
			f.AddServer("server-a", map[string]string{"tier": "green"})

			held := f.Held(term)

			if len(rec.failures()) != 1 || len(held) != 0 {
				t.Errorf("Held(%q) = %v, failing the test %d times; want nothing held and the test failed once, since the fake matches only key=value", term, held, len(rec.failures()))
			}
		})
	}
}

func TestList_RefusesASelectorTermTheFakeCannotMatchAndFailsTheTest(t *testing.T) {
	for _, term := range unmatchableTerms {
		t.Run(term, func(t *testing.T) {
			f, rec := newRecordedFake(t)

			status, code := call(t, f, http.MethodGet, "/servers?label_selector="+strings.ReplaceAll(term, " ", "%20"), "")

			if status != http.StatusNotImplemented || code != "not_implemented" || len(rec.failures()) != 1 {
				t.Errorf("listing servers with selector %q = %d %q, failing the test %d times; want 501 not_implemented and the test failed once", term, status, code, len(rec.failures()))
			}
		})
	}
}

func TestList_Answers400ToAPageThatIsNotAWholeNumberFromOne(t *testing.T) {
	for _, page := range []string{"first", "0", "-1", "1.5"} {
		t.Run(page, func(t *testing.T) {
			f, rec := newRecordedFake(t)

			status, code := call(t, f, http.MethodGet, "/servers?page="+page, "")

			if status != http.StatusBadRequest || code != "invalid_input" || len(rec.failures()) != 0 {
				t.Errorf("listing servers at page %q = %d %q, failing the test %d times; want 400 invalid_input, as Hetzner answers, without failing the test", page, status, code, len(rec.failures()))
			}
		})
	}
}

func TestByID_Answers400ToAnIDThatIsNotANumber(t *testing.T) {
	for _, path := range []string{"/servers/server-a", "/firewalls/firewall-a/actions/remove_from_resources", "/actions/action-a"} {
		t.Run(path, func(t *testing.T) {
			f, rec := newRecordedFake(t)
			method := http.MethodGet
			if strings.HasSuffix(path, "remove_from_resources") {
				method = http.MethodPost
			}

			status, code := call(t, f, method, path, "")

			if status != http.StatusBadRequest || code != "invalid_input" || len(rec.failures()) != 0 {
				t.Errorf("%s %s = %d %q, failing the test %d times; want 400 invalid_input, as Hetzner answers, without failing the test", method, path, status, code, len(rec.failures()))
			}
		})
	}
}

func TestCreate_Answers409ToANameTheProjectHoldsUntilItIsDropped(t *testing.T) {
	for _, kind := range []string{cloudtest.Servers, cloudtest.Firewalls, cloudtest.PrimaryIPs} {
		t.Run(kind, func(t *testing.T) {
			f, rec := newRecordedFake(t)
			create := func(name string) string {
				status, code := call(t, f, http.MethodPost, "/"+kind, fmt.Sprintf(`{"name": %q, "location": "place-a"}`, name))
				return strings.TrimSpace(fmt.Sprintf("%d %s", status, code))
			}

			got := []string{create("name-a"), create("name-a"), create("name-b")}
			held := f.Held("")[kind]
			f.Drop(kind, slices.Min(held))
			got = append(got, create("name-a"))

			if want := []string{"201", "409 uniqueness_error", "201", "201"}; !slices.Equal(got, want) || len(held) != 2 || len(rec.failures()) != 0 {
				t.Errorf("creating name-a twice, name-b, and name-a after its first was dropped answered %q with %d held before the drop, failing the test %d times; want %q with 2 held, as Hetzner answers, without failing the test", got, len(held), len(rec.failures()), want)
			}
		})
	}
}

func TestCreateServer_RefusesAFirewallsEntryWithNoFirewallIDAndFailsTheTest(t *testing.T) {
	for _, entry := range []string{`"firewall-a"`, `{"firewall": "firewall-a"}`, `{}`} {
		t.Run(entry, func(t *testing.T) {
			f, rec := newRecordedFake(t)
			body := `{"name": "server-a", "server_type": "type-a", "image": "image-a", "location": "place-a", "firewalls": [` + entry + `]}`

			status, code := call(t, f, http.MethodPost, "/servers", body)

			if status != http.StatusBadRequest || code != "invalid_input" || len(rec.failures()) != 1 {
				t.Errorf("creating a server with firewalls entry %s = %d %q, failing the test %d times; want 400 invalid_input and the test failed once", entry, status, code, len(rec.failures()))
			}
			if held := f.Held(""); len(held[cloudtest.Servers]) != 0 || len(held[cloudtest.PrimaryIPs]) != 0 {
				t.Errorf("the refused create left %v behind; want nothing created", held)
			}
		})
	}
}

func TestFirewallResources_FailTheTestOnAResourceTypeTheFakeDoesNotModel(t *testing.T) {
	labelled := `[{"type": "label_selector", "label_selector": {"selector": "tier=green"}}]`
	for name, request := range map[string]struct{ path, body string }{
		"apply_to":    {"/firewalls", `{"name": "firewall-a", "apply_to": ` + labelled + `}`},
		"remove_from": {"/firewalls/%d/actions/remove_from_resources", `{"remove_from": ` + labelled + `}`},
	} {
		t.Run(name, func(t *testing.T) {
			f, rec := newRecordedFake(t)
			path := request.path
			if strings.Contains(path, "%d") {
				status, _ := call(t, f, http.MethodPost, "/firewalls", `{"name": "firewall-b"}`)
				if status != http.StatusCreated {
					t.Fatalf("creating the firewall to remove from = %d", status)
				}
				path = fmt.Sprintf(path, f.Held("")[cloudtest.Firewalls][0])
			}

			status, code := call(t, f, http.MethodPost, path, request.body)

			if status != http.StatusNotImplemented || code != "not_implemented" || len(rec.failures()) != 1 {
				t.Errorf("POST %s with a label_selector resource = %d %q, failing the test %d times; want 501 not_implemented and the test failed once", path, status, code, len(rec.failures()))
			}
		})
	}
}

func TestFirewallResources_Answer404ToAnUnknownServerWithoutFailingTheTest(t *testing.T) {
	f, rec := newRecordedFake(t)

	status, code := call(t, f, http.MethodPost, "/firewalls", `{"name": "firewall-a", "apply_to": [{"type": "server", "server": {"id": 4242}}]}`)

	if status != http.StatusNotFound || code != "not_found" || len(rec.failures()) != 0 {
		t.Errorf("creating a firewall applied to an unknown server = %d %q, failing the test %d times; want 404 not_found, as Hetzner answers, without failing the test", status, code, len(rec.failures()))
	}
}
