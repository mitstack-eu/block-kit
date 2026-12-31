// Package gitops, an optional helper, commits the Kubernetes files a block renders to its GitOps repository on GitHub
// and judges the deploy by the objects those files declare, as the cluster's node reports show Argo CD applied them.
package gitops

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

// Deployment is one block's deploy into an Argo CD Application with the sources its verdict reads, each required but Facts and Desired, whose zero VerbAt lets every report count.
type Deployment struct {
	Repository    Repository
	Notifications Notifications
	// NodeReports may be nil beside Facts, which are then all the verdict reads of the cluster.
	NodeReports observe.NodeReportsAPI
	// Facts, when set, is read in place of NodeReports, which is then asked only about a cluster that never stated the Application's fact.
	Facts   observe.FactsAPI
	Desired contract.Desired
	// Application is the Argo CD Application that applies the block's files, as an identity's argocdApplication names it.
	Application string
	// Cluster is the subscription whose node reports carry Application, as an identity's clusterSubscription names it.
	Cluster string
	// Paths are the files the block owns, whose Kubernetes objects are what the verdict judges, and Deploy fills them from the files it commits.
	Paths []string
}

// Outcome is a verdict on the block's own commit and what it rests on.
type Outcome struct {
	Verdict Verdict
	// Revision is the one handed to Check when Argo CD notified a sync of it, and otherwise the block's own commit, the newest at or before it that changed one of its paths.
	Revision string
	// Judged is the revision the node report shows Argo CD compared, Revision or a later one holding its files as Revision does, and "" until a report counts.
	Judged string
	// Notification is the newest notification Check found at a revision holding the block's files as Revision does, the zero value when it found none.
	Notification Notification
	// Detail says what the verdict rests on, naming the object and Argo CD's message, or what a pending verdict waits for.
	Detail string
}

// Check judges the block's commit at revision by the objects d.Paths declare, as the newest node report of d.Cluster made since the verb shows them in d.Application at that commit or a later revision in which no commit changed one of d.Paths, or in a ReadOnly request one whose d.Paths are the same, since Argo CD notifies only of the whole Application.
func Check(ctx context.Context, d Deployment, revision string) (Outcome, error) {
	pending := Outcome{Verdict: VerdictPending, Revision: revision}
	if err := d.complete(revision); err != nil {
		return pending, err
	}
	line, err := lineageOf(ctx, d, revision)
	if err != nil {
		return pending, err
	}
	j := judgement{d: d, line: line, own: line.own}
	if j.notice, err = j.readNotice(ctx, revision); err != nil {
		return Outcome{Verdict: VerdictPending, Revision: j.own}, err
	}
	j.revision = j.own
	if j.notice.exact {
		j.revision = revision
	}
	out, err := j.fromReport(ctx)
	if why := j.notice.describe(d.Application, j.own); why != "" && err == nil {
		out.Detail += "; " + why
	}
	return out, err
}

func (d Deployment) complete(revision string) error {
	switch {
	case revision == "":
		return errors.New("gitops: no revision to judge")
	case d.Repository == nil || d.Notifications == nil || d.NodeReports == nil && d.Facts == nil || d.Application == "" || d.Cluster == "" || len(d.Paths) == 0:
		return errors.New("gitops: a verdict needs the repository, the notifications, the node reports or the facts, the Argo CD Application, the cluster subscription and the block's paths")
	}
	return nil
}

type judgement struct {
	d             Deployment
	line          lineage
	own, revision string
	notice        notice
}

// notice is the newest notification Check found, and whether its revision holds the block's files as its own commit does.
type notice struct {
	n            Notification
	found, holds bool
	exact        bool
	moved, path  string
}

func (j judgement) readNotice(ctx context.Context, revision string) (notice, error) {
	for i, at := range slices.Compact([]string{revision, j.own}) {
		n, ok, err := j.d.Notifications.Latest(ctx, j.d.Application, at)
		if err != nil || ok {
			return notice{n: n, found: ok, holds: ok, exact: i == 0}, err
		}
	}
	n, ok, err := j.d.Notifications.Latest(ctx, j.d.Application, "")
	if err != nil || !ok {
		return notice{}, err
	}
	out := notice{n: n, found: true}
	s, err := j.line.standing(ctx, n.Revision)
	out.moved, out.path, out.holds = s.moved, s.path, s.after && s.moved == ""
	return out, err
}

