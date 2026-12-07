package credrefresh_test

import (
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var providerNames = []string{"aws", "azure", "gcp", "stackit"}

// A whole-word match, since a substring match would false-positive on "flaws" for "aws".
var providerNamePattern = regexp.MustCompile(`(?i)\b(` + strings.Join(providerNames, "|") + `)\b`)

func mentionsProviderName(text string) string {
	return strings.ToLower(providerNamePattern.FindString(text))
}

func TestMentionsProviderName_MatchesWholeWordsOnlyNotSubstrings(t *testing.T) {
	cases := map[string]bool{
		"credrefresh is provider-agnostic":                false,
		"this generalises cloudid's aws-specific renewal": true,
		"AWS S3 credentials":                              true,
		"a design that flaws under load":                  false,
		"draws a diagram of the reconcile loop":           false,
		"the jaws of a dead credential":                   false,
	}
	for text, want := range cases {
		if got := mentionsProviderName(text) != ""; got != want {
			t.Errorf("mentionsProviderName(%q) matched = %v, want %v", text, got, want)
		}
	}
}

func TestPackageMakesNoProviderSpecificClaim(t *testing.T) {
	fset := token.NewFileSet()
	names, _ := filepath.Glob("*.go") // a fixed pattern, so Glob returns no error
	var files []*ast.File
	for _, name := range names {
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parsing credrefresh sources: %v", err)
		}
		files = append(files, f)
	}
	docPkg, err := doc.NewFromFiles(fset, files, "credrefresh", doc.AllDecls) // a _test.go file is read only for its examples
	if err != nil || docPkg.Name != "credrefresh" {
		t.Fatalf(`no "credrefresh" package found among the non-test .go files in this directory (err %v)`, err)
	}

	check := func(where, text string) {
		if name := mentionsProviderName(text); name != "" {
			t.Errorf("%s names a cloud provider (%q) — credrefresh is the provider-agnostic half split out of cloudid and must make no provider-specific claim", where, name)
		}
	}

	check("the package doc comment", docPkg.Doc)

	funcs := docPkg.Funcs
	for _, ty := range docPkg.Types {
		check("exported type "+ty.Name, ty.Name)
		funcs = slices.Concat(funcs, ty.Funcs, ty.Methods)
	}
	for _, fn := range funcs {
		check("exported func or method "+fn.Name, fn.Name)
	}
	for _, v := range slices.Concat(docPkg.Consts, docPkg.Vars) {
		for _, name := range v.Names {
			check("exported const or var "+name, name)
		}
	}
}
