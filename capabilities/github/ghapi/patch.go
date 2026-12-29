package ghapi

import (
	"regexp"
	"strconv"
	"strings"
)

// CommitFile is one file a commit changed as GitHub lists it, with Previous the path a renamed file had, and Patch empty for a file GitHub shows no patch of or one ReadCommit left out for its size.
type CommitFile struct {
	Path      string `json:"filename"`
	Previous  string `json:"previous_filename"`
	Status    string `json:"status"`
	Additions int    `json:"additions"`
	Deletions int    `json:"deletions"`
	Patch     string `json:"patch"`
}

// Before returns what the file held before its commit and whether it was held, given what it holds after it, nil for a file the commit removed; ok is false when the patch does not prove the answer, so the caller reads the file instead.
func (f CommitFile) Before(after []byte) (before []byte, held, ok bool) {
	switch f.Status {
	case "added":
		return nil, false, true
	case "modified":
	case "removed":
		if len(after) > 0 {
			return nil, false, false
		}
	default:
		return nil, false, false
	}
	// GitHub writes a byte that is no UTF-8 as U+FFFD, and a removed line that lost one shows no difference.
	if f.Patch == "" || strings.ContainsRune(f.Patch, '\uFFFD') {
		return nil, false, false
	}
	u := unpatch{after: strings.SplitAfter(string(after), "\n"), patch: strings.Split(f.Patch, "\n")}
	if last := len(u.after) - 1; u.after[last] == "" {
		u.after = u.after[:last]
	}
	for len(u.patch) > 0 {
		if !u.hunk() {
			return nil, false, false
		}
	}
	if u.added != f.Additions || u.removed != f.Deletions {
		return nil, false, false
	}
	u.before = append(u.before, u.after[u.read:]...)
	return []byte(strings.Join(u.before, "")), true, true
}

// unpatch walks the lines of a changed file beside its patch and collects the lines the file had before.
type unpatch struct {
	after, before  []string
	read           int
	patch          []string
	added, removed int
}

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// hunk takes one hunk back and reports whether the file holds what the hunk says it leads to.
func (u *unpatch) hunk() bool {
	head := hunkHeader.FindStringSubmatch(u.patch[0])
	if head == nil {
		return false
	}
	u.patch = u.patch[1:]
	was, wasLines := hunkRange(head[1], head[2])
	is, isLines := hunkRange(head[3], head[4])
	if is < u.read || is > len(u.after) {
		return false
	}
	u.before = append(u.before, u.after[u.read:is]...)
	u.read = is
	if len(u.before) != was {
		return false
	}
	for wasLines > 0 || isLines > 0 {
		kind, text, ok := u.line()
		if !ok {
			return false
		}
		if kind != '-' {
			if u.read >= len(u.after) || u.after[u.read] != text {
				return false
			}
			u.read++
			isLines--
		}
		if kind != '+' {
			u.before = append(u.before, text)
			wasLines--
		}
		switch kind {
		case '+':
			u.added++
		case '-':
			u.removed++
		}
	}
	return wasLines == 0 && isLines == 0
}

// hunkRange is how many lines come before a hunk and how many it spans, where git counts one when it names none and starts an empty span at the line before it.
func hunkRange(start, lines string) (before, spans int) {
	before, _ = strconv.Atoi(start)
	spans = 1
	if lines != "" {
		spans, _ = strconv.Atoi(lines)
	}
	if spans > 0 {
		before--
	}
	return before, spans
}

// line takes the patch's next line, with the newline it ends in unless git's marker says it has none.
func (u *unpatch) line() (kind byte, text string, ok bool) {
	if len(u.patch) == 0 || u.patch[0] == "" || !strings.Contains(" +-", u.patch[0][:1]) {
		return 0, "", false
	}
	kind, text = u.patch[0][0], u.patch[0][1:]+"\n"
	u.patch = u.patch[1:]
	if len(u.patch) > 0 && strings.HasPrefix(u.patch[0], `\`) {
		text = strings.TrimSuffix(text, "\n")
		u.patch = u.patch[1:]
	}
	return kind, text, true
}
