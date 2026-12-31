package dockerhost_test

// A Database lands each app's database in the app's own directory on the app's own network with no published port,
// keeps its password on the host, refuses a host without room with nothing written, reads the database through the
// host's node report, and removes it only once its final backup is uploaded.

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost"
	"github.com/mitstack-eu/block-kit/helpers/dockerhost/dockerhosttest"
)

const (
	dbBlock     = "docker-store"
	storeImage  = "example.org/store:2.1@sha256:0f9e"
	storeImage1 = "example.org/store:1.9@sha256:7a2c"
	tablesCheck = "store count-tables --db=app"
)

var (
	_ handler.Resource         = dockerhost.Database{}
	_ handler.ResourceReporter = dockerhost.Database{}
	_ handler.Observer         = dockerhost.Database{}
)

func storeDB() dockerhost.Database {
	return dockerhost.Database{Block: dbBlock, Type: "example.store-database", Engine: storeEngine()}
}

func newDBEnv(t *testing.T) *dockerhosttest.Database {
	t.Helper()
	return dockerhosttest.NewDatabase(t, storeDB())
}

func storeEngine() dockerhost.Engine {
	return dockerhost.Engine{
		Service: "store", Image: storeImage, Port: "7000", DataDir: "/data",
		Entrypoint:  []string{"sh", "-c", `exec store --user=app --password="$` + dockerhost.PasswordVariable + `"`},
		Command:     []string{"serve"},
		Healthcheck: []string{"CMD", "store", "ping"},
		Dump:        "store dump --db=" + dockerhost.DatabaseName,
		Restore:     "store load --db=" + dockerhost.DatabaseName,
		Trouble:     regexp.MustCompile(`FATAL`),
		Roles: &dockerhost.Roles{
			Rights:     []string{"connect", "read", "write"},
			Reserved:   regexp.MustCompile(`^(?:root|store_.*)$`),
			Entrypoint: []string{"sh", "-c", `exec store --user=app --password="$` + dockerhost.PasswordVariable + `" --roles`},
			Dump:       "store dump --with-owners --db=" + dockerhost.DatabaseName,
			Restore:    "store load --with-owners --db=" + dockerhost.DatabaseName,
		},
		Versions: &dockerhost.Versions{
			Input: "storeVersion", Default: "2",
			Each:   map[string]dockerhost.Version{"1": {Image: storeImage1, DataDir: "/data/1", Environment: map[string]string{"STORE_DATA": "/data/1/db"}}},
			Tables: []string{"CMD-SHELL", tablesCheck},
		},
	}
}

func withVersion(version string) map[string]string {
	return map[string]string{"storeVersion": version}
}

func holdingTables(e *dockerhosttest.Database, count string) {
	e.Containers["shop"] = map[string]any{"healthCheck": map[string]any{"exitCode": 0, "output": count}}
}

const (
	twoGroups = `[{"name":"shop_owner","rights":"write, connect"},{"name":"shop_reader","rights":"connect,read"}]`
	twoLogins = `[{"name":"shop_migrate","groups":"shop_owner"},{"name":"shop_api","groups":"shop_reader,shop_owner"}]`
	oneLogin  = `[{"name":"shop_api","groups":"shop_reader"}]`
)

func withRoles(groups, logins string) map[string]string {
	return map[string]string{"groups": groups, "logins": logins}
}

func refused(err error) string {
	var r *handler.Refused
	if errors.As(err, &r) {
		return r.Class
	}
	return ""
}

func TestDatabase_HoldsEveryDatabaseScenario(t *testing.T) {
	dockerhosttest.AssertDatabase(t, storeDB())
}

func TestDatabase_ReservesAndLimitsTheContainerToItsSizesWithNoSwapBeyondItsMemory(t *testing.T) {
	e := newDBEnv(t)

	e.Land(t, e.Desired("shop", map[string]string{"dbCpu": "250m", "dbMemory": "1Gi", "dbDisk": "2Gi"}))

	var got dockerhost.Reservation
	if err := json.Unmarshal([]byte(e.Main()["shop/reservations/"+dbBlock+".json"]), &got); err != nil || got != (dockerhost.Reservation{CPUMillis: 250, MemoryBytes: gib, DiskBytes: 2 * gib}) {
		t.Errorf("shop's reservation reads %+v, %v; want 250 millicores, 1 GiB and 2 GiB of disk", got, err)
	}
	if s := e.Compose(t, "shop").Services["store"]; s.CPUs != "0.25" || s.MemLimit != gib || s.MemswapLimit != gib {
		t.Errorf("shop's limits are %s CPUs and %d bytes, swap %d; want 0.25 and 1 GiB with no swap beyond", s.CPUs, s.MemLimit, s.MemswapLimit)
	}
}

func TestDatabase_LeavesTheAppsOwnVariablesAloneAndEscapesItsEntrypointForCompose(t *testing.T) {
	e := newDBEnv(t)
	e.Set(map[string]string{"shop/env.names": "DB_HOST=secret:db-host\n"})

	e.Land(t, e.Desired("shop", nil))

	if got := e.Main()["shop/env.names"]; got != "DB_HOST=secret:db-host\n" {
		t.Errorf("the app's own env.names reads %q after the database landed; want it as the app wrote it", got)
	}
	if got := e.Compose(t, "shop").Services["store"].Entrypoint; !slices.Equal(got, []string{"sh", "-c", `exec store --user=app --password="$$DB_PASSWORD"`}) {
		t.Errorf("the entrypoint is %q; want the engine's with each $ escaped for Compose", got)
	}
}

