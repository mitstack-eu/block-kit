package dockerhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/tools"
	"github.com/mitstack-eu/block-kit/observe"
)

const (
	routeFile = "route.caddy"
	// webBackupMaxAge leaves a removal an hour to read the longest backup in the host's reports.
	webBackupMaxAge = LongestBackup + time.Hour
)

// WebContainer runs one container with a web address and a kept folder, backed up daily, at most once per Docker host.
type WebContainer struct {
	// Block, a lowercase slug, names the container's service, its volume and every file but its route on the host.
	Block string
	// Resource is the declared resource the container's label names and whose recorded identity is the one Land answers.
	Resource string
	// Kind is what a refusal calls it, such as "wiki".
	Kind  string
	Image string
	// Command replaces the image's own when set, written with plain "$" signs, which the kit escapes for Compose.
	Command []string
	Port    int
	// DataDir is the kept folder's path in the container, and DiskBytes the size its volume is made at once.
	DataDir   string
	DiskBytes int64
	Reports   observe.NodeReportsAPI
	// Facts, when set, is read in place of Reports, which may then be nil and is asked only for the output of a container that is not healthy and about a host that states no facts yet.
	Facts observe.FactsAPI
	// GitHub makes the client of the host's repository, nil for one that waits 30 seconds at most.
	GitHub func(base, token string) *ghapi.Client
	Now    func() time.Time
}

// WebContainerAsk is what one subscription asks of a WebContainer.
type WebContainerAsk struct {
	Hostname               string
	CPUMillis, MemoryBytes int64
	// Environment holds no secret, since it is committed to the host's repository as plain text.
	Environment map[string]string
}

type webCompose struct {
	Services map[string]webService     `json:"services"`
	Networks map[string]composeNetwork `json:"networks"`
	Volumes  map[string]ComposeVolume  `json:"volumes"`
}

type webService struct {
	Image         string            `json:"image"`
	Command       []string          `json:"command,omitempty"`
	ContainerName string            `json:"container_name"`
	Restart       string            `json:"restart"`
	CPUs          json.Number       `json:"cpus"`
	MemLimit      int64             `json:"mem_limit"`
	MemswapLimit  int64             `json:"memswap_limit"`
	Environment   map[string]string `json:"environment,omitempty"`
	Volumes       []webMount        `json:"volumes"`
	Healthcheck   ComposeHealth     `json:"healthcheck"`
	SecurityOpt   []string          `json:"security_opt"`
	Labels        map[string]string `json:"labels"`
	Networks      []string          `json:"networks"`
}

type webMount struct {
	Type     string    `json:"type"`
	Source   string    `json:"source"`
	Target   string    `json:"target"`
	ReadOnly bool      `json:"read_only,omitempty"`
	Bind     *webBinds `json:"bind,omitempty"`
}

// webBinds keeps create_host_path false, since Compose would otherwise mount a missing source as an empty folder.
type webBinds struct {
	CreateHostPath bool `json:"create_host_path"`
}

func (w WebContainer) volume() string { return w.Block + "-data" }

func (w WebContainer) fileCompose() string { return w.Block + composeSuffix }

func (w WebContainer) hosted(t target) hosted {
	now := time.Now()
	if w.Now != nil {
		now = w.Now()
	}
	return hosted{
		target: t, block: w.Block, container: t.app + "-" + w.Block, what: t.app, kind: w.Kind, reports: w.Reports, facts: w.Facts, now: now,
		landed:       []string{w.fileCompose(), routeFile, w.Block + backupSuffix, reservationFile(w.Block)},
		maxBackupAge: webBackupMaxAge,
	}
}

func (w WebContainer) open(ctx context.Context, d contract.Desired) (*hostRepo, hosted, error) {
	t, err := readTarget(d)
	if err != nil {
		return nil, hosted{}, err
	}
	repo, err := dialHostRepo(ctx, d, w.recordedRepo(d), w.GitHub)
	return repo, w.hosted(t), err
}

