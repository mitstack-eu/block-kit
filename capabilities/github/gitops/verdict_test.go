package gitops_test

// Check judges a block's commit by the objects its files declare, as the newest node report made since the verb shows them in the Argo CD Application at that commit or a later revision holding its files, and a sibling's objects decide nothing.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/gitops"
	"github.com/mitstack-eu/block-kit/capabilities/github/gitops/gitopstest"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/helpers/calllog"
	"github.com/mitstack-eu/block-kit/helpers/reqcache"
	"github.com/mitstack-eu/block-kit/observe"
)

const (
	homeApp     = "app-home"
	homeCluster = "sub-cluster"
	dbPath      = "db/cluster.json"
	certPath    = "db/certificate.json"
	apiPath     = "api/deployment.json"
)

var (
	verbAt = time.Date(2026, 11, 9, 9, 46, 0, 0, time.UTC)
	dbObj  = gitops.Object{Group: "postgresql.cnpg.io", Kind: "Cluster", Namespace: "app-home-db", Name: "postgres"}
	cert   = gitops.Object{Group: "cert-manager.io", Kind: "Certificate", Namespace: "app-home-db", Name: "postgres-server"}
	api    = gitops.Object{Group: "apps", Kind: "Deployment", Namespace: "app-home", Name: "api"}
)

func manifest(o gitops.Object) []byte {
	apiVersion := "v1"
	if o.Group != "" {
		apiVersion = o.Group + "/v1"
	}
	raw, _ := json.Marshal(map[string]any{"apiVersion": apiVersion, "kind": o.Kind, "metadata": map[string]string{"name": o.Name, "namespace": o.Namespace}})
	return raw
}

func state(o gitops.Object, sync, health, message string) gitopstest.Object {
	return gitopstest.Object{Object: o, Sync: sync, Health: health, Message: message}
}

// home is an app's GitOps repository in which a sibling's Deployment landed before the block's own Cluster and Certificate.
type home struct {
	repo          *gitopstest.Repository
	sibling, own  string
	later         string
	notes         *gitopstest.Notifications
	reports       *gitopstest.NodeReports
	notifications gitops.Notifications
}

func newHome(t *testing.T) *home {
	t.Helper()
	h := &home{repo: gitopstest.NewRepository(), notes: gitopstest.NewNotifications(), reports: gitopstest.NewNodeReports()}
	h.notifications = h.notes
	h.sibling = h.commit(t, map[string][]byte{apiPath: manifest(api)})
	h.own = h.commit(t, map[string][]byte{dbPath: manifest(dbObj), certPath: manifest(cert)})
	return h
}

func (h *home) commit(t *testing.T, files map[string][]byte) string {
	t.Helper()
	head, _ := h.repo.Head(context.Background())
	return landOn(t, h.repo, head, files)
}

func (h *home) notify(revision, phase, health, message string) {
	h.notes.Set(gitops.Notification{App: homeApp, Revision: revision, Phase: phase, Health: health, Message: message})
}

func (h *home) report(revision string, objects ...gitopstest.Object) {
	h.reports.Report(homeCluster, verbAt.Add(time.Minute), gitopstest.Application{Name: homeApp, Revision: revision, Objects: objects})
}

func (h *home) healthyAt(revision string) {
	h.report(revision, gitopstest.Healthy(dbObj), gitopstest.Healthy(cert), gitopstest.Healthy(api))
}

func (h *home) deployment() gitops.Deployment {
	return gitops.Deployment{
		Repository: h.repo, Notifications: h.notifications, NodeReports: h.reports,
		Desired: contract.Desired{VerbAt: verbAt}, Application: homeApp, Cluster: homeCluster, Paths: []string{certPath, dbPath},
	}
}

func (h *home) check(t *testing.T, revision string) gitops.Outcome {
	t.Helper()
	out, err := gitops.Check(context.Background(), h.deployment(), revision)
	if err != nil {
		t.Fatalf("Check(%s) error = %v, want a verdict", revision, err)
	}
	return out
}

func (h *home) named(want string) string {
	return strings.NewReplacer("@own", h.own, "@sibling", h.sibling, "@later", h.later).Replace(want)
}

type verdictCase struct {
	name    string
	arrange func(t *testing.T, h *home)
	want    gitops.Verdict
	detail  []string
}