func (n notice) failedSync() bool {
	return n.holds && (n.n.Phase == "Error" || n.n.Phase == "Failed")
}

func (n notice) describe(app, own string) string {
	switch {
	case !n.found:
		return fmt.Sprintf("Argo CD has sent no notification of %s", app)
	case n.moved != "":
		return fmt.Sprintf("Argo CD's newest notification of %s is at %s, but commit %s after the block's own %s changed %s", app, n.n.Revision, n.moved, own, n.path)
	case !n.holds:
		return fmt.Sprintf("Argo CD sent no notification of %s at %s or a later revision holding the block's files, and its newest is at %s", app, own, n.n.Revision)
	}
	return ""
}

// fromReport reads the Application from the newest counting node report and judges the objects the block's files declare.
func (j judgement) fromReport(ctx context.Context) (Outcome, error) {
	out := Outcome{Verdict: VerdictPending, Revision: j.revision}
	if j.notice.holds {
		out.Notification = j.notice.n
	}
	app, why, err := j.d.shownApplication(ctx)
	if err != nil {
		return out, err
	}
	if why != "" {
		out.Detail = fmt.Sprintf("cluster subscription %s: %s", j.d.Cluster, why)
		return out, nil
	}
	if why, err = j.counts(ctx, app); why != "" || err != nil {
		out.Detail = why
		return out, err
	}
	out.Judged = app.Revision
	out.Verdict, why, err = j.judgeObjects(ctx, app)
	out.Detail = fmt.Sprintf("Argo CD Application %s at %s: %s", j.d.Application, app.Revision, why)
	return out, err
}

func (d Deployment) shownApplication(ctx context.Context) (observe.Application, string, error) {
	reported := observe.NodeReported{API: d.NodeReports, Newest: 2}
	if d.Facts == nil {
		app, why, err := reported.ArgoCDApplication(ctx, d.Desired, d.Cluster, d.Application)
		if err != nil {
			err = fmt.Errorf("gitops: reading the node reports of %s: %w", d.Cluster, err)
		}
		return app, why, err
	}
	app, why, err := observe.FactReported{API: d.Facts, Fallback: reported}.ArgoCDApplication(ctx, d.Desired, d.Cluster, d.Application)
	if err != nil {
		err = fmt.Errorf("gitops: reading the facts of %s: %w", d.Cluster, err)
	}
	return app, why, err
}

// counts says why the report's Application is no view of the block's commit, "" when it is one.
func (j judgement) counts(ctx context.Context, app observe.Application) (string, error) {
	switch {
	case app.RevisionUnread:
		return fmt.Sprintf("the newest node report carries no revision of Argo CD Application %s, as a report of an earlier talos-cluster-kit release does", j.d.Application), nil
	case app.Revision == "":
		return fmt.Sprintf("the newest node report gives Argo CD Application %s no revision to judge, as it does before Argo CD's first comparison and for an Application with several sources", j.d.Application), nil
	}
	s, err := j.line.standing(ctx, app.Revision)
	if err != nil {
		return "", err
	}
	if why := s.unheld(j.own); why != "" {
		return fmt.Sprintf("the newest node report shows Argo CD Application %s at %s, %s", j.d.Application, app.Revision, why), nil
	}
	if app.Objects == nil {
		return fmt.Sprintf("the newest node report carries no list of the objects Argo CD Application %s applied, as a report cut to fit its size does", j.d.Application), nil
	}
	return "", nil
}

