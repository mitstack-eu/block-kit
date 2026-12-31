package dockerhost

import (
	"encoding/json"
	"fmt"
	"maps"
	"strconv"
	"strings"
)

// The files a Database or a WebContainer writes in an app's directory, beside the app's own, as the host's pull agent reads them.
const (
	composeSuffix  = ".compose.yaml"
	envNamesSuffix = ".env.names"
	backupSuffix   = ".backup"
	requestSuffix  = ".backup-request"

	sizeLabel     = "eu.mitstack.size"
	agentEnvDir   = "/var/lib/mitstack-agent/env"
	labelSub      = "mitstack.dev/subscription"
	labelResource = "mitstack.dev/resource"
	labelApp      = "mitstack.dev/app"
	labelVersion  = "mitstack.dev/engine-version"
	restartPolicy = "unless-stopped"
	backupEvery   = "24h"
	healthRetries = 5

	noNewPrivileges = "no-new-privileges:true"
)

func (db Database) fileCompose() string  { return db.Block + composeSuffix }
func (db Database) fileEnvNames() string { return db.Block + envNamesSuffix }
func (db Database) fileBackup() string   { return db.Block + backupSuffix }
func (db Database) volume() string       { return db.Engine.Service + "-data" }

func appPath(app, name string) string { return app + "/" + name }

// composeText writes value for a compose file, where "$$" is a plain "$".
func composeText(value string) string { return strings.ReplaceAll(value, "$", "$$") }

func composeCPUs(millis int64) json.Number {
	return json.Number(strconv.FormatFloat(float64(millis)/millisPerCPU, 'f', -1, 64))
}

// Compose is the compose file a Database writes, which a block's test reads back.
type Compose struct {
	Services map[string]ComposeService `json:"services"`
	Networks map[string]composeNetwork `json:"networks"`
	Volumes  map[string]ComposeVolume  `json:"volumes"`
}

// ComposeService is the database container's service in a Compose.
type ComposeService struct {
	Image         string            `json:"image"`
	ContainerName string            `json:"container_name"`
	Restart       string            `json:"restart"`
	CPUs          json.Number       `json:"cpus"`
	MemLimit      int64             `json:"mem_limit"`
	MemswapLimit  int64             `json:"memswap_limit"`
	Entrypoint    []string          `json:"entrypoint"`
	Command       []string          `json:"command"`
	EnvFile       []composeEnvFile  `json:"env_file"`
	Environment   map[string]string `json:"environment,omitempty"`
	Volumes       []string          `json:"volumes"`
	Healthcheck   ComposeHealth     `json:"healthcheck"`
	SecurityOpt   []string          `json:"security_opt"`
	Labels        map[string]string `json:"labels"`
	Networks      []string          `json:"networks"`
	Ports         []string          `json:"ports,omitempty"`
}

type composeEnvFile struct {
	Path     string `json:"path"`
	Required bool   `json:"required"`
}

// ComposeHealth is a ComposeService's health check.
type ComposeHealth struct {
	Test        []string `json:"test"`
	Interval    string   `json:"interval"`
	Timeout     string   `json:"timeout"`
	Retries     int      `json:"retries"`
	StartPeriod string   `json:"start_period"`
}

type composeNetwork struct {
	Name string `json:"name"`
}

// ComposeVolume's size label holds the volume to the disk its container reserves.
type ComposeVolume struct {
	Labels map[string]string `json:"labels"`
}

// Network is the name of the app's own network.
func (c Compose) Network(name string) string { return c.Networks[name].Name }

func composeHealth(test []string) ComposeHealth {
	return ComposeHealth{Test: test, Interval: "30s", Timeout: "5s", Retries: healthRetries, StartPeriod: "60s"}
}

func composeNetworks(app string) map[string]composeNetwork {
	return map[string]composeNetwork{"default": {Name: "app-" + app}}
}

func composeVolumes(name string, diskBytes int64) map[string]ComposeVolume {
	return map[string]ComposeVolume{name: {Labels: map[string]string{sizeLabel: sizeText(diskBytes)}}}
}

