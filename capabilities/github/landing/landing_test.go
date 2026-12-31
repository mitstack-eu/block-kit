package landing_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	"github.com/mitstack-eu/block-kit/contract"
	kitobserve "github.com/mitstack-eu/block-kit/observe"
)

const (
	repo         = "acme/weather"
	token        = "ghs_landingtest0001"
	subscription = "sub_0a1b2c3d4e5f"
	dockerfile   = "FROM nginx:1.27\n"
	commitsPath  = "/repos/" + repo + "/commits"
)

var threeFiles = map[string]string{"CLAUDE.md": "# weather\n", "Dockerfile": "FROM nginx:1.27\n", "index.html": "<h1>weather</h1>\n"}

func client(f *landingtest.Fake) *ghapi.Client { return ghapi.NewClient(f.URL, token, nil) }

func land(t *testing.T, f *landingtest.Fake, files map[string]string, prior landing.Record) landing.Record {
	t.Helper()
	return mustLand(t, f, landing.Landing{Repository: repo, Message: "mitstack: land the starter", Files: files, Prior: prior})
}

// landed is a repository whose main holds threeFiles as the returned record has them.
func landed(t *testing.T) (*landingtest.Fake, landing.Record) {
	t.Helper()
	f := landingtest.New(t, repo)
	return f, land(t, f, threeFiles, landing.Record{})
}

// marked is a landing of files for the resource starter, with no record of an earlier one.
func marked(files map[string]string) landing.Landing {
	return landing.Landing{Repository: repo, Message: "mitstack: land the starter", Files: files, Subscription: subscription, Resource: "starter"}
}

func mustLand(t *testing.T, f *landingtest.Fake, l landing.Landing) landing.Record {
	t.Helper()
	rec, err := landing.Land(context.Background(), client(f), l)
	if err != nil {
		t.Fatalf("Land: %v", err)
	}
	return rec
}

// commitAs commits files onto main under exactly message, as any other holder of the repository does.
func commitAs(t *testing.T, f *landingtest.Fake, message string, files map[string]string) {
	t.Helper()
	mustLand(t, f, landing.Landing{Repository: repo, Message: message, Files: files})
}

func remove(c *ghapi.Client, recs ...landing.Record) (landing.Result, error) {
	return landing.Remove(context.Background(), c, landing.Removal{Subscription: subscription, Records: recs})
}

func identityOf(t *testing.T, rec landing.Record) map[string]string {
	t.Helper()
	identity, err := rec.Identity()
	if err != nil {
		t.Fatalf("Identity: %v", err)
	}
	return identity
}

func observe(t *testing.T, c *ghapi.Client, rec landing.Record) contract.Observation {
	return observeAs(t, c, rec, false)
}

func TestBlobHash_IsGitsBlobHash(t *testing.T) {
	if got, want := landing.BlobHash(nil), "e69de29bb2d1d6434b8b29ae775ad8c2e48c5391"; got != want {
		t.Errorf("BlobHash of the empty file = %s, want git's %s", got, want)
	}
}

func TestLandsFiles_NamesEachTypeThatKeepsALandingRecord(t *testing.T) {
	for typ, want := range map[string]bool{
		"github.commit": true, "github.scaffold-commit": true, "github.scaffold-contribution": true,
		"github.workflow-file": true, "github.deploy-workflow-file": true,
		"github.repository": false, "": false,
	} {
		if got := landing.LandsFiles(typ); got != want {
			t.Errorf("LandsFiles(%q) = %v, want %v", typ, got, want)
		}
	}
}

func TestLand_RecordsEachFileItCreatedInTheIdentityShapeADR0107Gives(t *testing.T) {
	f, rec := landed(t)

	identity := identityOf(t, rec)
	if identity["repository"] != repo {
		t.Errorf(`identity["repository"] = %q, want %q`, identity["repository"], repo)
	}
	var files []map[string]any
	if err := json.Unmarshal([]byte(identity["files"]), &files); err != nil {
		t.Fatalf(`identity["files"] = %q is not a JSON list: %v`, identity["files"], err)
	}
	want := []map[string]any{
		{"path": "CLAUDE.md", "blob": landing.BlobHash([]byte(threeFiles["CLAUDE.md"])), "created": true},
		{"path": "Dockerfile", "blob": landing.BlobHash([]byte(threeFiles["Dockerfile"])), "created": true},
		{"path": "index.html", "blob": landing.BlobHash([]byte(threeFiles["index.html"])), "created": true},
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("recorded files = %v, want %v", files, want)
	}
	back, err := landing.RecordFromIdentity(identity)
	if err != nil || !reflect.DeepEqual(back, rec) {
		t.Errorf("RecordFromIdentity = %+v, %v, want the record it came from, %+v", back, err, rec)
	}
	if !reflect.DeepEqual(f.Main(), threeFiles) {
		t.Errorf("main = %v, want the landed files", f.Main())
	}
}