func (w WebContainer) recordedApp(d contract.Desired) string {
	return d.RecordedResources[w.Resource].Identity["app"]
}

func (w WebContainer) recordedRepo(d contract.Desired) string {
	return d.RecordedResources[w.Resource].Identity["repo"]
}

// openRecorded opens the repository and directory the recorded identity names, since a name or host changed later would point past the container.
func (w WebContainer) openRecorded(ctx context.Context, d contract.Desired) (*hostRepo, hosted, error) {
	if app := w.recordedApp(d); app != "" {
		d.Params = map[string]string{paramApp: app}
	}
	if w.recordedRepo(d) != "" {
		host := maps.Clone(d.Bindings[reqHost])
		delete(host, "clusterRepoUrl")
		d.Bindings = map[string]map[string]string{reqHost: host}
	}
	return w.open(ctx, d)
}

// Land writes the container's files into its own directory on the host once every check passes, and answers the identity its resource records.
func (w WebContainer) Land(ctx context.Context, d contract.Desired, ask WebContainerAsk) (map[string]string, error) {
	repo, h, err := w.open(ctx, d)
	if err != nil {
		return nil, err
	}
	if err := retryOnMovedMain(func() error {
		snap, files, err := w.plan(ctx, d, repo, h, ask)
		if err != nil {
			return err
		}
		return h.land(ctx, repo, snap, files)
	}); err != nil {
		return nil, err
	}
	log.Printf("%s: subscription %s holds %s in %s", w.Block, h.subID, h.app, repo.fullName)
	return webIdentity(repo, h), nil
}

func webIdentity(repo *hostRepo, h hosted) map[string]string {
	identity := hostedIdentity(repo, h.target)
	identity["host"] = h.hostSub
	return identity
}

// otherHost is the subscription of the host that holds the kept folder when the request binds another one, "" otherwise.
func (w WebContainer) otherHost(d contract.Desired, h hosted) string {
	held := d.RecordedResources[w.Resource].Identity["host"]
	if held == h.hostSub {
		return ""
	}
	return held
}

// Check answers what Land would refuse or wait on, and writes nothing.
func (w WebContainer) Check(ctx context.Context, d contract.Desired, ask WebContainerAsk) error {
	repo, h, err := w.open(ctx, d)
	if err != nil {
		return err
	}
	_, _, err = w.plan(ctx, d, repo, h, ask)
	return err
}

// plan runs every check against main's head and answers the files Land writes on it.
func (w WebContainer) plan(ctx context.Context, d contract.Desired, repo *hostRepo, h hosted, ask WebContainerAsk) (snapshot, map[string]string, error) {
	if err := checkWebAsk(ask); err != nil {
		return snapshot{}, nil, err
	}
	if held := w.recordedRepo(d); held != "" && !strings.EqualFold(held, repo.fullName) {
		return snapshot{}, nil, handler.Refuse("host-fixed", "the kept folder of %s is on the host of %s and cannot move to the host of %s; keep that host, or remove the %s and add it again", h.app, held, repo.fullName, w.Kind)
	}
	if held := w.otherHost(d, h); held != "" {
		return snapshot{}, nil, handler.Refuse("host-fixed", "the kept folder of %s is on the host of subscription %s and cannot move to the host of subscription %s; keep that host, or remove the %s and add it again", h.app, held, h.hostSub, w.Kind)
	}
	if held := w.recordedApp(d); held != "" && held != h.app {
		return snapshot{}, nil, handler.Refuse("name-fixed", "the kept folder of the %s is under the name %q and cannot move to %q; keep the name %q", w.Kind, held, h.app, held)
	}
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return snapshot{}, nil, err
	}
	if err := w.refuseTaken(ctx, d, repo, snap, h); err != nil {
		return snapshot{}, nil, err
	}
	if err := refuseServedElsewhere(ctx, repo, snap, h.app, ask.Hostname); err != nil {
		return snapshot{}, nil, err
	}
	disk, err := h.heldDisk(ctx, repo, snap)
	if err != nil {
		return snapshot{}, nil, err
	}
	if disk != 0 && disk != w.DiskBytes {
		return snapshot{}, nil, handler.Refuse("disk-fixed", "the kept folder of %s was made at %s, and the host cannot resize it to %s", h.app, sizeText(disk), sizeText(w.DiskBytes))
	}
	size := Reservation{CPUMillis: ask.CPUMillis, MemoryBytes: ask.MemoryBytes, DiskBytes: w.DiskBytes}
	report, err := h.checkFits(ctx, d, repo, snap, size, probeMember)
	if err != nil {
		return snapshot{}, nil, err
	}
	probe, err := report.ProbeDir()
	if err != nil {
		return snapshot{}, nil, err
	}
	files, err := w.renderFiles(h, ask, size, probe)
	if err != nil {
		return snapshot{}, nil, err
	}
	return snap, files, nil
}