func runVerdicts(t *testing.T, cases []verdictCase) {
	t.Helper()
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			tc.arrange(t, h)

			out := h.check(t, h.own)

			if out.Verdict != tc.want || out.Revision != h.own {
				t.Fatalf("Check(%s) = %+v; want %s on the block's own commit", h.own, out, tc.want)
			}
			for _, want := range tc.detail {
				if !strings.Contains(out.Detail, h.named(want)) {
					t.Errorf("Detail = %q, want it to name %q", out.Detail, h.named(want))
				}
			}
			if out.Detail == "" || strings.Contains(out.Detail, `phase ""`) || strings.Contains(out.Detail, `health ""`) {
				t.Errorf("Detail = %q, want it to say why without an empty phase or health", out.Detail)
			}
			byFacts := h.deployment()
			byFacts.NodeReports, byFacts.Facts = nil, h.reports
			if got, err := gitops.Check(t.Context(), byFacts, h.own); err != nil || got.Verdict != out.Verdict || got.Judged != out.Judged {
				t.Errorf("Check of a cluster that states facts = %+v, %v; want the node report's %+v", got, err, out)
			}
		})
	}
}

func TestCheck_JudgesOnlyTheObjectsTheBlocksFilesDeclare(t *testing.T) {
	runVerdicts(t, []verdictCase{
		{"a sibling's Degraded Deployment beside the block's Progressing Cluster is pending, naming the Cluster", func(_ *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Degraded", "successfully synced (all tasks run)")
			h.report(h.own, state(dbObj, "Synced", "Progressing", "Setting up primary"), gitopstest.Healthy(cert), state(api, "Synced", "Degraded", "Back-off pulling image"))
		}, gitops.VerdictPending, []string{"Cluster.postgresql.cnpg.io app-home-db/postgres reads health Progressing: Setting up primary"}},
		{"the block's own Cluster reading Degraded fails, naming it and Argo CD's message", func(_ *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Degraded", "successfully synced (all tasks run)")
			h.report(h.own, state(dbObj, "Synced", "Degraded", "the storage class local-path is missing"), gitopstest.Healthy(cert), gitopstest.Healthy(api))
		}, gitops.VerdictFailed, []string{"Cluster.postgresql.cnpg.io app-home-db/postgres reads Degraded: the storage class local-path is missing"}},
		{"every object of the block Synced and Healthy beside a Degraded sibling succeeds", func(_ *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Degraded", "successfully synced (all tasks run)")
			h.report(h.own, gitopstest.Healthy(dbObj), gitopstest.Healthy(cert), state(api, "Synced", "Degraded", "Back-off pulling image"))
		}, gitops.VerdictSucceeded, []string{homeApp, "@own"}},
		{"an object of a kind Argo CD runs no health check for counts as Healthy", func(_ *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Healthy", "")
			h.report(h.own, gitopstest.Healthy(dbObj), state(cert, "Synced", "", ""))
		}, gitops.VerdictSucceeded, nil},
		{"a sync that failed on a sibling's object only leaves the block's Synced and Healthy objects to decide", func(_ *testing.T, h *home) {
			h.notify(h.own, "Failed", "Degraded", "one or more objects failed to apply: Deployment.apps api is invalid")
			h.report(h.own, gitopstest.Healthy(dbObj), gitopstest.Healthy(cert), state(api, "OutOfSync", "Missing", ""))
		}, gitops.VerdictSucceeded, nil},
		{"a failed sync with an object of the block OutOfSync fails, naming the sync and the object", func(_ *testing.T, h *home) {
			h.notify(h.own, "Failed", "Degraded", "one or more objects failed to apply")
			h.report(h.own, gitopstest.Healthy(dbObj), state(cert, "OutOfSync", "Missing", ""))
		}, gitops.VerdictFailed, []string{"phase Failed: one or more objects failed to apply", "Certificate.cert-manager.io app-home-db/postgres-server reads sync OutOfSync"}},
		{"an object of the block OutOfSync without a failed sync is pending, naming it", func(_ *testing.T, h *home) {
			h.notify(h.own, "Running", "Progressing", "")
			h.report(h.own, gitopstest.Healthy(dbObj), state(cert, "OutOfSync", "Missing", ""))
		}, gitops.VerdictPending, []string{"Certificate.cert-manager.io app-home-db/postgres-server reads sync OutOfSync"}},
		{"an object of the block the Application does not list is pending, naming it", func(_ *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Healthy", "")
			h.report(h.own, gitopstest.Healthy(dbObj), gitopstest.Healthy(api))
		}, gitops.VerdictPending, []string{"Certificate.cert-manager.io app-home-db/postgres-server is not among the objects"}},
		{"an object whose manifest names no namespace, which Argo CD applied in one, is pending, naming the namespace to write", func(t *testing.T, h *home) {
			unnamed := cert
			unnamed.Namespace = ""
			h.own = h.commit(t, map[string][]byte{certPath: manifest(unnamed)})
			h.notify(h.own, "Succeeded", "Healthy", "")
			h.report(h.own, gitopstest.Healthy(dbObj), gitopstest.Healthy(cert))
		}, gitops.VerdictPending, []string{"Certificate.cert-manager.io postgres-server is not among the objects it applied, though it applied that kind and name in namespace app-home-db"}},
		{"an object of the block Missing is pending, naming it", func(_ *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Missing", "")
			h.report(h.own, state(dbObj, "Synced", "Missing", ""), gitopstest.Healthy(cert))
		}, gitops.VerdictPending, []string{"Cluster.postgresql.cnpg.io app-home-db/postgres reads health Missing"}},
	})
}