func TestUnsubscribe_RemovesEveryUnchangedLandedFileAndNamesTheChangedOneKept(t *testing.T) {
	f, rec := landed(t)
	f.Edit("index.html", "<h1>my weather</h1>\n")
	if obs := observe(t, client(f), rec); obs.State != contract.Present {
		t.Fatalf("observe before unsubscribe = %s (%s), want present while main carries two landed files unchanged", obs.State, obs.StatusDetail)
	}

	got, err := remove(client(f), rec)
	if err != nil {
		t.Fatalf("Remove: %v", err)
	}

	if want := map[string]string{"index.html": "<h1>my weather</h1>\n"}; !reflect.DeepEqual(f.Main(), want) {
		t.Errorf("main = %v, want only the file the app changed, %v", f.Main(), want)
	}
	if want := []landing.Kept{{Repository: repo, Path: "index.html", Reason: "changed"}}; !reflect.DeepEqual(got.Kept, want) {
		t.Errorf("Kept = %+v, want %+v", got.Kept, want)
	}
	pulls := f.Pulls()
	if len(pulls) != 1 || !pulls[0].Merged || !strings.Contains(pulls[0].Body, "index.html") {
		t.Errorf("pull requests = %+v, want one removal merged whose description names index.html kept", pulls)
	}
	if obs := observe(t, client(f), rec); obs.State != contract.Absent {
		t.Errorf("observe after unsubscribe = %s (%s), want absent, since main carries none of the landed files unchanged", obs.State, obs.StatusDetail)
	}
}

func TestLand_RecordsAPathMainHeldAsNotCreatedAndUnsubscribeLeavesIt(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "# weather\n"})
	rec := land(t, f, map[string]string{"README.md": "# weather\n", "Dockerfile": "FROM nginx:1.27\n"}, landing.Record{})

	want := []landing.File{
		{Path: "Dockerfile", Blob: landing.BlobHash([]byte("FROM nginx:1.27\n")), Created: true},
		{Path: "README.md", Blob: landing.BlobHash([]byte("# weather\n")), Created: false},
	}
	if !reflect.DeepEqual(rec.Files, want) {
		t.Fatalf("recorded files = %+v, want %+v", rec.Files, want)
	}
	if _, err := remove(client(f), rec); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if want := map[string]string{"README.md": "# weather\n"}; !reflect.DeepEqual(f.Main(), want) {
		t.Errorf("main = %v, want README.md byte for byte and nothing else, %v", f.Main(), want)
	}
}

func offer(t *testing.T, f *landingtest.Fake, files map[string]string, prior landing.Record) landing.Record {
	t.Helper()
	rec, err := landing.Offer(context.Background(), client(f), landing.Landing{Repository: repo, Files: files, Prior: prior})
	if err != nil {
		t.Fatalf("Offer: %v", err)
	}
	return rec
}

func observeOffer(t *testing.T, f *landingtest.Fake, rec landing.Record, unsubscribing bool) contract.Observation {
	t.Helper()
	identity := identityOf(t, rec)
	o := landing.OfferObserver{Client: func(context.Context, contract.Desired) (*ghapi.Client, error) { return client(f), nil }}
	obs, err := o.ObserveResource(context.Background(), contract.ResourceRef{Name: "contribution", Type: "github.scaffold-contribution", Identity: identity, Unsubscribing: unsubscribing})
	if err != nil {
		t.Fatalf("ObserveResource: %v", err)
	}
	return obs
}

