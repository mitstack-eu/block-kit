package hostexec_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"strings"
	"testing"
)

// RunOutput sends the script exactly as Run does, so a reader who finds it without Run's doc must not miss the CloudTrail constraint.
func TestRunOutputDocCarriesTheSameCloudTrailConstraintAsRun(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "hostexec.go", nil, parser.ParseComments)
	if err != nil {
		t.Fatalf("parsing hostexec.go: %v", err)
	}
	var doc string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && fn.Recv == nil && fn.Name.Name == "RunOutput" {
			doc = fn.Doc.Text()
		}
	}
	if !strings.Contains(doc, "CloudTrail") {
		t.Errorf("the doc of RunOutput in hostexec.go is %q, want it to name CloudTrail, since RunOutput shares sendSSMCommand with Run", doc)
	}
}
