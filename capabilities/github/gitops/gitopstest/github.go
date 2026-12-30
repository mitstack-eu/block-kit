package gitopstest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strings"
)

// ServeGitHubCommit answers GitHub's GET /repos/{owner}/{repo}/commits/{sha} for the revision the request's path ends in, with the parent and files gitops.GitHubRepository reads, and as GitHub does, 422 for a revision r never held.
func (r *Repository) ServeGitHubCommit(w http.ResponseWriter, req *http.Request) {
	revision := path.Base(req.URL.Path)
	parent, changed, err := r.Changed(req.Context(), revision)
	if err != nil {
		writeJSON(w, http.StatusUnprocessableEntity, map[string]string{"message": "No commit found for SHA: " + revision})
		return
	}
	parents := []map[string]string{}
	if parent != "" {
		parents = append(parents, map[string]string{"sha": parent})
	}
	files := make([]map[string]any, 0, len(changed))
	for _, p := range changed {
		was, _, wasErr := r.ReadFile(req.Context(), parent, p)
		is, _, isErr := r.ReadFile(req.Context(), revision, p)
		if err := cmp.Or(wasErr, isErr); err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"message": err.Error()})
			return
		}
		files = append(files, CommitFile(p, was, is))
	}
	writeJSON(w, http.StatusOK, map[string]any{"sha": revision, "parents": parents, "files": files})
}

// CommitFile is how GitHub lists a file a commit changed from was to is, nil for one that did not exist, with a patch that replaces every line.
func CommitFile(path string, was, is []byte) map[string]any {
	status := "modified"
	switch {
	case was == nil:
		status = "added"
	case is == nil:
		status = "removed"
	}
	removed, deletions := patchLines("-", was)
	added, additions := patchLines("+", is)
	file := map[string]any{"filename": path, "status": status, "additions": additions, "deletions": deletions}
	if additions+deletions > 0 {
		file["patch"] = fmt.Sprintf("@@ -%d,%d +%d,%d @@%s%s", min(1, deletions), deletions, min(1, additions), additions, removed, added)
	}
	return file
}

func patchLines(sign string, content []byte) (patch string, lines int) {
	for line := range strings.Lines(string(content)) {
		text, ended := strings.CutSuffix(line, "\n")
		patch += "\n" + sign + text
		if !ended {
			patch += "\n\\ No newline at end of file"
		}
		lines++
	}
	return patch, lines
}

// ServeGitHubList answers GitHub's GET /repos/{owner}/{repo}/commits with the newest commit at or before the query's sha that changed its path, none when no commit did, and as GitHub does, 404 for a revision r never held.
func (r *Repository) ServeGitHubList(w http.ResponseWriter, req *http.Request) {
	query := req.URL.Query()
	revision := query.Get("sha")
	for {
		parent, changed, err := r.Changed(req.Context(), revision)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
			return
		}
		if slices.Contains(changed, query.Get("path")) {
			writeJSON(w, http.StatusOK, []map[string]string{{"sha": revision}})
			return
		}
		if parent == "" {
			writeJSON(w, http.StatusOK, []map[string]string{})
			return
		}
		revision = parent
	}
}

// ServeGitHubCompare answers GitHub's GET /repos/{owner}/{repo}/compare/{base}...{head} with how head stands to base in r's one line of commits, and as GitHub does, 404 for a revision r never held.
func (r *Repository) ServeGitHubCompare(w http.ResponseWriter, req *http.Request) {
	base, head, _ := strings.Cut(path.Base(req.URL.Path), "...")
	commits := r.Commits()
	at := func(revision string) int {
		return slices.IndexFunc(commits, func(c Commit) bool { return c.Revision == revision })
	}
	from, to := at(base), at(head)
	if from < 0 || to < 0 {
		writeJSON(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
		return
	}
	status := map[int]string{-1: "behind", 0: "identical", 1: "ahead"}[cmp.Compare(to, from)]
	writeJSON(w, http.StatusOK, map[string]string{"status": status})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