func TestDatabase_RefusesWhatItCannotLandAndWritesNothing(t *testing.T) {
	for _, tc := range []struct {
		name, class, says string
		params            map[string]string
		before            func(*testing.T, *dockerhosttest.Database)
		edit              func(*contract.Desired)
	}{
		{name: "a disk that does not parse", class: "invalid-param", says: `params["dbDisk"] is "lots"`, params: map[string]string{"dbDisk": "lots"}},
		{name: "memory past what the host has free", class: "host-full", says: "the host has 2.5 vCPU, 512 MiB and 69 GiB of disk free",
			params: map[string]string{"dbMemory": "1Gi"},
			before: func(_ *testing.T, e *dockerhosttest.Database) {
				e.Set(map[string]string{"blog/reservations/docker-app-slice.json": `{"cpuMillis":1000,"memoryBytes":6979321856,"diskBytes":1073741824}`})
			}},
		{name: "a host that takes no backups", class: "host-takes-no-backups", says: "the host holds no backup public key",
			before: func(_ *testing.T, e *dockerhosttest.Database) { e.BackupError = "the host holds no backup public key" }},
		{name: "a host that has sent no report", says: "no node report giving its allocatable capacity",
			before: func(_ *testing.T, e *dockerhosttest.Database) { e.Silent = true }},
		{name: "an app whose database another subscription holds", class: "app-taken", says: "belongs to the subscription sub_db_other",
			before: func(t *testing.T, e *dockerhosttest.Database) {
				other := e.Desired("shop", nil)
				other.SubscriptionID = "sub_db_other"
				e.Land(t, other)
			}},
		{name: "a request without the GitHub connection", class: "missing-github-access", says: "the GitHub connection is missing",
			edit: func(d *contract.Desired) { d.Secrets = nil }},
		{name: "a host repository outside the connection's account", class: "host-binding", says: "is not a repository of the GitHub connection's account acme",
			edit: func(d *contract.Desired) {
				d.Bindings["host"]["clusterRepoUrl"] = "https://github.com/other/docker-host"
			}},
		{name: "a host repository outside the account the request's GitHub config names", class: "host-binding", says: "is not a repository of the GitHub connection's account other-account",
			edit: func(d *contract.Desired) {
				d.Instances = map[string]contract.InstanceConfig{"github": {Config: map[string]string{"owner": "other-account"}}}
			}},
		{name: "a password secret the host cannot keep a generated value under", class: "invalid-param", says: `the password secret "../blog/title"`,
			before: func(_ *testing.T, e *dockerhosttest.Database) {
				e.DB.PasswordSecret = func(contract.Desired) string { return "../blog/title" }
			}},
		{name: "a login joining the superuser", class: "invalid-param", says: "the login shop_api joins root, which is no group params[\"groups\"] names",
			params: withRoles(twoGroups, `[{"name":"shop_api","groups":"shop_reader,root"}]`)},
		{name: "a login joining the database's owner", class: "invalid-param", says: "the login shop_api joins app, which is no group params[\"groups\"] names",
			params: withRoles(twoGroups, `[{"name":"shop_api","groups":"app"}]`)},
		{name: "a login asking for superuser itself", class: "invalid-param", says: "the login shop_api asks for superuser, and a login holds only the fields name and groups",
			params: withRoles(twoGroups, `[{"name":"shop_api","groups":"shop_reader","superuser":"true"}]`)},
		{name: "a group asking to log in", class: "invalid-param", says: "the group shop_owner asks for login, and a group holds only the fields name and rights",
			params: withRoles(`[{"name":"shop_owner","rights":"connect","login":"true"}]`, "")},
		{name: "a login whose groups are not text", class: "invalid-param", says: "the login shop_api gives groups as something other than text",
			params: withRoles(twoGroups, `[{"name":"shop_api","groups":["shop_reader"]}]`)},
		{name: "a group asking for CREATEROLE", class: "invalid-param", says: "the group shop_owner asks for the right createrole, and a group holds only connect, read and write",
			params: withRoles(`[{"name":"shop_owner","rights":"connect,createrole"}]`, "")},
		{name: "a group asking for replication", class: "invalid-param", says: "the group shop_owner asks for the right replication",
			params: withRoles(`[{"name":"shop_owner","rights":"replication"}]`, "")},
		{name: "a group asking for ownership of the database", class: "invalid-param", says: "the group shop_owner asks for the right owner",
			params: withRoles(`[{"name":"shop_owner","rights":"owner"}]`, "")},
		{name: "a login named app", class: "invalid-param", says: "the login app takes the name of the database's own login app",
			params: withRoles(twoGroups, `[{"name":"app","groups":"shop_reader"}]`)},
		{name: "two logins of one name", class: "invalid-param", says: "the name shop_api is given twice",
			params: withRoles(twoGroups, `[{"name":"shop_api","groups":"shop_reader"},{"name":"shop_api","groups":"shop_owner"}]`)},
		{name: "a login named as a group", class: "invalid-param", says: "the name shop_reader is given twice",
			params: withRoles(twoGroups, `[{"name":"shop_reader","groups":"shop_owner"}]`)},
		{name: "a login named as the secret the database's password is kept under", class: "invalid-param",
			says:   "the login password takes the name of the secret the database's own password is kept under",
			params: withRoles(twoGroups, `[{"name":"password","groups":"shop_reader"}]`)},
		{name: "a login whose variable names are the database's own login's", class: "invalid-param",
			says:   "the login db reaches the app as DB_USER and DB_PASSWORD, the names the app reads the database's own login by",
			params: withRoles(twoGroups, `[{"name":"db","groups":"shop_reader"}]`)},
		{name: "an update taking out a group a login still joins", class: "invalid-param",
			says:   "the login shop_api joins shop_reader, which is no group params[\"groups\"] names",
			params: withRoles(`[{"name":"shop_owner","rights":"connect"}]`, oneLogin),
			before: func(t *testing.T, e *dockerhosttest.Database) {
				e.Land(t, e.Desired("shop", withRoles(twoGroups, oneLogin)))
			}},
		{name: "a group named as the engine reserves", class: "invalid-param", says: "the group store_admin takes a name docker-store keeps for itself",
			params: withRoles(`[{"name":"store_admin","rights":"connect"}]`, "")},
		{name: "a login named off the pattern", class: "invalid-param", says: `the login "SC-Records" is not a lowercase letter or underscore followed by up to 62 lowercase letters, digits and underscores`,
			params: withRoles(twoGroups, `[{"name":"SC-Records","groups":"shop_reader"}]`)},
		{name: "logins that do not read as entries", class: "invalid-param", says: `params["logins"] does not read as a list of entries with the fields name and groups`,
			params: withRoles(twoGroups, `shop_api`)},
		{name: "groups that do not read as entries", class: "invalid-param", says: `params["groups"] does not read as a list of entries with the fields name and rights`,
			params: withRoles(`{"name":"shop_owner"}`, "")},
		{name: "a login and groups asked of an engine that makes none", class: "invalid-param", says: "docker-store makes no privilege group or extra login",
			params: withRoles(twoGroups, twoLogins),
			before: func(_ *testing.T, e *dockerhosttest.Database) { e.DB.Engine.Roles = nil }},
		{name: "a version the engine does not run", class: "invalid-param", says: `params["storeVersion"] is "0"; docker-store runs only 1 and 2`,
			params: withVersion("0")},
		{name: "a change of version on a database landed before it named one", class: "version-unchecked",
			says:   `set params["storeVersion"] to 2 first, which makes shop's database report how many tables it holds, and to 1 once it reads active`,
			params: withVersion("1"),
			before: func(t *testing.T, e *dockerhosttest.Database) { e.Land(t, e.Desired("shop", nil)) }},
		{name: "a change of version on a database holding a table", class: "version-holds-data",
			says:   `shop's database holds 3 tables on version 2, whose data version 1 cannot read, so params["storeVersion"] stays 2`,
			params: withVersion("1"),
			before: func(t *testing.T, e *dockerhosttest.Database) {
				e.Land(t, e.Desired("shop", withVersion("2")))
				holdingTables(e, "3")
			}},
		{name: "a GitHub API base off the allowlist", class: "untrusted-api-base", says: "github api base rejected",
			edit: func(d *contract.Desired) {
				d.Instances = map[string]contract.InstanceConfig{"github": {Endpoint: "https://api.github.example.org"}}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDBEnv(t)
			if tc.before != nil {
				tc.before(t, e)
			}
			held := e.Under("shop")
			d := e.Desired("shop", tc.params)
			if tc.edit != nil {
				tc.edit(&d)
			}

			var resource handler.Resource = e.DB
			err := resource.Ensure(context.Background(), d)

			if err == nil || refused(err) != tc.class || !strings.Contains(err.Error(), tc.says) {
				t.Errorf("Ensure = %v; want a %q refusal naming %q", err, tc.class, tc.says)
			}
			if got := e.Under("shop"); !maps.Equal(got, held) {
				t.Errorf("a refused subscribe left shop holding %v; want it as it was, %v", slices.Sorted(maps.Keys(got)), slices.Sorted(maps.Keys(held)))
			}
		})
	}
}

