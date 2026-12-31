package dockerhost_test

// A host that states facts answers each reader as its node report does, and a fact that is missing, too old or unreadable is a wait of its own, never an app that did not fail or a host that holds no data.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost/dockerhosttest"
	"github.com/mitstack-eu/block-kit/observe"
)

// recordedHost is one host with three apps, of which blog's last release failed and wiki's container is down.
const recordedHost = `{"host":{
 "capacity":{"allocatable":{"cpuMillis":3500,"memoryBytes":7516192768,"diskBytes":75161927680}},
 "agent":{"exitCode":0,"syncedCommit":"` + synced + `"},"probe":{"dir":"/usr/local/lib/host-probe"},
 "apps":{"shop":[{"container":"shop-web","subscription":"sub_shop","image":"example.org/shop@sha256:9f00","state":"running","health":"healthy"}],
  "blog":[{"container":"blog-web","subscription":"sub_blog","image":"example.org/blog@sha256:cd34","state":"running","health":"starting"}],
  "wiki":[{"container":"wiki-web","subscription":"sub_wiki","image":"example.org/wiki@sha256:ab12","state":"exited"}]},
 "releases":{"shop":{"subscription":"sub_shop","image":"example.org/shop@sha256:9f00","exitCode":0},
  "blog":{"subscription":"sub_blog","image":"example.org/blog@sha256:ef56","exitCode":3},"wiki":{}},
 "volumes":[{"app":"shop","block":"docker-app-slice"},{"app":"blog","block":"docker-app-slice"}],
 "backups":{"error":null,"runs":[
  {"app":"blog","block":"docker-app-slice","request":"final-7","result":"uploaded","at":"2026-11-02T03:00:00Z"},
  {"app":"shop","block":"docker-app-slice","request":"final-7","result":"uploaded","at":"2026-11-02T02:00:00Z"}]}}}`

var hostRead = received(39, recordedHost)

func hostFacts(api observe.FactsAPI) dockerhost.HostFacts {
	return dockerhost.HostFacts{API: api, Host: hostSub, Now: hostRead.ReceivedAt.Add(time.Minute)}
}

// factReaders is each reader of a host's facts and the fact it cannot answer without.
var factReaders = map[string]struct {
	needs string
	read  func(dockerhost.HostFacts, string) (string, error)
}{
	"Capacity": {contract.FactCapacity, func(h dockerhost.HostFacts, app string) (string, error) {
		got, err := h.Capacity(context.Background(), app)
		return fmt.Sprintf("%+v", got), err
	}},
	"SyncedCommit": {contract.FactAgent, func(h dockerhost.HostFacts, _ string) (string, error) {
		return h.SyncedCommit(context.Background())
	}},
	"ProbeDir": {contract.FactProbe, func(h dockerhost.HostFacts, _ string) (string, error) {
		return h.ProbeDir(context.Background())
	}},
	"AppContainers": {contract.ContainersFact("shop"), func(h dockerhost.HostFacts, app string) (string, error) {
		got, err := h.AppContainers(context.Background(), app)
		return withoutLogs(got), err
	}},
	"AppHealth": {contract.ContainersFact("shop"), func(h dockerhost.HostFacts, app string) (string, error) {
		unhealthy, waits, err := h.AppHealth(context.Background(), app, "sub_"+app, appCauses)
		return fmt.Sprintf("%+v %q", unhealthy, waits), err
	}},
	"AppRelease": {contract.ReleaseFact("shop"), func(h dockerhost.HostFacts, app string) (string, error) {
		got, err := h.AppRelease(context.Background(), app, "sub_"+app)
		return fmt.Sprintf("%+v", got), err
	}},
	"ReleaseAgainst": {contract.ReleaseFact("shop"), func(h dockerhost.HostFacts, app string) (string, error) {
		got, err := h.ReleaseAgainst(context.Background(), app, "sub_"+app, "example.org/blog@sha256:ef56")
		return fmt.Sprintf("%+v", got), err
	}},
}