func TestOffer_RecordsWhatALandingWouldWithoutWritingToTheRepository(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"CLAUDE.md": "# the app's own\n"})

	rec := offer(t, f, threeFiles, landing.Record{})

	want := []landing.File{
		{Path: "CLAUDE.md", Blob: landing.BlobHash([]byte(threeFiles["CLAUDE.md"])), Created: false},
		{Path: "Dockerfile", Blob: landing.BlobHash([]byte(threeFiles["Dockerfile"])), Created: true},
		{Path: "index.html", Blob: landing.BlobHash([]byte(threeFiles["index.html"])), Created: true},
	}
	if rec.Repository != repo || !slices.Equal(rec.Files, want) {
		t.Errorf("Offer = %+v, want %s with files %+v", rec, repo, want)
	}
	if w := f.Writes(); len(w) != 0 {
		t.Errorf("Offer sent writes %+v, want none, since another block commits the files", w)
	}
}

func TestLandAndOffer_AgainOnceTheFilesAreOnMainKeepTheRecordAndReadEachListedFileOnce(t *testing.T) {
	reads := []string{"GET /git/ref/heads/main", "GET /contents/CLAUDE.md", "GET /contents/Dockerfile", "GET /contents/index.html"}
	for _, tc := range []struct {
		verb  string
		again func(*testing.T, *landingtest.Fake, map[string]string, landing.Record) landing.Record
		want  []string
	}{
		{"Offer", offer, reads},
		{"Land", land, append(slices.Clone(reads), "GET /git/commits/HEAD", "GET /git/trees/{sha}?recursive=1")},
	} {
		t.Run(tc.verb, func(t *testing.T) {
			f := landingtest.New(t, repo)
			first := land(t, f, threeFiles, landing.Record{})
			head, mark := f.Head(), len(f.Requests())

			if again := tc.again(t, f, threeFiles, first); !reflect.DeepEqual(again, first) {
				t.Errorf("recorded %+v, want the first record %+v, since the block created those paths", again, first)
			}

			var got []string
			for _, r := range f.Requests()[mark:] {
				path := strings.NewReplacer("/repos/"+repo, "", "?ref="+head, "", head, "HEAD").Replace(r.Path)
				got = append(got, r.Method+" "+sha.ReplaceAllString(path, "{sha}"))
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("requests = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestLandAndOffer_KeepAPathTheNewFileSetDropsRecordedOnlyWhileMainHoldsItAsTheyCreatedIt(t *testing.T) {
	dropped := landing.File{Path: "Dockerfile", Blob: landing.BlobHash([]byte(threeFiles["Dockerfile"])), Created: true}
	for _, tc := range []struct {
		name     string
		heldLast string
		heldNow  string
		want     []landing.File
	}{
		{"main holds it unchanged", "", threeFiles["Dockerfile"], []landing.File{dropped}},
		{"main holds it edited by the app", "", "FROM scratch\n", nil},
		{"it never reached main", "", "", nil},
		{"main held it before the first landing", "FROM scratch\n", "FROM scratch\n", nil},
	} {
		for verb, again := range map[string]func(*testing.T, *landingtest.Fake, map[string]string, landing.Record) landing.Record{"Land": land, "Offer": offer} {
			t.Run(verb+": "+tc.name, func(t *testing.T) {
				f := landingtest.New(t, repo)
				seedDockerfile(f, tc.heldLast)
				first := offer(t, f, map[string]string{"Dockerfile": threeFiles["Dockerfile"]}, landing.Record{})
				seedDockerfile(f, tc.heldNow)

				rec := again(t, f, map[string]string{"notes.txt": "kept\n"}, first)

				want := append(tc.want, landing.File{Path: "notes.txt", Blob: landing.BlobHash([]byte("kept\n")), Created: true})
				if !reflect.DeepEqual(rec.Files, want) {
					t.Errorf("recorded files = %+v, want %+v", rec.Files, want)
				}
			})
		}
	}
}

// seedDockerfile always commits a README, since a main with no commit is read as holding nothing.
func seedDockerfile(f *landingtest.Fake, content string) {
	files := map[string]string{"README.md": "# weather\n"}
	if content != "" {
		files["Dockerfile"] = content
	}
	f.Seed(files)
}

func TestLand_AgainWithNoRecordReadsTheFilesItCreatedFromItsOwnCommit(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "# the app's own\n"})
	files := map[string]string{"README.md": "# weather\n", "Dockerfile": dockerfile, "docs/a b\nc.md": "odd\n"}
	first := mustLand(t, f, marked(files))
	head, message := f.Head(), f.Message("main")
	if got := kitobserve.GitHubTrailers(message).SubscriptionID; got != subscription || !strings.HasPrefix(message, "mitstack: land the starter\n\n") {
		t.Errorf("the commit message %q names subscription %q, want %q after the landing's own message", message, got, subscription)
	}

	if again := mustLand(t, f, marked(files)); !reflect.DeepEqual(again, first) || f.Head() != head {
		t.Errorf("a landing whose first answer was lost recorded %+v on commit %s, want the first landing's record %+v and commit %s", again, f.Head(), first, head)
	}

	newer := mustLand(t, f, marked(map[string]string{"Dockerfile": "FROM nginx:1.28\n"}))
	want := []landing.File{{Path: "Dockerfile", Blob: landing.BlobHash([]byte("FROM nginx:1.28\n")), Created: true}}
	if !reflect.DeepEqual(newer.Files, want) || f.Main()["Dockerfile"] != "FROM nginx:1.28\n" {
		t.Errorf("recorded files = %+v with main %q, want %+v and the new content on main", newer.Files, f.Main(), want)
	}
}

func TestLand_WhoseMessageClosesWithAClaimsTrailersKeepsItsHolderAndIsFoundAgain(t *testing.T) {
	claim := kitobserve.GitHubClaim{SubscriptionID: subscription, HolderID: "app_webapp01"}
	trailers, err := claim.Trailers()
	for _, after := range []string{"", "\n\nCo-authored-by: Ada <ada@example.com>"} {
		f, l := landingtest.New(t, repo), marked(threeFiles)
		l.Message = "land\n\n" + trailers + after
		first, again := mustLand(t, f, l), mustLand(t, f, l)
		if message := f.Message("main"); err != nil || kitobserve.GitHubTrailers(message) != claim || !strings.HasSuffix(message, after) || !reflect.DeepEqual(again, first) {
			t.Errorf("a landing (%v) with the message %q committed %q and recorded %+v when repeated, want one that names %+v, closes with %q, and the first record %+v", err, l.Message, message, again, claim, after, first)
		}
	}
}

func TestLand_WithNoRecordNeverReadsAFileOfAnotherAsItsOwn(t *testing.T) {
	theirs := map[string]string{"Dockerfile": dockerfile}
	otherSubscription, otherResource := marked(theirs), marked(theirs)
	otherSubscription.Subscription, otherResource.Resource = "sub_another", "another"
	for name, arrange := range map[string]func(t *testing.T, f *landingtest.Fake){
		"a person's file":                    func(t *testing.T, f *landingtest.Fake) { commitAs(t, f, "Add a Dockerfile", theirs) },
		"a file another subscription landed": func(t *testing.T, f *landingtest.Fake) { mustLand(t, f, otherSubscription) },
		"a file another resource landed":     func(t *testing.T, f *landingtest.Fake) { mustLand(t, f, otherResource) },
		"a file its own landing found and rewrote": func(t *testing.T, f *landingtest.Fake) {
			commitAs(t, f, "Add a Dockerfile", map[string]string{"Dockerfile": "FROM scratch\n"})
			mustLand(t, f, marked(theirs))
		},
		"a file of a commit that quotes a landing's message": func(t *testing.T, f *landingtest.Fake) {
			other := landingtest.New(t, repo)
			mustLand(t, other, marked(theirs))
			commitAs(t, f, "Copy the starter\n\n"+other.Message("main")+"\n\nReviewed by a person.", theirs)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"README.md": "# weather\n"})
			arrange(t, f)

			rec := mustLand(t, f, marked(theirs))

			want := []landing.File{{Path: "Dockerfile", Blob: landing.BlobHash([]byte(dockerfile)), Created: false}}
			if !reflect.DeepEqual(rec.Files, want) {
				t.Fatalf("recorded files = %+v, want %+v", rec.Files, want)
			}
			if _, err := remove(client(f), rec); err != nil || f.Main()["Dockerfile"] != dockerfile {
				t.Errorf("after an unsubscribe (%v) main = %v, want the Dockerfile left on it", err, f.Main())
			}
		})
	}
}