func TestDatabase_ADryRunBeforeAnyAppExistsRefusesAGroupOrLoginItCouldNotMake(t *testing.T) {
	for name, tc := range map[string]struct{ params map[string]string }{
		"a right outside the engine's list":   {withRoles(`[{"name":"shop_owner","rights":"superuser"}]`, "")},
		"a login joining no group asked":      {withRoles(twoGroups, `[{"name":"shop_api","groups":"shop_admin"}]`)},
		"a login reaching the app as DB_USER": {withRoles(twoGroups, `[{"name":"db","groups":"shop_reader"}]`)},
		"a name given twice":                  {withRoles(twoGroups, `[{"name":"shop_reader","groups":"shop_owner"}]`)},
		"a login named app":                   {withRoles(twoGroups, `[{"name":"app","groups":"shop_reader"}]`)},
		"a name the engine reserves":          {withRoles(`[{"name":"store_admin","rights":"connect"}]`, "")},
	} {
		t.Run(name, func(t *testing.T) {
			e := newDBEnv(t)
			d := e.Desired("shop", tc.params)
			delete(d.Params, "appName")
			d.AppID, d.SubscriptionID = "", ""

			_, err := e.DB.ObserveResource(context.Background(), contract.ResourceRef{Name: dockerhost.DatabaseResource, Desired: d})

			if refused(err) != "invalid-param" {
				t.Errorf("ObserveResource = %v; want an invalid-param refusal before the app or its subscription is read", err)
			}
		})
	}
}