func withoutLogs(containers []dockerhost.Container) string {
	for i := range containers {
		containers[i].Logs = nil
	}
	text, _ := json.Marshal(containers)
	return string(text)
}

func TestHostFacts_AnswerWhatTheNodeReportAnswersForTheSameHost(t *testing.T) {
	report := newest(t, hostRead)
	facts := hostFacts(dockerhosttest.FactsOf(t, hostRead))
	for _, app := range []string{"shop", "blog", "wiki"} {
		capacity, _ := dockerhost.Capacity(report, true, app)
		commit, _ := report.SyncedCommit()
		probe, _ := report.ProbeDir()
		containers, _ := report.AppContainers(app)
		unhealthy, waits, _ := report.AppHealth(app, "sub_"+app, appCauses)
		release, _ := report.AppRelease(app, "sub_"+app)
		asked, _ := report.ReleaseAgainst(app, "sub_"+app, "example.org/blog@sha256:ef56")
		for reader, want := range map[string]string{
			"Capacity": fmt.Sprintf("%+v", capacity), "SyncedCommit": commit, "ProbeDir": probe, "AppContainers": withoutLogs(containers),
			"AppHealth": fmt.Sprintf("%+v %q", unhealthy, waits), "AppRelease": fmt.Sprintf("%+v", release), "ReleaseAgainst": fmt.Sprintf("%+v", asked),
		} {
			if got, err := factReaders[reader].read(facts, app); got != want || err != nil {
				t.Errorf("%s of %s by facts = %s, %v; want the node report's %s", reader, app, got, err, want)
			}
		}
	}
	tooMuch := dockerhost.Ask{Part: "shop", Kind: "app", Size: dockerhost.Reservation{CPUMillis: 3501}}
	byFacts, byReport := facts.CheckRoom(t.Context(), tooMuch, dockerhost.Reservation{}), dockerhost.CheckRoom(report, true, tooMuch, dockerhost.Reservation{})
	if refused(byFacts) != "host-full" || byFacts.Error() != byReport.Error() {
		t.Errorf("CheckRoom of more than the host has by facts = %v; want the node report's %v", byFacts, byReport)
	}
}

func TestHostFacts_AFactThatIsMissingTooOldOrUnreadableIsAWaitThatNamesWhichAndNoAnswer(t *testing.T) {
	for name, tc := range map[string]struct {
		reason observe.FactReason
		spoil  func(facts dockerhosttest.Facts, needs string)
	}{
		"never stated": {observe.FactNeverStated, func(f dockerhosttest.Facts, needs string) { delete(f, needs) }},
		"too old": {observe.FactTooOld, func(f dockerhosttest.Facts, needs string) {
			f[needs] = contract.Fact{Name: needs, Value: f[needs].Value, At: hostRead.ReceivedAt.Add(-2 * time.Hour)}
		}},
		"unreadable": {observe.FactUnreadable, func(f dockerhosttest.Facts, needs string) {
			f[needs] = contract.Fact{Name: needs, Value: json.RawMessage(`{"exitStatus":1,"stderr":"docker does not answer"}`), At: hostRead.ReceivedAt}
		}},
	} {
		for reader, r := range factReaders {
			facts := dockerhosttest.FactsOf(t, hostRead)
			tc.spoil(facts, r.needs)

			got, err := r.read(hostFacts(facts), "shop")

			var missing *observe.FactNotReadError
			if !errors.As(err, &missing) || missing.Reason != tc.reason || missing.Name != r.needs || !waitsForSignal(err) {
				t.Errorf("%s with the fact %s %s = %s, %v; want a wait naming that fact and reason", reader, r.needs, name, got, err)
			}
		}
	}
}

