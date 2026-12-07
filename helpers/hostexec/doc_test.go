package hostexec_test

import (
	"go/ast"
	"go/doc"
	"go/parser"
	"go/token"
	"path/filepath"
	"strings"
	"testing"
)

// RunOutput sends the script exactly as Run does, so a reader who finds it without Run's doc must not miss the CloudTrail constraint.
func TestRunOutputDocCarriesTheSameCloudTrailConstraintAsRun(t *testing.T) {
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
			t.Fatalf("parsing the hostexec sources: %v", err)
		}
		files = append(files, f)
	}
	pkg, err := doc.NewFromFiles(fset, files, "hostexec", doc.AllDecls)
	if err != nil || pkg.Name != "hostexec" {
		t.Fatalf("parsing the hostexec sources: %v", err)
	}

	var runOutput *doc.Func
	for _, fn := range pkg.Funcs {
		if fn.Name == "RunOutput" {
			runOutput = fn
		}
	}

	if runOutput == nil || !strings.Contains(runOutput.Doc, "CloudTrail") {
		t.Errorf("RunOutput doc = %+v, want an exported RunOutput whose doc names CloudTrail, since it shares sendSSMCommand with Run", runOutput)
	}
}
