// The reasons the guard counts are the reasons the kit's docs list.
package guard

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestReasons_TheCodeAndTheDocsTableListTheSameReasons(t *testing.T) {
	want := []string{"account_unmapped", "address_refused", "hello_refused", "hello_timeout", "host_not_reached", "no_host_port", "no_set",
		"no_token", "not_connect", "onward_proxy", "request_unreadable", "stale_set", "token_refused", "tunnel_host_unknown"}
	listed := func(path, pattern, from string) []string {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		_, text, _ := strings.Cut(string(raw), from)
		text, _, _ = strings.Cut(text, "\n\n")
		var names []string
		for _, match := range regexp.MustCompile(pattern).FindAllStringSubmatch(text, -1) {
			names = append(names, match[1])
		}
		slices.Sort(names)
		return names
	}

	code := listed("refusals.go", `(?m)^\treason\w+\s+= "([a-z_]+)"$`, "const (")
	docs := listed("../../../../docs/helpers.md", "(?m)^\\| `([a-z_]+)` \\|", "| Reason | The guard refused the tunnel because |")
	if !slices.Equal(code, want) || !slices.Equal(docs, want) {
		t.Fatalf("the code counts the reasons %v and the docs table lists %v; want both %v", code, docs, want)
	}
}