func TestHostFacts_ReadTheNodeReportOnlyOfAHostThatNeverStatedItsAgent(t *testing.T) {
	older := map[string]contract.Fact{contract.FactAgent: {Name: contract.FactAgent, Value: json.RawMessage(`{}`), At: hostRead.ReceivedAt.Add(-9 * time.Hour)}}
	for name, tc := range map[string]struct {
		facts   dockerhosttest.Facts
		reports []observe.NodeReport
		reads   bool
	}{
		"a host that states no facts yet":        {dockerhosttest.Facts{}, []observe.NodeReport{hostRead}, true},
		"a host that stated its agent once":      {older, []observe.NodeReport{hostRead}, false},
		"a host that has sent nothing in either": {dockerhosttest.Facts{}, nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			facts := hostFacts(tc.facts)
			facts.Fallback = &hostReports{reports: tc.reports}

			dir, err := facts.ProbeDir(t.Context())

			if (dir == "/usr/local/lib/host-probe") != tc.reads || (err == nil) != tc.reads || !tc.reads && !waitsForSignal(err) {
				t.Errorf("ProbeDir of %s = %q, %v; want the node report read %v and a wait otherwise", name, dir, err, tc.reads)
			}
		})
	}
}

func TestHostFacts_OfAHostBindingWithNoSubscriptionOrAnAbsentHostReadNoFact(t *testing.T) {
	unbound, absent := hostFacts(nil), hostFacts(nil)
	unbound.Host = ""
	absent.Desired = attestedAbsent(hostSub)

	_, unboundErr := unbound.SyncedCommit(t.Context())
	_, absentErr := absent.Capacity(t.Context(), "shop")

	if refused(unboundErr) != "host-binding" || refused(absentErr) != "host-absent" {
		t.Errorf("an unbound host answers %v and an absent one %v; want refusals host-binding and host-absent", unboundErr, absentErr)
	}
}

func TestFinalBackup_ByFactsReadsOneAppsBackupsAndRemovesNothingOnAFactItCannotRead(t *testing.T) {
	recorded := dockerhosttest.FactsOf(t, hostRead)
	without := func(name string) dockerhosttest.Facts {
		facts := maps.Clone(recorded)
		delete(facts, name)
		return facts
	}
	for name, tc := range map[string]struct {
		facts dockerhosttest.Facts
		done  bool
		reads string
	}{
		"shop's own backup is stated":        {recorded, true, contract.FactVolumes + " " + contract.BackupsFact("shop")},
		"only the other apps' are stated":    {without(contract.BackupsFact("shop")), false, contract.FactVolumes + " " + contract.BackupsFact("shop")},
		"which volumes it holds is not read": {without(contract.FactVolumes), false, contract.FactVolumes},
	} {
		t.Run(name, func(t *testing.T) {
			asked, read := "", &askedFacts{Facts: tc.facts}

			done, err := finalBackup("final-7", &asked).DoneByFacts(t.Context(), hostFacts(read))

			var wait *handler.Waiting
			if done != tc.done || errors.As(err, &wait) == tc.done || asked != "" {
				t.Errorf("DoneByFacts = %v, %v, asking %q; want done %v, a wait otherwise and no new request", done, err, asked, tc.done)
			}
			if got := strings.Join(read.names, " "); got != tc.reads {
				t.Errorf("DoneByFacts read the facts %q; want %q alone", got, tc.reads)
			}
		})
	}
}

type askedFacts struct {
	dockerhosttest.Facts
	names []string
}

func (a *askedFacts) Fact(ctx context.Context, ask observe.FactAsk) (contract.Fact, error) {
	a.names = append(a.names, ask.Name)
	return a.Facts.Fact(ctx, ask)
}

func TestDatabase_OfAHostThatStatesFactsHoldsEveryDatabaseScenario(t *testing.T) {
	db := storeDB()
	db.Facts = dockerhosttest.Facts{}

	dockerhosttest.AssertDatabase(t, db)
}