func TestDatabase_NamesThePasswordSecretTheBlockChoosesForASubscriptionAndPasswordWhenItChoosesNone(t *testing.T) {
	for chosen, secret := range map[string]string{"": "password", "WORDPRESS_DB_PASSWORD": "WORDPRESS_DB_PASSWORD"} {
		e := newDBEnv(t)
		e.DB.PasswordSecret = func(d contract.Desired) string { return d.Params["passwordSecret"] }
		d := e.Desired("shop", map[string]string{"passwordSecret": chosen})

		e.Land(t, d)

		source := "generated:" + dbBlock + ":" + secret
		if got, out := e.Main()["shop/"+dbBlock+".env.names"], e.Observe(t, d).Outputs["passwordSecret"]; got != dockerhost.PasswordVariable+"="+source+"\n" || out != source {
			t.Errorf("choosing %q, the env.names reads %q and passwordSecret %q; want %s=%s and %s", chosen, got, out, dockerhost.PasswordVariable, source, source)
		}
	}
}

func TestDatabase_RendersEachGroupAndLoginAskedIntoTheContainerItsEnvNamesAndItsOutputs(t *testing.T) {
	e := newDBEnv(t)
	d := e.Desired("shop", withRoles(twoGroups, twoLogins))

	e.Land(t, d)

	wantNames := "DB_PASSWORD=generated:docker-store:password\n" +
		"DB_PASSWORD_SHOP_API=generated:docker-store:shop_api\n" +
		"DB_PASSWORD_SHOP_MIGRATE=generated:docker-store:shop_migrate\n"
	if got := e.Main()["shop/"+dbBlock+".env.names"]; got != wantNames {
		t.Errorf("the env.names reads %q; want %q", got, wantNames)
	}
	s := e.Compose(t, "shop").Services["store"]
	wantEnv := map[string]string{
		dockerhost.GroupsVariable: "shop_owner=connect,write shop_reader=connect,read",
		dockerhost.LoginsVariable: "shop_api=shop_owner,shop_reader shop_migrate=shop_owner",
	}
	if !maps.Equal(s.Environment, wantEnv) {
		t.Errorf("the container's environment is %v; want %v", s.Environment, wantEnv)
	}
	if want := []string{"sh", "-c", `exec store --user=app --password="$$DB_PASSWORD" --roles`}; !slices.Equal(s.Entrypoint, want) {
		t.Errorf("the entrypoint is %q; want the engine's roles entrypoint %q", s.Entrypoint, want)
	}
	for key, want := range map[string]string{"command": "store dump --with-owners --db=app", "restore": "store load --with-owners --db=app"} {
		if got := e.BackupLine(t, "shop", key); got != want {
			t.Errorf("the backup file's %s is %q; want the engine's %q, which keeps owners and grants", key, got, want)
		}
	}
	out := e.Observe(t, d).Outputs
	wantSecrets := "shop_api=generated:docker-store:shop_api,shop_migrate=generated:docker-store:shop_migrate"
	if out["loginSecrets"] != wantSecrets || out["passwordSecret"] != "generated:docker-store:password" || out["username"] != "app" {
		t.Errorf("the outputs are %v; want loginSecrets %q beside the app login's own", out, wantSecrets)
	}
}

func TestDatabase_KeepsMakingRolesOnceAskedSoALoginTakenOutIsDroppedAtTheNextStart(t *testing.T) {
	for _, tc := range []struct {
		name, logins, groups, wantLogins, wantNames, wantSecrets string
	}{
		{name: "one login taken out", groups: twoGroups, logins: oneLogin,
			wantLogins:  "shop_api=shop_reader",
			wantNames:   "DB_PASSWORD=generated:docker-store:password\nDB_PASSWORD_SHOP_API=generated:docker-store:shop_api\n",
			wantSecrets: "shop_api=generated:docker-store:shop_api"},
		{name: "every group and login taken out",
			wantNames: "DB_PASSWORD=generated:docker-store:password\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDBEnv(t)
			e.Land(t, e.Desired("shop", withRoles(twoGroups, twoLogins)))
			d := e.Desired("shop", withRoles(tc.groups, tc.logins))

			e.Land(t, d)

			s := e.Compose(t, "shop").Services["store"]
			if got := s.Environment[dockerhost.LoginsVariable]; got != tc.wantLogins || !slices.Contains(s.Entrypoint, `exec store --user=app --password="$$DB_PASSWORD" --roles`) {
				t.Errorf("the container runs %q with %s %q; want the roles entrypoint with %q", s.Entrypoint, dockerhost.LoginsVariable, got, tc.wantLogins)
			}
			if _, set := s.Environment[dockerhost.LoginsVariable]; !set {
				t.Errorf("the container's environment %v names no %s; want it set, so the engine drops what was taken out", s.Environment, dockerhost.LoginsVariable)
			}
			if got := e.Main()["shop/"+dbBlock+".env.names"]; got != tc.wantNames {
				t.Errorf("the env.names reads %q; want %q", got, tc.wantNames)
			}
			if got, set := e.Observe(t, d).Outputs["loginSecrets"]; got != tc.wantSecrets || set != (tc.wantSecrets != "") {
				t.Errorf("loginSecrets reads %q, set %v; want %q, set only while a login is asked", got, set, tc.wantSecrets)
			}
		})
	}
}