func TestCheck_CountsOnlyAReportMadeSinceTheVerbShowingARevisionThatHoldsTheCommit(t *testing.T) {
	healthy := []gitopstest.Object{gitopstest.Healthy(dbObj), gitopstest.Healthy(cert)}
	after := verbAt.Add(time.Minute)
	cases := []verdictCase{
		{"a node report older than the verb is pending, naming the missing report", func(_ *testing.T, h *home) {
			h.reports.Report(homeCluster, verbAt.Add(-time.Minute), gitopstest.Application{Name: homeApp, Revision: h.own, Objects: healthy})
		}, gitops.VerdictPending, []string{homeCluster, "no node report made since the verb has arrived"}},
		{"a newer report made after the verb then decides", func(_ *testing.T, h *home) {
			h.reports.Report(homeCluster, verbAt.Add(-time.Minute), gitopstest.Application{Name: homeApp, Revision: h.own, Objects: []gitopstest.Object{state(dbObj, "Synced", "Degraded", "old")}})
			h.healthyAt(h.own)
		}, gitops.VerdictSucceeded, nil},
		{"a report from a kit release that carries no revision is pending, naming the missing revision", func(_ *testing.T, h *home) {
			h.reports.Report(homeCluster, after, gitopstest.Application{Name: homeApp, RevisionLeftOut: true, Objects: healthy})
		}, gitops.VerdictPending, []string{"carries no revision of Argo CD Application " + homeApp}},
		{"a report holding a null revision, as before Argo CD's first comparison or for an Application with several sources, is pending, naming no revision to judge",
			func(_ *testing.T, h *home) { h.report("", healthy...) },
			gitops.VerdictPending, []string{"gives Argo CD Application " + homeApp + " no revision to judge", "first comparison", "several sources"}},
		{"a report at an earlier revision is pending, naming that revision", func(_ *testing.T, h *home) { h.report(h.sibling, gitopstest.Healthy(api)) },
			gitops.VerdictPending, []string{"at @sibling, which does not hold the block's commit @own"}},
		{"a report at a sibling's later commit holding the block's files counts", func(t *testing.T, h *home) {
			h.later = h.commit(t, map[string][]byte{apiPath: append(manifest(api), '\n')})
			h.healthyAt(h.later)
		}, gitops.VerdictSucceeded, []string{homeApp + " at @later"}},
		{"a report at a later commit that changed the block's file is pending, naming the commit and the file",
			func(t *testing.T, h *home) { h.healthyAt(h.commit(t, map[string][]byte{certPath: nil})) },
			gitops.VerdictPending, []string{"after the block's own @own changed " + certPath}},
		{"a report from a kit release that carries no health is pending, naming the missing health", func(_ *testing.T, h *home) {
			h.report(h.own, gitopstest.Object{Object: dbObj, Sync: "Synced", HealthLeftOut: true}, gitopstest.Healthy(cert))
		}, gitops.VerdictPending, []string{"Cluster.postgresql.cnpg.io app-home-db/postgres carries no health"}},
		{"a report whose list of applied objects was cut to fit its size is pending, naming the missing list", func(_ *testing.T, h *home) { h.report(h.own) },
			gitops.VerdictPending, []string{"carries no list of the objects Argo CD Application " + homeApp + " applied"}},
		{"a report naming no such Application is pending, naming it", func(_ *testing.T, h *home) {
			h.reports.Report(homeCluster, after, gitopstest.Application{Name: "cluster-root", Revision: h.own, Objects: healthy})
		}, gitops.VerdictPending, []string{`names no Argo CD Application "` + homeApp + `"`}},
		{"the reports of another cluster are never read", func(_ *testing.T, h *home) {
			h.reports.Report("sub-other", after, gitopstest.Application{Name: homeApp, Revision: h.own, Objects: healthy})
		}, gitops.VerdictPending, []string{"no node report made since the verb has arrived"}},
	}
	for i, tc := range cases {
		cases[i].arrange = func(t *testing.T, h *home) {
			h.notify(h.own, "Succeeded", "Healthy", "")
			tc.arrange(t, h)
		}
	}
	runVerdicts(t, cases)
}

