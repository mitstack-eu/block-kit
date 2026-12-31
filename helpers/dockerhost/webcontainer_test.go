package dockerhost_test

// A WebContainer lands one container with a web address and one kept folder in a directory of its own, at most once per host.

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost/dockerhosttest"
	"github.com/mitstack-eu/block-kit/observe"
)

const (
	wikiBlock = "org-wiki"
	wikiSub   = "sub_wiki"
	wikiImage = "example.org/wiki:1.4@sha256:0f9e"
)

var (
	wikiCauses = dockerhost.ContainerCauses{NotRunning: "the wiki is not running", Unhealthy: "the wiki reads unhealthy"}
	wikiFiles  = []string{"notes/org-wiki.backup", "notes/org-wiki.compose.yaml", "notes/reservations/org-wiki.json", "notes/route.caddy"}
)

func newWiki(t *testing.T) (*dockerhosttest.Host, dockerhost.WebContainer) {
	t.Helper()
	h := dockerhosttest.New(t, dockerhosttest.Repo, dockerhosttest.Sub, wikiBlock, wikiBlock)
	return h, dockerhost.WebContainer{
		Block: wikiBlock, Resource: "wiki", Kind: "wiki", Image: wikiImage, Port: 8080, DataDir: "/srv/pages", DiskBytes: 5 * gib,
		Reports: h, GitHub: h.GitHub, Now: func() time.Time { return time.Unix(1793620800, 0) },
	}
}

func wikiDesired(app string) contract.Desired {
	return contract.Desired{
		Identity: contract.Identity{SubscriptionID: wikiSub, BlockID: wikiBlock, OrgID: "org_0123456789ab"},
		Params:   map[string]string{"appName": app},
		Secrets:  map[string]map[string]string{"github": {"token": dockerhosttest.Token, "owner": dockerhosttest.Owner}},
		Bindings: map[string]map[string]string{"host": dockerhosttest.Requirements()["host"]["hetzner.docker-host"]},
	}
}

func wikiAsk(app string) dockerhost.WebContainerAsk {
	return dockerhost.WebContainerAsk{
		Hostname: app + ".apps.example.org", CPUMillis: 500, MemoryBytes: gib / 2,
		Environment: map[string]string{"WIKI_CLIENT": "pays$5"},
	}
}

func landWiki(t *testing.T, w dockerhost.WebContainer, app string) {
	t.Helper()
	identity, err := w.Land(context.Background(), wikiDesired(app), wikiAsk(app))
	if err != nil {
		t.Fatalf("Land(%s) = %v; want it landed", app, err)
	}
	if want := wikiIdentity(app); !maps.Equal(identity, want) {
		t.Errorf("Land(%s) answers the identity %v; want %v", app, identity, want)
	}
}

func wikiIdentity(app string) map[string]string {
	return map[string]string{"repo": dockerhosttest.Repo, "app": app, "host": dockerhosttest.Sub}
}

// recordedWiki asks for app while the platform holds the identity an earlier Land answered for notes.
func recordedWiki(app string) contract.Desired {
	d := wikiDesired(app)
	d.RecordedResources = map[string]contract.RecordedResource{"wiki": {Identity: wikiIdentity("notes")}}
	return d
}

// heldBySub is the compose file another subscription's wiki has under app.
func heldBySub(app, sub string) map[string]string {
	return map[string]string{app + "/org-wiki.compose.yaml": `{"services":{"org-wiki":{"labels":{"mitstack.dev/subscription":"` + sub + `"}}}}`}
}

// appRoute is the route an app of the same name writes over the wiki's.
var appRoute = map[string]string{"notes/route.caddy": "notes.apps.example.org {\n  reverse_proxy notes-web:8080\n}\n"}

func paths(files map[string]string) []string { return slices.Sorted(maps.Keys(files)) }

func canonical(t *testing.T, text string) string {
	t.Helper()
	var v any
	if err := json.Unmarshal([]byte(text), &v); err != nil {
		t.Fatalf("%q does not parse: %v", text, err)
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		t.Fatalf("encoding %v: %v", v, err)
	}
	return string(out)
}

