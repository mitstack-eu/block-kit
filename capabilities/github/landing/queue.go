package landing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

const queueQuery = `query($owner: String!, $name: String!, $number: Int!, $unlisted: Boolean!) {
  repository(owner: $owner, name: $name) {
    squashMergeCommitMessage
    mergeCommitMessage
    mergeQueue(branch: "main") @include(if: $unlisted) { configuration { mergeMethod } }
    pullRequest(number: $number) {
      id
      state
      headRefOid
      body
      isInMergeQueue
      isMergeQueueEnabled
      timelineItems(last: 2, itemTypes: [ADDED_TO_MERGE_QUEUE_EVENT, REMOVED_FROM_MERGE_QUEUE_EVENT, HEAD_REF_FORCE_PUSHED_EVENT]) {
        nodes { __typename ... on RemovedFromMergeQueueEvent { reason } }
      }
    }
  }
}`

const enqueueMutation = `mutation($id: ID!, $head: GitObjectID!) {
  enqueuePullRequest(input: {pullRequestId: $id, expectedHeadOid: $head}) { clientMutationId }
}`

// queuePlace is where a pull request stands with main's merge queue.
type queuePlace struct {
	id, body string
	// state is OPEN, CLOSED or MERGED, and head the commit its branch stands at.
	state, head string
	// enabled is true of a main that has a queue, and method is how that queue merges.
	enabled bool
	method  string
	queued  bool
	// dropped is why the queue took the pull request out unmerged, empty once its branch was force-pushed since.
	dropped string
	// squashMessage and mergeMessage are what the repository builds those commits' messages from.
	squashMessage, mergeMessage string
}

// queuePlace reads where pr stands, asking for the queue's method only when main's rules did not name it.
func (a api) queuePlace(ctx context.Context, pr openPull) (queuePlace, error) {
	owner, name, _ := strings.Cut(a.repo, "/")
	var answer struct {
		Repository struct {
			SquashMergeCommitMessage string `json:"squashMergeCommitMessage"`
			MergeCommitMessage       string `json:"mergeCommitMessage"`
			MergeQueue               struct {
				Configuration struct {
					MergeMethod string `json:"mergeMethod"`
				} `json:"configuration"`
			} `json:"mergeQueue"`
			PullRequest struct {
				ID                  string `json:"id"`
				State               string `json:"state"`
				HeadRefOid          string `json:"headRefOid"`
				Body                string `json:"body"`
				IsInMergeQueue      bool   `json:"isInMergeQueue"`
				IsMergeQueueEnabled bool   `json:"isMergeQueueEnabled"`
				TimelineItems       struct {
					Nodes []queueEvent `json:"nodes"`
				} `json:"timelineItems"`
			} `json:"pullRequest"`
		} `json:"repository"`
	}
	variables := map[string]any{"owner": owner, "name": name, "number": pr.number, "unlisted": pr.queue == ""}
	if err := a.graph(ctx, queueQuery, variables, &answer); err != nil {
		return queuePlace{}, err
	}
	repository, pull := answer.Repository, answer.Repository.PullRequest
	if pull.ID == "" {
		return queuePlace{}, fmt.Errorf("landing: github answered no pull request #%d of %s", pr.number, a.repo)
	}
	method := pr.queue
	if method == "" {
		method = repository.MergeQueue.Configuration.MergeMethod
	}
	return queuePlace{id: pull.ID, body: pull.Body, state: pull.State, head: pull.HeadRefOid,
		enabled: pull.IsMergeQueueEnabled, method: method, queued: pull.IsInMergeQueue, dropped: droppedFor(pull.TimelineItems.Nodes), squashMessage: repository.SquashMergeCommitMessage, mergeMessage: repository.MergeCommitMessage}, nil
}

type queueEvent struct {
	Kind   string `json:"__typename"`
	Reason string `json:"reason"`
}