func TestCheck_ARemovalSucceedsOnceTheApplicationNoLongerListsTheObjectsItRemoved(t *testing.T) {
	cases := []struct {
		name   string
		listed []gitopstest.Object
		want   gitops.Verdict
		detail string
	}{
		{"the removed Cluster still listed for pruning is pending, naming it", []gitopstest.Object{state(dbObj, "OutOfSync", "Healthy", ""), gitopstest.Healthy(api)},
			gitops.VerdictPending, "Cluster.postgresql.cnpg.io app-home-db/postgres, which the commit removed, is still among the objects"},
		{"no removed object listed succeeds", []gitopstest.Object{gitopstest.Healthy(api)}, gitops.VerdictSucceeded, homeApp},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			removal := h.commit(t, map[string][]byte{dbPath: nil, certPath: nil})
			h.notify(removal, "Succeeded", "Healthy", "")
			h.report(removal, tc.listed...)

			out := h.check(t, removal)

			if out.Verdict != tc.want || out.Revision != removal || !strings.Contains(out.Detail, tc.detail) {
				t.Errorf("Check(%s) = %+v; want %s on the removal, detail naming %q", removal, out, tc.want, tc.detail)
			}
		})
	}
}

func TestCheck_ACommitWhoseFilesDeclareNoObjectAndRemoveNoneIsPending(t *testing.T) {
	const workflowPath = ".github/workflows/scan.yml"
	cases := []struct {
		name  string
		files map[string][]byte
	}{
		{"a path no commit holds", nil},
		{"a file declaring no Kubernetes object", map[string][]byte{workflowPath: []byte("name: scan\non: [push]\n")}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newHome(t)
			if tc.files != nil {
				h.own = h.commit(t, tc.files)
			}
			h.notify(h.own, "Succeeded", "Healthy", "")
			h.healthyAt(h.own)
			d := h.deployment()
			d.Paths = []string{workflowPath}

			out, err := gitops.Check(context.Background(), d, h.own)

			if err != nil || out.Verdict != gitops.VerdictPending || !strings.Contains(out.Detail, "declare no Kubernetes object") {
				t.Errorf("Check(%s) = %+v, %v; want pending, naming that the block's files declare no Kubernetes object", h.own, out, err)
			}
		})
	}
}

func TestCheck_RefusesADeploymentMissingASourceOrItsPathsOrARevision(t *testing.T) {
	h := newHome(t)
	noReports, noPaths := h.deployment(), h.deployment()
	noReports.NodeReports, noPaths.Paths = nil, nil
	cases := []struct {
		name     string
		d        gitops.Deployment
		revision string
	}{
		{"no node reports", noReports, h.own},
		{"no paths, which would judge no object and succeed on none", noPaths, h.own},
		{"no revision", h.deployment(), ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := gitops.Check(context.Background(), tc.d, tc.revision)

			if err == nil || out.Verdict != gitops.VerdictPending {
				t.Errorf("Check = %+v, %v; want pending with an error", out, err)
			}
		})
	}
}