func TestLand_AgainWithNoRecordLeavesWhatAPersonMadeOfItsFile(t *testing.T) {
	for name, deletesFirst := range map[string]bool{"edited": false, "deleted and made again": true} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			first := mustLand(t, f, marked(threeFiles))
			if deletesFirst {
				f.Remove("Dockerfile")
			}
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})

			again := mustLand(t, f, marked(threeFiles))

			if !reflect.DeepEqual(again, first) {
				t.Errorf("recorded files = %+v, want the first landing's, %+v", again.Files, first.Files)
			}
			got, err := remove(client(f), again)
			kept := []landing.Kept{{Repository: repo, Path: "Dockerfile", Reason: "changed"}}
			if want := map[string]string{"Dockerfile": "FROM scratch\n"}; err != nil || !reflect.DeepEqual(f.Main(), want) || !reflect.DeepEqual(got.Kept, kept) {
				t.Errorf("after an unsubscribe (%v) main = %v and kept %+v, want only the person's Dockerfile, named kept", err, f.Main(), got.Kept)
			}
		})
	}
}

func TestLand_FailsWithNothingWrittenWhenItsEarlierLandingCannotBeRead(t *testing.T) {
	markedBy := "land\n\n" + kitobserve.GitHubSubscriptionTrailer(subscription) + "\nMitstack-Landing: "
	noHash := markedBy + `{"resource":"starter","created":{"Dockerfile":"x"}}`
	for name, arrange := range map[string]func(t *testing.T, f *landingtest.Fake){
		"GitHub fails the read": func(t *testing.T, f *landingtest.Fake) {
			mustLand(t, f, marked(threeFiles))
			f.Answer(http.MethodGet, commitsPath, http.StatusInternalServerError)
		},
		"its mark is no JSON":         func(t *testing.T, f *landingtest.Fake) { commitAs(t, f, markedBy+"{", threeFiles) },
		"its mark holds no blob hash": func(t *testing.T, f *landingtest.Fake) { commitAs(t, f, noHash, threeFiles) },
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			arrange(t, f)
			head := f.Head()

			rec, err := landing.Land(context.Background(), client(f), marked(map[string]string{"Dockerfile": "FROM nginx:1.28\n"}))

			if err == nil || !strings.Contains(err.Error(), "Dockerfile") || f.Head() != head {
				t.Errorf("Land = %+v, %v with main at %s; want an error naming Dockerfile and main left at %s", rec, err, f.Head(), head)
			}
		})
	}
}

