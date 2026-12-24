package landing

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/observe"
)

// markTrailer opens the line of a landing's commit message that names the resource it is for and each file it created.
const markTrailer = "Mitstack-Landing: "

// maxHistoryBody bounds one page of a file's commits, whose entries each carry a whole commit message.
const maxHistoryBody = 8 << 20

// historyCommits is how many of a file's newest commits one read lists, the most GitHub puts on a page.
const historyCommits = 100

type mark struct {
	Resource string `json:"resource"`
	// Created holds the blob hash of each file the landing created, by path.
	Created map[string]string `json:"created"`
}

// checkMark refuses a landing that names only one of its subscription and resource, or a subscription that could forge a trailer line.
func (l Landing) checkMark() error {
	if l.Subscription == "" && l.Resource == "" {
		return nil
	}
	if !subscriptionID.MatchString(l.Subscription) || l.Resource == "" {
		return fmt.Errorf("landing: a marked landing names a subscription id and a resource, and this one names %q and %q", l.Subscription, l.Resource)
	}
	return nil
}

// message is l.Message, closed for a marked landing by the trailers a later landing with no Prior reads back.
func (l Landing) message(rec Record) (string, error) {
	if l.Resource == "" {
		return l.Message, nil
	}
	m := mark{Resource: l.Resource, Created: map[string]string{}}
	for _, f := range rec.Files {
		if f.Created {
			m.Created[f.Path] = f.Blob
		}
	}
	encoded, err := json.Marshal(m)
	if err != nil {
		return "", fmt.Errorf("landing: encode the mark of %s: %w", l.Resource, err)
	}
	return l.Message + "\n\n" + observe.GitHubSubscriptionTrailer(l.Subscription) + "\n" + markTrailer + string(encoded), nil
}

// landedBefore is path as l's own subscription and resource last created it, read from the newest historyCommits commits that changed path, and not found when none of them is such a landing.
func (l Landing) landedBefore(ctx context.Context, c *ghapi.Client, head, path string) (File, bool, error) {
	query := url.Values{"sha": {head}, "path": {path}, "per_page": {strconv.Itoa(historyCommits)}}
	var commits []struct {
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	if err := c.ReadJSON(ctx, "/repos/"+l.Repository+"/commits?"+query.Encode(), maxHistoryBody, &commits); err != nil {
		return File{}, false, fmt.Errorf("landing: read which commits changed %s of %s: %w", path, l.Repository, err)
	}
	if len(commits) == 0 {
		return File{}, false, fmt.Errorf("landing: main of %s holds %s, but GitHub lists no commit that changed it", l.Repository, path)
	}
	for _, commit := range commits {
		encoded, marked := markIn(commit.Commit.Message, l.Subscription)
		if !marked {
			continue
		}
		var m mark
		if err := json.Unmarshal([]byte(encoded), &m); err != nil {
			return File{}, false, fmt.Errorf("landing: a commit that changed %s of %s carries a mark that is no JSON: %w", path, l.Repository, err)
		}
		if m.Resource != l.Resource {
			continue
		}
		blob, created := m.Created[path]
		if created && !blobHash.MatchString(blob) {
			return File{}, false, fmt.Errorf("landing: a commit that changed %s of %s marks it with blob %q, want a 40-character blob hash", path, l.Repository, blob)
		}
		return File{Path: path, Blob: blob, Created: created}, created, nil
	}
	return File{}, false, nil
}

// markIn is the mark in the closing paragraph of a message whose trailers name subscription.
func markIn(message, subscription string) (string, bool) {
	if observe.GitHubTrailers(message).SubscriptionID != subscription {
		return "", false
	}
	message = strings.TrimSpace(message)
	for _, line := range strings.Split(message[strings.LastIndex(message, "\n\n")+1:], "\n") {
		if encoded, ok := strings.CutPrefix(line, markTrailer); ok {
			return encoded, true
		}
	}
	return "", false
}