// limitless is a platform from before the limit: it answers every report, whatever number it is asked for.
type limitless struct {
	observe.NodeReportsAPI
	limits []int
}

func (l *limitless) ClusterReports(ctx context.Context, d contract.Desired, cluster string) (observe.ClusterReports, error) {
	return l.NewestClusterReports(ctx, d, cluster, 0)
}

func (l *limitless) NewestClusterReports(ctx context.Context, d contract.Desired, cluster string, limit int) (observe.ClusterReports, error) {
	l.limits = append(l.limits, limit)
	reports, err := l.NodeReports(ctx, d, cluster)
	return observe.ClusterReports{Reports: reports}, err
}

func TestCheck_AsksThePlatformOnceForTheTwoNewestReportsAndJudgesTheNewestOfAllAPlatformWithoutTheLimitAnswers(t *testing.T) {
	h := newHome(t)
	h.report(h.own, state(dbObj, "Synced", "Degraded", "old"))
	h.reports.Report(homeCluster, verbAt.Add(2*time.Minute), gitopstest.Application{Name: homeApp, Revision: h.own, Objects: []gitopstest.Object{gitopstest.Healthy(dbObj), gitopstest.Healthy(cert)}})
	h.report(h.own, state(dbObj, "Synced", "Degraded", "old"))
	d, platform := h.deployment(), &limitless{NodeReportsAPI: h.reports}
	d.NodeReports = platform

	out, err := gitops.Check(context.Background(), d, h.own)

	if err != nil || out.Verdict != gitops.VerdictSucceeded {
		t.Errorf("Check = %+v, %v; want %s from the report made last", out, err, gitops.VerdictSucceeded)
	}
	if !slices.Equal(platform.limits, []int{2}) {
		t.Errorf("Check asked for the newest %v reports, 0 being every one; want the newest 2, once", platform.limits)
	}
}

func TestCheck_ReturnsTheNodeReportsError(t *testing.T) {
	h := newHome(t)
	h.notify(h.own, "Succeeded", "Healthy", "")
	boom := errors.New("platform: 503")
	h.reports.FailWith(boom)

	_, err := gitops.Check(context.Background(), h.deployment(), h.own)

	if !errors.Is(err, boom) {
		t.Errorf("Check error = %v, want the node reports' error", err)
	}
}

func TestCheck_AFailedWalkIsAnErrorAndNoVerdict(t *testing.T) {
	h := newHome(t)
	d := h.deployment()
	d.Repository = failingChanged{h.repo}

	out, err := gitops.Check(context.Background(), d, h.own)

	if err == nil || out.Verdict != gitops.VerdictPending {
		t.Errorf("Check on an unreadable history = %+v, %v; want an error and a pending verdict", out, err)
	}
}

