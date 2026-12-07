package dockerhost

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

// DatabaseResource is the one resource a Database block declares.
const DatabaseResource = "database"

const (
	reqHost     = "host"
	paramApp    = "appName"
	paramCPU    = "dbCpu"
	paramMemory = "dbMemory"
	paramDisk   = "dbDisk"

	defaultCPU    = "0.5"
	defaultMemory = "512Mi"
	defaultDisk   = "1Gi"
)

// DatabaseName and DatabaseUser are the same for every app, and its container reads the password as PasswordVariable.
const (
	DatabaseName       = "app"
	DatabaseUser       = "app"
	PasswordVariable   = "DB_PASSWORD"
	passwordSecretName = "password"
)

// Database runs one app's database on its org's Docker host, lands it only with room, removes it only after a backup.
type Database struct {
	// Block is the block's id, which names its files and labels its volume and backups on the host.
	Block   string
	Type    string
	Engine  Engine
	Reports observe.NodeReportsAPI
	// PasswordSecret names, from a subscription's request, the host secret holding its password; nil or "" keeps "password".
	PasswordSecret func(d contract.Desired) string
	// GitHub makes the client of the host's repository, nil for one that waits 30 seconds at most.
	GitHub func(base, token string) *ghapi.Client
	Now    func() time.Time
}

// Engine is what a Database takes from its database engine; the rest is the same for every engine.
type Engine struct {
	// Service names the compose service, the container <app>-<Service> and its volume.
	Service string
	Image   string
	Port    string
	DataDir string
	// Entrypoint is written with plain "$" signs, which the kit escapes for Compose.
	Entrypoint  []string
	Command     []string
	Environment map[string]string
	Healthcheck []string
	// Dump writes the database to its output and Restore loads a dump from its input, each one shell command line.
	Dump, Restore string
	Trouble       *regexp.Regexp
	Roles         *Roles
	// Versions, when set, lets a subscription choose which of the engine's versions it runs.
	Versions *Versions
}

// Versions are the versions of an engine a subscription chooses between through one input, none reading another's data.
type Versions struct {
	// Input is the param naming the version; a request leaving it empty runs Default with the Engine's own files.
	Input   string
	Default string
	// Each holds every version but Default, which runs the Engine's own Image, DataDir and Environment.
	Each map[string]Version
	// Tables is the health check of a database naming its version, which prints how many tables the app's database holds.
	Tables []string
}

// Version is what one of an engine's versions runs in place of the Engine's own; its Environment adds to the Engine's.
type Version struct {
	Image, DataDir string
	Environment    map[string]string
}

func (v *Versions) runs(name string) bool {
	_, other := v.Each[name]
	return name == v.Default || other
}

// named lists the versions in order, as "1 and 2" or "1, 2 and 3".
func (v *Versions) named() string {
	names := append(slices.Collect(maps.Keys(v.Each)), v.Default)
	slices.Sort(names)
	last := len(names) - 1
	if last == 0 {
		return names[0]
	}
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

var (
	appRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	subIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
	// secretRe is a name the host's agent keeps a generated value under: a lowercase slug or a variable name.
	secretRe = regexp.MustCompile(`^(?:[a-z0-9][a-z0-9-]*|[A-Za-z_][A-Za-z0-9_]*)$`)
)

func (db Database) now() time.Time {
	if db.Now == nil {
		return time.Now()
	}
	return db.Now()
}

type target struct {
	subID, app, hostSub string
}

type request struct {
	target
	size           Reservation
	passwordSource string
	roles          roles
	makesRoles     bool
	// version is the engine version the request names, "" when it names none.
	version string
}

func readTarget(d contract.Desired) (target, error) {
	t := target{subID: d.SubscriptionID, app: d.Params[paramApp], hostSub: d.Bindings[reqHost]["subscriptionId"]}
	if !subIDRe.MatchString(t.subID) {
		return target{}, handler.Refuse("invalid-subscription", "the subscription id %q is not letters, digits, underscores and hyphens", t.subID)
	}
	if err := handler.NeedsAppName(d); err != nil {
		return target{}, err
	}
	if !appRe.MatchString(t.app) {
		return target{}, handler.Refuse("invalid-param",
			`params["%s"] is %q; the host runs an app only from a directory of lowercase letters, digits and hyphens`, paramApp, t.app)
	}
	return t, nil
}

func (db Database) readRequest(d contract.Desired) (request, error) {
	t, err := readTarget(d)
	if err != nil {
		return request{}, err
	}
	var size Reservation
	if size.CPUMillis, err = readParam(d.Params, paramCPU, defaultCPU, ParseCPU); err != nil {
		return request{}, err
	}
	if size.MemoryBytes, err = readParam(d.Params, paramMemory, defaultMemory, ParseSize); err != nil {
		return request{}, err
	}
	if size.DiskBytes, err = readParam(d.Params, paramDisk, defaultDisk, ParseSize); err != nil {
		return request{}, err
	}
	source, err := db.passwordSource(d)
	if err != nil {
		return request{}, err
	}
	asked, err := db.readRoles(d, source)
	if err != nil {
		return request{}, err
	}
	version, err := db.readVersion(d)
	if err != nil {
		return request{}, err
	}
	return request{target: t, size: size, passwordSource: source, roles: asked, version: version}, nil
}

// readVersion is the version the request names, "" when it names none, refusing one the engine does not run.
func (db Database) readVersion(d contract.Desired) (string, error) {
	v := db.Engine.Versions
	if v == nil {
		return "", nil
	}
	named := strings.TrimSpace(d.Params[v.Input])
	if named == "" || v.runs(named) {
		return named, nil
	}
	return "", handler.Refuse("invalid-param", `params["%s"] is %q; %s runs only %s`, v.Input, named, db.Block, v.named())
}

func (db Database) passwordSource(d contract.Desired) (string, error) {
	name := passwordSecretName
	if db.PasswordSecret != nil {
		if chosen := db.PasswordSecret(d); chosen != "" {
			name = chosen
		}
	}
	if !secretRe.MatchString(name) {
		return "", handler.Refuse("invalid-param",
			"the password secret %q is neither a lowercase slug of letters, digits and dashes nor a variable name of letters, digits and underscores", name)
	}
	return "generated:" + db.Block + ":" + name, nil
}

func readParam(params map[string]string, name, fallback string, parse func(string) (int64, error)) (int64, error) {
	v := strings.TrimSpace(params[name])
	if v == "" {
		v = fallback
	}
	n, err := parse(v)
	if err != nil {
		return 0, handler.Refuse("invalid-param", `params["%s"] is %q; %v`, name, v, err)
	}
	return n, nil
}

func (db Database) container(t target) string { return t.app + "-" + db.Engine.Service }

func (db Database) identity(repo *hostRepo, t target) map[string]string {
	return map[string]string{"repo": repo.fullName, "app": t.app}
}

func (db Database) dial(d contract.Desired) (*hostRepo, error) {
	return dialHostRepo(d, d.RecordedResources[DatabaseResource].Identity["repo"], db.GitHub)
}