func TestDatabase_LandsOnTheHostRepositoryOfAnOwnerTheRequestCarriesOnlyInTheGitHubConfig(t *testing.T) {
	e := newDBEnv(t)
	d := e.Desired("shop", nil)
	d.Secrets = map[string]map[string]string{"github": {"token": dockerhosttest.Token}}
	d.Instances = map[string]contract.InstanceConfig{"github": {Config: map[string]string{"owner": dockerhosttest.Owner}}}

	_, err := e.DB.EnsureResources(context.Background(), d)

	if err != nil {
		t.Fatalf("EnsureResources with the owner %q only in the GitHub config = %v; want the database landed on %s", dockerhosttest.Owner, err, dockerhosttest.Repo)
	}
	if _, landed := e.Main()["shop/"+dbBlock+".compose.yaml"]; !landed {
		t.Errorf("%s holds %v; want shop's compose file landed on it", dockerhosttest.Repo, slices.Sorted(maps.Keys(e.Main())))
	}
	for _, r := range e.Writes() {
		if !strings.HasPrefix(r.Path, "/repos/"+dockerhosttest.Repo+"/") {
			t.Errorf("%s %s wrote outside the host repository; want every write under /repos/%s/", r.Method, r.Path, dockerhosttest.Repo)
		}
	}
}

func TestDatabase_WaitsForTheHostsNextReportWhileItGivesNoCapacityAndWritesNothing(t *testing.T) {
	e := newDBEnv(t)
	e.Silent = true

	_, err := e.DB.EnsureResources(context.Background(), e.Desired("shop", nil))

	if !waitsForSignal(err) || !strings.Contains(err.Error(), "shop's database waits for that capacity report") {
		t.Errorf("EnsureResources on a host that has sent no report = %v; want a wait for its next report naming the capacity report", err)
	}
	if got := e.Under("shop"); len(got) != 0 {
		t.Errorf("a waiting subscribe left shop holding %v; want nothing", slices.Sorted(maps.Keys(got)))
	}
}

func TestDatabase_UpgradeKeepsTheVolumesDiskAndAnUnchangedOneWritesNothing(t *testing.T) {
	e := newDBEnv(t)
	e.Land(t, e.Desired("shop", map[string]string{"dbDisk": "2Gi"}))
	writes := len(e.Writes())

	e.Land(t, e.Desired("shop", map[string]string{"dbDisk": "2Gi"}))
	_, err := e.DB.EnsureResources(context.Background(), e.Desired("shop", map[string]string{"dbDisk": "3Gi"}))

	if got := len(e.Writes()); got != writes {
		t.Errorf("an unchanged upgrade made %d writes; want none", got-writes)
	}
	if refused(err) != "disk-fixed" || !strings.Contains(err.Error(), `keep params["dbDisk"] at 2Gi`) {
		t.Errorf("an upgrade to 3Gi = %v; want a disk-fixed refusal keeping 2Gi", err)
	}
}

func TestDatabase_RendersTheVersionItsInputNamesWithTheHealthCheckCountingTheTablesItHolds(t *testing.T) {
	for _, tc := range []struct {
		name, version, image, volume string
		environment                  map[string]string
	}{
		{name: "the default version named", version: "2", image: storeImage, volume: "store-data:/data"},
		{name: "the other version", version: "1", image: storeImage1, volume: "store-data:/data/1", environment: map[string]string{"STORE_DATA": "/data/1/db"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDBEnv(t)

			e.Land(t, e.Desired("shop", withVersion(tc.version)))

			s := e.Compose(t, "shop").Services["store"]
			want := []any{tc.image, []string{tc.volume}, tc.environment, []string{"CMD-SHELL", tablesCheck},
				map[string]string{"mitstack.dev/subscription": "sub_db_shop", "mitstack.dev/resource": "database", "mitstack.dev/app": "shop", "mitstack.dev/engine-version": tc.version}}
			got := []any{s.Image, s.Volumes, s.Environment, s.Healthcheck.Test, s.Labels}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("version %s renders the image, volume, environment, health check and labels %q; want %q", tc.version, got, want)
			}
		})
	}
}