// droppedFor is why the queue dropped a pull request whose last two events are joining and leaving it, since a force-push during or after its stay means a new commit that may join again.
func droppedFor(events []queueEvent) string {
	if len(events) != 2 || events[0].Kind != "AddedToMergeQueueEvent" || events[1].Kind != "RemovedFromMergeQueueEvent" {
		return ""
	}
	if events[1].Reason == "" {
		return "GitHub gives no reason"
	}
	return events[1].Reason
}

// queueWait is what a pull request waits on in the queue or dropped by it, empty for one that may join.
func (a api) queueWait(pr openPull, place queuePlace) string {
	switch {
	case place.queued:
		return fmt.Sprintf("%s, which is in main's merge queue. %s", a.named(pr), waitEndsOnce("the queue's checks pass"))
	case place.dropped != "":
		return fmt.Sprintf("%s, which main's merge queue dropped (%s). %s", a.named(pr), place.dropped, waitEndsOnce("main has a newer commit or someone queues it again"))
	}
	return ""
}

// readQueueWait is queueWait of a pull request into a main whose rules list a queue, and empty for any other.
func (a api) readQueueWait(ctx context.Context, pr openPull) (string, error) {
	if pr.queue == "" {
		return "", nil
	}
	place, err := a.queuePlace(ctx, pr)
	return a.queueWait(pr, place), err
}

// queuedFrom is what the pull request open from branch waits on while a queue main's rulesets require holds it, empty otherwise, since a push to the branch is expected to take it out of the queue.
func (a api) queuedFrom(ctx context.Context, branch string) (string, error) {
	rules, err := a.rulesOf(ctx, "main")
	if err != nil || queueMethod(rules) == "" {
		return "", err
	}
	pr, open, err := a.openPullRequest(ctx, branch)
	if err != nil || !open {
		return "", err
	}
	pr.queue = queueMethod(rules)
	place, err := a.queuePlace(ctx, pr)
	if err != nil || !place.queued {
		return "", err
	}
	return a.queueWait(pr, place), nil
}

// joinQueue puts pr in main's queue unless it is there or was dropped, and answers the wait it then stands on, never done, since only the queue merges it.
func (a api) joinQueue(ctx context.Context, pr openPull, place queuePlace, trailer string) error {
	if waitsOn := a.queueWait(pr, place); waitsOn != "" {
		return a.waitOnQueue(waitsOn)
	}
	if err := a.keepTrailer(ctx, pr, place, trailer); err != nil {
		return err
	}
	err := a.enqueue(ctx, place.id, pr.head)
	var refused *graphError
	switch {
	case errors.As(err, &refused):
		return a.unqueued(ctx, pr, refused)
	case err != nil:
		return fmt.Errorf("landing: queue %s: %w", a.named(pr), err)
	}
	place.queued = true
	return a.waitOnQueue(a.queueWait(pr, place))
}

// unqueued tells a pull request another call changed, and one GitHub does not queue yet, from a refusal waiting does not lift.
func (a api) unqueued(ctx context.Context, pr openPull, refused *graphError) error {
	place, err := a.queuePlace(ctx, pr)
	if err != nil {
		return fmt.Errorf("landing: queue %s: %w; reading it after that: %w", a.named(pr), refused, err)
	}
	if err := a.unchanged(pr, place); err != nil {
		return err
	}
	if refused.notYet() {
		return handler.Wait("GitHub has not queued %s yet, and the wait ends once it is merged or closed: %v", a.named(pr), refused)
	}
	return fmt.Errorf("landing: queue %s: %w", a.named(pr), refused)
}

// unchanged answers a wait that is sent again once pr is no longer open at the commit this call read.
func (a api) unchanged(pr openPull, place queuePlace) error {
	if place.state == "OPEN" && place.head == pr.head {
		return nil
	}
	return a.overtaken(fmt.Sprintf("pull request #%d", pr.number), fmt.Errorf("it was open at %s and is now %s at %s", pr.head, strings.ToLower(place.state), place.head))
}

