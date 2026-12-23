package ghapi_test

// ReadFolder reads what main holds under one path, and Folder compares it with the files a block wants there.

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

var (
	mainRef     = get(gitops + "/git/ref/heads/main")
	mainCommit  = get(gitops + "/git/commits/" + shaRev1)
	mainListing = get(gitops + "/git/trees/" + shaBaseTree + "?recursive=1")
	folderReads = []string{mainRef, mainCommit, mainListing}
)

func entry(path, mode, kind, sha string, size int) string {
	return fmt.Sprintf(`{"path":%q,"mode":%q,"type":%q,"sha":%q,"size":%d}`, path, mode, kind, sha, size)
}

func plain(path, content string) string {
	return entry(path, "100644", "blob", blobSHA(content), len(content))
}

func holding(entries ...string) map[string][]reply {
	return map[string][]reply{
		mainRef:     {{body: `{"object":{"sha":"` + shaRev1 + `"}}`}},
		mainCommit:  {{body: `{"tree":{"sha":"` + shaBaseTree + `"}}`}},
		mainListing: {{body: `{"truncated":false,"tree":[` + strings.Join(entries, ",") + `]}`}},
	}
}

func folderAt(t *testing.T, path string, entries ...string) ghapi.Folder {
	t.Helper()
	on, err := serve(t, &fakeGitHub{routes: holding(entries...)}).ReadFolder(context.Background(), revRepo, path)
	if err != nil {
		t.Fatalf("ReadFolder(%q) = %v", path, err)
	}
	return on
}

func TestFolder_ComparesWhatMainHoldsWithTheWantedFiles(t *testing.T) {
	on := folderAt(t, "shop/ui", entry("shop/ui", "040000", "tree", shaBaseTree, 0), entry("shop/ui/parts", "040000", "tree", shaBaseTree, 0),
		plain("shop/ui/same.css", "same"), plain("shop/ui/old.css", "old"), plain("shop/ui/parts/extra.css", "extra"),
		plain("shop/ui-kit/other.css", "other"), plain("shop/ui.css", "beside the folder"))
	wanted := map[string]string{"same.css": "same", "old.css": "new", "parts/added.css": "added"}

	if on.Head != shaRev1 || on.BlockedBy != "" {
		t.Errorf("the folder stands at %q, blocked by %q; want %s and nothing", on.Head, on.BlockedBy, shaRev1)
	}
	if got, want := on.Paths(), []string{"old.css", "parts/extra.css", "same.css"}; !slices.Equal(got, want) {
		t.Errorf("Paths = %q; want %q, sorted, with no directory and nothing outside the folder", got, want)
	}
	if got, want := on.Differing(wanted), map[string]string{"old.css": "new", "parts/added.css": "added"}; !maps.Equal(got, want) {
		t.Errorf("Differing = %q; want %q", got, want)
	}
	if got, want := on.Beside(wanted), []string{"parts/extra.css"}; !slices.Equal(got, want) {
		t.Errorf("Beside = %q; want %q", got, want)
	}
	if !on.Holds("old.css") || on.Holds("parts") || on.Holds("parts/added.css") {
		t.Error("Holds must say yes for a file main holds and no for a directory or a file it lacks")
	}
}

func TestFolder_NamesWhatIsNotSureToBeReplaced(t *testing.T) {
	const mebibyte = 1048576
	on := folderAt(t, "ui", entry("ui/link", "120000", "blob", blobSHA("same.css"), 8), entry("ui/module", "160000", "commit", shaRev2, 0),
		entry("ui/large", "100644", "blob", shaBase, mebibyte+1), entry("ui/limit", "100644", "blob", shaBase, mebibyte), entry("ui/script", "100755", "blob", blobSHA("run"), 3))

	for path, want := range map[string]bool{"link": false, "module": false, "large": false, "limit": true, "script": true, "absent": false} {
		if got := on.Replaceable(path); got != want {
			t.Errorf("Replaceable(%q) = %t; want %t", path, got, want)
		}
	}
	if on.Carries("link", "same.css") {
		t.Error("a link counts as a file holding the path it points to; want it to differ from any content")
	}
}

func TestReadFolder_NamesWhatLiesWhereTheFolderWould(t *testing.T) {
	for name, tc := range map[string]struct{ entry, want string }{
		"a file at the folder's path": {plain("shop/ui", "a file"), "shop/ui"},
		"a link at its parent":        {entry("shop", "120000", "blob", shaBase, 4), "shop"},
		"a submodule at its parent":   {entry("shop", "160000", "commit", shaRev2, 0), "shop"},
		"a file with a longer name":   {plain("shop/ui.css", "a file"), ""},
		"a file with a shorter name":  {plain("shop/u", "a file"), ""},
	} {
		if on := folderAt(t, "shop/ui", tc.entry); on.BlockedBy != tc.want || len(on.Paths()) != 0 {
			t.Errorf("%s: blocked by %q holding %q; want %q and no file", name, on.BlockedBy, on.Paths(), tc.want)
		}
	}
}