func TestLandAndOffer_ReadAnEarlierLandingOnlyForAHeldFileOfAMarkedLandWithNoRecord(t *testing.T) {
	for _, tc := range []struct {
		name  string
		call  func(context.Context, *ghapi.Client, landing.Landing) (landing.Record, error)
		again landing.Landing
		prior bool
		want  []string
	}{
		{"no record, one held file and one new", landing.Land, marked(map[string]string{"Dockerfile": dockerfile, "new.txt": "new\n"}), false, []string{"Dockerfile"}},
		{"a record", landing.Land, marked(threeFiles), true, nil},
		{"no mark", landing.Land, landing.Landing{Repository: repo, Message: "land", Files: threeFiles}, false, nil},
		{"an offer, whose files another block commits", landing.Offer, marked(threeFiles), false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			first := mustLand(t, f, marked(threeFiles))
			if tc.prior {
				tc.again.Prior = first
			}
			mark := len(f.Requests())

			if _, err := tc.call(context.Background(), client(f), tc.again); err != nil {
				t.Fatalf("the repeat failed: %v", err)
			}

			var got []string
			for _, r := range f.Requests()[mark:] {
				if u, err := url.Parse(r.Path); err == nil && u.Path == commitsPath {
					got = append(got, u.Query().Get("path"))
				}
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("read the history of %q, want of %q", got, tc.want)
			}
		})
	}
}

func TestLand_RefusesAMarkItCannotReadBackBeforeAnyRequest(t *testing.T) {
	noResource, noSubscription, forged, another := marked(threeFiles), marked(threeFiles), marked(threeFiles), marked(threeFiles)
	noResource.Resource, noSubscription.Subscription, forged.Subscription = "", "", "sub_a\nMitstack-Holder: b"
	another.Message = "land\n\n" + kitobserve.GitHubSubscriptionTrailer("sub_another")
	for name, l := range map[string]landing.Landing{"no resource": noResource, "no subscription": noSubscription, "a subscription holding a line break": forged, "a message naming another subscription": another} {
		f := landingtest.New(t, repo)
		if _, err := landing.Land(context.Background(), client(f), l); err == nil || len(f.Requests()) != 0 {
			t.Errorf("%s: Land = %v after %d requests, want an error before any", name, err, len(f.Requests()))
		}
	}
}

// starter names the landing ReadBack looks for, as a block that commits its own files does.
var starter = landing.Landing{Repository: repo, Subscription: subscription, Resource: "starter"}

