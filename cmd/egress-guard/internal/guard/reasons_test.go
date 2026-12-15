// A fresh guard serves each reason it counts at zero, and the kit's docs list the same reasons.
package guard

import (
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestReasons_AFreshGuardServesAtZeroEachReasonTheDocsTableLists(t *testing.T) {
	g, err := New(Options{Log: io.Discard, MaxSetAge: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	families, err := g.registry.Gather()
	if err != nil {
		t.Fatal(err)
	}
	served := map[string]float64{}
	for _, family := range families {
		for _, metric := range family.GetMetric() {
			for _, label := range metric.GetLabel() {
				served[label.GetValue()] = metric.GetCounter().GetValue()
			}
		}
	}

	docs, err := os.ReadFile("../../../../docs/helpers.md")
	if err != nil {
		t.Fatal(err)
	}
	_, table, _ := strings.Cut(string(docs), "| Reason | The guard refused the tunnel because |")
	table, _, _ = strings.Cut(table, "\n\n")
	listed := map[string]float64{}
	for _, row := range regexp.MustCompile("(?m)^\\| `([a-z_]+)` \\|").FindAllStringSubmatch(table, -1) {
		listed[row[1]] = 0
	}
	if len(listed) == 0 || fmt.Sprint(served) != fmt.Sprint(listed) {
		t.Fatalf("a fresh guard serves the reasons %v and the docs table lists %v; want the same reasons, each at zero", served, listed)
	}
}