// waitOnQueue marks only a removal's wait as one, since a proposal and a withdrawal land outside an unsubscribe.
func (a api) waitOnQueue(waitsOn string) error {
	if a.purpose == "" {
		return handler.WaitOnRemoval("%s", waitsOn)
	}
	return handler.Wait("%s", waitsOn)
}

// keepTrailer makes the commit the queue builds carry trailer, which GitHub takes from no caller but from the branch's commit or pr's description, as the repository's settings say.
func (a api) keepTrailer(ctx context.Context, pr openPull, place queuePlace, trailer string) error {
	var setting string
	switch {
	case place.method == "SQUASH" && place.squashMessage == "BLANK":
		setting = "squash merging"
	case place.method == "MERGE" && place.mergeMessage != "PR_BODY":
		setting = "merge commits"
	case !slices.Contains([]string{"SQUASH", "MERGE", "REBASE"}, place.method):
		return fmt.Errorf("landing: %s is not queued, since GitHub names the merge method %q for main's merge queue", a.named(pr), place.method)
	}
	if setting != "" {
		return fmt.Errorf("landing: %s is not queued, since the merge queue's commit would not carry the line %q: set the default commit message of %s in the settings of %s to include the pull request's description", a.named(pr), trailer, setting, a.repo)
	}
	described := strings.TrimSpace(place.body)
	if strings.HasSuffix(described, "\n\n"+trailer) {
		return nil
	}
	return a.repos(ctx, http.MethodPatch, fmt.Sprintf("/pulls/%d", pr.number), map[string]any{"body": described + "\n\n" + trailer}, nil)
}

// enqueue asks for the pull request's place in the queue at head alone, so a commit pushed since does not merge in its stead.
func (a api) enqueue(ctx context.Context, id, head string) error {
	if err := contract.RefuseWrite(ctx, http.MethodPost); err != nil {
		return err
	}
	var answer struct {
		EnqueuePullRequest *struct{} `json:"enqueuePullRequest"`
	}
	if err := a.graph(ctx, enqueueMutation, map[string]any{"id": id, "head": head}, &answer); err != nil {
		return err
	}
	if answer.EnqueuePullRequest == nil {
		return errors.New("landing: github queued nothing and gave no reason")
	}
	return nil
}

// graphError is what GitHub's GraphQL API refused in a 200 answer, each message scrubbed of the token.
type graphError struct {
	kinds, messages []string
}

func (e *graphError) Error() string {
	return "landing: github POST /graphql refused: " + strings.Join(e.messages, "; ")
}

// notYet tells a pull request that cannot be queued at this moment, which GitHub is expected to call UNPROCESSABLE, from a refusal waiting does not lift.
func (e *graphError) notYet() bool {
	return !slices.ContainsFunc(e.kinds, func(kind string) bool { return kind != "UNPROCESSABLE" })
}

// graph sends document to the GraphQL API and decodes its data into out, a query being a POST that a read-only context may send.
func (a api) graph(ctx context.Context, document string, variables map[string]any, out any) error {
	var answer struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := a.send(ctx, http.MethodPost, "/graphql", map[string]any{"query": document, "variables": variables}, &answer); err != nil {
		return err
	}
	if len(answer.Errors) > 0 {
		refused := &graphError{}
		for _, e := range answer.Errors {
			refused.kinds = append(refused.kinds, e.Type)
			refused.messages = append(refused.messages, strings.TrimSpace(e.Type+" "+safe.LogSafe(e.Message, a.c.Token)))
		}
		return refused
	}
	if len(answer.Data) == 0 {
		return errors.New("landing: github POST /graphql answered neither data nor an error")
	}
	if err := json.Unmarshal(answer.Data, out); err != nil {
		return fmt.Errorf("landing: decode the answer to POST /graphql: %w", err)
	}
	return nil
}
