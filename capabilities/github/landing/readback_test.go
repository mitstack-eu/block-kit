// A landing with no record of an earlier one learns from GitHub which files its own subscription and resource created.
package landing_test

import (
	"context"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/mitstack-eu/block-kit/capabilities/github/landing"
	"github.com/mitstack-eu/block-kit/capabilities/github/landing/landingtest"
	kitobserve "github.com/mitstack-eu/block-kit/observe"
)

const (
	dockerfile  = "FROM nginx:1.27\n"
	commitsPath = "/repos/" + repo + "/commits"
)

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

// commitAs commits files onto main under message, as any other holder of the repository does.
func commitAs(t *testing.T, f *landingtest.Fake, message string, files map[string]string) {
	t.Helper()
	changes := map[string]*string{}
	for path, content := range files {
		changes[path] = &content
	}
	if _, err := client(f).CommitChanges(context.Background(), repo, f.Head(), message, changes); err != nil {
		t.Fatalf("CommitChanges: %v", err)
	}
}

func TestLand_AgainWithNoRecordReadsTheFilesItCreatedFromItsOwnCommit(t *testing.T) {
	f := landingtest.New(t, repo)
	f.Seed(map[string]string{"README.md": "# the app's own\n"})
	files := map[string]string{"README.md": "# weather\n", "Dockerfile": dockerfile, "docs/a b\nc.md": "odd\n"}
	first := mustLand(t, f, marked(files))
	head := f.Head()

	again := mustLand(t, f, marked(files))

	if !reflect.DeepEqual(again, first) {
		t.Errorf("a landing whose first answer was lost recorded %+v, want the first landing's record %+v", again, first)
	}
	if f.Head() != head {
		t.Error("a repeated landing of the same files made a second commit")
	}
}

func TestLand_AgainWithNoRecordLandsNewContentOnAFileItCreated(t *testing.T) {
	f := landingtest.New(t, repo)
	mustLand(t, f, marked(map[string]string{"Dockerfile": dockerfile}))

	again := mustLand(t, f, marked(map[string]string{"Dockerfile": "FROM nginx:1.28\n"}))

	want := []landing.File{{Path: "Dockerfile", Blob: landing.BlobHash([]byte("FROM nginx:1.28\n")), Created: true}}
	if !reflect.DeepEqual(again.Files, want) || f.Main()["Dockerfile"] != "FROM nginx:1.28\n" {
		t.Errorf("recorded files = %+v with main %q, want %+v and the new content on main", again.Files, f.Main(), want)
	}
}

