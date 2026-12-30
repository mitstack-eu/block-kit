package gitops_test

// A request compares a repository's files by the git blob SHAs one listing of a commit names, and reads a file's content only where the listing cannot answer.

import (
	"bytes"
	"context"
	"fmt"
	"log"
	"maps"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops/gitopstest"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
)

func part(i int) gitops.Object {
	return gitops.Object{Kind: "ConfigMap", Namespace: "app-home", Name: fmt.Sprintf("part-%02d", i)}
}

// parts is n manifests at tag, each declaring one object.
func parts(n int, tag string) map[string][]byte {
	files := map[string][]byte{}
	for i := range n {
		o := part(i)
		files[fmt.Sprintf("%s.json", o.Name)] = fmt.Appendf(nil, `{"apiVersion":"v1","kind":%q,"metadata":{"name":%q,"namespace":%q,"annotations":{"image":%q}}}`+"\n", o.Kind, o.Name, o.Namespace, tag)
	}
	return files
}

// healthyParts is a longHome whose own commit set or added n parts, and whose Application runs each of them Healthy at the last of later commits of another block.
func healthyParts(t *testing.T, n int, deployed map[string][]byte, later int) (longHome, gitops.Deployment) {
	t.Helper()
	h, files := newLongHome(t), parts(n, "v2")
	if deployed != nil {
		landOn(t, h.github, h.own, deployed)
	}
	h.own = landOn(t, h.github, h.fake.head(), files)
	running := h.own
	if later > 0 {
		running = h.fake.landSiblings(later)
	}
	var objects []gitopstest.Object
	for i := range n {
		objects = append(objects, gitopstest.Healthy(part(i)))
	}
	h.report(running, objects...)
	h.notify(running, "Succeeded", "Healthy", "")
	d := h.deployment()
	d.Repository, d.Paths, d.Desired.ReadOnly = h.github, slices.Sorted(maps.Keys(files)), true
	return h, d
}