func TestDatabase_ChangesVersionOnceItsHealthCheckReportsNoTableAndWaitsWhileItReportsNone(t *testing.T) {
	for _, tc := range []struct {
		name, output, image string
		waits               bool
		edit                func(e *dockerhosttest.Database)
	}{
		{name: "a database holding no table lands the other version and reads active", output: "0", image: storeImage1},
		{name: "a health check that has printed no count yet waits with nothing written", output: "?column? 1 (1 row)", image: storeImage, waits: true},
		{name: "a count from before the host synced main's head waits with nothing written", output: "0", image: storeImage, waits: true,
			edit: func(e *dockerhosttest.Database) { e.Lagging = "c0ffee" }},
		{name: "a count from a container still starting waits with nothing written", output: "0", image: storeImage, waits: true,
			edit: func(e *dockerhosttest.Database) { e.Containers["shop"]["health"] = "starting" }},
		{name: "a count in a report older than the host's report interval waits with nothing written", output: "0", image: storeImage, waits: true,
			edit: func(e *dockerhosttest.Database) {
				e.DB.Now = func() time.Time { return time.Now().Add(10 * time.Minute) }
			}},
		{name: "a count in a report within the host's report interval lands the other version", output: "0", image: storeImage1,
			edit: func(e *dockerhosttest.Database) {
				e.DB.Now = func() time.Time { return time.Now().Add(3 * time.Minute) }
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDBEnv(t)
			e.Land(t, e.Desired("shop", withVersion("2")))
			holdingTables(e, tc.output)
			if tc.edit != nil {
				tc.edit(e)
			}
			held := e.Under("shop")
			d := e.Desired("shop", withVersion("1"))

			_, err := e.DB.EnsureResources(context.Background(), d)

			if waited := waitsForSignal(err); waited != tc.waits || (!tc.waits && err != nil) {
				t.Fatalf("EnsureResources to version 1 with the health check printing %q = %v; want a wait %v", tc.output, err, tc.waits)
			}
			if got := e.Compose(t, "shop").Services["store"].Image; got != tc.image {
				t.Errorf("shop's database runs %s; want %s", got, tc.image)
			}
			if tc.waits && !maps.Equal(e.Under("shop"), held) {
				t.Errorf("a waiting change of version left shop holding %v; want it as it was", e.Under("shop"))
			}
			if !tc.waits && e.Observe(t, d).State != contract.Present {
				t.Errorf("shop's database on version 1 reads %s; want present", e.Observe(t, d).State)
			}
		})
	}
}

func TestDatabase_GivesUpWhenMainMovesUnderEachOfThreeAttempts(t *testing.T) {
	e := newDBEnv(t)
	moves := 0
	e.BeforeWrite(func(method, _ string) error {
		if method == "PATCH" {
			moves++
			e.Set(map[string]string{"other/compose.yaml": strings.Repeat("x", moves)})
		}
		return nil
	})

	_, err := e.DB.EnsureResources(context.Background(), e.Desired("shop", nil))

	if !errors.Is(err, ghapi.ErrNotFastForward) || moves != 3 {
		t.Errorf("EnsureResources under a main moving at each commit = %v after %d attempts; want it to give up after 3", err, moves)
	}
}

func TestDatabase_UnsubscribeAsksForTheFinalBackupByItsTimeNamesAFailureAndKeepsTheAppsOwnFiles(t *testing.T) {
	ctx := context.Background()
	e := newDBEnv(t)
	e.Land(t, e.Desired("shop", nil))
	e.Set(map[string]string{"shop/compose.yaml": "services: {}\n"})
	e.Volumes["shop"] = true
	e.BackupResult = ""

	_, _ = e.DB.Delete(ctx, e.Desired("shop", nil))
	if got := strings.TrimSpace(e.Main()["shop/"+dbBlock+".backup-request"]); got != "final-1793620800" {
		t.Fatalf("the backup request reads %q; want final-1793620800, named for the clock's time", got)
	}
	e.BackupResult = "failed: the store answered 403"
	if _, err := e.DB.Delete(ctx, e.Desired("shop", nil)); err == nil || !strings.Contains(err.Error(), "the store answered 403") {
		t.Errorf("Delete after a failed final backup = %v; want a failure naming the host's reason", err)
	}
	e.BackupResult = dockerhosttest.Uploaded
	if _, err := e.DB.Delete(ctx, e.Desired("shop", nil)); err != nil || !slices.Equal(slices.Collect(maps.Keys(e.Under("shop"))), []string{"shop/compose.yaml"}) {
		t.Errorf("Delete once the backup is uploaded = %v leaving %v; want only the app's own compose file", err, slices.Collect(maps.Keys(e.Under("shop"))))
	}
}

func TestDatabase_UnsubscribeRemovesADatabaseTheHostNeverMadeAVolumeForAndLeavesAnotherSubscriptions(t *testing.T) {
	ctx := context.Background()
	e := newDBEnv(t)
	e.Land(t, e.Desired("shop", nil))
	other := e.Desired("shop", nil)
	other.SubscriptionID = "sub_db_other"

	if _, err := e.DB.Delete(ctx, other); err != nil || !slices.Equal(slices.Sorted(maps.Keys(e.Under("shop"))), landedFiles("shop")) {
		t.Errorf("another subscription's Delete = %v leaving %v; want shop's database left whole", err, slices.Sorted(maps.Keys(e.Under("shop"))))
	}
	if _, err := e.DB.Delete(ctx, e.Desired("shop", nil)); err != nil || len(e.Under("shop")) != 0 {
		t.Errorf("Delete of a database with no volume = %v leaving %v; want it removed with no backup", err, e.Under("shop"))
	}
}