func checkWebAsk(ask WebContainerAsk) error {
	if ask.CPUMillis <= 0 {
		return fmt.Errorf("the container's CPUMillis is %d, and it needs more than none", ask.CPUMillis)
	}
	if ask.MemoryBytes <= 0 {
		return fmt.Errorf("the container's MemoryBytes is %d, and it needs more than none", ask.MemoryBytes)
	}
	if !hostnameRe.MatchString(ask.Hostname) {
		return handler.Refuse("invalid-param", "%q is not a lowercase hostname of two or more labels, so the host's edge cannot serve it", ask.Hostname)
	}
	return nil
}

// refuseServedElsewhere refuses a hostname another app's route serves, since the edge refuses a config that defines one site twice.
func refuseServedElsewhere(ctx context.Context, repo *hostRepo, snap snapshot, app, hostname string) error {
	for _, p := range slices.Sorted(maps.Keys(snap.paths)) {
		other := path.Dir(p)
		if other == app || p != appPath(other, routeFile) {
			continue
		}
		route, err := repo.read(ctx, snap.head, p)
		if err != nil {
			return err
		}
		if slices.Contains(SiteNames(route), hostname) {
			return handler.Refuse("hostname-taken", "%q already serves %s on the host, which serves a hostname for one app only; give another hostname", other, hostname)
		}
	}
	return nil
}

// refuseTaken refuses a directory this subscription does not hold that has any file in it, and a host already running the block under another name.
func (w WebContainer) refuseTaken(ctx context.Context, d contract.Desired, repo *hostRepo, snap snapshot, h hosted) error {
	holds, err := w.holds(ctx, d, repo, snap, h)
	if err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(snap.paths)) {
		dir, name := path.Split(p)
		dir = strings.TrimSuffix(dir, "/")
		if !holds && strings.HasPrefix(p, h.app+"/") {
			return handler.Refuse("app-taken", "the host already runs something named %q, so %s cannot take that name; give another %s", h.app, w.Block, paramApp)
		}
		if dir != h.app && name == w.fileCompose() {
			return handler.Refuse("one-per-host", "the host already runs one %s, named %q, and takes no second; use that one, or remove it first", w.Kind, dir)
		}
	}
	owns, err := w.ownsRoute(ctx, repo, snap, h)
	if err == nil && !owns {
		return handler.Refuse("app-taken", "%s serves another container than the %s's, so something else took the name %q since; remove that first", appPath(h.app, routeFile), w.Kind, h.app)
	}
	return err
}

// ownsRoute is false once the directory's route, which every block names alike, serves another container.
func (w WebContainer) ownsRoute(ctx context.Context, repo *hostRepo, snap snapshot, h hosted) (bool, error) {
	p := appPath(h.app, routeFile)
	if !snap.paths[p] {
		return true, nil
	}
	route, err := repo.read(ctx, snap.head, p)
	return strings.Contains(route, " "+h.container+":"), err
}