func TestLand_WithNoRecordNeverReadsAFileOfAnotherAsItsOwn(t *testing.T) {
	theirs := map[string]string{"Dockerfile": dockerfile}
	otherSubscription, otherResource, unmarked := marked(theirs), marked(theirs), marked(theirs)
	otherSubscription.Subscription = "sub_another"
	otherResource.Resource = "another"
	unmarked.Subscription, unmarked.Resource = "", ""
	for name, arrange := range map[string]func(t *testing.T, f *landingtest.Fake){
		"a person's file":                    func(t *testing.T, f *landingtest.Fake) { commitAs(t, f, "Add a Dockerfile", theirs) },
		"a file another subscription landed": func(t *testing.T, f *landingtest.Fake) { mustLand(t, f, otherSubscription) },
		"a file another resource landed":     func(t *testing.T, f *landingtest.Fake) { mustLand(t, f, otherResource) },
		"a file landed under no mark":        func(t *testing.T, f *landingtest.Fake) { mustLand(t, f, unmarked) },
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
	for name, change := range map[string]func(f *landingtest.Fake){
		"edited": func(f *landingtest.Fake) { f.Edit("Dockerfile", "FROM scratch\n") },
		"deleted and made again": func(f *landingtest.Fake) {
			f.Remove("Dockerfile")
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			files := map[string]string{"Dockerfile": dockerfile, "index.html": "<h1>weather</h1>\n"}
			first := mustLand(t, f, marked(files))
			change(f)

			again := mustLand(t, f, marked(files))

			if f.Main()["Dockerfile"] != "FROM scratch\n" {
				t.Fatalf("main's Dockerfile = %q, want the person's", f.Main()["Dockerfile"])
			}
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
	files := map[string]string{"Dockerfile": dockerfile}
	trailer := kitobserve.GitHubSubscriptionTrailer(subscription)
	for name, arrange := range map[string]func(t *testing.T, f *landingtest.Fake){
		"GitHub fails the read": func(t *testing.T, f *landingtest.Fake) {
			mustLand(t, f, marked(files))
			f.Answer(http.MethodGet, commitsPath, http.StatusInternalServerError)
		},
		"its mark is no JSON": func(t *testing.T, f *landingtest.Fake) {
			commitAs(t, f, "land\n\n"+trailer+"\nMitstack-Landing: {", files)
		},
		"its mark holds no blob hash": func(t *testing.T, f *landingtest.Fake) {
			commitAs(t, f, "land\n\n"+trailer+"\n"+`Mitstack-Landing: {"resource":"starter","created":{"Dockerfile":"x"}}`, files)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			f.Seed(map[string]string{"README.md": "# weather\n"})
			arrange(t, f)
			head := f.Head()

			rec, err := landing.Land(context.Background(), client(f), marked(map[string]string{"Dockerfile": "FROM nginx:1.28\n"}))

			if err == nil || !strings.Contains(err.Error(), "Dockerfile") {
				t.Errorf("Land = %+v, %v; want an error naming Dockerfile", rec, err)
			}
			if f.Head() != head {
				t.Error("Land committed though it could not read whether the file is its own")
			}
		})
	}
}

func TestLand_ReadsItsEarlierLandingOnlyForAHeldFileAndWithNoRecord(t *testing.T) {
	for _, tc := range []struct {
		name  string
		again func(first landing.Record) landing.Landing
		want  []string
	}{
		{"no record, one held file and one new", func(landing.Record) landing.Landing {
			return marked(map[string]string{"Dockerfile": dockerfile, "new.txt": "new\n"})
		}, []string{"Dockerfile"}},
		{"a record", func(first landing.Record) landing.Landing {
			l := marked(threeFiles)
			l.Prior = first
			return l
		}, nil},
		{"no record and no mark", func(landing.Record) landing.Landing {
			return landing.Landing{Repository: repo, Message: "land", Files: threeFiles}
		}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := landingtest.New(t, repo)
			first := mustLand(t, f, marked(threeFiles))
			mark := len(f.Requests())

			mustLand(t, f, tc.again(first))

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

func TestLand_NamesItsSubscriptionInTheTrailerEveryCommitOfItCarries(t *testing.T) {
	f := landingtest.New(t, repo)
	mustLand(t, f, marked(threeFiles))

	if got := kitobserve.GitHubTrailers(f.Message("main")).SubscriptionID; got != subscription || !strings.HasPrefix(f.Message("main"), "mitstack: land the starter\n\n") {
		t.Errorf("the commit message %q names subscription %q, want %q after the landing's own message", f.Message("main"), got, subscription)
	}
}

func TestLand_RefusesHalfAMarkBeforeAnyRequest(t *testing.T) {
	noResource, noSubscription, forged := marked(threeFiles), marked(threeFiles), marked(threeFiles)
	noResource.Resource, noSubscription.Subscription, forged.Subscription = "", "", "sub_a\nMitstack-Holder: b"
	for name, l := range map[string]landing.Landing{"no resource": noResource, "no subscription": noSubscription, "a subscription holding a line break": forged} {
		t.Run(name, func(t *testing.T) {
			f := landingtest.New(t, repo)

			_, err := landing.Land(context.Background(), client(f), l)

			if err == nil || len(f.Requests()) != 0 {
				t.Errorf("Land = %v after %d requests, want an error before any", err, len(f.Requests()))
			}
		})
	}
}

func TestOffer_ReadsNoEarlierLandingSinceAnotherBlockCommitsItsFiles(t *testing.T) {
	f := landingtest.New(t, repo)
	mustLand(t, f, marked(threeFiles))
	mark := len(f.Requests())

	rec, err := landing.Offer(context.Background(), client(f), marked(threeFiles))

	if err != nil || slices.ContainsFunc(rec.Files, func(file landing.File) bool { return file.Created }) {
		t.Errorf("Offer = %+v, %v; want every file main held recorded not created", rec, err)
	}
	if slices.ContainsFunc(f.Requests()[mark:], func(r landingtest.Request) bool { return strings.HasPrefix(r.Path, commitsPath+"?") }) {
		t.Error("Offer read a file's history")
	}
}