func TestCheck_ANotificationAtAnAncestorOrNoneLeavesTheVerdictToTheNodeReport(t *testing.T) {
	runVerdicts(t, []verdictCase{
		{"a Degraded notification at an ancestor, sent before the commit landed, leaves Synced and Healthy objects to succeed, naming it", func(_ *testing.T, h *home) {
			h.notify(h.sibling, "Succeeded", "Degraded", "successfully synced (all tasks run)")
			h.healthyAt(h.own)
		}, gitops.VerdictSucceeded, []string{"sent no notification of " + homeApp + " at @own", "its newest is at @sibling"}},
		{"the same notification beside the block's Cluster reading Degraded fails, naming the Cluster", func(_ *testing.T, h *home) {
			h.notify(h.sibling, "Succeeded", "Degraded", "successfully synced (all tasks run)")
			h.report(h.own, state(dbObj, "Synced", "Degraded", "the storage class local-path is missing"), gitopstest.Healthy(cert), gitopstest.Healthy(api))
		}, gitops.VerdictFailed, []string{"Cluster.postgresql.cnpg.io app-home-db/postgres reads Degraded: the storage class local-path is missing", "its newest is at @sibling"}},
		{"the same notification and no report since the verb is pending, naming both", func(_ *testing.T, h *home) {
			h.notify(h.sibling, "Succeeded", "Degraded", "successfully synced (all tasks run)")
		}, gitops.VerdictPending, []string{"no node report made since the verb has arrived", "its newest is at @sibling"}},
		{"a failed sync at an ancestor fails nothing, so an object of the block OutOfSync is pending, naming it", func(_ *testing.T, h *home) {
			h.notify(h.sibling, "Failed", "Degraded", "one or more objects failed to apply")
			h.report(h.own, gitopstest.Healthy(dbObj), state(cert, "OutOfSync", "Missing", ""))
		}, gitops.VerdictPending, []string{"Certificate.cert-manager.io app-home-db/postgres-server reads sync OutOfSync", "its newest is at @sibling"}},
		{"a report at the block's own commit counts 60 commits behind the head of a repository with no History", func(t *testing.T, h *home) {
			for i := range 60 {
				h.commit(t, map[string][]byte{apiPath: append(manifest(api), strings.Repeat("\n", i+1)...)})
			}
			h.healthyAt(h.own)
		}, gitops.VerdictSucceeded, []string{homeApp + " at @own"}},
		{"no notification at all leaves Synced and Healthy objects to succeed, naming that none exists", func(_ *testing.T, h *home) {
			h.healthyAt(h.own)
		}, gitops.VerdictSucceeded, []string{"Argo CD has sent no notification of " + homeApp}},
		{"a failed sync at a later revision holding the block's files still fails beside an object not Synced", func(t *testing.T, h *home) {
			h.later = h.commit(t, map[string][]byte{apiPath: append(manifest(api), '\n')})
			h.notify(h.later, "Failed", "Degraded", "one or more objects failed to apply")
			h.report(h.later, gitopstest.Healthy(dbObj), state(cert, "OutOfSync", "Missing", ""))
		}, gitops.VerdictFailed, []string{"sync at @later ended in phase Failed", "reads sync OutOfSync"}},
	})
}

// longHome is home on GitHub, where siblings' commits follow the block's own.
type longHome struct {
	*home
	github *gitops.GitHubRepository
	fake   *fakeGitHub
}

func newLongHome(t *testing.T) longHome {
	t.Helper()
	github, fake := newGitHubRepo(t)
	h := longHome{&home{notes: gitopstest.NewNotifications(), reports: gitopstest.NewNodeReports()}, github, fake}
	h.notifications = h.notes
	h.sibling = landOn(t, github, "", map[string][]byte{apiPath: manifest(api)})
	h.own = landOn(t, github, h.sibling, map[string][]byte{dbPath: manifest(dbObj), certPath: manifest(cert)})
	return h
}

// checkRunning is Check's answer for the block's own commit while Argo CD runs revision with each object Healthy, and fails t when the call's count differs from the requests GitHub got.
func (h longHome) checkRunning(t *testing.T, revision string) (gitops.Outcome, error) {
	t.Helper()
	h.healthyAt(revision)
	h.notify(revision, "Succeeded", "Healthy", "")
	d := h.deployment()
	d.Repository = h.github
	ctx, before := calllog.Counting(reqcache.With(context.Background())), h.fake.received()
	out, err := gitops.Check(ctx, d, h.own)
	got := h.fake.received() - before
	if line, _ := calllog.Counted(ctx, "validate"); !strings.HasSuffix(line, fmt.Sprintf("=%d", got)) {
		t.Errorf("the call counts %q, while GitHub got %d requests", line, got)
	}
	return out, err
}