func landedFiles(app string) []string {
	return slices.Sorted(slices.Values([]string{app + "/" + dbBlock + ".backup", app + "/" + dbBlock + ".compose.yaml", app + "/" + dbBlock + ".env.names", app + "/reservations/" + dbBlock + ".json"}))
}

func TestDatabase_UnsubscribeKeepsTheDatabaseWhileTheHostCannotShowAFinalBackup(t *testing.T) {
	for name, host := range map[string]func(*dockerhosttest.Host){
		"a host that has sent no report": func(h *dockerhosttest.Host) { h.Silent = true },
		"a host that takes no backups":   func(h *dockerhosttest.Host) { h.BackupError = "the host holds no backup public key" },
	} {
		t.Run(name, func(t *testing.T) {
			e := newDBEnv(t)
			e.Land(t, e.Desired("shop", nil))
			e.Volumes["shop"] = true
			host(e.Host)

			_, err := e.DB.Delete(context.Background(), e.Desired("shop", nil))

			if err == nil || !slices.Equal(slices.Sorted(maps.Keys(e.Under("shop"))), landedFiles("shop")) {
				t.Errorf("Delete = %v leaving %v; want an error or a wait with shop's database kept whole", err, slices.Sorted(maps.Keys(e.Under("shop"))))
			}
		})
	}
}

func TestDatabase_SubscriptionLogsReadsTheDatabaseContainersOwnLines(t *testing.T) {
	e := newDBEnv(t)
	e.Land(t, e.Desired("shop", nil))
	e.Containers["shop"] = map[string]any{"subscription": "sub_db_shop", "logs": "LOG: ready\n"}

	lines, err := e.DB.SubscriptionLogs(context.Background(), e.Desired("shop", nil))

	if err != nil || !slices.Equal(lines, []string{"shop-store | LOG: ready"}) {
		t.Errorf("SubscriptionLogs = %q, %v; want the container's line led by its name", lines, err)
	}
}