// renderCompose writes JSON, which Compose reads as YAML, so no value needs quoting by hand.
func (db Database) renderCompose(r request) (string, error) {
	e, run := db.Engine, db.engineRun(r.version)
	words, environment := e.Entrypoint, run.environment
	if r.makesRoles {
		words = e.Roles.Entrypoint
		environment = withVariables(run.environment, map[string]string{
			GroupsVariable: entriesText(r.roles.groups),
			LoginsVariable: entriesText(r.roles.logins),
		})
	}
	labels := map[string]string{labelSub: r.subID, labelResource: DatabaseResource, labelApp: r.app}
	if r.version != "" {
		labels[labelVersion] = r.version
	}
	var entrypoint []string
	for _, word := range words {
		entrypoint = append(entrypoint, composeText(word))
	}
	c := Compose{
		Services: map[string]ComposeService{e.Service: {
			Image:         run.image,
			ContainerName: db.container(r.target),
			Restart:       restartPolicy,
			CPUs:          composeCPUs(r.size.CPUMillis),
			MemLimit:      r.size.MemoryBytes,
			MemswapLimit:  r.size.MemoryBytes,
			Entrypoint:    entrypoint,
			Command:       e.Command,
			EnvFile:       []composeEnvFile{{Path: agentEnvDir + "/" + r.app + "." + db.Block + ".env", Required: true}},
			Environment:   environment,
			Volumes:       []string{db.volume() + ":" + run.dataDir},
			Healthcheck:   composeHealth(run.healthcheck),
			SecurityOpt:   []string{noNewPrivileges},
			Labels:        labels,
			Networks:      []string{"default"},
		}},
		Networks: composeNetworks(r.app),
		Volumes:  composeVolumes(db.volume(), r.size.DiskBytes),
	}
	out, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return "", fmt.Errorf("rendering %s's database compose file: %w", r.app, err)
	}
	return string(out) + "\n", nil
}

// engineRun is what a database's container runs: the Engine's own, or the version a request names.
type engineRun struct {
	image, dataDir string
	environment    map[string]string
	healthcheck    []string
}

// engineRun is the Engine's own run for a request naming no version; a named one counts its tables in its health check.
func (db Database) engineRun(version string) engineRun {
	e := db.Engine
	run := engineRun{image: e.Image, dataDir: e.DataDir, environment: e.Environment, healthcheck: e.Healthcheck}
	if version == "" {
		return run
	}
	run.healthcheck = e.Versions.Tables
	if other, ok := e.Versions.Each[version]; ok {
		run.image, run.dataDir = other.Image, other.DataDir
		run.environment = withVariables(e.Environment, other.Environment)
	}
	return run
}

// withVariables is a copy of environment holding added too, leaving environment as it was.
func withVariables(environment, added map[string]string) map[string]string {
	out := maps.Clone(environment)
	if out == nil {
		out = map[string]string{}
	}
	maps.Copy(out, added)
	return out
}

// sizeText writes bytes as the whole GiB or MiB the agent's size label takes.
func sizeText(bytes int64) string {
	if mib := bytes / bytesPerMiB; mib%mibPerGiB == 0 {
		return strconv.FormatInt(mib/mibPerGiB, 10) + "GiB"
	}
	return strconv.FormatInt(bytes/bytesPerMiB, 10) + "MiB"
}

// outputs are the connection the database hands its app's other blocks, with the host's name for the password and never the password itself.
func (db Database) outputs(t target, passwordSource string, logins []role) map[string]string {
	out := map[string]string{
		"host": db.container(t), "port": db.Engine.Port, "dbName": DatabaseName, "username": DatabaseUser,
		"passwordSecret": passwordSource,
	}
	if len(logins) > 0 {
		out[outputLoginSecrets] = db.loginSecrets(logins)
	}
	return out
}

func (db Database) renderBackup(r request) string {
	dump, restore := db.Engine.Dump, db.Engine.Restore
	if r.makesRoles {
		dump, restore = db.Engine.Roles.Dump, db.Engine.Roles.Restore
	}
	return "service=" + db.Engine.Service + "\ncommand=" + dump + "\nrestore=" + restore + "\nevery=" + backupEvery + "\n"
}

// renderFiles is every file a Database writes in the app's directory, the backup request aside.
func (db Database) renderFiles(r request) (map[string]string, error) {
	compose, err := db.renderCompose(r)
	if err != nil {
		return nil, err
	}
	reservation, err := json.Marshal(r.size)
	if err != nil {
		return nil, fmt.Errorf("rendering %s's database reservation: %w", r.app, err)
	}
	return map[string]string{
		appPath(r.app, db.fileCompose()):          compose,
		appPath(r.app, db.fileEnvNames()):         PasswordVariable + "=" + r.passwordSource + "\n" + db.loginNames(r),
		appPath(r.app, db.fileBackup()):           db.renderBackup(r),
		appPath(r.app, reservationFile(db.Block)): string(reservation) + "\n",
	}, nil
}