func TestWebContainer_LandsOneDirectoryWithItsContainerRouteSizedVolumeAndDailyBackup(t *testing.T) {
	h, w := newWiki(t)

	landWiki(t, w, "notes")

	if got := paths(h.Under("notes")); !slices.Equal(got, wikiFiles) {
		t.Fatalf("notes holds %v; want %v alone", got, wikiFiles)
	}
	const wantCompose = `{
		"services": {"org-wiki": {
			"image": "example.org/wiki:1.4@sha256:0f9e",
			"container_name": "notes-org-wiki",
			"restart": "unless-stopped",
			"cpus": 0.5, "mem_limit": 536870912, "memswap_limit": 536870912,
			"environment": {"WIKI_CLIENT": "pays$$5"},
			"volumes": [
				{"type": "bind", "source": "/usr/local/lib/host-probe", "target": "/mitstack-probe", "read_only": true, "bind": {"create_host_path": false}},
				{"type": "volume", "source": "org-wiki-data", "target": "/srv/pages"}
			],
			"healthcheck": {"test": ["CMD", "/mitstack-probe/mitstack-probe", "http://127.0.0.1:8080/"],
				"interval": "30s", "timeout": "5s", "retries": 5, "start_period": "60s"},
			"security_opt": ["no-new-privileges:true"],
			"labels": {"mitstack.dev/subscription": "sub_wiki", "mitstack.dev/resource": "wiki", "mitstack.dev/app": "notes"},
			"networks": ["default"]
		}},
		"networks": {"default": {"name": "app-notes"}},
		"volumes": {"org-wiki-data": {"labels": {"eu.mitstack.size": "5GiB"}}}
	}`
	if got, want := canonical(t, h.Main()["notes/org-wiki.compose.yaml"]), canonical(t, wantCompose); got != want {
		t.Errorf("the compose file reads\n%s\nwant\n%s", got, want)
	}
	for path, want := range map[string]string{
		"notes/route.caddy":                "notes.apps.example.org {\n  encode zstd gzip\n  reverse_proxy notes-org-wiki:8080\n}\n",
		"notes/org-wiki.backup":            "volumes=org-wiki-data\nevery=24h\n",
		"notes/reservations/org-wiki.json": `{"cpuMillis":500,"memoryBytes":536870912,"diskBytes":5368709120}` + "\n",
	} {
		if got := h.Main()[path]; got != want {
			t.Errorf("%s reads %q; want %q", path, got, want)
		}
	}
	if got := h.Message("main"); !strings.Contains(got, "\n\nMitstack-Subscription: sub_wiki\n") {
		t.Errorf("the commit reads %q; want it to name the subscription", got)
	}
}

func TestWebContainer_RunsTheCommandItNamesWordForWordAndTheImagesOwnOtherwise(t *testing.T) {
	for name, command := range map[string][]string{
		"the image's own":            nil,
		"a list with a shell's text": {"sh", "-c", `echo "$HOME" > /srv/pages/a b`},
	} {
		t.Run(name, func(t *testing.T) {
			h, w := newWiki(t)
			w.Command = command

			landWiki(t, w, "notes")

			var c struct {
				Services map[string]struct{ Command []string }
			}
			if err := json.Unmarshal([]byte(h.Main()["notes/org-wiki.compose.yaml"]), &c); err != nil {
				t.Fatalf("the compose file does not parse: %v", err)
			}
			var ran []string
			for _, word := range c.Services["org-wiki"].Command {
				ran = append(ran, strings.ReplaceAll(word, "$$", "$"))
			}
			if !slices.Equal(ran, command) || strings.Count(strings.Join(c.Services["org-wiki"].Command, " "), "$$") != strings.Count(strings.Join(command, " "), "$") {
				t.Errorf("the command reads %q; want %q with each $ doubled for Compose", c.Services["org-wiki"].Command, command)
			}
		})
	}
}