func TestFolder_NamesWhatIsInTheWayOfAWantedFile(t *testing.T) {
	on := folderAt(t, "ui", plain("ui/parts", "a file"), plain("ui/icons/mine.svg", "mine"), plain("ui/same.css", "old"), plain("ui/part", "a file"), plain("ui/icons-old/a.svg", "a"))
	wanted := map[string]string{"parts/a.css": "a", "parts/b.css": "b", "icons": "a file", "same.css": "new"}
	if got, want := on.InTheWay(wanted), []string{"icons/mine.svg", "parts"}; !slices.Equal(got, want) {
		t.Errorf("InTheWay = %q; want %q, a file where a wanted directory goes and what lies in a directory where a wanted file goes", got, want)
	}
}

func TestReadFolder_IsEmptyWhileTheRepositoryHasNoMain(t *testing.T) {
	f := &fakeGitHub{routes: map[string][]reply{mainRef: {notFound}}}

	on, err := serve(t, f).ReadFolder(context.Background(), revRepo, "ui")

	if err != nil || on.Head != "" || len(on.Differing(map[string]string{"a.css": "a"})) != 1 || !slices.Equal(f.keys(), []string{mainRef}) {
		t.Errorf("ReadFolder = head %q, %v after %q; want an empty folder after main's ref alone", on.Head, err, f.keys())
	}
}

func TestReadFolder_ListsACommitOnceInARequest(t *testing.T) {
	f := &fakeGitHub{routes: holding(plain("ui/a.css", "a"), plain("docs/b.md", "b"))}
	c, ctx := serve(t, f), reqcache.With(context.Background())

	for _, path := range []string{"ui", "docs"} {
		if on, err := c.ReadFolder(ctx, revRepo, path); err != nil || len(on.Paths()) != 1 {
			t.Errorf("ReadFolder(%q) holds %q, %v; want its one file", path, on.Paths(), err)
		}
	}

	if got, want := f.keys(), append(slices.Clone(folderReads), mainRef); !slices.Equal(got, want) {
		t.Errorf("requests = %q\nwant       %q, main's ref read each time and its listing once", got, want)
	}
}

func TestReadFolder_FailsRatherThanReadPartOfAFolder(t *testing.T) {
	read := func(path string) func(c *ghapi.Client) (any, error) {
		return func(c *ghapi.Client) (any, error) {
			_, err := c.ReadFolder(context.Background(), revRepo, path)
			return nil, err
		}
	}
	truncated := holding()
	truncated[mainListing] = []reply{{body: `{"truncated":true,"tree":[]}`}}
	runAPICases(t, []apiCase{
		{name: "a listing GitHub truncated", routes: truncated, call: read("ui"), err: errAny, errHas: "truncated", requests: folderReads},
		{name: "an empty path, before any request", call: read(""), err: errAny, errHas: "invalid repository path"},
	})
}

func TestFolder_ReadsAFileAtTheCommitItWasListedAt(t *testing.T) {
	content := get(gitops + "/contents/ui/a.css?ref=" + shaRev1)
	routes := holding(plain("ui/a.css", "body {}"), entry("ui/link", "120000", "blob", shaBase, 5))
	routes[content] = []reply{{body: `{"type":"file","encoding":"base64","content":"` + strings.TrimSpace(wrappedBase64("body {}")) + `"}`}, {http.StatusBadGateway, `{}`}, notFound}
	f := &fakeGitHub{routes: routes}
	on, err := serve(t, f).ReadFolder(context.Background(), revRepo, "ui")
	if err != nil {
		t.Fatal(err)
	}

	for _, read := range []struct{ path, text, fails string }{{"a.css", "body {}", ""}, {"absent.css", "", ""}, {"link", "", ""}, {"a.css", "", "returned 502"}, {"a.css", "", "404"}} {
		if text, err := on.Read(context.Background(), read.path); text != read.text || (err != nil) != (read.fails != "") || err != nil && !strings.Contains(err.Error(), read.fails) {
			t.Errorf("Read(%q) = %q, %v; want %q and an error naming %q", read.path, text, err, read.text, read.fails)
		}
	}
	if got, want := f.keys(), append(slices.Clone(folderReads), content, content, content); !slices.Equal(got, want) {
		t.Errorf("requests = %q\nwant       %q, none for a file the folder lacks or a link", got, want)
	}
}
