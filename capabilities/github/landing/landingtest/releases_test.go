package landingtest_test

// The fake holds a repository's releases, their files and its Actions access the way GitHub answers them.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
)

func TestFake_ListsReleasesNewestFirstWithTheirFiles(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n"})
	f.Publish(landingtest.Release{Tag: "v0.1.0", Assets: map[string][]byte{"b.tgz": []byte("bb"), "a.tgz": []byte("a")}})
	f.Publish(landingtest.Release{Tag: "v0.2.0-rc.1", Prerelease: true})
	f.Publish(landingtest.Release{Tag: "v0.2.0", Draft: true})

	newest, err := client(f).Releases(context.Background(), repo, 1)
	if err != nil || len(newest) != 1 || newest[0].TagName != "v0.2.0" || !newest[0].Draft {
		t.Fatalf("Releases(1) = %+v, %v; want the draft v0.2.0 alone, the page per_page asks for", newest, err)
	}
	all, err := client(f).Releases(context.Background(), repo, 10)
	tags := []string{}
	for _, r := range all {
		tags = append(tags, r.TagName)
	}
	if want := []string{"v0.2.0", "v0.2.0-rc.1", "v0.1.0"}; err != nil || !slices.Equal(tags, want) || !all[1].Prerelease {
		t.Fatalf("Releases(10) = %v, %v; want %v, newest published first, with the prerelease marked", tags, err, want)
	}
	files := all[2].Assets
	if len(files) != 2 || files[0].Name != "a.tgz" || files[0].Size != 1 || files[1].Name != "b.tgz" || files[1].Size != 2 || files[0].ID == files[1].ID {
		t.Errorf("v0.1.0 lists files %+v; want a.tgz of 1 byte and b.tgz of 2, each with its own ID", files)
	}
}

func TestFake_ServesAReleaseFilesBytesAndAnswers404ForAnUnknownOne(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n"})
	f.Publish(landingtest.Release{Tag: "v1.0.0", Assets: map[string][]byte{"pkg.tgz": []byte("packed")}})
	listed, err := client(f).Releases(context.Background(), repo, 1)
	if err != nil || len(listed) != 1 || len(listed[0].Assets) != 1 {
		t.Fatalf("Releases = %+v, %v; want v1.0.0 with its one file", listed, err)
	}

	data, err := client(f).ReadReleaseAsset(context.Background(), repo, listed[0].Assets[0].ID, 1<<10)
	if err != nil || string(data) != "packed" {
		t.Errorf("ReadReleaseAsset = %q, %v; want the bytes uploaded", data, err)
	}
	if _, err := client(f).ReadReleaseAsset(context.Background(), repo, listed[0].Assets[0].ID+1000, 1<<10); !errors.Is(err, ghapi.ErrAssetNotFound) {
		t.Errorf("ReadReleaseAsset of an unknown ID = %v; want ErrAssetNotFound", err)
	}
}

func TestFake_ResolvesATagToTheCommitMainHeldWhenItWasPublished(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"check.yml": "at the tag\n"})
	tagged := f.Head()
	f.Publish(landingtest.Release{Tag: "v1.0.0"})
	f.Seed(map[string]string{"check.yml": "after the tag\n"})
	c := client(f)

	var commit struct {
		SHA string `json:"sha"`
	}
	if err := c.ReadJSON(context.Background(), "/repos/"+repo+"/commits/v1.0.0", 1<<16, &commit); err != nil || commit.SHA != tagged {
		t.Fatalf("GET commits/v1.0.0 = %q, %v; want %q, the commit main held at the release", commit.SHA, err, tagged)
	}
	content, found, err := c.ReadFileAt(context.Background(), repo, commit.SHA, "check.yml")
	if err != nil || !found || string(content) != "at the tag\n" {
		t.Errorf("ReadFileAt(the tag's commit) = %q, %v, %v; want the file as the tag holds it", content, found, err)
	}
	if err := c.ReadJSON(context.Background(), "/repos/"+repo+"/commits/v9.9.9", 1<<16, &commit); err == nil || errors.Is(err, ghapi.ErrRepoNotFound) {
		t.Errorf("GET commits/v9.9.9 = %v; want the 422 GitHub answers for a ref naming no commit", err)
	}
}

func TestFake_AnswerNextAnswersOneRequestAndThenServesAsBefore(t *testing.T) {
	f := landingtest.New(t, repo)
	f.AnswerNext(http.MethodGet, "/repos/"+repo, http.StatusNotFound)
	c := client(f)

	_, lost := c.ReadRepository(context.Background(), repo)
	_, back := c.ReadRepository(context.Background(), repo)

	if !errors.Is(lost, ghapi.ErrRepoNotFound) || back != nil {
		t.Errorf("the two reads answered %v, then %v; want ErrRepoNotFound once, then the repository again", lost, back)
	}
}

