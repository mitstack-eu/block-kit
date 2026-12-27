package ghapi_test

// A subscription creates one private repository, finds it again after a repeat, a cut-off or a rename, and never takes or deletes one that is not its own.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const ordered = "acme/sub-first-notes"

var (
	orderer  = observe.GitHubClaim{SubscriptionID: creator, HolderID: "holder-first"}
	ownTopic = observe.GitHubSubscriptionTopic(creator)
)

// heldRepo is a repository of repoHost; writtenTo is whether a commit followed GitHub's first.
type heldRepo struct {
	description string
	topics      []string
	private     bool
	writtenTo   bool
}

// repoHost is a fake GitHub that keeps repositories by full name, redirects from a renamed one and refuses the calls refuse names.
type repoHost struct {
	mu      sync.Mutex
	repos   map[string]*heldRepo
	renamed map[string]string
	refuse  map[string]int
	reads   int
	writes  []string
}

func newRepoHost(t *testing.T) (*repoHost, *httptest.Server) {
	t.Helper()
	h := &repoHost{repos: map[string]*heldRepo{}, renamed: map[string]string{}, refuse: map[string]int{}}
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return h, srv
}

func (h *repoHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	call := r.Method + " " + r.URL.Path
	if r.Method == http.MethodGet {
		h.reads++
	} else {
		h.writes = append(h.writes, call)
	}
	if status := h.refuse[call]; status != 0 {
		answerJSON(w, status, map[string]string{"message": "refused for " + r.Header.Get("Authorization")})
		return
	}
	if r.URL.Path == "/orgs/acme/repos" {
		h.create(w, r)
		return
	}
	parts := strings.SplitN(strings.TrimPrefix(r.URL.Path, "/repos/"), "/", 3)
	name, rest := strings.Join(parts[:2], "/"), strings.Join(parts[2:], "")
	if to := h.renamed[name]; to != "" {
		http.Redirect(w, r, strings.Replace(r.URL.RequestURI(), name, to, 1), http.StatusMovedPermanently)
		return
	}
	repo := h.repos[name]
	if repo == nil {
		answerJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	switch {
	case r.Method == http.MethodDelete:
		delete(h.repos, name)
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut:
		var sent struct{ Names []string }
		_ = json.NewDecoder(r.Body).Decode(&sent)
		repo.topics = sent.Names
		answerJSON(w, http.StatusOK, map[string]any{"names": repo.topics})
	case rest == "topics":
		answerJSON(w, http.StatusOK, map[string]any{"names": append([]string{}, repo.topics...)})
	case rest == "branches":
		_, _ = fmt.Fprint(w, `[{"name":"main"}]`)
	case rest == "commits" && repo.writtenTo:
		_, _ = fmt.Fprint(w, commitBy("ada@example.com", "Our start", "unsigned"))
	case rest == "commits":
		_, _ = fmt.Fprint(w, commitBy("noreply@github.com", "Initial commit", "valid"))
	case h.refuse[call+"/topics"] != 0:
		// An answer that leaves the topics out sends the reader to the list GitHub refuses.
		_, _ = fmt.Fprint(w, about(name, fmt.Sprintf("%q", repo.description)))
	default:
		answerJSON(w, http.StatusOK, map[string]any{"full_name": name, "default_branch": "main", "description": repo.description, "topics": append([]string{}, repo.topics...)})
	}
}

func (h *repoHost) create(w http.ResponseWriter, r *http.Request) {
	var sent struct {
		Name, Description string
		Private           bool
	}
	_ = json.NewDecoder(r.Body).Decode(&sent)
	name := "acme/" + sent.Name
	if h.repos[name] != nil {
		w.WriteHeader(http.StatusUnprocessableEntity)
		_, _ = fmt.Fprint(w, nameAnswer)
		return
	}
	delete(h.renamed, name)
	h.repos[name] = &heldRepo{description: sent.Description, private: sent.Private}
	answerJSON(w, http.StatusCreated, map[string]string{"full_name": name})
}

func answerJSON(w http.ResponseWriter, status int, body any) {
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func orderedOn(srv *httptest.Server, recorded string) ghapi.SubscriptionRepository {
	return ghapi.SubscriptionRepository{Client: ghapi.NewClient(srv.URL, token, srv.Client()), Claim: orderer, Name: ordered, Recorded: recorded}
}

// ended is ok without an error, "refused" for one the engine never sends again, and "retried" for any other, none of which may carry the token.
func ended(t *testing.T, ok string, err error) string {
	t.Helper()
	if err == nil {
		return ok
	}
	kittest.AssertNoSecret(t, "the error", err.Error(), token)
	if refused := new(handler.Refused); errors.As(err, &refused) {
		return "refused"
	}
	return "retried"
}

// verbs are the calls a block makes, each answering how it ended.
var verbs = map[string]func(*testing.T, ghapi.SubscriptionRepository) string{
	"ensure": func(t *testing.T, r ghapi.SubscriptionRepository) string {
		name, err := r.Ensure(context.Background())
		return ended(t, name, err)
	},
	"observe": func(t *testing.T, r ghapi.SubscriptionRepository) string {
		seen, err := r.Observe(context.Background())
		state := string(seen.State)
		if seen.State == contract.Present {
			state = seen.Identity["repo"]
			if output := seen.Outputs["repo"]; output != state {
				state = fmt.Sprintf("%s with the output %q", state, output)
			}
		}
		if seen.WaitingOnPerson != nil && strings.Contains(seen.WaitingOnPerson.Action, ownTopic) {
			state += ", a person marks it"
		}
		return ended(t, state, err)
	},
	"delete": func(t *testing.T, r ghapi.SubscriptionRepository) string {
		return ended(t, "done", r.Delete(context.Background()))
	},
}

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSubscriptionRepository_OneOrderEndsInOnePrivateMarkedRepositoryWhereverAnInstanceStops(t *testing.T) {
	var srv *httptest.Server
	github := roundTrip(func(r *http.Request) (*http.Response, error) { return srv.Client().Transport.RoundTrip(r) })
	for stop := range kittest.StopAtEachCall(github) {
		var host *repoHost
		host, srv = newRepoHost(t)
		first := orderedOn(srv, "")
		first.Client.HTTP = &http.Client{Transport: stop}

		stop.Between(
			func() { _, _ = first.Ensure(context.Background()) },
			func() { _, _ = orderedOn(srv, "").Ensure(context.Background()) },
		)
		got := verbs["ensure"](t, orderedOn(srv, ""))

		repo := host.repos[ordered]
		if got != ordered || len(host.repos) != 1 || repo == nil || !repo.private || !slices.Equal(repo.topics, []string{ownTopic}) {
			t.Errorf("%v: the last subscribe = %q with repositories %v; want only %s, private and marked", stop, got, host.repos, ordered)
		}
	}
}

func TestSubscriptionRepository_TakesAndDeletesOnlyARepositoryTwoThingsShowToBeItsOwn(t *testing.T) {
	made, other := ghapi.CreationDescription(creator), observe.GitHubSubscriptionTopic("sub_second")
	const asks = "unknown, a person marks it"
	for _, tc := range []struct {
		name                    string
		repo                    heldRepo
		recorded                string
		ensure, observe, delete string
		left                    int
	}{
		{"recorded and marked, its description edited", heldRepo{description: "Notes", topics: []string{"go", ownTopic}, writtenTo: true}, ordered, ordered, ordered, "done", 0},
		{"cut off before the topic", heldRepo{description: made, topics: []string{"go"}}, "", ordered, ordered, "done", 0},
		{"cut off before the record, and written to since", heldRepo{description: made, topics: []string{ownTopic}, writtenTo: true}, "", ordered, ordered, "done", 0},
		{"cut off before the topic, and written to since", heldRepo{description: made, writtenTo: true}, "", "refused", asks, "refused", 1},
		{"recorded, its topic taken off", heldRepo{description: "Notes", writtenTo: true}, ordered, "refused", asks, "refused", 1},
		{"recorded, and another subscription's too", heldRepo{description: made, topics: []string{ownTopic, other}}, ordered, "refused", asks, "refused", 1},
		{"recorded, and marked with its holder too", heldRepo{topics: orderer.Topics(), writtenTo: true}, ordered, ordered, ordered, "done", 0},
		{"recorded, and another holder's too", heldRepo{description: made, topics: []string{ownTopic, observe.GitHubHolderTopic("holder-second")}}, ordered, "refused", asks, "refused", 1},
		{"cut off as it replaced a recorded one that is gone", heldRepo{description: made}, "acme/gone", ordered, ordered, "done", 0},
		{"a person's, while the recorded one is gone", heldRepo{description: "Notes"}, "acme/gone", "refused", "absent", "done", 1},
		{"a person's, at the name to create", heldRepo{description: "Notes"}, "", "refused", "absent", "done", 1},
		{"a person's, with the topic added by mistake", heldRepo{description: "Notes", topics: []string{ownTopic}}, "", "refused", "absent", "done", 1},
	} {
		for verb, want := range map[string]string{"ensure": tc.ensure, "observe": tc.observe, "delete": tc.delete} {
			host, srv := newRepoHost(t)
			repo := tc.repo
			host.repos[ordered] = &repo

			got := verbs[verb](t, orderedOn(srv, tc.recorded))

			left := 1
			if verb == "delete" {
				left = tc.left
			}
			if got != want || len(host.repos) != left || (tc.left == 1 && len(host.writes) > 0) {
				t.Errorf("%s, %s = %q after the writes %q; want %q with %d left", tc.name, verb, got, host.writes, want, left)
			}
			for _, topic := range tc.repo.topics {
				if !slices.Contains(repo.topics, topic) {
					t.Errorf("%s, %s left the topics %q; want %s kept", tc.name, verb, repo.topics, topic)
				}
			}
		}
	}
}

func TestSubscriptionRepository_FollowsARename(t *testing.T) {
	made := ghapi.CreationDescription(creator)
	for _, tc := range []struct {
		name, recorded          string
		repo                    heldRepo
		ensure, observe, delete string
		left                    int
	}{
		{"its own, recorded under the old name", ordered, heldRepo{topics: []string{ownTopic}}, "acme/kept", "acme/kept", "done", 0},
		{"its own, cut off before the topic", "", heldRepo{description: made}, "acme/kept", "acme/kept", "done", 0},
		{"its own by the description, and written to since", "", heldRepo{description: made, writtenTo: true}, "refused", "unknown, a person marks it", "refused", 1},
		{"a person's, which left the name free", "", heldRepo{description: "Notes"}, ordered, "absent", "done", 1},
		{"its own, recorded under the new name, the old one taken since", "acme/kept", heldRepo{topics: []string{ownTopic}}, "acme/kept", "acme/kept", "done", 1},
	} {
		for verb, want := range map[string]string{"ensure": tc.ensure, "observe": tc.observe, "delete": tc.delete} {
			host, srv := newRepoHost(t)
			repo := tc.repo
			host.repos["acme/kept"], host.renamed[ordered] = &repo, "acme/kept"
			if tc.recorded == "acme/kept" {
				host.renamed, host.repos[ordered] = nil, &heldRepo{description: "Notes"}
			}

			got := verbs[verb](t, orderedOn(srv, tc.recorded))

			if got != want || (verb == "delete" && len(host.repos) != tc.left) {
				t.Errorf("%s, %s = %q with repositories %v; want %q", tc.name, verb, got, host.repos, want)
			}
		}
	}
}

func TestSubscriptionRepository_ReadsAbsentOnlyWhenTheRepositoryItselfAnswers404(t *testing.T) {
	read := "GET /repos/" + ordered
	for _, tc := range []struct {
		call            string
		status          int
		observe, delete string
	}{
		{read, http.StatusNotFound, "absent", "done"},
		{read, http.StatusUnauthorized, "retried", "retried"},
		{read, http.StatusForbidden, "refused", "refused"},
		{read, http.StatusInternalServerError, "retried", "retried"},
		{read + "/topics", http.StatusInternalServerError, "retried", "retried"},
		{read + "/topics", http.StatusNotFound, "retried", "retried"},
		{read + "/branches", http.StatusNotFound, "retried", "retried"},
		{read + "/commits", http.StatusNotFound, "retried", "retried"},
	} {
		for verb, want := range map[string]string{"observe": tc.observe, "delete": tc.delete} {
			host, srv := newRepoHost(t)
			host.repos[ordered] = &heldRepo{description: ghapi.CreationDescription(creator)}
			host.refuse[tc.call] = tc.status

			if got := verbs[verb](t, orderedOn(srv, ordered)); got != want || len(host.writes) > 0 {
				t.Errorf("%s with %s answered %d = %q after the writes %q; want %q and none", verb, tc.call, tc.status, got, host.writes, want)
			}
		}
	}
}

func TestSubscriptionRepository_AsksGitHubOnceAboutASettledRepository(t *testing.T) {
	for _, verb := range []string{"ensure", "observe"} {
		host, srv := newRepoHost(t)
		host.repos[ordered] = &heldRepo{topics: []string{ownTopic}, writtenTo: true}

		if got := verbs[verb](t, orderedOn(srv, ordered)); got != ordered || host.reads != 1 || len(host.writes) > 0 {
			t.Errorf("%s = %q after %d reads and the writes %q; want %s after one read", verb, got, host.reads, host.writes, ordered)
		}
	}
}

func TestSubscriptionRepository_EnsureNamesWhatItMadeAlsoWhenTheTopicFails(t *testing.T) {
	host, srv := newRepoHost(t)
	host.refuse["PUT /repos/"+ordered+"/topics"] = http.StatusBadGateway

	name, err := orderedOn(srv, "").Ensure(context.Background())

	if name != ordered || ended(t, "done", err) != "retried" {
		t.Errorf("Ensure = %q, %v; want %s beside an error the engine sends again", name, err, ordered)
	}
}

func TestSubscriptionRepository_RefusesAnAccountThatIsNoOrganisation(t *testing.T) {
	host, srv := newRepoHost(t)
	host.refuse["POST /orgs/acme/repos"] = http.StatusNotFound

	if _, err := orderedOn(srv, "").Ensure(context.Background()); ended(t, "done", err) != "refused" || !strings.Contains(err.Error(), "acme") {
		t.Errorf("Ensure: %v; want a refusal naming acme, since no retry finds the organisation", err)
	}
	const answered = "ghapi: github POST /orgs/acme/repos returned 404: "
	if err := (ghapi.Creator{Client: orderedOn(srv, "").Client, SubscriptionID: creator}).CreateRepo(context.Background(), "acme", "notes"); err == nil || !strings.HasPrefix(err.Error(), answered) {
		t.Errorf("CreateRepo: %v; want GitHub's answer alone, %q", err, answered)
	}
}

func TestSubscriptionRepository_TouchesNothingForNoSubscription(t *testing.T) {
	for verb, call := range verbs {
		host, srv := newRepoHost(t)
		host.repos[ordered] = &heldRepo{topics: []string{observe.GitHubSubscriptionTopic("")}}
		unnamed := orderedOn(srv, ordered)
		unnamed.Claim.SubscriptionID = ""

		if got := call(t, unnamed); got != "retried" || len(host.writes) > 0 {
			t.Errorf("%s = %q after the writes %q; want an error and none", verb, got, host.writes)
		}
	}
}

func TestSubscriptionRepositoryOf_NamesOneRepositoryForEachSubscriptionAndBlock(t *testing.T) {
	d := contract.Desired{
		Identity: contract.Identity{SubscriptionID: creator, BlockID: "@acme/notes"},
		Holder:   &contract.Holder{ID: orderer.HolderID},
		Secrets:  map[string]map[string]string{"github": {"owner": "acme"}},
	}
	got, err := ghapi.SubscriptionRepositoryOf(nil, d, "acme/kept")
	if want := (ghapi.SubscriptionRepository{Claim: orderer, Name: ordered, Recorded: "acme/kept"}); err != nil || got != want {
		t.Errorf("SubscriptionRepositoryOf = %+v, %v; want %+v", got, err, want)
	}

	d.Secrets = nil
	if _, err := ghapi.SubscriptionRepositoryOf(nil, d, ""); ended(t, "named", err) != "refused" {
		t.Errorf("SubscriptionRepositoryOf with no GitHub account: %v; want a refusal", err)
	}
}
