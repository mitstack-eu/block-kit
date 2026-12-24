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

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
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

// commitAs commits files onto main under exactly message, as any other holder of the repository does.
func commitAs(t *testing.T, f *landingtest.Fake, message string, files map[string]string) {
	t.Helper()
	mustLand(t, f, landing.Landing{Repository: repo, Message: message, Files: files})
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
			files := map[string]string{"Dockerfile": dockerfile, "index.html": "<h1>weather</h1>\n"}
			first := mustLand(t, f, marked(files))
			if deletesFirst {
				f.Remove("Dockerfile")
			}
			f.Seed(map[string]string{"Dockerfile": "FROM scratch\n"})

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

func TestLand_RefusesHalfAMarkBeforeAnyRequest(t *testing.T) {
	noResource, noSubscription, forged := marked(threeFiles), marked(threeFiles), marked(threeFiles)
	noResource.Resource, noSubscription.Subscription, forged.Subscription = "", "", "sub_a\nMitstack-Holder: b"
	for name, l := range map[string]landing.Landing{"no resource": noResource, "no subscription": noSubscription, "a subscription holding a line break": forged} {
		f := landingtest.New(t, repo)
		if _, err := landing.Land(context.Background(), client(f), l); err == nil || len(f.Requests()) != 0 {
			t.Errorf("%s: Land = %v after %d requests, want an error before any", name, err, len(f.Requests()))
		}
	}
}