// healthCheck is one request that compares what head holds with files and then judges the deploy.
func healthCheck(t *testing.T, h longHome, d gitops.Deployment, files map[string][]byte) (gitops.Outcome, []string) {
	t.Helper()
	ctx, before := calllog.Counting(reqcache.With(context.Background())), h.fake.received()
	head, err := h.github.Head(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for got, err := range gitops.CompareFiles(ctx, h.github, head, files) {
		if err != nil || !got.Same {
			t.Errorf("CompareFiles of a file nobody changed = %+v, %v; want it the same", got, err)
		}
	}
	out, err := gitops.Check(ctx, d, h.own)
	if err != nil {
		t.Errorf("Check error = %v, want a verdict", err)
	}
	return out, h.fake.askedSince(before)
}

func TestAHealthCheckOfUnchangedFilesCostsAsManyRequestsForThreeFilesAsForTwentyFour(t *testing.T) {
	behind := []string{"commits", "compare", "ref", "trees", "trees"}
	for _, tc := range []struct {
		name  string
		first bool
		later int
		want  []string
	}{
		{"the first deploy at head", true, 0, []string{"commits", "ref", "trees"}},
		{"an image bump at head", false, 0, []string{"commits", "ref", "trees"}},
		{"another block's commit since", false, 1, behind},
		{"more commits of other blocks since than files", false, 40, behind},
		{"more commits of other blocks since than one page of a listing", false, 150, behind},
	} {
		for _, n := range []int{3, 24} {
			t.Run(fmt.Sprintf("%s, %d files", tc.name, n), func(t *testing.T) {
				deployed := parts(n, "v1")
				if tc.first {
					deployed = nil
				}
				h, d := healthyParts(t, n, deployed, tc.later)
				for _, round := range []string{"first", "second"} {
					out, asked := healthCheck(t, h, d, parts(n, "v2"))
					if out.Verdict != gitops.VerdictSucceeded || !slices.Equal(asked, tc.want) {
						t.Errorf("the %s check = %s, %q, asking %q; want %s asking %q", round, out.Verdict, out.Detail, asked, gitops.VerdictSucceeded, tc.want)
					}
				}
			})
		}
	}
}

func TestCheck_AtALaterRevisionJudgesAHealthCheckByContentAndADeployByHistory(t *testing.T) {
	change := map[string][]byte{"part-02.json": []byte("{}\n")}
	changed := func(t *testing.T, h longHome) (running, by string) {
		by = landOn(t, h.github, h.fake.head(), change)
		return h.fake.landSiblings(30), by
	}
	const notHeld, moved = "which does not hold the block's commit ", " after the block's own "
	for _, tc := range []struct {
		name string
		// running lands what follows the block's own commit and returns the revision Argo CD runs and the commit the detail names.
		running  func(t *testing.T, h longHome) (running, by string)
		settling bool
		listedAs map[string]map[string]string
		cut      bool
		failOn   string
		want     gitops.Verdict
		detail   string
		history  int
	}{
		{name: "a changed file is named with the commit that changed it", running: changed, want: gitops.VerdictPending, detail: moved, history: 2},
		{name: "a file gone since is named too", running: func(t *testing.T, h longHome) (string, string) {
			by := landOn(t, h.github, h.fake.head(), map[string][]byte{"part-02.json": nil})
			return h.fake.landSiblings(30), by
		}, want: gitops.VerdictPending, detail: moved, history: 2},
		{name: "a change put back leaves a health check nothing to read", running: func(t *testing.T, h longHome) (string, string) {
			changed(t, h)
			return landOn(t, h.github, h.fake.head(), parts(6, "v2")), ""
		}, want: gitops.VerdictSucceeded, detail: "each of the 6 objects"},
		{name: "a change put back keeps a deploy's verdict pending", running: func(t *testing.T, h longHome) (string, string) {
			changed(t, h)
			by := landOn(t, h.github, h.fake.head(), parts(6, "v2"))
			return by, by
		}, settling: true, want: gitops.VerdictPending, detail: moved, history: 5},
		{name: "a revision before the block's own commit", running: func(_ *testing.T, h longHome) (string, string) {
			h.fake.landSiblings(30)
			return h.fake.parentOf(h.own), ""
		}, want: gitops.VerdictPending, detail: notHeld},
		{name: "a link among the files is asked about alone", running: func(_ *testing.T, h longHome) (string, string) { return h.fake.landSiblings(30), "" },
			listedAs: map[string]map[string]string{"part-02.json": {"path": "part-02.json", "mode": "120000", "type": "blob", "sha": gitBlob("part-01.json")}},
			want:     gitops.VerdictSucceeded, detail: "each of the 6 objects", history: 1},
		{name: "listings GitHub cut settle no file", running: changed, cut: true, want: gitops.VerdictPending, detail: moved, history: 5},
		{name: "listings GitHub fails settle no file", running: changed, failOn: "git/trees/", want: gitops.VerdictPending, detail: moved, history: 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, d := healthyParts(t, 6, parts(6, "v1"), 0)
			d.Desired.ReadOnly = !tc.settling
			running, by := tc.running(t, h)
			var objects []gitopstest.Object
			for i := range 6 {
				objects = append(objects, gitopstest.Healthy(part(i)))
			}
			h.reports, h.notes = gitopstest.NewNodeReports(), gitopstest.NewNotifications()
			d.NodeReports, d.Notifications = h.reports, h.notes
			h.report(running, objects...)
			h.notify(running, "Succeeded", "Healthy", "")
			h.fake.listedAs, h.fake.truncated, h.fake.failOn = tc.listedAs, tc.cut, tc.failOn
			before := h.fake.received()

			out, err := gitops.Check(reqcache.With(context.Background()), d, h.own)

			if err != nil || out.Verdict != tc.want || !strings.Contains(out.Detail, tc.detail) || by != "" && !strings.Contains(out.Detail, "commit "+by+moved+h.own+" changed part-0") {
				t.Errorf("Check with Argo CD at %s = %+v, %v; want %s naming %q and commit %q", running, out, err, tc.want, tc.detail, by)
			}
			if asked := h.fake.askedSince(before); count(asked, "last") != tc.history {
				t.Errorf("Check asked %q; want the history of a file asked for %d times", asked, tc.history)
			}
		})
	}
}

func count(asked []string, kind string) int {
	return len(slices.DeleteFunc(slices.Clone(asked), func(k string) bool { return k != kind }))
}