// holds says whether the directory is this subscription's: by its compose file, or, with that file lost, by its backup or
// reservation file under the recorded name, and never by the route, which an app that took the name since writes too.
func (w WebContainer) holds(ctx context.Context, d contract.Desired, repo *hostRepo, snap snapshot, h hosted) (bool, error) {
	owner, err := w.owner(ctx, repo, snap, h.app)
	if err != nil || owner != "" {
		return owner == h.subID, err
	}
	leftover := snap.paths[appPath(h.app, w.Block+backupSuffix)] || snap.paths[appPath(h.app, reservationFile(w.Block))]
	return leftover && w.recordedApp(d) == h.app, nil
}

// owner is the subscription the container's compose file names, "" when the directory holds none, and an error for a
// file that names nobody, since a removal that took it for another's would pass and leave the container running.
func (w WebContainer) owner(ctx context.Context, repo *hostRepo, snap snapshot, app string) (string, error) {
	p := appPath(app, w.fileCompose())
	if !snap.paths[p] {
		return "", nil
	}
	text, err := repo.read(ctx, snap.head, p)
	if err != nil {
		return "", err
	}
	var c webCompose
	parseErr := json.Unmarshal([]byte(text), &c)
	owner := c.Services[w.Block].Labels[labelSub]
	if parseErr != nil || owner == "" {
		return "", errors.Join(fmt.Errorf("%s names no subscription, so whose container it runs cannot be told; restore the file in %s", p, repo.fullName), parseErr)
	}
	return owner, nil
}

func (w WebContainer) renderFiles(h hosted, ask WebContainerAsk, size Reservation, probeDir string) (map[string]string, error) {
	route, err := Edge{Compress: true}.Site(Route{Hostname: ask.Hostname, Upstream: fmt.Sprintf("%s:%d", h.container, w.Port)})
	if err != nil {
		return nil, fmt.Errorf("rendering %s's route: %w", h.app, err)
	}
	compose, err := json.MarshalIndent(w.compose(h, ask, size, probeDir), "", "  ")
	if err != nil {
		return nil, fmt.Errorf("rendering %s's compose file: %w", h.app, err)
	}
	reservation, err := json.Marshal(size)
	if err != nil {
		return nil, fmt.Errorf("rendering %s's reservation: %w", h.app, err)
	}
	return map[string]string{
		appPath(h.app, w.fileCompose()):          string(compose) + "\n",
		appPath(h.app, routeFile):                route,
		appPath(h.app, w.Block+backupSuffix):     "volumes=" + w.volume() + "\nevery=" + backupEvery + "\n",
		appPath(h.app, reservationFile(w.Block)): string(reservation) + "\n",
	}, nil
}

func (w WebContainer) compose(h hosted, ask WebContainerAsk, size Reservation, probeDir string) webCompose {
	environment := map[string]string{}
	for name, value := range ask.Environment {
		environment[name] = composeText(value)
	}
	var command []string
	for _, word := range w.Command {
		command = append(command, composeText(word))
	}
	return webCompose{
		Services: map[string]webService{w.Block: {
			Image:         w.Image,
			Command:       command,
			ContainerName: h.container,
			Restart:       restartPolicy,
			CPUs:          composeCPUs(size.CPUMillis),
			MemLimit:      size.MemoryBytes,
			MemswapLimit:  size.MemoryBytes,
			Environment:   environment,
			Volumes: []webMount{
				{Type: "bind", Source: probeDir, Target: path.Dir(tools.ProbePath), ReadOnly: true, Bind: &webBinds{}},
				{Type: "volume", Source: w.volume(), Target: w.DataDir},
			},
			Healthcheck: composeHealth([]string{"CMD", tools.ProbePath, fmt.Sprintf("http://127.0.0.1:%d/", w.Port)}),
			SecurityOpt: []string{noNewPrivileges},
			Labels:      map[string]string{labelSub: h.subID, labelResource: w.Resource, labelApp: h.app},
			Networks:    []string{"default"},
		}},
		Networks: composeNetworks(h.app),
		Volumes:  composeVolumes(w.volume(), size.DiskBytes),
	}
}