func TestReadBack_RecordsOnlyWhatItsOwnSubscriptionsCommitCreated(t *testing.T) {
	const older = "FROM nginx:1.26\n"
	own := "land\n\n" + kitobserve.GitHubSubscriptionTrailer(subscription)
	commit := func(message, content string) func(*testing.T, *landingtest.Fake) {
		return func(t *testing.T, f *landingtest.Fake) {
			commitAs(t, f, message, map[string]string{"Dockerfile": content})
		}
	}
	mark := func(resource, content string) func(*testing.T, *landingtest.Fake) {
		return func(t *testing.T, f *landingtest.Fake) {
			l := marked(map[string]string{"Dockerfile": content})
			l.Resource = resource
			mustLand(t, f, l)
		}
	}
	deleted := func(_ *testing.T, f *landingtest.Fake) { f.Remove("Dockerfile") }
	removal := func(t *testing.T, f *landingtest.Fake) {
		rec := landing.Record{Repository: repo, Files: []landing.File{{Path: "Dockerfile", Blob: landing.BlobHash([]byte(dockerfile)), Created: true}}}
		if _, err := remove(client(f), rec); err != nil {
			t.Fatalf("Remove: %v", err)
		}
	}
	for name, tc := range map[string]struct {
		commits []func(*testing.T, *landingtest.Fake)
		found   bool
	}{
		"its commit names only the subscription":                      {[]func(*testing.T, *landingtest.Fake){commit(own, dockerfile)}, true},
		"GitHub added co-authors after its line":                      {[]func(*testing.T, *landingtest.Fake){commit(own+"\n\nCo-authored-by: Ada <ada@example.com>", dockerfile)}, true},
		"its commit also carries its mark":                            {[]func(*testing.T, *landingtest.Fake){mark("starter", dockerfile)}, true},
		"another of its resources rewrote the file since":             {[]func(*testing.T, *landingtest.Fake){commit(own, dockerfile), mark("another", older)}, true},
		"it rewrote what it created":                                  {[]func(*testing.T, *landingtest.Fake){commit(own, older), commit(own, dockerfile)}, true},
		"a person changed the file since":                             {[]func(*testing.T, *landingtest.Fake){commit(own, dockerfile), commit("Pin nginx", older)}, true},
		"a person deleted the file since":                             {[]func(*testing.T, *landingtest.Fake){commit(own, dockerfile), deleted}, true},
		"a person's commit":                                           {[]func(*testing.T, *landingtest.Fake){commit("Add a Dockerfile", dockerfile)}, false},
		"a person's commit that quotes its line":                      {[]func(*testing.T, *landingtest.Fake){commit(own+"\n\nWe need it back.", dockerfile)}, false},
		"another subscription's commit":                               {[]func(*testing.T, *landingtest.Fake){commit("land\n\n"+kitobserve.GitHubSubscriptionTrailer("sub_another"), dockerfile)}, false},
		"a commit marked for another of its resources":                {[]func(*testing.T, *landingtest.Fake){mark("another", dockerfile)}, false},
		"it rewrote a person's file":                                  {[]func(*testing.T, *landingtest.Fake){commit("Add a Dockerfile", older), commit(own, dockerfile)}, false},
		"it rewrote a person's file and marked that":                  {[]func(*testing.T, *landingtest.Fake){commit("Add a Dockerfile", older), mark("starter", dockerfile)}, false},
		"its unsubscribe removed the file and a person made it again": {[]func(*testing.T, *landingtest.Fake){commit(own, dockerfile), removal, commit("Add a Dockerfile", dockerfile)}, false},
	} {
		for _, onto := range []string{"an empty repository", "a repository with files"} {
			t.Run(name+" on "+onto, func(t *testing.T) {
				f := landingtest.New(t, repo)
				if onto != "an empty repository" {
					f.Seed(map[string]string{"README.md": "# weather\n"})
				}
				for _, commit := range tc.commits {
					commit(t, f)
				}
				want := landing.Record{Repository: repo}
				if tc.found {
					want.Files = []landing.File{{Path: "Dockerfile", Blob: landing.BlobHash([]byte(dockerfile)), Created: true}}
				}

				if got, err := landing.ReadBack(context.Background(), client(f), starter, "main", "Dockerfile"); err != nil || !reflect.DeepEqual(got, want) {
					t.Errorf("ReadBack = %+v, %v; want %+v", got, err, want)
				}
			})
		}
	}
}

