package dockerhost

import (
	"context"
	"encoding/json"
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

const routeFile = "route.caddy"

// WebContainer runs one container with a web address and a kept folder, backed up daily, at most once per Docker host.
type WebContainer struct {
	// Block names the container's files, service and volume on the host, as a lowercase slug.
	Block string
	// Resource is the declared resource whose recorded identity is the one Land answers.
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
	// LastCheck, when set, runs once every other check passed, on each Land and Check, so it writes nothing and accepts what an earlier Land already holds.
	LastCheck func(context.Context) error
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
		target: t, block: w.Block, container: t.app + "-" + w.Block, what: t.app, kind: w.Kind, reports: w.Reports, now: now,
		landed: []string{w.fileCompose(), routeFile, w.Block + backupSuffix, reservationFile(w.Block)},
	}
}

func (w WebContainer) open(d contract.Desired) (*hostRepo, hosted, error) {
	t, err := readTarget(d)
	if err != nil {
		return nil, hosted{}, err
	}
	repo, err := dialHostRepo(d, d.RecordedResources[w.Resource].Identity["repo"], w.GitHub)
	return repo, w.hosted(t), err
}

// Land writes the container's files into its own directory on the host once every check passes, commits nothing when
// main already holds them, and answers the identity its resource records.
func (w WebContainer) Land(ctx context.Context, d contract.Desired, ask WebContainerAsk) (map[string]string, error) {
	repo, h, err := w.open(d)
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
	return hostedIdentity(repo, h.target), nil
}

// Check answers what Land would refuse or wait on, and writes nothing.
func (w WebContainer) Check(ctx context.Context, d contract.Desired, ask WebContainerAsk) error {
	repo, h, err := w.open(d)
	if err != nil {
		return err
	}
	_, _, err = w.plan(ctx, d, repo, h, ask)
	return err
}

// plan runs every check against main's head and answers the files Land writes on it.
func (w WebContainer) plan(ctx context.Context, d contract.Desired, repo *hostRepo, h hosted, ask WebContainerAsk) (snapshot, map[string]string, error) {
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return snapshot{}, nil, err
	}
	if err := w.refuseTaken(ctx, repo, snap, h.target); err != nil {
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
	report, err := h.checkFits(ctx, d, repo, snap, size)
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
	if ask.LastCheck != nil {
		if err := ask.LastCheck(ctx); err != nil {
			return snapshot{}, nil, err
		}
	}
	return snap, files, nil
}

// refuseTaken refuses a directory holding anything this subscription did not write, and a host already running the block under another name.
func (w WebContainer) refuseTaken(ctx context.Context, repo *hostRepo, snap snapshot, t target) error {
	owner, err := w.owner(ctx, repo, snap, t.app)
	if err != nil {
		return err
	}
	for _, p := range slices.Sorted(maps.Keys(snap.paths)) {
		dir, name := path.Split(p)
		dir = strings.TrimSuffix(dir, "/")
		if owner != t.subID && strings.HasPrefix(p, t.app+"/") {
			return handler.Refuse("app-taken", "the host already runs something named %q, so %s cannot take that name; give another %s", t.app, w.Block, paramApp)
		}
		if dir != t.app && name == w.fileCompose() {
			return handler.Refuse("one-per-host", "the host already runs one %s, named %q, and takes no second; use that one, or remove it first", w.Kind, dir)
		}
	}
	return nil
}

// owner is the subscription the container's compose file names, "" when the directory holds none.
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
	if err := json.Unmarshal([]byte(text), &c); err != nil || c.Services[w.Block].Labels[labelSub] == "" {
		return foreignOwner, nil
	}
	return c.Services[w.Block].Labels[labelSub], nil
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
			Healthcheck: ComposeHealth{
				Test:     []string{"CMD", tools.ProbePath, fmt.Sprintf("http://127.0.0.1:%d/", w.Port)},
				Interval: "30s", Timeout: "5s", Retries: healthRetries, StartPeriod: "60s",
			},
			SecurityOpt: []string{"no-new-privileges:true"},
			Labels:      map[string]string{labelSub: h.subID, labelApp: h.app},
			Networks:    []string{"default"},
		}},
		Networks: map[string]composeNetwork{"default": {Name: "app-" + h.app}},
		Volumes:  map[string]ComposeVolume{w.volume(): {Labels: map[string]string{sizeLabel: sizeText(size.DiskBytes)}}},
	}
}

// Observe reads the container absent while its directory holds nothing of this subscription, present once the host runs
// its files, and unhealthy with one of causes when it stops serving after it once did.
func (w WebContainer) Observe(ctx context.Context, d contract.Desired, causes ContainerCauses) (contract.Observation, error) {
	repo, h, err := w.open(d)
	if err != nil {
		return contract.Observation{}, err
	}
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return contract.Observation{}, err
	}
	owner, err := w.owner(ctx, repo, snap, h.app)
	if err != nil {
		return contract.Observation{}, err
	}
	if owner != h.subID {
		return contract.Observation{State: contract.Absent}, nil
	}
	return h.observe(ctx, d, repo, snap, causes, nil)
}

// Remove waits for the host to upload a final backup of the kept folder, and only then takes the container's files, and
// with them its volume, off the host. It deletes no backup, and leaves a directory this subscription does not hold.
func (w WebContainer) Remove(ctx context.Context, d contract.Desired) error {
	repo, h, err := w.open(d)
	if err != nil {
		return err
	}
	return retryOnMovedMain(func() error {
		snap, err := repo.snapshot(ctx)
		if err != nil {
			return err
		}
		owner, err := w.owner(ctx, repo, snap, h.app)
		if err != nil || owner != h.subID {
			return err
		}
		return h.remove(ctx, d, repo, snap, true)
	})
}