func TestWebContainer_RefusesWhatItCannotLandAndACheckBeforehandAnswersTheSame(t *testing.T) {
	for _, tc := range []struct {
		name, class, says string
		host              func(*dockerhosttest.Host)
		landedAt          int64
		ask               func(*dockerhost.WebContainerAsk)
	}{
		{name: "a name an app holds", class: "app-taken", says: `the host already runs something named "notes"`,
			host: func(h *dockerhosttest.Host) { h.Set(map[string]string{"notes/compose.yaml": "services: {}\n"}) }},
		{name: "a name another subscription's wiki holds", class: "app-taken", says: `the host already runs something named "notes"`,
			host: func(h *dockerhosttest.Host) { h.Set(heldBySub("notes", "sub_first")) }},
		{name: "a second wiki on one host", class: "one-per-host", says: `the host already runs one wiki, named "first"`,
			host: func(h *dockerhosttest.Host) { h.Set(heldBySub("first", "sub_first")) }},
		{name: "a host without room", class: "host-full", says: "notes asks for 0.5 vCPU, 512 MiB and 5 GiB of disk; give the wiki less",
			host: func(h *dockerhosttest.Host) { h.Allocatable.MemoryBytes = gib / 4 }},
		{name: "a host that takes no backups", class: "host-takes-no-backups", says: "the host holds no backup public key",
			host: func(h *dockerhosttest.Host) { h.BackupError = "the host holds no backup public key" }},
		{name: "a host release that copies no health probe", class: "host-release", says: "names no copy of the health probe",
			host: func(h *dockerhosttest.Host) { h.Probe = nil }},
		{name: "a host that could not copy its health probe", class: "host-probe", says: "no space left",
			host: func(h *dockerhosttest.Host) { h.Probe = map[string]any{"error": "no space left"} }},
		{name: "a probe at a relative path", class: "host-probe", says: `"probes" as its health probe's directory`,
			host: func(h *dockerhosttest.Host) { h.Probe = map[string]any{"dir": "probes"} }},
		{name: "a kept folder made at another size", class: "disk-fixed", says: "made at 10GiB, and the host cannot resize it to 5GiB", landedAt: 10 * gib},
		{name: "a route another container has taken over since", class: "app-taken", says: "notes/route.caddy serves another container", landedAt: 5 * gib,
			host: func(h *dockerhosttest.Host) { h.Set(appRoute) }},
		{name: "a hostname the edge cannot serve", class: "invalid-param", says: `"notes" is not a lowercase hostname`,
			ask: func(a *dockerhost.WebContainerAsk) { a.Hostname = "notes" }},
		{name: "a hostname another app's route serves", class: "hostname-taken", says: `"shop" already serves notes.apps.example.org`,
			host: func(h *dockerhosttest.Host) {
				h.Set(map[string]string{"shop/route.caddy": "shop.example.org {\n  respond 204\n}\nnotes.apps.example.org {\n  respond 204\n}\n"})
			}},
		{name: "files left without a container by a subscription it has no record of", class: "app-taken", says: `the host already runs something named "notes"`,
			host: func(h *dockerhosttest.Host) { h.Set(map[string]string{"notes/org-wiki.backup": "every=24h\n"}) }},
		{name: "a compose file nobody can read", says: "notes/org-wiki.compose.yaml names no subscription",
			host: func(h *dockerhosttest.Host) { h.Set(map[string]string{"notes/org-wiki.compose.yaml": "services: {\n"}) }},
		{name: "no processor share", says: "CPUMillis is 0", ask: func(a *dockerhost.WebContainerAsk) { a.CPUMillis = 0 }},
		{name: "less than no memory", says: "MemoryBytes is -1", ask: func(a *dockerhost.WebContainerAsk) { a.MemoryBytes = -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, w := newWiki(t)
			if tc.landedAt != 0 {
				earlier := w
				earlier.DiskBytes = tc.landedAt
				landWiki(t, earlier, "notes")
			}
			if tc.host != nil {
				tc.host(h)
			}
			ask := wikiAsk("notes")
			if tc.ask != nil {
				tc.ask(&ask)
			}
			held := h.Main()

			checked := w.Check(context.Background(), wikiDesired("notes"), ask)
			_, landed := w.Land(context.Background(), wikiDesired("notes"), ask)

			for verb, err := range map[string]error{"Check": checked, "Land": landed} {
				if err == nil || refused(err) != tc.class || !strings.Contains(err.Error(), tc.says) {
					t.Errorf("%s = %v; want a %q refusal naming %q", verb, err, tc.class, tc.says)
				}
			}
			if got := h.Main(); !maps.Equal(got, held) {
				t.Errorf("a refused subscribe left the host holding %v; want it as it was, %v", paths(got), paths(held))
			}
		})
	}
}