func TestCheck_OverALongGitHubHistory(t *testing.T) {
	changeDB := func(t *testing.T, h longHome, files map[string][]byte) string {
		h.later = landOn(t, h.github, h.fake.head(), files)
		return h.fake.landSiblings(200)
	}
	many := map[string][]byte{dbPath: []byte("{}")}
	for i := range 300 {
		many[fmt.Sprintf("a/%03d.json", i)] = []byte("{}")
	}
	notHeld, moved := "which does not hold the block's commit @own", "but commit @later after the block's own @own changed "+dbPath
	for _, tc := range []struct {
		name string
		// running lands what follows the block's own commit and returns the revision Argo CD runs.
		running func(t *testing.T, h longHome) string
		want    gitops.Verdict
		detail  string
	}{
		{"a revision 200 commits after the block's own succeeds", func(_ *testing.T, h longHome) string { return h.fake.landSiblings(200) }, gitops.VerdictSucceeded, "each of the 2 objects"},
		{"a revision before the block's own commit does not hold it", func(_ *testing.T, h longHome) string { h.fake.landSiblings(200); return h.sibling }, gitops.VerdictPending, notHeld},
		{"a revision on a fork without the block's own commit does not hold it", func(_ *testing.T, h longHome) string { h.fake.landSiblings(200); return h.fake.fork(h.sibling) }, gitops.VerdictPending, notHeld},
		{"a revision GitHub does not know does not hold it", func(*testing.T, longHome) string { return strings.Repeat("a", 40) }, gitops.VerdictPending, notHeld},
		{"a chart version, which is no commit, does not hold it", func(*testing.T, longHome) string { return "15.2.0" }, gitops.VerdictPending, notHeld},
		{"a later change of the block's file 200 commits back is named", func(t *testing.T, h longHome) string { return changeDB(t, h, map[string][]byte{dbPath: []byte("{}")}) }, gitops.VerdictPending, moved},
		{"a later change among 300 other files is named", func(t *testing.T, h longHome) string { return changeDB(t, h, many) }, gitops.VerdictPending, moved},
		{"a later change a further commit took back is named by that commit", func(t *testing.T, h longHome) string {
			changeDB(t, h, map[string][]byte{dbPath: []byte("{}")})
			return changeDB(t, h, map[string][]byte{dbPath: manifest(dbObj)})
		}, gitops.VerdictPending, moved},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newLongHome(t)
			running := tc.running(t, h)

			out, err := h.checkRunning(t, running)

			if err != nil || out.Verdict != tc.want || out.Revision != h.own || !strings.Contains(out.Detail, h.named(tc.detail)) {
				t.Errorf("Check(%s) with Argo CD at %s = %+v, %v; want %s naming %q", h.own, running, out, err, tc.want, h.named(tc.detail))
			}
		})
	}
}

func TestARevisionWhoseHistoryNamesNoCommitForTheBlocksFileIsNamedItself(t *testing.T) {
	ctx, h := context.Background(), newLongHome(t)
	merge := h.fake.landSiblings(1)
	h.healthyAt(merge)
	h.notify(h.sibling, "Succeeded", "Healthy", "")
	d := h.deployment()
	d.Repository = droppedHistory{h.github, merge}
	owned := func(context.Context, string) ([]string, error) { return d.Paths, nil }

	out, err := gitops.Check(ctx, d, h.own)
	_, revertErr := gitops.Revert(ctx, d.Repository, h.notes, gitops.BlockRevert{App: homeApp, Failed: h.own, Owned: owned, Message: "revert"})

	if want := "but commit " + merge + " after the block's own"; err != nil || out.Verdict != gitops.VerdictPending || !strings.Contains(out.Detail, want) {
		t.Errorf("Check = %+v, %v; want %s naming %q", out, err, gitops.VerdictPending, want)
	}
	if !errors.Is(revertErr, gitops.ErrHeadMoved) || h.fake.head() != merge {
		t.Errorf("Revert error = %v with head %s; want ErrHeadMoved and head still %s", revertErr, h.fake.head(), merge)
	}
}

func TestCheck_ReadsGitHubAsOftenAt400CommitsAsAt200(t *testing.T) {
	reads := map[int]int{}
	for _, distance := range []int{200, 400} {
		h := newLongHome(t)
		tip := h.fake.landSiblings(distance)
		before := h.fake.received()

		out, err := h.checkRunning(t, tip)

		if err != nil || out.Verdict != gitops.VerdictSucceeded {
			t.Errorf("Check %d commits behind = %+v, %v; want %s", distance, out, err, gitops.VerdictSucceeded)
		}
		reads[distance] = h.fake.received() - before
	}
	t.Logf("requests to GitHub by distance: %v", reads)
	if reads[200] != reads[400] {
		t.Errorf("Check made %d requests at 200 commits and %d at 400, want as many", reads[200], reads[400])
	}
}

func TestCheck_AFailedHistoryReadIsAnErrorAndNoVerdict(t *testing.T) {
	for _, request := range []string{"compare/", "commits?"} {
		h := newLongHome(t)
		tip := h.fake.landSiblings(1)
		h.fake.failOn = request

		out, err := h.checkRunning(t, tip)

		if err == nil || out.Verdict != gitops.VerdictPending {
			t.Errorf("Check with GitHub failing %s = %+v, %v; want an error and a pending verdict", request, out, err)
		}
	}
}