func TestReadBack_FailsRatherThanAnswerFromAReadThatFailed(t *testing.T) {
	const contents, commit = "/repos/" + repo + "/contents/Dockerfile", "/repos/" + repo + "/git/commits/"
	own := "land\n\n" + kitobserve.GitHubSubscriptionTrailer(subscription)
	for name, tc := range map[string]struct {
		message string
		answers map[string]int
	}{
		"the history fails":                      {own, map[string]int{commitsPath: http.StatusBadGateway}},
		"the history answers 404":                {own, map[string]int{commitsPath: http.StatusNotFound}},
		"the history answers 409":                {own, map[string]int{commitsPath: http.StatusConflict}},
		"the file as landed fails":               {own, map[string]int{contents: http.StatusBadGateway}},
		"the file and its commit answer 404":     {own, map[string]int{contents: http.StatusNotFound, commit + "LANDED": http.StatusNotFound}},
		"the commit before its own answers 404":  {own, map[string]int{commit + "BEFORE": http.StatusNotFound}},
		"its mark is no JSON":                    {own + "\nMitstack-Landing: {", nil},
		"no commit listed ever changed the file": {"", nil},
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"README.md": "# weather\n"})
			before := f.Head()
			if tc.message != "" {
				commitAs(t, f, tc.message, map[string]string{"Dockerfile": dockerfile})
			}
			for path, status := range tc.answers {
				f.Answer(http.MethodGet, strings.NewReplacer("LANDED", f.Head(), "BEFORE", before).Replace(path), status)
			}

			if rec, err := landing.ReadBack(context.Background(), client(f), starter, "main", "Dockerfile"); err == nil || !strings.Contains(err.Error(), "Dockerfile") || strings.Contains(err.Error(), "on main") {
				t.Errorf("ReadBack = %+v, %v; want an error naming Dockerfile, and not main, since it reads the file at a commit", rec, err)
			}
		})
	}
}

func TestReadBack_FailsOnAHistoryThatLeavesOutACommitsParents(t *testing.T) {
	message, _ := json.Marshal("land\n\n" + kitobserve.GitHubSubscriptionTrailer(subscription))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`[{"sha":"` + strings.Repeat("a", 40) + `","commit":{"message":` + string(message) + `}}]`))
	}))
	t.Cleanup(srv.Close)

	if rec, err := landing.ReadBack(context.Background(), ghapi.NewClient(srv.URL, token, nil), starter, "main", "Dockerfile"); err == nil || !strings.Contains(err.Error(), "parents") {
		t.Errorf("ReadBack = %+v, %v; want an error that names the missing parents, since a commit with none would count as having created the file", rec, err)
	}
}

func TestReadBack_RefusesALandingThatNamesNoOwnerBeforeAnyRequest(t *testing.T) {
	nobody, noResource, noRepository := starter, starter, starter
	nobody.Subscription, nobody.Resource, noResource.Resource, noRepository.Repository = "", "", "", "weather"
	for name, l := range map[string]landing.Landing{"neither a subscription nor a resource": nobody, "no resource": noResource, "a repository with no owner": noRepository, "no branch": starter} {
		f, branch := landingtest.New(t, repo), "main"
		if name == "no branch" {
			branch = ""
		}
		if _, err := landing.ReadBack(context.Background(), client(f), l, branch, "Dockerfile"); err == nil || len(f.Requests()) != 0 {
			t.Errorf("%s: ReadBack = %v after %d requests, want an error before any", name, err, len(f.Requests()))
		}
	}
}

func TestOfferObserver_OutsideAnUnsubscribeAnswersPresentWhileTheRepositoryCanBeRead(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(f *landingtest.Fake) landing.Record
	}{
		{"an empty record", func(*landingtest.Fake) landing.Record { return landing.Record{Repository: repo} }},
		{"files not yet on main", func(f *landingtest.Fake) landing.Record { return offer(t, f, threeFiles, landing.Record{}) }},
		{"files on main unchanged", func(f *landingtest.Fake) landing.Record {
			rec := offer(t, f, threeFiles, landing.Record{})
			f.Seed(threeFiles)
			return rec
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			rec := tc.arrange(f)

			obs := observeOffer(t, f, rec, false)

			if obs.State != contract.Present {
				t.Errorf("observe outside an unsubscribe = %s (%s), want present while %s can be read", obs.State, obs.StatusDetail, repo)
			}
		})
	}
}