func TestDatabase_ObserveReadsTheDatabasePresentOnlyOnceTheHostRunsItsFilesHealthy(t *testing.T) {
	logs := "LOG: ready\nFATAL: password authentication failed for user \"app\"\n"
	for _, tc := range []struct {
		name                                 string
		land, other                          bool
		host                                 func(*dockerhosttest.Host)
		engine                               func(*dockerhost.Engine)
		state                                contract.State
		says, cause                          string
		unwell, neverActive, recorded, whole bool
	}{
		{name: "nothing landed", state: contract.Absent},
		{name: "a database another subscription holds", land: true, other: true, state: contract.Absent},
		{name: "landed and running", land: true, state: contract.Present, says: "shop-store runs"},
		{name: "a silent host", land: true, host: func(h *dockerhosttest.Host) { h.Silent = true }, state: contract.Unknown, says: "no node report"},
		{name: "a report naming no synced commit", land: true, host: func(h *dockerhosttest.Host) { h.Unsynced = true }, state: contract.Unknown,
			says: "carries no host.agent.syncedCommit"},
		{name: "an agent behind on the database's files", land: true, state: contract.Unknown, says: "whose " + dbBlock + ".env.names differs from main's head",
			host: func(h *dockerhosttest.Host) {
				synced := h.Head()
				h.Set(map[string]string{"shop/" + dbBlock + ".env.names": "DB_PASSWORD=generated:elsewhere:password\n"})
				h.Lagging = synced
			}},
		{name: "an agent behind only on another app's files", land: true, state: contract.Present, says: "shop-store runs",
			host: func(h *dockerhosttest.Host) {
				synced := h.Head()
				h.Set(map[string]string{"web/README.md": "Another app.\n"})
				h.Lagging = synced
			}},
		{name: "an agent that synced a commit the repository does not hold", land: true, host: func(h *dockerhosttest.Host) { h.Lagging = "0000000" },
			state: contract.Unknown, says: "whether the database's files changed since cannot be read"},
		{name: "a container still starting", land: true, host: func(h *dockerhosttest.Host) { h.Containers["shop"] = map[string]any{"health": "starting"} },
			state: contract.Unknown, says: "still starting"},
		{name: "a database missing its env.names", land: true, host: func(h *dockerhosttest.Host) { h.Set(map[string]string{"shop/" + dbBlock + ".env.names": ""}) },
			state: contract.Unknown, says: "without " + dbBlock + ".env.names"},
		{name: "a report naming no container of the database", land: true, host: func(h *dockerhosttest.Host) { h.Containers["shop"] = map[string]any{"container": "shop-web"} },
			state: contract.Unknown, says: "shows no shop-store"},
		{name: "a container that exited before it ever read active", land: true, neverActive: true, state: contract.Unknown, says: "reads exited: FATAL: password authentication failed",
			host: func(h *dockerhosttest.Host) { h.Containers["shop"] = map[string]any{"state": "exited", "logs": logs} }},
		{name: "a container that exited on a host that sends no output before it ever read active", land: true, neverActive: true, state: contract.Unknown,
			says: "reads exited; this host's node report carries no container output", host: func(h *dockerhosttest.Host) { h.Containers["shop"] = map[string]any{"state": "exited"} }},
		{name: "a container restarting before it ever read active", land: true, neverActive: true, state: contract.Unknown, says: "reads restarting: FATAL",
			host: func(h *dockerhosttest.Host) {
				h.Containers["shop"] = map[string]any{"state": "restarting", "health": "unhealthy", "logs": logs}
			}},
		{name: "a container restarting after it read active", land: true, state: contract.Present, unwell: true, cause: dockerhost.DatabaseNotRunning,
			whole: true, says: "shop-store reads restarting",
			host: func(h *dockerhosttest.Host) {
				h.Containers["shop"] = map[string]any{"state": "restarting", "health": "unhealthy", "logs": logs}
			}},
		{name: "an unhealthy container of an engine naming no trouble", land: true, state: contract.Present, unwell: true, whole: true, says: "shop-store reads unhealthy",
			engine: func(en *dockerhost.Engine) { en.Trouble = nil },
			host: func(h *dockerhosttest.Host) {
				h.Containers["shop"] = map[string]any{"health": "unhealthy", "logs": logs}
			}},
		{name: "an unhealthy container that never read active", land: true, neverActive: true, state: contract.Unknown, says: "before it ever read active",
			host: func(h *dockerhosttest.Host) {
				h.Containers["shop"] = map[string]any{"health": "unhealthy", "logs": logs}
			}},
		{name: "a request naming its repository only in the recorded identity", land: true, recorded: true, state: contract.Present, says: "shop-store runs"},
		{name: "an unhealthy container names its health and no output line", land: true, state: contract.Present, unwell: true, cause: dockerhost.DatabaseUnhealthy,
			whole: true, says: "shop-store reads unhealthy",
			host: func(h *dockerhosttest.Host) {
				h.Containers["shop"] = map[string]any{"health": "unhealthy", "logs": logs}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newDBEnv(t)
			if tc.land {
				landed := e.Desired("shop", nil)
				if tc.other {
					landed.SubscriptionID = "sub_db_other"
				}
				e.Land(t, landed)
			}
			if tc.host != nil {
				tc.host(e.Host)
			}
			if tc.engine != nil {
				tc.engine(&e.DB.Engine)
			}

			d := e.Desired("shop", nil)
			d.NeverActive = tc.neverActive
			if tc.recorded {
				d.Bindings["host"]["clusterRepoUrl"] = ""
				d.RecordedResources = map[string]contract.RecordedResource{dockerhost.DatabaseResource: {Identity: map[string]string{"repo": dockerhosttest.Repo}}}
			}

			obs := e.Observe(t, d)

			detail := obs.StatusDetail
			if obs.Unhealthy != nil {
				detail = obs.Unhealthy.Detail
			}
			if obs.State != tc.state || (obs.Unhealthy != nil) != tc.unwell || !strings.Contains(detail, tc.says) || (tc.whole && detail != tc.says) ||
				(tc.cause != "" && obs.Unhealthy.Cause != tc.cause) {
				t.Errorf("ObserveResource = %+v; want %s, unhealthy %v %q, naming %q", obs, tc.state, tc.unwell, tc.cause, tc.says)
			}
			if obs.State == contract.Present && (obs.Outputs["host"] != "shop-store" || obs.Outputs["port"] != "7000") {
				t.Errorf("the outputs are %v; want host shop-store on port 7000", obs.Outputs)
			}
		})
	}
}

var updateDatabaseFiles = flag.Bool("update-database-files", false, "write testdata/database-files.golden.json from what a Database renders")

const databaseFilesGolden = "testdata/database-files.golden.json"

func TestDatabase_WithNoGroupOrLoginAskedRendersTodaysFilesByteForByte(t *testing.T) {
	e := newDBEnv(t)

	e.Land(t, e.Desired("shop", nil))

	got, err := json.MarshalIndent(e.Under("shop"), "", "  ")
	if err != nil {
		t.Fatalf("encoding shop's files: %v", err)
	}
	got = append(got, '\n')
	if *updateDatabaseFiles {
		if err := os.WriteFile(databaseFilesGolden, got, 0o644); err != nil {
			t.Fatalf("writing %s: %v", databaseFilesGolden, err)
		}
	}
	want, err := os.ReadFile(databaseFilesGolden)
	if err != nil {
		t.Fatalf("reading %s: %v", databaseFilesGolden, err)
	}
	if string(got) != string(want) {
		t.Errorf("shop's files with no group or login asked read\n%s\nwant them byte for byte as %s holds them\n%s", got, databaseFilesGolden, want)
	}
}

func TestDatabase_AContextMarkedReadOnlyLandsNothingOnTheHostRepository(t *testing.T) {
	e := newDBEnv(t)
	before := len(e.Requests())

	_, err := e.DB.EnsureResources(contract.WithReadOnly(context.Background()), e.Desired("shop", nil))

	if !errors.Is(err, contract.ErrReadOnly) {
		t.Errorf("EnsureResources for a read-only context = %v, want an error wrapping contract.ErrReadOnly", err)
	}
	for _, r := range e.Requests()[before:] {
		if r.Method != "GET" {
			t.Errorf("a read-only context sent %s %s to the host repository, want nothing but reads", r.Method, r.Path)
		}
	}
}