func TestWebContainer_RefusesAnotherHostOrNameSinceItsKeptFolderWouldStayBehind(t *testing.T) {
	for _, tc := range []struct{ app, recorded, as, class, says string }{
		{app: "notes", recorded: "repo", as: dockerhosttest.Owner + "/first-host", class: "host-fixed", says: "/first-host"},
		{app: "notes", recorded: "host", as: "sub_first_host", class: "host-fixed", says: "sub_first_host"},
		{app: "renamed", recorded: "app", as: "notes", class: "name-fixed", says: `keep the name "notes"`},
	} {
		h, w := newWiki(t)
		h.Set(heldBySub("notes", wikiDesired("notes").SubscriptionID))
		d := recordedWiki(tc.app)
		d.RecordedResources["wiki"].Identity[tc.recorded] = tc.as

		checked := w.Check(context.Background(), d, wikiAsk(tc.app))
		_, landed := w.Land(context.Background(), d, wikiAsk(tc.app))

		for verb, err := range map[string]error{"Check": checked, "Land": landed} {
			if refused(err) != tc.class || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("%s = %v; want a %s refusal saying %q", verb, err, tc.class, tc.says)
			}
		}
		if len(h.Writes()) != 0 {
			t.Errorf("the refused %s wrote %v; want nothing", tc.class, h.Writes())
		}
	}
}

func TestWebContainer_WaitsForAHostThatHasNotReportedItsRoomOrCopiedItsProbeYet(t *testing.T) {
	for name, host := range map[string]func(*dockerhosttest.Host){
		"no report yet":       func(h *dockerhosttest.Host) { h.Silent = true },
		"no probe copied yet": func(h *dockerhosttest.Host) { h.Probe = map[string]any{"dir": nil, "error": nil} },
	} {
		t.Run(name, func(t *testing.T) {
			h, w := newWiki(t)
			host(h)

			_, err := w.Land(context.Background(), wikiDesired("notes"), wikiAsk("notes"))

			if !waitsForSignal(err) || len(h.Under("notes")) != 0 {
				t.Errorf("Land = %v leaving %v; want a wait for the host's next report and nothing written", err, paths(h.Under("notes")))
			}
		})
	}
}

func TestWebContainer_ACheckWritesNothingAndARepeatedLandCommitsOnlyWhatChanged(t *testing.T) {
	ctx := context.Background()
	h, w := newWiki(t)
	if err := w.Check(contract.WithReadOnly(ctx), wikiDesired("notes"), wikiAsk("notes")); err != nil || len(h.Writes()) != 0 {
		t.Fatalf("Check on a host with room = %v after %d writes; want nil and none", err, len(h.Writes()))
	}
	landWiki(t, w, "notes")
	head := h.Head()

	landWiki(t, w, "notes")
	if h.Head() != head {
		t.Errorf("landing the same wiki again moved main; want no commit")
	}

	h.Set(map[string]string{"notes/org-wiki.backup-request": "final-1\n"})
	more := wikiAsk("notes")
	more.MemoryBytes = gib
	if _, err := w.Land(ctx, wikiDesired("notes"), more); err != nil {
		t.Fatalf("Land with more memory = %v; want it landed", err)
	}
	if got := h.Main(); !strings.Contains(got["notes/org-wiki.compose.yaml"], `"mem_limit": 1073741824`) || !slices.Equal(paths(h.Under("notes")), wikiFiles) {
		t.Errorf("notes holds %v; want 1 GiB of memory and the older removal's backup request gone", h.Under("notes"))
	}
}