func TestOfferObserver_DuringAnUnsubscribeIsPresentOnlyWhileMainCarriesAFileItCreatedUnchanged(t *testing.T) {
	for _, tc := range []struct {
		name    string
		arrange func(f *landingtest.Fake) landing.Record
		want    contract.State
		naming  string
	}{
		{"one created file on main unchanged", func(f *landingtest.Fake) landing.Record {
			rec := offer(t, f, threeFiles, landing.Record{})
			f.Seed(map[string]string{"Dockerfile": threeFiles["Dockerfile"]})
			return rec
		}, contract.Present, "Dockerfile"},
		{"none of its files ever on main", func(f *landingtest.Fake) landing.Record { return offer(t, f, threeFiles, landing.Record{}) }, contract.Absent, ""},
		{"only a changed file on main", func(f *landingtest.Fake) landing.Record {
			rec := offer(t, f, threeFiles, landing.Record{})
			f.Seed(map[string]string{"index.html": "<h1>the app's own</h1>\n"})
			return rec
		}, contract.Absent, ""},
		{"an empty record", func(*landingtest.Fake) landing.Record { return landing.Record{Repository: repo} }, contract.Absent, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			rec := tc.arrange(f)

			obs := observeOffer(t, f, rec, true)

			if obs.State != tc.want || !strings.Contains(obs.StatusDetail, tc.naming) {
				t.Errorf("observe during an unsubscribe = %s (%s), want %s naming %q", obs.State, obs.StatusDetail, tc.want, tc.naming)
			}
		})
	}
}

func TestOfferObserver_ReadsADeletedRepositoryAbsentAndAnUnreadableOneUnknownEitherWay(t *testing.T) {
	for _, unsubscribing := range []bool{false, true} {
		deleted := landingtest.New(t, repo)
		rec := offer(t, deleted, threeFiles, landing.Record{})
		deleted.DeleteRepository()
		if obs := observeOffer(t, deleted, rec, unsubscribing); obs.State != contract.Absent {
			t.Errorf("unsubscribing %v: observe of a deleted repository = %s (%s), want absent", unsubscribing, obs.State, obs.StatusDetail)
		}

		unreadable := landingtest.New(t, repo)
		unreadable.Answer(http.MethodGet, "/repos/"+repo, http.StatusInternalServerError)
		if obs := observeOffer(t, unreadable, rec, unsubscribing); obs.State != contract.Unknown {
			t.Errorf("unsubscribing %v: observe of a repository answering 500 = %s (%s), want unknown", unsubscribing, obs.State, obs.StatusDetail)
		}
	}
}

func TestOfferObserver_AnInstallationListPastItsBoundIsUnknownNamingTheCallAndTheBound(t *testing.T) {
	rec := offer(t, landingtest.New(t, repo), threeFiles, landing.Record{})
	github := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/installation/repositories" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"pad":"` + strings.Repeat("a", 1<<20+1-len(`{"pad":""}`)) + `"}`))
	}))
	t.Cleanup(github.Close)

	obs := observeOffer(t, &landingtest.Fake{Server: github}, rec, false)

	if want := "GET /installation/repositories?per_page=1: the answer is longer than 1048576 bytes"; obs.State != contract.Unknown || !strings.Contains(obs.StatusDetail, want) {
		t.Errorf("observe = %s (%s); want unknown naming %q", obs.State, obs.StatusDetail, want)
	}
}

func TestLandAndRemove_LandNothingForAContextMarkedReadOnly(t *testing.T) {
	f, rec := landed(t)
	writes := len(f.Writes())
	ctx := contract.WithReadOnly(context.Background())

	_, landErr := landing.Land(ctx, client(f), landing.Landing{Repository: repo, Message: "again", Files: map[string]string{"new.txt": "new\n"}, Prior: rec})
	_, removeErr := landing.Remove(ctx, client(f), landing.Removal{Subscription: subscription, Records: []landing.Record{rec}})

	for call, err := range map[string]error{"Land": landErr, "Remove": removeErr} {
		if !errors.Is(err, contract.ErrReadOnly) {
			t.Errorf("%s for a read-only context = %v, want an error wrapping contract.ErrReadOnly", call, err)
		}
	}
	if got := len(f.Writes()); got != writes {
		t.Errorf("the repository took %d writes after the read-only calls, want the %d the first landing made", got, writes)
	}
}