func (j judgement) judgeObjects(ctx context.Context, app observe.Application) (Verdict, string, error) {
	// Both revisions hold the block's files alike, and a request keeps each listing, so one that waits lists its own commit alone while the Application's revision moves on.
	running := j.own
	if _, listed := listAhead(ctx, j.d.Repository, app.Revision, 1); listed.whole {
		running = app.Revision
	}
	declared, err := objectsAt(ctx, j.d.Repository, running, j.d.Paths)
	if err != nil {
		return VerdictPending, "", err
	}
	listed := make([]*observe.AppliedObject, len(declared))
	for i, o := range declared {
		listed[i] = find(app, o)
	}
	if verdict, why := j.failed(app, declared, listed); verdict == VerdictFailed {
		return verdict, why, nil
	}
	for i, o := range declared {
		if why := notReady(app, o, listed[i]); why != "" {
			return VerdictPending, why, nil
		}
	}
	return j.removedGone(ctx, app, running, declared)
}

// failed names the first object reading Degraded, or beside a failed sync Argo CD notified, the first not Synced.
func (j judgement) failed(app observe.Application, declared []Object, listed []*observe.AppliedObject) (Verdict, string) {
	for i, o := range declared {
		if listed[i] != nil && listed[i].Health.Status == "Degraded" {
			return VerdictFailed, fmt.Sprintf("%s reads Degraded%s", o, withMessage(listed[i].Health.Message))
		}
	}
	if !j.notice.failedSync() {
		return VerdictPending, ""
	}
	n := j.notice.n
	for i, o := range declared {
		if listed[i] == nil || listed[i].Sync != "Synced" {
			return VerdictFailed, fmt.Sprintf("Argo CD's sync at %s ended in phase %s%s, and %s", n.Revision, n.Phase, withMessage(n.Message), notReady(app, o, listed[i]))
		}
	}
	return VerdictPending, ""
}

// notReady says why an object the block declares keeps its commit pending, "" once it reads Synced and Healthy or with no health check.
func notReady(app observe.Application, o Object, got *observe.AppliedObject) string {
	switch {
	case got == nil:
		return unlisted(app, o)
	case got.Sync != "Synced":
		return fmt.Sprintf("%s reads sync %s", o, got.Sync)
	case got.Health.Status == observe.HealthUnknown:
		return fmt.Sprintf("%s carries no health, as a report of an earlier talos-cluster-kit release does", o)
	case got.Health.Status != "" && got.Health.Status != "Healthy":
		return fmt.Sprintf("%s reads health %s%s", o, got.Health.Status, withMessage(got.Health.Message))
	}
	return ""
}

// removedGone succeeds once no object the block's files declared before its own commit, and no longer do, is among those the Application applied, and never on a commit that declares and removes none; declared is what running, a revision holding the files as own does, declares.
func (j judgement) removedGone(ctx context.Context, app observe.Application, running string, declared []Object) (Verdict, string, error) {
	before, err := j.changedObjectsBefore(ctx, running)
	if err != nil {
		return VerdictPending, "", err
	}
	removed := slices.DeleteFunc(before, func(o Object) bool { return slices.Contains(declared, o) })
	if len(declared) == 0 && len(removed) == 0 {
		return VerdictPending, fmt.Sprintf("the block's files at %s declare no Kubernetes object, and the commit removed none, so no report can show its deploy", j.own), nil
	}
	for _, o := range removed {
		if find(app, o) != nil {
			return VerdictPending, fmt.Sprintf("%s, which the commit removed, is still among the objects it applied", o), nil
		}
	}
	return VerdictSucceeded, fmt.Sprintf("each of the %d objects the block's files declare reads Synced, and Healthy or with no health check, and none of the %d it removed is applied", len(declared), len(removed)), nil
}

// unlisted says the Application applied no object o names, and names the namespace it applied one of o's kind and name in when o's manifest names none, since Argo CD lists an object its manifest leaves to the Application's namespace under that namespace.
func unlisted(app observe.Application, o Object) string {
	why := fmt.Sprintf("%s is not among the objects it applied", o)
	if o.Namespace != "" {
		return why
	}
	for _, got := range app.Objects {
		if got.Group == o.Group && got.Kind == o.Kind && got.Name == o.Name && got.Namespace != "" {
			return why + fmt.Sprintf(", though it applied that kind and name in namespace %s, which the block's manifest must name as metadata.namespace", got.Namespace)
		}
	}
	return why
}