func TestWebContainer_ALostComposeFileReadsUnknownUntilTheNextLandWritesItAgain(t *testing.T) {
	ctx := context.Background()
	h, w := newWiki(t)
	landWiki(t, w, "notes")
	h.Remove("notes/org-wiki.compose.yaml")

	obs, err := w.Observe(ctx, recordedWiki("notes"), wikiCauses)
	if err != nil || obs.State != contract.Unknown || !strings.Contains(obs.StatusDetail, "without org-wiki.compose.yaml") {
		t.Errorf("Observe = %+v, %v; want unknown naming the lost file", obs, err)
	}

	if _, err := w.Land(ctx, recordedWiki("notes"), wikiAsk("notes")); err != nil || !slices.Equal(paths(h.Under("notes")), wikiFiles) {
		t.Errorf("Land = %v leaving %v; want %v back", err, paths(h.Under("notes")), wikiFiles)
	}
}

func TestWebContainer_FailsToReadOrRemoveAContainerWhoseComposeFileNamesNoSubscription(t *testing.T) {
	ctx := context.Background()
	h, w := newWiki(t)
	landWiki(t, w, "notes")
	h.Set(map[string]string{"notes/org-wiki.compose.yaml": "services: {\n"})

	obs, observed := w.Observe(ctx, recordedWiki("notes"), wikiCauses)
	removed := w.Remove(ctx, recordedWiki("notes"))

	if observed == nil || removed == nil || !slices.Equal(paths(h.Under("notes")), wikiFiles) {
		t.Errorf("Observe = %+v, %v and Remove = %v leaving %v; want both to fail and every file kept", obs, observed, removed, paths(h.Under("notes")))
	}
}

func TestWebContainer_ObserveReadsItPresentOnlyOnceTheHostRunsItsFilesHealthy(t *testing.T) {
	for _, tc := range []struct {
		name, says, cause string
		state             contract.State
		neverActive       bool
		host              func(*dockerhosttest.Host)
	}{
		{name: "landed and running", state: contract.Present, says: "notes-org-wiki runs"},
		{name: "a directory another subscription holds", state: contract.Absent, host: func(h *dockerhosttest.Host) { h.Set(heldBySub("notes", "sub_other")) }},
		{name: "its files taken off the host's repository", state: contract.Absent, host: func(h *dockerhosttest.Host) { h.Remove(wikiFiles...) }},
		{name: "its route alone taken off", state: contract.Unknown, says: "without route.caddy", host: func(h *dockerhosttest.Host) { h.Remove("notes/route.caddy") }},
		{name: "a host that has not synced its files", state: contract.Unknown, says: "whose org-wiki.backup differs", host: func(h *dockerhosttest.Host) {
			h.Lagging = h.Head()
			h.Set(map[string]string{"notes/org-wiki.backup": "every=48h\n"})
		}},
		{name: "a container that restarts", state: contract.Present, cause: wikiCauses.NotRunning,
			host: func(h *dockerhosttest.Host) { h.Containers["notes"] = map[string]any{"state": "restarting"} }},
		{name: "a container that answers with an error", state: contract.Present, cause: wikiCauses.Unhealthy,
			host: func(h *dockerhosttest.Host) { h.Containers["notes"] = map[string]any{"health": "unhealthy"} }},
		{name: "a container that never served", state: contract.Unknown, neverActive: true, says: "before it ever read active",
			host: func(h *dockerhosttest.Host) { h.Containers["notes"] = map[string]any{"health": "unhealthy"} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, w := newWiki(t)
			landWiki(t, w, "notes")
			if tc.host != nil {
				tc.host(h)
			}
			d := wikiDesired("notes")
			d.NeverActive = tc.neverActive

			obs, err := w.Observe(context.Background(), d, wikiCauses)

			if err != nil || obs.State != tc.state || !strings.Contains(obs.StatusDetail, tc.says) {
				t.Fatalf("Observe = %+v, %v; want %s naming %q", obs, err, tc.state, tc.says)
			}
			if got := obs.Unhealthy; (got != nil) != (tc.cause != "") || (got != nil && got.Cause != tc.cause) {
				t.Errorf("Observe reads unhealthy as %+v; want the cause %q", got, tc.cause)
			}
			if want := wikiIdentity("notes"); obs.State == contract.Present && !maps.Equal(obs.Identity, want) {
				t.Errorf("Observe answers the identity %v; want %v, as Land did", obs.Identity, want)
			}
		})
	}
}

