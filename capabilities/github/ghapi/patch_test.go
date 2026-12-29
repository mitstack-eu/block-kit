package ghapi_test

// CommitFile.Before takes a file's patch back to what the file held before its commit, and says so when the patch does not prove it.

import (
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
)

// The hunks are git's own diff of the two texts, which GitHub sends without the newline after the last.
const twoHunks = `@@ -1,5 +1,5 @@
 line 1
-line 2
+line two
 line 3
 line 4
 line 5
@@ -14,7 +14,7 @@ line 13
 line 14
 line 15
 line 16
-line 17
 line 18
 line 19
 line 20
+line 21
\ No newline at end of file`

func numbered(edit func(lines []string) []string) string {
	var lines []string
	for _, n := range strings.Fields("1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 19 20") {
		lines = append(lines, "line "+n)
	}
	return strings.Join(edit(lines), "\n")
}

func TestCommitFile_BeforeTakesThePatchBack(t *testing.T) {
	long := numbered(func(lines []string) []string { return append(lines, "") })
	edited := numbered(func(lines []string) []string {
		lines[1] = "line two"
		return append(append(lines[:16:16], lines[17:]...), "line 21")
	})
	modified := func(patch string, additions, deletions int) ghapi.CommitFile {
		return ghapi.CommitFile{Status: "modified", Patch: patch, Additions: additions, Deletions: deletions}
	}
	for _, tc := range []struct {
		name  string
		file  ghapi.CommitFile
		after string
		want  string
		held  bool
		ok    bool
	}{
		{"two hunks of a longer file", modified(twoHunks, 2, 2), edited, long, true, true},
		{"a file of one line", modified("@@ -1 +1 @@\n-old\n+new", 1, 1), "new\n", "old\n", true, true},
		{"a newline added at the end", modified("@@ -1 +1 @@\n-same\n\\ No newline at end of file\n+same", 1, 1), "same\n", "same", true, true},
		{"a file that was empty", modified("@@ -0,0 +1 @@\n+new", 1, 0), "new\n", "", true, true},
		{"a carriage return stays", modified("@@ -1 +1 @@\n-old\r\n+new\r", 1, 1), "new\r\n", "old\r\n", true, true},
		{"a file the commit added", ghapi.CommitFile{Status: "added"}, "new\n", "", false, true},
		{"a file the commit removed", ghapi.CommitFile{Status: "removed", Deletions: 2, Patch: "@@ -1,2 +0,0 @@\n-one\n-two"}, "", "one\ntwo\n", true, true},
		{"a removed file that is still held", ghapi.CommitFile{Status: "removed", Deletions: 1, Patch: "@@ -1 +0,0 @@\n-one"}, "one\n", "", false, false},
		{"no patch, as for a file too large or not text", modified("", 1, 1), "new\n", "", false, false},
		{"a file renamed", ghapi.CommitFile{Status: "renamed", Previous: "old.yaml", Patch: "@@ -1 +1 @@\n-old\n+new", Additions: 1, Deletions: 1}, "new\n", "", false, false},
		{"other content than the patch leads to", modified("@@ -1 +1 @@\n-old\n+new", 1, 1), "newer\n", "", false, false},
		{"other context than the patch names", modified(twoHunks, 2, 2), strings.Replace(edited, "line 15\n", "line 15b\n", 1), "", false, false},
		{"content that ends before the hunk", modified(twoHunks, 2, 2), "line 1\nline two\nline 3\nline 4\nline 5\n", "", false, false},
		{"a patch cut within a hunk", modified(strings.TrimSuffix(twoHunks, "\n+line 21\n\\ No newline at end of file"), 1, 2), edited, "", false, false},
		{"a patch cut between hunks", modified(twoHunks[:strings.Index(twoHunks, "\n@@ -14")], 2, 2), edited, "", false, false},
		{"a hunk that starts elsewhere in the old file", modified("@@ -2 +1 @@\n-old\n+new", 1, 1), "new\n", "", false, false},
		{"text that is no patch", modified("@@ old @@\n-old\n+new", 1, 1), "new\n", "", false, false},
		{"a removed line whose bytes were no text", modified("@@ -1 +1 @@\n-\uFFFD\n+new", 1, 1), "new\n", "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, held, ok := tc.file.Before([]byte(tc.after))
			if string(before) != tc.want || held != tc.held || ok != tc.ok {
				t.Errorf("Before = %q, held %v, ok %v; want %q, %v, %v", before, held, ok, tc.want, tc.held, tc.ok)
			}
		})
	}
}