func withMessage(message string) string {
	if message == "" {
		return ""
	}
	return ": " + message
}

func find(app observe.Application, o Object) *observe.AppliedObject {
	for i, got := range app.Objects {
		if got.Group == o.Group && got.Kind == o.Kind && got.Namespace == o.Namespace && got.Name == o.Name {
			return &app.Objects[i]
		}
	}
	return nil
}

// changedObjectsBefore reads the objects declared before the block's own commit by each of its files that commit changed, which names a linked directory it removed and none of its files, or that running's listing cannot settle, such as a link, since any other file declares what it still does; running is a revision holding the files as own does.
func (j judgement) changedObjectsBefore(ctx context.Context, running string) ([]Object, error) {
	repo := j.d.Repository
	parent, changed, err := repo.Changed(ctx, j.own)
	if err != nil {
		return nil, fmt.Errorf("gitops: reading the parent of %s: %w", j.own, err)
	}
	paths := j.d.Paths
	ctx, listed := listAhead(ctx, repo, running, len(paths))
	if len(changed) < ghapi.MaxCommitFiles {
		paths = slices.DeleteFunc(slices.Clone(paths), func(path string) bool {
			_, settled := listed.blob(path)
			return settled && !slices.ContainsFunc(changed, func(c string) bool { return strings.HasPrefix(path+"/", c+"/") })
		})
	}
	var objects []Object
	for _, path := range paths {
		before, err := beforeCommit(ctx, repo, commitRead{own: j.own, parent: parent, running: running}, path)
		if err != nil {
			return nil, err
		}
		declared, err := before.objects(parent)
		if err != nil {
			return nil, err
		}
		objects = append(objects, declared...)
	}
	return objects, nil
}

// commitRead is a commit, its parent and a revision holding the read files as the commit does.
type commitRead struct{ own, parent, running string }

// beforeCommit takes the commit's change of path back from its content, or reads path at the parent when the repository has no patch that proves it.
func beforeCommit(ctx context.Context, repo Repository, c commitRead, path string) (File, error) {
	if r, ok := repo.(undoer); ok {
		content, held, err := readAt(ctx, repo, c.running, path)
		if err != nil {
			return File{}, err
		}
		before, known, err := r.undo(ctx, c.own, File{Path: path, Content: content, Held: held})
		if err != nil || known {
			return before, err
		}
	}
	content, held, err := readAt(ctx, repo, c.parent, path)
	return File{Path: path, Content: content, Held: held}, err
}

// objectsAt reads the objects each of paths declares at revision, passing over a path revision does not hold.
func objectsAt(ctx context.Context, repo Repository, revision string, paths []string) ([]Object, error) {
	ctx, _ = listAhead(ctx, repo, revision, len(paths))
	var objects []Object
	for _, path := range paths {
		content, held, err := readAt(ctx, repo, revision, path)
		if err != nil {
			return nil, err
		}
		declared, err := File{Path: path, Content: content, Held: held}.objects(revision)
		if err != nil {
			return nil, err
		}
		objects = append(objects, declared...)
	}
	return objects, nil
}

// objects reads what f declares, nothing when revision does not hold it.
func (f File) objects(revision string) ([]Object, error) {
	if !f.Held {
		return nil, nil
	}
	declared, err := Objects(f.Content)
	if err != nil {
		return nil, fmt.Errorf("gitops: reading the objects %s declares at %s: %w", f.Path, revision, err)
	}
	return declared, nil
}

// Wait checks the commit every poll until the verdict is no longer pending, and a failed deploy is an outcome, not an error.
func Wait(ctx context.Context, d Deployment, revision string, poll time.Duration) (Outcome, error) {
	if poll <= 0 {
		return Outcome{Verdict: VerdictPending}, errors.New("gitops: the poll interval must be positive")
	}
	last := Outcome{Verdict: VerdictPending}
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return last, ctx.Err()
		case <-timer.C:
		}
		out, err := Check(ctx, d, revision)
		if err != nil || out.Verdict != VerdictPending {
			return out, err
		}
		last = out
		timer.Reset(poll)
	}
}