func TestDatabase_OfAHostThatStatesFactsTakesAFailingContainersOutputFromTheNodeReportWhenItCanBeRead(t *testing.T) {
	crashed := map[string]any{"state": "exited", "logs": "LOG: ready\nFATAL: password authentication failed\n"}
	unwell := map[string]any{"health": "unhealthy", "healthCheck": map[string]any{"output": "no answer on port 7000"}}
	for name, tc := range map[string]struct {
		container   map[string]any
		neverActive bool
		reports     error
		state       contract.State
		says        string
	}{
		"a container that never read active and exited": {container: crashed, neverActive: true, state: contract.Unknown, says: "shop-store reads exited: FATAL: password authentication failed"},
		"a container whose health check fails":          {container: unwell, state: contract.Present, says: `shop-store reads unhealthy, and its health check said "no answer on port 7000"`},
		"a container whose reports cannot be read":      {container: unwell, reports: errors.New("the platform answered 503"), state: contract.Present, says: "shop-store reads unhealthy"},
	} {
		t.Run(name, func(t *testing.T) {
			db := storeDB()
			db.Facts = dockerhosttest.Facts{}
			e := dockerhosttest.NewDatabase(t, db)
			d := e.Desired("shop", nil)
			e.Land(t, d)
			e.Containers["shop"], d.NeverActive = tc.container, tc.neverActive
			if tc.reports != nil {
				e.DB.Reports = &hostReports{err: tc.reports}
			}

			obs := e.Observe(t, d)

			detail := obs.StatusDetail
			if obs.Unhealthy != nil {
				detail = obs.Unhealthy.Detail
			}
			if obs.State != tc.state || !strings.HasSuffix(detail, tc.says) {
				t.Errorf("ObserveResource = %+v; want %s ending in %q", obs, tc.state, tc.says)
			}
		})
	}
}

// volumesReadEarlier states the host's volumes as read before its agent's newest sync.
type volumesReadEarlier struct{ *dockerhosttest.Host }

func (h volumesReadEarlier) Fact(ctx context.Context, ask observe.FactAsk) (contract.Fact, error) {
	fact, err := h.Host.Fact(ctx, ask)
	if ask.Name == contract.FactVolumes {
		fact.At = fact.At.Add(-time.Minute)
	}
	return fact, err
}

func TestWebContainer_RemovedWithNoVolumeStatedWaitsForVolumesReadSinceTheAgentsSync(t *testing.T) {
	h, w := newWiki(t)
	w.Facts, w.Reports = volumesReadEarlier{h}, nil
	landWiki(t, w, "notes")

	early := w.Remove(t.Context(), wikiDesired("notes"))
	kept := len(h.Under("notes"))
	w.Facts = h
	since := w.Remove(t.Context(), wikiDesired("notes"))

	if !waitsForSignal(early) || kept != len(wikiFiles) || since != nil || len(h.Under("notes")) != 0 {
		t.Errorf("Remove with volumes read before the sync = %v keeping %d files, and since it = %v keeping %d; want a wait keeping %d and then none", early, kept, since, len(h.Under("notes")), len(wikiFiles))
	}
}

func TestWebContainer_OfAHostThatStatesFactsKeepsEveryFileWhileAFactCannotBeRead(t *testing.T) {
	h, w := newWiki(t)
	w.Facts, w.Reports = h, nil
	landWiki(t, w, "notes")
	h.Volumes["notes"] = true

	running, runErr := w.Observe(t.Context(), wikiDesired("notes"), wikiCauses)
	h.Silent = true
	silent, silentErr := w.Observe(t.Context(), wikiDesired("notes"), wikiCauses)
	kept := w.Remove(t.Context(), wikiDesired("notes"))

	if running.State != contract.Present || runErr != nil || silent.State != contract.Unknown || silentErr != nil {
		t.Errorf("Observe = %+v, %v and of a silent host %+v, %v; want present and then unknown", running, runErr, silent, silentErr)
	}
	var wait *handler.Waiting
	if !errors.As(kept, &wait) || len(h.Under("notes")) != len(wikiFiles) {
		t.Errorf("Remove from a silent host = %v leaving %v; want a wait with every file kept", kept, paths(h.Under("notes")))
	}
}