// Observe reads the container absent while this subscription holds no directory for it, present only once the host runs it
// and it has served, and unhealthy with one of causes when it then stops serving.
func (w WebContainer) Observe(ctx context.Context, d contract.Desired, causes ContainerCauses) (contract.Observation, error) {
	repo, h, err := w.openRecorded(ctx, d)
	if err != nil {
		return contract.Observation{}, err
	}
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return contract.Observation{}, err
	}
	holds, err := w.holds(ctx, d, repo, snap, h)
	if err != nil {
		return contract.Observation{}, err
	}
	if !holds {
		return contract.Observation{State: contract.Absent}, nil
	}
	if held := w.otherHost(d, h); held != "" {
		return unknown("%s is on the host of subscription %s, and the reports at hand are of the host of subscription %s", h.app, held, h.hostSub), nil
	}
	obs, err := h.observe(ctx, d, repo, snap, causes, nil)
	if obs.Identity != nil {
		obs.Identity = webIdentity(repo, h)
	}
	return obs, err
}

// Remove takes this subscription's files, and with them the volume, off the host, after a final backup of any kept folder
// the host has made, and deletes no backup.
func (w WebContainer) Remove(ctx context.Context, d contract.Desired) error {
	repo, h, err := w.openRecorded(ctx, d)
	if err != nil {
		return err
	}
	return retryOnMovedMain(func() error {
		snap, err := repo.snapshot(ctx)
		if err != nil {
			return err
		}
		holds, err := w.holds(ctx, d, repo, snap, h)
		if err != nil || !holds {
			return err
		}
		if held := w.otherHost(d, h); held != "" {
			return handler.Refuse("host-fixed", "%s is on the host of subscription %s, and the host of subscription %s cannot tell whether its kept folder holds data, so nothing is removed; give the %s its own host again and remove it then", h.app, held, h.hostSub, w.Kind)
		}
		if err := h.awaitVolume(ctx, d, repo, snap); err != nil {
			return err
		}
		owns, err := w.ownsRoute(ctx, repo, snap, h)
		if err != nil {
			return err
		}
		mine := h
		if !owns {
			mine.landed = slices.DeleteFunc(slices.Clone(h.landed), func(name string) bool { return name == routeFile })
		}
		return mine.remove(ctx, d, repo, snap, true)
	})
}

// awaitVolume waits while the newest report lists no volume and predates the landed files, since the host may have made
// the volume after it, and a removal would then drop its data with no backup.
func (h hosted) awaitVolume(ctx context.Context, d contract.Desired, repo *hostRepo, snap snapshot) error {
	report, found, err := h.newestReport(ctx, d, agentMember, volumesMember)
	if err != nil {
		return err
	}
	if !found {
		return handler.Wait("the host has sent no node report, so %s is kept until one shows whether it holds data", h.what)
	}
	if report.absence != nil {
		return nil // an absent host holds no data
	}
	var parts finalBackupParts
	if err := report.Decode(&parts); err != nil {
		return fmt.Errorf("decoding the host's newest node report: %w", err)
	}
	if h.finalBackup(repo, snap).holdsData(parts) {
		return nil
	}
	if waits := h.behind(ctx, repo, report, snap.head); waits != "" {
		return handler.Wait("%s, so %s is kept until a report shows whether it holds data", waits, h.what)
	}
	// The two facts may arrive in two requests, and the host may have made the volume between their readings.
	if report.readAt[contract.FactVolumes].Before(report.readAt[contract.FactAgent]) {
		return handler.WaitForSignal("the host last stated its volumes before its agent's newest sync, so %s is kept until it states them again", h.what)
	}
	return nil
}