func TestFake_HoldsTheActionsAccessLevelASetChanges(t *testing.T) {
	f := landingtest.New(t, repo)
	c := client(f)
	if level, err := c.ActionsAccess(context.Background(), repo); err != nil || level != "none" {
		t.Fatalf("ActionsAccess of a new repository = %q, %v; want none, GitHub's level for a private one", level, err)
	}
	f.AllowActionsFrom("user")
	if level, err := c.ActionsAccess(context.Background(), repo); err != nil || level != "user" {
		t.Fatalf("ActionsAccess after AllowActionsFrom(user) = %q, %v", level, err)
	}

	err := c.SetActionsAccess(context.Background(), repo, "organization")

	if err != nil || f.ActionsAccess() != "organization" || len(f.Writes()) != 1 {
		t.Errorf("SetActionsAccess = %v, leaving %q after writes %v; want organization set by one PUT", err, f.ActionsAccess(), f.Writes())
	}
}

func TestFake_UnpublishRemovesTheReleaseAndItsFilesButKeepsItsTag(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n"})
	tagged := f.Head()
	f.Publish(landingtest.Release{Tag: "v1.0.0", Assets: map[string][]byte{"pkg.tgz": []byte("packed")}})
	f.Publish(landingtest.Release{Tag: "v1.1.0"})
	c := client(f)
	listed, err := c.Releases(context.Background(), repo, 10)
	if err != nil || len(listed) != 2 {
		t.Fatalf("Releases = %+v, %v; want both releases", listed, err)
	}

	f.Unpublish("v1.0.0")

	left, err := c.Releases(context.Background(), repo, 10)
	if err != nil || len(left) != 1 || left[0].TagName != "v1.1.0" {
		t.Errorf("Releases after Unpublish(v1.0.0) = %+v, %v; want v1.1.0 alone", left, err)
	}
	if _, err := c.ReadReleaseAsset(context.Background(), repo, listed[1].Assets[0].ID, 1<<10); !errors.Is(err, ghapi.ErrAssetNotFound) {
		t.Errorf("ReadReleaseAsset of the removed release's file = %v; want ErrAssetNotFound", err)
	}
	var commit struct {
		SHA string `json:"sha"`
	}
	if err := c.ReadJSON(context.Background(), "/repos/"+repo+"/commits/v1.0.0", 1<<16, &commit); err != nil || commit.SHA != tagged {
		t.Errorf("GET commits/v1.0.0 after Unpublish = %q, %v; want %q, since deleting a release leaves its tag", commit.SHA, err, tagged)
	}
}

func TestFake_AnswersACommitWithItsParentAndTheFilesItTouched(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n", "old.txt": "gone soon\n"})
	root := f.Head()
	f.Seed(map[string]string{"README.md": "two\n", "new.txt": "added\n"})
	f.Remove("old.txt")
	c := client(f)

	parent, paths, err := c.CommitParentAndPaths(context.Background(), repo, root)
	if err != nil || parent != "" || !slices.Equal(paths, []string{"README.md", "old.txt"}) {
		t.Errorf("CommitParentAndPaths(root) = %q, %v, %v; want no parent and every file the root added", parent, paths, err)
	}
	parent, paths, err = c.CommitParentAndPaths(context.Background(), repo, f.Head())
	if err != nil || parent == "" || parent == root || !slices.Equal(paths, []string{"old.txt"}) {
		t.Errorf("CommitParentAndPaths(head) = %q, %v, %v; want the commit before the removal and old.txt alone", parent, paths, err)
	}
}

func TestFake_ListsAtMost100ReleasesInAPageAsGitHubDoes(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n"})
	for i := range 101 {
		f.Publish(landingtest.Release{Tag: fmt.Sprintf("v0.0.%d", i)})
	}

	var page []ghapi.Release
	err := client(f).ReadJSON(context.Background(), "/repos/"+repo+"/releases?per_page=150", 1<<20, &page)

	if err != nil || len(page) != 100 {
		t.Errorf("GET releases?per_page=150 = %d releases, %v; want 100, GitHub's largest page", len(page), err)
	}
}

func TestFake_KeepsTheFilesAReleaseWasPublishedWith(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n"})
	files := map[string][]byte{"a.tgz": []byte("a")}
	f.Publish(landingtest.Release{Tag: "v1.0.0", Assets: files})

	files["b.tgz"] = []byte("b")

	listed, err := client(f).Releases(context.Background(), repo, 1)
	if err != nil || len(listed) != 1 || len(listed[0].Assets) != 1 || listed[0].Assets[0].Name != "a.tgz" {
		t.Errorf("Releases after the caller's map changed = %+v, %v; want a.tgz alone, as published", listed, err)
	}
}

func TestFake_ListsTheDefaultPageForAPerPageBelowOne(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "one\n"})
	f.Publish(landingtest.Release{Tag: "v1.0.0"})

	for _, perPage := range []string{"0", "-1"} {
		var listed []struct {
			TagName string `json:"tag_name"`
		}
		err := client(f).ReadJSON(context.Background(), "/repos/"+repo+"/releases?per_page="+perPage, 1<<16, &listed)
		if err != nil || len(listed) != 1 {
			t.Errorf("GET releases?per_page=%s = %+v, %v; want v1.0.0 on the default page", perPage, listed, err)
		}
	}
}
