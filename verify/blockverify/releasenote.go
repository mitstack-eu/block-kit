package main

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/mitstack-eu/block-kit/contract"
)

const releaseNoteLimit = 300

// releaseNoteProblem is what a new version's release note gets wrong, or empty; baseVersion is the version it follows, and empty on a new block.
func releaseNoteProblem(m contract.Manifest, baseVersion string) string {
	var problems []string
	if length := utf8.RuneCountInString(m.ReleaseNote()); length > releaseNoteLimit {
		problems = append(problems, fmt.Sprintf("holds %d characters, and may hold at most %d", length, releaseNoteLimit))
	}
	if earlier := earlierVersions(m, baseVersion); len(earlier) > 0 {
		problems = append(problems, "names "+namedFiles(earlier)+", earlier than this version")
	}
	if len(problems) == 0 {
		return ""
	}
	return fmt.Sprintf("spec.releaseNote %s; say only what %s changes for the user, then what the user must do, if anything",
		strings.Join(problems, " and "), m.Version())
}

// earlierVersions are the block's own versions before this one that its release note names, and never the version of another product.
func earlierVersions(m contract.Manifest, baseVersion string) []string {
	current, ok := releaseNumbers(m.Version())
	if !ok {
		return nil
	}
	base, hasBase := releaseNumbers(baseVersion)
	note := readNote(m.ReleaseNote())
	_, slug, private := strings.Cut(m.ID(), "/")
	if !private {
		slug = m.ID()
	}
	var earlier []string
	for i, word := range note {
		named, ok := releaseNumbers(word.text)
		if !ok || slices.Compare(named, current) >= 0 {
			continue
		}
		heading := note.opensSentence(i) && word.ends == ":"
		sameLine := slices.Equal(named[:2], current[:2]) || (hasBase && slices.Equal(named[:2], base[:2]))
		if note.follows(i, m.ID(), slug, m.Block.Metadata.Name) || heading || (sameLine && !note.followsProduct(i)) {
			if version := strings.TrimPrefix(word.text, "v"); !slices.Contains(earlier, version) {
				earlier = append(earlier, version)
			}
		}
	}
	return earlier
}

var releasePattern = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)(?:[-+][0-9A-Za-z.+-]+)?$`)

// releaseNumbers are the major, minor and patch numbers of a version, and not ok on any other word, such as an address or an image name.
func releaseNumbers(word string) (numbers []int, ok bool) {
	parts := releasePattern.FindStringSubmatch(word)
	if parts == nil {
		return nil, false
	}
	for _, part := range parts[1:] {
		n, err := strconv.Atoi(part)
		if err != nil {
			return nil, false
		}
		numbers = append(numbers, n)
	}
	return numbers, true
}

// noteWord is one word of a release note without its quotes and brackets, and the punctuation that ends it.
type noteWord struct{ text, ends string }

type noteWords []noteWord

func readNote(note string) noteWords {
	const wraps, punctuation = "()[]\"'`", ".,:;!?"
	var words noteWords
	for _, field := range strings.Fields(note) {
		field = strings.TrimLeft(field, wraps)
		text := strings.TrimRight(field, wraps+punctuation)
		words = append(words, noteWord{text, strings.Trim(field[len(text):], wraps)})
	}
	return words
}

func (w noteWords) opensSentence(i int) bool {
	return i == 0 || strings.ContainsAny(w[i-1].ends, ".:;!?")
}

// follows reports whether word i stands right behind one of names, each one word or more.
func (w noteWords) follows(i int, names ...string) bool {
	return slices.ContainsFunc(names, func(name string) bool {
		parts := strings.Fields(name)
		if len(parts) == 0 || len(parts) > i {
			return false
		}
		return slices.EqualFunc(w[i-len(parts):i], parts, func(word noteWord, part string) bool {
			return word.ends == "" && strings.EqualFold(word.text, part)
		})
	})
}

// followsProduct reports whether word i stands right behind a word written like a product's name, such as Postgres or block-kit.
func (w noteWords) followsProduct(i int) bool {
	if i == 0 || w[i-1].ends != "" {
		return false
	}
	name := w[i-1].text
	if w.opensSentence(i - 1) {
		// A sentence opens with a capital whatever its first word is.
		_, size := utf8.DecodeRuneInString(name)
		name = name[size:]
	}
	return strings.ContainsFunc(name, func(r rune) bool { return r == '-' || unicode.IsUpper(r) || unicode.IsDigit(r) })
}