func TestWebContainer_RemoveTakesTheFinalBackupFirstAndThenEveryFile(t *testing.T) {
	ctx := context.Background()
	h, w := newWiki(t)
	landWiki(t, w, "notes")
	h.Volumes["notes"], h.BackupResult = true, ""

	asked := w.Remove(ctx, wikiDesired("notes"))
	var waits *handler.Waiting
	if !errors.As(asked, &waits) || h.Main()["notes/org-wiki.backup-request"] != "final-1793620800\n" || h.Main()["notes/org-wiki.compose.yaml"] == "" {
		t.Fatalf("Remove = %v leaving %v; want a wait on the final backup it asked for, the container kept", asked, h.Under("notes"))
	}
	h.BackupResult = dockerhosttest.Uploaded
	if err := w.Remove(ctx, wikiDesired("notes")); err != nil || len(h.Under("notes")) != 0 {
		t.Errorf("Remove once the backup is uploaded = %v leaving %v; want nothing left", err, paths(h.Under("notes")))
	}
	if err := w.Remove(ctx, wikiDesired("notes")); err != nil {
		t.Errorf("Remove of what is already gone = %v; want nil", err)
	}
}

func TestWebContainer_RemoveTriedAgainLaterTakesANewFinalBackupOfWhatWasWrittenSince(t *testing.T) {
	ctx := context.Background()
	h, w := newWiki(t)
	landWiki(t, w, "notes")
	h.Set(map[string]string{"notes/org-wiki.backup-request": "final-1793613000\n"})
	h.Volumes["notes"], h.BackedUpAt = true, w.Now().Add(-2*dockerhost.LongestBackup)

	again := w.Remove(ctx, wikiDesired("notes"))
	var waits *handler.Waiting
	if !errors.As(again, &waits) || h.Main()["notes/org-wiki.backup-request"] != "final-1793620800\n" || h.Main()["notes/org-wiki.compose.yaml"] == "" {
		t.Fatalf("Remove over a final backup twice as old as one can take = %v leaving %v; want a wait on a new one, the container kept", again, h.Under("notes"))
	}
	h.BackedUpAt = w.Now().Add(-dockerhost.LongestBackup - 10*time.Minute)
	if err := w.Remove(ctx, wikiDesired("notes")); err != nil || len(h.Under("notes")) != 0 {
		t.Errorf("Remove once a backup that took as long as one can is reported = %v leaving %v; want nothing left", err, paths(h.Under("notes")))
	}
}

func TestWebContainer_RemoveLeavesARouteAnotherContainerHasTakenOver(t *testing.T) {
	h, w := newWiki(t)
	landWiki(t, w, "notes")
	h.Set(appRoute)

	if err := w.Remove(context.Background(), wikiDesired("notes")); err != nil || !maps.Equal(h.Under("notes"), appRoute) {
		t.Errorf("Remove = %v leaving %v; want the other container's route alone", err, h.Under("notes"))
	}
}

func TestWebContainer_RemoveTakesOffWhatItRecordedAndNeverPassesWithTheContainerLeft(t *testing.T) {
	for _, tc := range []struct {
		name, app string
		change    func(*dockerhosttest.Host, contract.Desired)
	}{
		{name: "the host names its repository no more", app: "notes", change: func(_ *dockerhosttest.Host, d contract.Desired) {
			d.Bindings["host"] = map[string]string{"subscriptionId": dockerhosttest.Sub}
		}},
		{name: "the host names another repository now", app: "notes", change: func(_ *dockerhosttest.Host, d contract.Desired) {
			d.Bindings["host"] = map[string]string{"subscriptionId": dockerhosttest.Sub, "clusterRepoUrl": "https://github.com/" + dockerhosttest.Owner + "/another-host"}
		}},
		{name: "its name changed after it landed", app: "renamed", change: func(*dockerhosttest.Host, contract.Desired) {}},
		{name: "its compose file is gone", app: "notes", change: func(h *dockerhosttest.Host, _ contract.Desired) {
			h.Remove("notes/org-wiki.compose.yaml")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, w := newWiki(t)
			landWiki(t, w, "notes")
			d := recordedWiki(tc.app)
			tc.change(h, d)

			if err := w.Remove(context.Background(), d); err != nil || len(h.Under("notes")) != 0 {
				t.Errorf("Remove = %v leaving %v; want nothing left", err, paths(h.Under("notes")))
			}
		})
	}
}

