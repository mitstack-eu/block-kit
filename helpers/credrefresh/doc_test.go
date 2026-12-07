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

func mentionsProviderName(text string) (name string, found bool) {
	m := providerNamePattern.FindString(text)
	return strings.ToLower(m), m != ""
}

func TestMentionsProviderName_MatchesWholeWordsOnlyNotSubstrings(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"credrefresh is provider-agnostic", false},
		{"this generalises cloudid's aws-specific renewal", true},
		{"AWS S3 credentials", true},
		{"a design that flaws under load", false},
		{"draws a diagram of the reconcile loop", false},
		{"the jaws of a dead credential", false},
	}
	for _, c := range cases {
		if _, got := mentionsProviderName(c.text); got != c.want {
			t.Errorf("mentionsProviderName(%q) matched = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestPackageMakesNoProviderSpecificClaim(t *testing.T) {
	fset := token.NewFileSet()
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.ParseComments)
		if err != nil {
			t.Fatalf("parsing credrefresh sources: %v", err)
		}
		files = append(files, f)
	}
	docPkg, err := doc.NewFromFiles(fset, files, "credrefresh", doc.AllDecls)
	if err != nil || docPkg.Name != "credrefresh" {
		t.Fatalf(`no "credrefresh" package found among the non-test .go files in this directory (err %v)`, err)
	}

	check := func(where, text string) {
		if name, found := mentionsProviderName(text); found {
			t.Errorf("%s names a cloud provider (%q) — credrefresh is the provider-agnostic half split out of cloudid and must make no provider-specific claim", where, name)
		}
	}

	check("the package doc comment", docPkg.Doc)

	for _, fn := range docPkg.Funcs {
		check("exported func "+fn.Name, fn.Name)
	}
	for _, ty := range docPkg.Types {
		check("exported type "+ty.Name, ty.Name)
		for _, fn := range slices.Concat(ty.Funcs, ty.Methods) {
			check("exported func or method "+fn.Name, fn.Name)
		}
	}
	for _, v := range slices.Concat(docPkg.Consts, docPkg.Vars) {
		for _, name := range v.Names {
			check("exported const or var "+name, name)
		}
	}
}
