package main

// published-base accepts a commit's workflow files only where no reusable workflow they call can have built another commit or repository.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const caller = `# The repository's own CI.
name: CI
on:
  push:
    branches: [main]
permissions: {}
jobs:
  go:
    uses: acme/kit/.github/workflows/ci-go.yml@v0.140.0 # the template
    permissions:
      contents: read
    with:
      push: ${{ github.ref == 'refs/heads/main' }}
      images: |
        [{"name":"app"}]
  after:
    needs: [go, "other"]
    runs-on: ubuntu-latest
    steps:
      - name: Use the image
        env:
          REF: ${{ needs.go.outputs.digests }}
        run: |
          # ref: in a script is no key
          echo "ref: $REF"
      - uses: actions/checkout@v5
`

// ownCommit is published-base's answer on a base commit holding files, whose image is proven in every other way.
func ownCommit(t *testing.T, files map[string]string) (string, int) {
	t.Helper()
	_, log, _, exit := published(t, func(p *publication) { p.files = files })
	return log, exit
}

func TestOwnCommit_AcceptsAWorkflowThatNeverNamesAnotherCommit(t *testing.T) {
	checkout := "on: push\njobs:\n  a:\n    runs-on: x\n    steps:\n    - uses: actions/checkout@v5\n      with:\n        ref: other\n"
	for name, files := range map[string]map[string]string{
		"one workflow calling the template":                                      {"ci.yml": caller},
		"a workflow that calls no reusable workflow may check out what it likes": {"ci.yml": caller, "nightly.yaml": checkout},
		"a local reusable workflow calling the template": {"go.yml": caller,
			"ci.yml": strings.Replace(caller, "acme/kit/.github/workflows/ci-go.yml@v0.140.0", "./.github/workflows/go.yml", 1)},
	} {
		t.Run(name, func(t *testing.T) {
			if out, exit := ownCommit(t, files); exit != 0 {
				t.Errorf("exit = %d; want 0\n%s", exit, out)
			}
		})
	}
}

func TestOwnCommit_RefusesEverySpellingOfAnotherCommitOrRepositoryAndEveryFileItCannotRead(t *testing.T) {
	with := func(lines string) string { return strings.Replace(caller, "    with:\n", "    with:\n"+lines, 1) }
	const named, unread, unlisted = "ci.yml names another commit or repository", "ci.yml cannot be read", "ci.yml lists nothing under"
	for name, c := range map[string]struct{ content, want string }{
		"ref":                             {with("      ref: other\n"), named},
		"repository":                      {with("      repository: acme/other\n"), named},
		"another letter case":             {with("      Ref: other\n"), named},
		"a value on the next line":        {with("      ref:\n        other\n"), unread},
		"a lower-case ref under env":      {strings.Replace(caller, "REF: ", "ref: ", 1), named},
		"a key after a block scalar":      {with("      setup: |\n        true\n      ref: other\n"), named},
		"a double-quoted key":             {with("      \"ref\": other\n"), unread},
		"a single-quoted key":             {with("      'ref': other\n"), unread},
		"an escaped key":                  {with("      \"\\x72ef\": other\n"), unread},
		"a flow mapping":                  {strings.Replace(caller, "permissions: {}", "with: {ref: other}", 1), unread},
		"a flow mapping over two lines":   {with("      a: {b: \"x\n        y # \", ref: other}\n"), unread},
		"a mapping in a flow sequence":    {with("      a: [ref: other]\n"), unread},
		"an explicit key":                 {with("      ? ref\n      : other\n"), unread},
		"a tagged key":                    {with("      !!str ref: other\n"), unread},
		"an anchor":                       {with("      a: &a other\n"), unread},
		"an alias":                        {with("      a: *a\n"), unread},
		"a merge key":                     {with("      <<: other\n"), unread},
		"an expression as a key":          {with("      ${{ insert }}: other\n"), unread},
		"a quoted value over two lines":   {with("      a: \"b\n        ref: other\"\n"), unread},
		"a value over two lines":          {with("      a: b\n        c\n"), unread},
		"a carriage return":               {with("      a: b\r      ref: other\n"), unread},
		"a Unicode line break":            {with("      a: b\u2028      ref: other\n"), unread},
		"a tab":                           {with("      a:\tb\n"), unread},
		"bytes that are not UTF-8":        {with("      a: \xff\n"), unread},
		"a second document":               {caller + "---\n" + caller, unread},
		"an indented block scalar header": {with("      a: |2\n          b\n"), unread},
		"a space before the colon":        {with("      ref : other\n"), unread},
		"a key after a scalar in a list":  {with("      a:\n        - b: |\n            c\n          ref: other\n"), named},
		"inputs given as an expression":   {strings.Replace(caller, "    with:\n", "    with: ${{ fromJSON(vars.INPUTS) }}\n    env:\n", 1), unlisted},
		"inputs given as a script":        {strings.Replace(caller, "    with:\n", "    with: |\n      ${{ fromJSON(vars.INPUTS) }}\n    env:\n", 1), unlisted},
		"inputs given on the last line":   {caller + "    with: ${{ fromJSON(vars.INPUTS) }}\n", unlisted},
		"no YAML at all":                  {"nothing\n", unread},
		"an empty file":                   {"", "ci.yml calls no reusable workflow"},
		"no call of a reusable workflow":  {"on: push\njobs:\n  a:\n    runs-on: x\n", "ci.yml calls no reusable workflow"},
		"another project's reusable workflow": {strings.Replace(caller, "acme/kit/.github/workflows/ci-go.yml@", "acme/other/.github/workflows/ci-go.yml@", 1),
			"ci.yml calls acme/other/.github/workflows/ci-go.yml@v0.140.0"},
		"a workflow whose name starts as the template's": {strings.Replace(caller, "ci-go.yml@", "ci-go.yml.other@", 1), "ci.yml calls acme/kit/.github/workflows/ci-go.yml.other@v0.140.0"},
		"a local reusable workflow the commit does not hold": {strings.Replace(caller, "acme/kit/.github/workflows/ci-go.yml@v0.140.0", "./.github/workflows/gone.yml", 1),
			"ci.yml calls ./.github/workflows/gone.yml"},
	} {
		t.Run(name, func(t *testing.T) {
			if out, exit := ownCommit(t, map[string]string{"ci.yml": c.content}); exit != 1 || !strings.Contains(out, c.want) {
				t.Errorf("exit = %d; want 1 saying %q\n%s", exit, c.want, out)
			}
		})
	}
}

func TestOwnCommit_ReadsEveryOtherWorkflowFileOfTheCommit(t *testing.T) {
	for name, c := range map[string]struct{ file, content, want string }{
		"another file calling the template at another commit": {"release.yaml",
			strings.Replace(caller, "    with:\n", "    with:\n      ref: other\n", 1), "release.yaml names another commit or repository"},
		"another file that cannot be read": {"odd.yml", "\"on\": push\n", "odd.yml cannot be read"},
	} {
		t.Run(name, func(t *testing.T) {
			if out, exit := ownCommit(t, map[string]string{"ci.yml": caller, c.file: c.content}); exit != 1 || !strings.Contains(out, c.want) {
				t.Errorf("exit = %d; want 1 saying %q\n%s", exit, c.want, out)
			}
		})
	}
}

func TestOwnCommit_RefusesAMissingAndALinkedWorkflowFile(t *testing.T) {
	if out, exit := ownCommit(t, map[string]string{"other.yml": caller}); exit != 1 || !strings.Contains(out, "holds no ci.yml") {
		t.Errorf("without ci.yml: exit = %d; want 1 naming it\n%s", exit, out)
	}
	target := filepath.Join(t.TempDir(), "target.yml")
	if err := os.WriteFile(target, []byte(caller), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.Symlink(target, filepath.Join(dir, "ci.yml")); err != nil {
		t.Fatal(err)
	}
	wantUnproven(t, "ci.yml is no regular file", func(p *publication) { p.flags["files"] = dir })
}
