package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/mitstack-eu/block-kit/cmd/internal/gitdiff"
)

type addedLine struct {
	path   string
	number int
	text   string
	// synctest says whether the line stands in a test file that can hold tests on synctest's own clock.
	synctest bool
}

// addedLines returns every line the working tree adds over base, with each untracked file's lines among them, so a change is judged before it is committed too.
func addedLines(top, base string) ([]addedLine, error) {
	if _, err := gitdiff.Run(top, "", "rev-parse", "--verify", "--quiet", base+"^{commit}"); err != nil {
		return nil, fmt.Errorf("-base %q is not a commit", base)
	}
	// Renames are followed so a moved file adds none of the lines it carries.
	// --text shows the lines of a file whose attributes call it binary or switch its diff off.
	patch, err := gitdiff.Run(top, "", slices.Concat(gitdiff.DiffFlags,
		[]string{"--text", "--no-relative", "--src-prefix=a/", "--dst-prefix=b/", "-M", "-U0", base, "--"})...)
	if err != nil {
		return nil, err
	}
	lines, err := withoutBinaryFiles(top, parsePatch(patch))
	if err != nil {
		return nil, err
	}
	untracked, err := gitdiff.Untracked(top)
	if err != nil {
		return nil, err
	}
	for _, p := range untracked {
		body, ok, err := gitdiff.ReadFile(filepath.Join(top, filepath.FromSlash(p)))
		if err != nil {
			return nil, err
		}
		if !ok || isBinary(body) {
			continue
		}
		for i, text := range strings.Split(strings.TrimSuffix(body, "\n"), "\n") {
			lines = append(lines, addedLine{path: p, number: i + 1, text: text})
		}
	}
	return lines, nil
}

// binaryProbe is how many bytes from a file's start git searches for the zero byte that makes the file binary.
const binaryProbe = 8000

func isBinary(body string) bool {
	return strings.IndexByte(body[:min(len(body), binaryProbe)], 0) >= 0
}

// withoutBinaryFiles drops the lines of each file whose content is binary, since an attribute can call a text file binary too.
func withoutBinaryFiles(top string, lines []addedLine) ([]addedLine, error) {
	encodings, err := gitdiff.Attributes(top, "working-tree-encoding", filesOf(lines))
	if err != nil {
		return nil, err
	}
	binary := map[string]bool{}
	for file, encoding := range encodings {
		if encoding != "unspecified" {
			continue // git commits such a file as UTF-8, so a zero byte in the working tree does not make it binary
		}
		body, _, err := gitdiff.ReadFile(filepath.Join(top, filepath.FromSlash(file)))
		if err != nil {
			return nil, err
		}
		binary[file] = isBinary(body)
	}
	return slices.DeleteFunc(lines, func(l addedLine) bool { return binary[l.path] }), nil
}

func filesOf(lines []addedLine) []string {
	var files []string
	for _, l := range lines {
		files = append(files, l.path)
	}
	slices.Sort(files)
	return slices.Compact(files)
}

// vendored holds each file of lines that .gitattributes marks as taken from an outside package, with the attribute GitHub reads for such a file.
func vendored(top string, lines []addedLine) (map[string]bool, error) {
	values, err := gitdiff.Attributes(top, "linguist-vendored", filesOf(lines))
	if err != nil {
		return nil, err
	}
	marked := map[string]bool{}
	for file, value := range values {
		marked[file] = value == "set" || value == "true"
	}
	return marked, nil
}

func markSynctest(top string, lines []addedLine) error {
	imports := map[string]bool{}
	for _, file := range filesOf(lines) {
		if !strings.HasSuffix(file, "_test.go") {
			continue
		}
		body, _, err := gitdiff.ReadFile(filepath.Join(top, filepath.FromSlash(file)))
		if err != nil {
			return err
		}
		imports[file] = importsSynctest(body)
	}
	for i, l := range lines {
		lines[i].synctest = imports[l.path]
	}
	return nil
}

// importsSynctest is false for a file Go cannot read, so its sleeps are still judged.
func importsSynctest(body string) bool {
	file, err := parser.ParseFile(token.NewFileSet(), "", body, parser.ImportsOnly)
	return err == nil && slices.ContainsFunc(file.Imports, func(i *ast.ImportSpec) bool { return i.Path.Value == `"testing/synctest"` })
}

// parsePatch reads a zero-context patch, counting each hunk's lines from its header so an added line that starts with +++ is never taken for a file header.
func parsePatch(patch string) []addedLine {
	var lines []addedLine
	path, number, removed, added := "", 0, 0, 0
	for _, ln := range strings.Split(patch, "\n") {
		switch {
		case removed > 0 && strings.HasPrefix(ln, "-"):
			removed--
		case added > 0 && strings.HasPrefix(ln, "+"):
			lines = append(lines, addedLine{path: path, number: number, text: ln[1:]})
			number++
			added--
		case removed > 0 || added > 0:
			// git's no-newline marker sits inside a hunk and counts as neither side.
		case strings.HasPrefix(ln, "+++ "):
			path = headPath(ln[len("+++ "):])
		default:
			removed, number, added, _ = gitdiff.Hunk(ln)
		}
	}
	return lines
}

// headPath reads a +++ header's name, which git quotes when it holds a quote, a backslash or a control character, and ends with a tab when it holds a space.
func headPath(s string) string {
	s = strings.TrimSuffix(s, "\t")
	if unquoted, err := strconv.Unquote(s); err == nil {
		s = unquoted
	}
	return strings.TrimPrefix(s, "b/")
}
