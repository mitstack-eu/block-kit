package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// buildsOwnCommit fails unless every reusable workflow the files in folder call is the template at path or a file beside them, and none of the calling files names a ref or a repository.
func buildsOwnCommit(folder, workflow, path string) error {
	entries, err := os.ReadDir(folder)
	if err != nil {
		return fmt.Errorf("the commit's workflow files cannot be read: %w", err)
	}
	keys := map[string][]workflowKey{}
	for _, entry := range entries {
		name := entry.Name()
		if ext := filepath.Ext(name); ext != ".yml" && ext != ".yaml" {
			continue
		}
		if !entry.Type().IsRegular() {
			return fmt.Errorf("%s is no regular file", name)
		}
		raw, err := os.ReadFile(filepath.Join(folder, name))
		if err != nil {
			return err
		}
		if keys[name], err = workflowKeys(string(raw)); err != nil {
			return fmt.Errorf("%s cannot be read: %w", name, err)
		}
	}
	if _, held := keys[workflow]; !held {
		return fmt.Errorf("the commit holds no %s", workflow)
	}
	_, template, _ := strings.Cut(strings.TrimPrefix(path, "https://"), "/")
	for _, entry := range entries {
		name := entry.Name()
		called := calls(keys[name])
		if len(called) == 0 {
			if name == workflow {
				return fmt.Errorf("%s calls no reusable workflow", name)
			}
			continue
		}
		for _, call := range called {
			local, isLocal := strings.CutPrefix(call, "./.github/workflows/")
			if _, held := keys[local]; strings.HasPrefix(call, template+"@") || isLocal && held {
				continue
			}
			return fmt.Errorf("%s calls %s, which is neither the template nor a workflow file of the commit", name, call)
		}
		if i := slices.IndexFunc(keys[name], workflowKey.namesSource); i >= 0 {
			return fmt.Errorf("%s names another commit or repository under %s", name, strings.Join(keys[name][i].path, "."))
		}
		if path := unlistedInputs(keys[name]); path != "" {
			return fmt.Errorf("%s gives inputs as one value under %s, which could name another commit", name, path)
		}
	}
	return nil
}

// unlistedInputs is the first with key that lists no input beneath it, or empty.
func unlistedInputs(keys []workflowKey) string {
	for i, k := range keys {
		if strings.EqualFold(k.path[len(k.path)-1], "with") && (i+1 == len(keys) || len(keys[i+1].path) <= len(k.path)) {
			return strings.Join(k.path, ".")
		}
	}
	return ""
}

// workflowKey is one mapping key, its path holding the keys around it and "-" for a list item, with the value on its line.
type workflowKey struct {
	path  []string
	value string
}

// namesSource holds for a key GitHub could read as the ref or repository input, whose letter case it ignores while it keeps that of a variable under env.
func (k workflowKey) namesSource() bool {
	name := k.path[len(k.path)-1]
	lower := strings.ToLower(name)
	if lower != "ref" && lower != "repository" {
		return false
	}
	return name == lower || len(k.path) < 2 || k.path[len(k.path)-2] != "env"
}

func calls(keys []workflowKey) []string {
	var called []string
	for _, k := range keys {
		if len(k.path) == 3 && strings.EqualFold(k.path[0], "jobs") && strings.EqualFold(k.path[2], "uses") {
			called = append(called, strings.Trim(k.value, `"'`))
		}
	}
	return called
}

const (
	quotedYAML = `"(?:[^"\\]|\\.)*"|'(?:[^']|'')*'`
	flowItem   = `(?:` + quotedYAML + `|[A-Za-z0-9_./-][^\[\]{}"'#:,]*)`
)

var (
	blockKey    = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*):(?: +(.*))?$`)
	blockHeader = regexp.MustCompile(`^[|>][-+]?$`)
	yamlComment = regexp.MustCompile(`^#.*$| +#.*$`)
	closedValue = regexp.MustCompile(`^(` + quotedYAML + `|\{ *\}|\[ *(?:` + flowItem + ` *(?:, *` + flowItem + ` *)*)?\])(?: +#.*)?$`)
	plainValue  = regexp.MustCompile("^(?:[^\\[\\]{},&*!|>%@\"'`#?:-]|[?:-][^ ])")
)

// workflowKeys reads the block style workflow files are written in, each key and value on its own line, and refuses every other YAML form, since a key hidden in one would pass unseen.
func workflowKeys(content string) ([]workflowKey, error) {
	if !utf8.ValidString(content) {
		return nil, errors.New("it is not UTF-8")
	}
	type level struct {
		column int
		name   string
	}
	var keys []workflowKey
	var around []level
	// script is the column of the key or item holding the block scalar being read, or -1.
	script := -1
	for i, line := range strings.Split(content, "\n") {
		unread := fmt.Errorf("line %d holds YAML this check does not read", i+1)
		// YAML breaks a line at some of these, and a tab hides a column.
		if strings.ContainsFunc(line, func(r rune) bool { return unicode.IsControl(r) || strings.ContainsRune("\u2028\u2029\ufeff", r) }) {
			return nil, unread
		}
		text := strings.TrimLeft(line, " ")
		column := len(line) - len(text)
		if script >= 0 && (text == "" || column > script) {
			continue
		}
		script = -1
		if text == "" || text[0] == '#' || line == "---" && len(around) == 0 {
			continue
		}
		owner, item := column, false
		for text == "-" || strings.HasPrefix(text, "- ") {
			for len(around) > 0 && (around[len(around)-1].column > column || around[len(around)-1] == level{column, "-"}) {
				around = around[:len(around)-1]
			}
			around = append(around, level{column, "-"})
			owner, item = column, true
			rest := strings.TrimLeft(text[1:], " ")
			column += len(text) - len(rest)
			text = rest
		}
		value, m := text, blockKey.FindStringSubmatch(text)
		if m != nil {
			for len(around) > 0 && around[len(around)-1].column >= column {
				around = around[:len(around)-1]
			}
			around = append(around, level{column, m[1]})
			path := make([]string, len(around))
			for j, l := range around {
				path[j] = l.name
			}
			value, owner = m[2], column
			keys = append(keys, workflowKey{path: path})
		} else if !item {
			return nil, unread
		}
		read, isScript, ok := workflowValue(value)
		if !ok {
			return nil, unread
		}
		if isScript {
			script = owner
		}
		if m != nil {
			keys[len(keys)-1].value = read
		}
	}
	return keys, nil
}

// workflowValue reads a value that ends on its own line, or the header of a block scalar.
func workflowValue(text string) (value string, isScript, ok bool) {
	if m := closedValue.FindStringSubmatch(strings.TrimRight(text, " ")); m != nil {
		return m[1], false, true
	}
	value = strings.TrimRight(yamlComment.ReplaceAllString(text, ""), " ")
	switch {
	case value == "":
		return "", false, true
	case blockHeader.MatchString(value):
		return "", true, true
	}
	return value, false, plainValue.MatchString(value) && !strings.Contains(value, ": ") && !strings.HasSuffix(value, ":")
}