func TestWebContainer_RemoveKeepsEveryFileWhileAnotherHostAnswersForTheFolder(t *testing.T) {
	for name, absences := range map[string]map[string]contract.Absence{"reporting": nil, "absent": attestedAbsent("sub_other_host").Absences} {
		t.Run(name, func(t *testing.T) {
			h, w := newWiki(t)
			landWiki(t, w, "notes")
			h.Volumes["notes"] = true
			d := recordedWiki("notes")
			d.Bindings["host"] = map[string]string{"subscriptionId": "sub_other_host", "clusterRepoUrl": "https://github.com/" + dockerhosttest.Owner + "/another-host"}
			d.Absences = absences

			err := w.Remove(context.Background(), d)

			if refused(err) != "host-fixed" || !strings.Contains(err.Error(), dockerhosttest.Sub) || !slices.Equal(paths(h.Under("notes")), wikiFiles) {
				t.Errorf("Remove = %v leaving %v; want a refusal naming the first host, and every file kept", err, paths(h.Under("notes")))
			}
		})
	}
}

func TestWebContainer_ObserveReadsNothingFromTheReportsOfAHostItDidNotLandOn(t *testing.T) {
	_, w := newWiki(t)
	landWiki(t, w, "notes")
	d := recordedWiki("notes")
	d.RecordedResources["wiki"].Identity["host"] = "sub_first_host"

	obs, err := w.Observe(context.Background(), d, wikiCauses)

	if err != nil || obs.State != contract.Unknown || !strings.Contains(obs.StatusDetail, "sub_first_host") {
		t.Errorf("Observe = %+v, %v; want unknown naming the first host", obs, err)
	}
}

// lateReports answers no report on its first read, and the host's own from then on.
type lateReports struct {
	host *dockerhosttest.Host
	read bool
}

func (l *lateReports) NodeReports(ctx context.Context, d contract.Desired, subID string) ([]observe.NodeReport, error) {
	if !l.read {
		l.read = true
		return nil, nil
	}
	return l.host.NodeReports(ctx, d, subID)
}

func TestWebContainer_RemoveWaitsForAReportThatSawTheFilesBeforeItTakesNoVolumeToMeanNoData(t *testing.T) {
	ctx := context.Background()
	h, w := newWiki(t)
	before := h.Head()
	landWiki(t, w, "notes")
	h.Lagging = before

	for name, reports := range map[string]observe.NodeReportsAPI{"on hand": h, "arriving during the removal": &lateReports{host: h}} {
		w.Reports = reports
		var waits *handler.Waiting
		if err := w.Remove(ctx, wikiDesired("notes")); !errors.As(err, &waits) || !slices.Equal(paths(h.Under("notes")), wikiFiles) {
			t.Fatalf("Remove with a report from before the container landed %s = %v leaving %v; want a wait and every file kept", name, err, paths(h.Under("notes")))
		}
	}

	gone := wikiDesired("notes")
	gone.Absences = attestedAbsent(dockerhosttest.Sub).Absences
	if err := w.Remove(ctx, gone); err != nil || len(h.Under("notes")) != 0 {
		t.Errorf("Remove once the platform reads the host itself absent = %v leaving %v; want nothing left", err, paths(h.Under("notes")))
	}
}

func TestWebContainer_RemoveLeavesADirectoryItDoesNotHoldAsItWas(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"an app's own directory":      {"notes/compose.yaml": "services: {}\n", "notes/route.caddy": "notes.example.org {\n}\n"},
		"another subscription's wiki": heldBySub("notes", "sub_other"),
	} {
		t.Run(name, func(t *testing.T) {
			h, w := newWiki(t)
			h.Set(files)

			if err := w.Remove(context.Background(), wikiDesired("notes")); err != nil || !maps.Equal(h.Under("notes"), files) {
				t.Errorf("Remove = %v leaving %v; want the directory untouched", err, h.Under("notes"))
			}
		})
	}
}