func TestARequestThatWaitsWhileOthersCommitListsOneRevision(t *testing.T) {
	h, d := healthyParts(t, 4, nil, 0)
	d.Desired.ReadOnly = false
	ctx, before := reqcache.With(context.Background()), h.fake.received()
	for poll := range 4 {
		running := h.fake.landSiblings(1)
		h.reports = gitopstest.NewNodeReports()
		d.NodeReports = h.reports
		h.report(running, gitopstest.Healthy(part(0)))

		if out, err := gitops.Check(ctx, d, h.own); err != nil || out.Verdict != gitops.VerdictPending {
			t.Errorf("poll %d = %+v, %v; want %s", poll, out, err, gitops.VerdictPending)
		}
	}
	if asked := h.fake.askedSince(before); count(asked, "trees") != 1 {
		t.Errorf("four polls at four revisions asked %q; want one listing", asked)
	}
}

func TestCheck_NamesAnObjectItsCommitRemovedWithoutReadingTheFilesOfTheParent(t *testing.T) {
	h, d := healthyParts(t, 4, parts(4, "v2"), 0)
	h.own = landOn(t, h.github, h.fake.head(), map[string][]byte{"part-03.json": nil, "part-02.json": fmt.Appendf(nil, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"renamed","namespace":"app-home"}}`)})
	kept := parts(2, "v2")
	kept["part-02.json"], kept["part-03.json"] = []byte(h.fake.filesAt(h.own)["part-02.json"]), nil
	healthy := []gitopstest.Object{gitopstest.Healthy(part(0)), gitopstest.Healthy(part(1)), gitopstest.Healthy(gitops.Object{Kind: "Secret", Namespace: "app-home", Name: "renamed"})}
	h.notify(h.own, "Succeeded", "Healthy", "")
	for gone, want := range map[int]string{2: "ConfigMap app-home/part-02, which the commit removed", 3: "ConfigMap app-home/part-03, which the commit removed"} {
		h.reports = gitopstest.NewNodeReports()
		d.NodeReports = h.reports
		h.report(h.own, append(slices.Clone(healthy), gitopstest.Healthy(part(gone)))...)

		out, asked := healthCheck(t, h, d, kept)

		if out.Verdict != gitops.VerdictPending || !strings.Contains(out.Detail, want) || slices.Contains(asked, "contents") {
			t.Errorf("Check with object %d still applied = %s, %q, asking %q; want %s naming %q and no file read", gone, out.Verdict, out.Detail, asked, gitops.VerdictPending, want)
		}
	}
}

func TestCheck_NamesAnObjectItsCommitRemovedFromWhatALinkLeadsTo(t *testing.T) {
	declaring := func(objects ...int) []byte {
		var held []string
		for _, i := range objects {
			held = append(held, string(parts(i+1, "v1")[part(i).Name+".json"]))
		}
		return []byte("[" + strings.Join(held, ",") + "]")
	}
	for name, tc := range map[string]struct {
		before, change map[string][]byte
		kept           int
	}{
		"a link whose target the commit changed": {
			map[string][]byte{"app/b.json": []byte(linkTo("shared/b.json")), "shared/b.json": declaring(3, 9)}, map[string][]byte{"shared/b.json": declaring(3)}, 4},
		"a file in a linked directory whose target the commit changed": {
			map[string][]byte{"app": []byte(linkTo("shared")), "shared/b.json": declaring(3, 9)}, map[string][]byte{"shared/b.json": declaring(3)}, 4},
		"a linked directory the commit removed": {map[string][]byte{"app": []byte(linkTo("shared")), "shared/b.json": declaring(9)}, map[string][]byte{"app": nil}, 3},
		"a linked directory the commit replaced by files": {
			map[string][]byte{"app": []byte(linkTo("shared")), "shared/b.json": declaring(3, 9)}, map[string][]byte{"app": nil, "app/b.json": declaring(3)}, 4},
		"a link the commit removed": {map[string][]byte{"app/b.json": []byte(linkTo("shared/b.json")), "shared/b.json": declaring(9)}, map[string][]byte{"app/b.json": nil}, 3},
	} {
		t.Run(name, func(t *testing.T) {
			h := newLongHome(t)
			maps.Copy(tc.before, parts(3, "v1"))
			maps.Copy(tc.change, parts(3, "v2"))
			h.own = landOn(t, h.github, landOn(t, h.github, h.own, tc.before), tc.change)
			h.notify(h.own, "Succeeded", "Healthy", "")
			var applied []gitopstest.Object
			for i := range tc.kept {
				applied = append(applied, gitopstest.Healthy(part(i)))
			}
			for want, running := range map[string][]gitopstest.Object{
				string(gitops.VerdictPending):   append(slices.Clone(applied), gitopstest.Healthy(part(9))),
				string(gitops.VerdictSucceeded): applied,
			} {
				h.reports = gitopstest.NewNodeReports()
				h.report(h.own, running...)
				d := h.deployment()
				d.Repository, d.Paths, d.Desired.ReadOnly = h.github, []string{"app/b.json", "part-00.json", "part-01.json", "part-02.json"}, true

				out, err := gitops.Check(reqcache.With(context.Background()), d, h.own)

				if err != nil || string(out.Verdict) != want || want == string(gitops.VerdictPending) && !strings.Contains(out.Detail, "part-09, which the commit removed") {
					t.Errorf("Check with %d objects applied = %s, %q, %v; want %s", len(running), out.Verdict, out.Detail, err, want)
				}
			}
		})
	}
}

func TestCompareFiles_LogsWhyAListingFailedAndNeverTheToken(t *testing.T) {
	for name, tc := range map[string]struct {
		answerTree func(map[string]any)
		failOn     string
		want       string
	}{
		"an answer that does not decode": {answerTree: func(answer map[string]any) { answer["tree"] = "no list" }, want: "decode tree"},
		"a server error":                 {failOn: "git/trees/", want: "returned 500"},
	} {
		t.Run(name, func(t *testing.T) {
			var logged bytes.Buffer
			log.SetOutput(&logged)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })
			github, f := newGitHubRepo(t)
			files := parts(3, "v1")
			revision := landOn(t, github, "", files)
			f.answerTree, f.failOn = tc.answerTree, tc.failOn

			for got, err := range gitops.CompareFiles(context.Background(), github, revision, files) {
				if err != nil || !got.Same {
					t.Errorf("CompareFiles beside a failed listing = %+v, %v; want each file read and the same", got, err)
				}
			}

			lines := slices.DeleteFunc(strings.Split(logged.String(), "\n"), func(line string) bool { return !strings.Contains(line, tc.want) })
			if len(lines) != 1 || !strings.Contains(lines[0], revision) || !strings.Contains(lines[0], fakeRepo) {
				t.Errorf("the log says %q of the failed listing, want one line naming %q, the repository and %s", lines, tc.want, revision)
			}
			if strings.Contains(logged.String(), githubToken) {
				t.Error("the log carries the token")
			}
		})
	}
}

func TestCompareFiles(t *testing.T) {
	const path = "dir/a.yaml"
	content := []byte("a\n")
	unnamed := func(answer map[string]any) {
		answer["tree"] = slices.DeleteFunc(answer["tree"].([]map[string]string), func(e map[string]string) bool { return e["path"] == path })
	}
	entry := func(path, mode, kind, sha string) map[string]map[string]string {
		return map[string]map[string]string{"dir/a.yaml": {"path": path, "mode": mode, "type": kind, "sha": sha}}
	}
	crowd := map[string]map[string]string{}
	for i := range 20_000 {
		name := fmt.Sprintf("other/%d", i)
		crowd[name] = map[string]string{"path": name, "mode": "100644", "type": "blob", "sha": gitBlob("")}
	}
	same, differs := gitops.Compared{Path: path, Held: true, Same: true}, gitops.Compared{Path: path, Held: true}
	for _, tc := range []struct {
		name     string
		path     string
		content  []byte
		listedAs map[string]map[string]string
		cut      bool
		failOn   string
		answer   func(map[string]any)
		want     gitops.Compared
		reads    int
	}{
		{name: "a file held as given", path: path, content: content, want: same},
		{name: "a file held otherwise", path: path, content: []byte("b\n"), want: differs},
		{name: "a file not held", path: "gone.yaml", content: content, want: gitops.Compared{Path: "gone.yaml"}},
		{name: "a file neither held nor wanted", path: "gone.yaml", want: gitops.Compared{Path: "gone.yaml", Same: true}},
		{name: "a file held and not wanted", path: path, want: differs},
		{name: "an empty file is no absent one", path: "empty.yaml", content: []byte{}, want: gitops.Compared{Path: "empty.yaml", Held: true, Same: true}},
		{name: "an executable file", path: path, content: content, listedAs: entry(path, "100755", "blob", gitBlob("a\n")), want: same},
		{name: "a listing GitHub cut names nothing absent", path: path, content: content, cut: true, want: same, reads: 3},
		{name: "a listing that does not say whether GitHub cut it", path: path, content: content, answer: func(answer map[string]any) { unnamed(answer); delete(answer, "truncated") }, want: same, reads: 3},
		{name: "a listing with an entry of no path", path: path, content: content, answer: func(answer map[string]any) {
			unnamed(answer)
			answer["tree"] = append(answer["tree"].([]map[string]string), map[string]string{"mode": "100644", "type": "blob", "sha": gitBlob("a\n")})
		}, want: same, reads: 3},
		{name: "a listing of more entries than a request keeps", path: path, content: content, listedAs: crowd, want: same, reads: 3},
		{name: "a listing GitHub fails", path: path, content: content, failOn: "git/trees/", want: same, reads: 3},
		{name: "a link, whose SHA is that of its target's name", path: path, content: []byte("b.yaml"), listedAs: entry(path, "120000", "blob", gitBlob("b.yaml")), want: differs, reads: 1},
		{name: "a file behind a linked directory", path: path, content: content, listedAs: entry("dir", "120000", "blob", gitBlob("elsewhere")), want: same, reads: 1},
		{name: "a file within a submodule", path: path, content: content, listedAs: entry("dir", "160000", "commit", gitBlob("")), want: same, reads: 1},
		{name: "a SHA-256 repository", path: path, content: content, listedAs: entry(path, "100644", "blob", gitBlob("a\n")+gitBlob("a\n")[:24]), want: same, reads: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			github, f := newGitHubRepo(t)
			held := map[string][]byte{path: content, "empty.yaml": {}, "x.yaml": []byte("x\n"), "y.yaml": []byte("y\n")}
			memory := gitopstest.NewRepository()
			for _, repo := range []gitops.Repository{github, memory} {
				revision, before := landOn(t, repo, "", held), f.received()
				f.listedAs, f.truncated, f.failOn, f.answerTree = tc.listedAs, tc.cut, tc.failOn, tc.answer
				files := map[string][]byte{tc.path: tc.content, "x.yaml": []byte("x\n"), "y.yaml": []byte("y\n")}
				var paths []string
				for got, err := range gitops.CompareFiles(context.Background(), repo, revision, files) {
					paths = append(paths, got.Path)
					if want := (gitops.Compared{Path: got.Path, Held: true, Same: true}); err != nil || got != tc.want && got != want || got.Path == tc.path && got != tc.want {
						t.Errorf("CompareFiles over %T = %+v, %v; want %+v", repo, got, err, tc.want)
					}
				}
				reads := len(slices.DeleteFunc(f.askedSince(before), func(kind string) bool { return kind != "contents" }))
				if !slices.Equal(paths, slices.Sorted(maps.Keys(files))) || repo == gitops.Repository(github) && reads != tc.reads {
					t.Errorf("CompareFiles over %T yielded %q after %d file reads; want each path in order after %d", repo, paths, reads, tc.reads)
				}
			}
		})
	}
}

func TestCompareFiles_AnEmptyRepositoryHoldsNothingAndIsNotAsked(t *testing.T) {
	github, f := newGitHubRepo(t)
	for got, err := range gitops.CompareFiles(context.Background(), github, "", parts(3, "v1")) {
		if err != nil || got.Held || got.Same {
			t.Errorf("CompareFiles in an empty repository = %+v, %v; want nothing held", got, err)
		}
	}
	if f.received() != 0 {
		t.Errorf("CompareFiles in an empty repository made %d requests, want none", f.received())
	}
}

func TestARequestGitHubRefusesGetsNothingAnotherRequestRead(t *testing.T) {
	const stranger = "ghs_tokenOfAnotherOrganisation0123"
	owner, f := newGitHubRepo(t)
	files := parts(5, "v1")
	revision := landOn(t, owner, "", files)
	f.stranger = stranger
	other := &gitops.GitHubRepository{Client: ghapi.NewClient(owner.Client.Base, stranger, http.DefaultClient), Repo: owner.Repo}
	paths := slices.Sorted(maps.Keys(files))
	read := func(repo gitops.Repository) (held, refused int) {
		ctx := reqcache.With(context.Background())
		for got, err := range gitops.CompareFiles(ctx, repo, revision, files) {
			if err != nil && got == (gitops.Compared{Path: got.Path}) {
				refused++
			}
		}
		for got, err := range gitops.ReadFiles(ctx, repo, revision, paths) {
			if err != nil && got.Content == nil && !got.Held {
				refused++
			} else if err == nil && string(got.Content) == string(files[got.Path]) {
				held++
			}
		}
		return held, refused
	}
	var requests sync.WaitGroup
	for range 8 {
		requests.Go(func() {
			if held, refused := read(owner); held != 5 || refused != 0 {
				t.Errorf("the owner's request got %d files and %d refusals, want 5 and none", held, refused)
			}
		})
		requests.Go(func() {
			if held, refused := read(other); held != 0 || refused != 10 {
				t.Errorf("a request GitHub refuses got %d files and %d refusals, want none and 10", held, refused)
			}
		})
	}
	requests.Wait()
}

func TestCallersWithinOneRequestShareOneListing(t *testing.T) {
	github, f := newGitHubRepo(t)
	files := parts(9, "v1")
	revision := landOn(t, github, "", files)
	ctx, before := reqcache.With(context.Background()), f.received()
	var callers sync.WaitGroup
	for range 8 {
		callers.Go(func() {
			for got, err := range gitops.CompareFiles(ctx, github, revision, files) {
				if err != nil || !got.Same {
					t.Errorf("CompareFiles beside other callers = %+v, %v; want the same", got, err)
				}
			}
		})
	}
	callers.Wait()
	for got, err := range gitops.CompareFiles(ctx, github, revision, map[string][]byte{"part-00.json": []byte("{}\n")}) {
		if err != nil || got.Same {
			t.Errorf("CompareFiles of one changed file after the listing = %+v, %v; want it to differ", got, err)
		}
	}
	if asked := f.askedSince(before); !slices.Equal(asked, []string{"trees"}) {
		t.Errorf("eight callers and a ninth of one file asked GitHub %q, want one listing", asked)
	}
}

func TestReadFiles_AFileTheListingNamesButGitHubDoesNotAnswerIsAnError(t *testing.T) {
	github, f := newGitHubRepo(t)
	revision := landOn(t, github, "", parts(3, "v1"))
	f.listedAs = map[string]map[string]string{"ghost.json": {"path": "ghost.json", "mode": "100644", "type": "blob", "sha": gitBlob("ghost")}}
	for got, err := range gitops.ReadFiles(context.Background(), github, revision, []string{"ghost.json", "part-00.json", "part-01.json"}) {
		if got.Path == "ghost.json" && (err == nil || got.Held) {
			t.Errorf("ReadFiles of a listed file GitHub answers 404 for = %+v, %v; want an error", got, err)
		}
	}
}

func TestMovedPath_ComparesTwoRevisionsOnGitHubByTheirListings(t *testing.T) {
	h := newLongHome(t)
	first := landOn(t, h.github, h.own, parts(4, "v1"))
	second := landOn(t, h.github, first, map[string][]byte{"part-01.json": []byte("{}\n"), "part-02.json": nil})
	third := landOn(t, h.github, second, parts(4, "v1"))
	for _, tc := range []struct {
		name, from, to string
		paths          []string
		want           string
	}{
		{"the first that differs is named", first, second, []string{"part-00.json", "part-01.json", "part-02.json"}, "part-01.json"},
		{"a file gone since", first, second, []string{"part-00.json", "part-03.json", "part-02.json"}, "part-02.json"},
		{"files changed and put back", first, third, []string{"part-00.json", "part-01.json", "part-02.json"}, ""},
		{"files of an empty repository", "", third, []string{"never.json", "part-00.json", "part-01.json"}, "part-00.json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before := h.fake.received()

			got, err := gitops.MovedPath(context.Background(), h.github, tc.from, tc.to, tc.paths)

			if err != nil || got != tc.want {
				t.Errorf("MovedPath = %q, %v; want %q", got, err, tc.want)
			}
			if asked := h.fake.askedSince(before); slices.Contains(asked, "contents") {
				t.Errorf("MovedPath asked %q, want no file read", asked)
			}
		})
	}
}
