package landing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/bounded"
	"github.com/mitstack-eu/block-kit/helpers/safe"
)

// maxBody bounds a read, since a pull request or ref listing is small and no answer here carries file content.
const maxBody = 1 << 20

// api calls the GitHub routes ghapi has no method for, on one repository.
type api struct {
	c    *ghapi.Client
	repo string
	// purpose names the pull request a wait names, "removal" when empty.
	purpose string
}

// statusError is an answer outside 2xx, its body scrubbed of the token.
type statusError struct {
	call   string
	status int
	body   string
	// accepted is the permission GitHub's X-Accepted-GitHub-Permissions header says the call needs, empty when it sent none.
	accepted string
}

func (e *statusError) Error() string {
	return fmt.Sprintf("landing: github %s answered %d: %s", e.call, e.status, e.body)
}

func statusOf(err error) int {
	var s *statusError
	if errors.As(err, &s) {
		return s.status
	}
	return 0
}

// refusedWith reports whether err is GitHub's answer whose errors include message, which its own message does not repeat.
func refusedWith(err error, message string) bool {
	type reason struct{ Message string }
	var answer struct{ Errors []reason }
	var s *statusError
	return errors.As(err, &s) && json.Unmarshal([]byte(s.body), &answer) == nil && slices.Contains(answer.Errors, reason{message})
}

func (a api) repos(ctx context.Context, method, path string, payload, out any) error {
	return a.call(ctx, method, "/repos/"+a.repo+path, payload, out)
}

// call is send under the rule that a read-only context sends GitHub no write.
func (a api) call(ctx context.Context, method, path string, payload, out any) error {
	if err := contract.RefuseWrite(ctx, method); err != nil {
		return fmt.Errorf("landing: %s %s: %w", method, path, err)
	}
	return a.send(ctx, method, path, payload, out)
}

func (a api) send(ctx context.Context, method, path string, payload, out any) error {
	var body io.Reader
	if payload != nil {
		b, err := json.Marshal(payload)
		if err != nil {
			return fmt.Errorf("landing: encode %s %s: %w", method, path, err)
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, a.c.Base+path, body)
	if err != nil {
		return fmt.Errorf("landing: build %s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+a.c.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("Content-Type", "application/json")
	resp, err := a.c.HTTPClient().Do(req)
	if err != nil {
		return fmt.Errorf("landing: %w", ghapi.SendError(method, path, err))
	}
	defer resp.Body.Close()
	raw, err := bounded.Read(resp, method+" "+path, maxBody)
	if err != nil {
		return fmt.Errorf("landing: %w", err)
	}
	if resp.StatusCode >= http.StatusMultipleChoices {
		return &statusError{call: method + " " + path, status: resp.StatusCode, body: safe.LogSafe(string(raw), a.c.Token), accepted: resp.Header.Get("X-Accepted-GitHub-Permissions")}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("landing: decode the answer to %s %s: %w", method, path, err)
	}
	return nil
}
