package dockerhost

import (
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

// Roles is how an engine makes the privilege groups and extra logins a subscription asks for.
type Roles struct {
	Rights []string
	// Reserved matches the role names the engine keeps for itself, nil when it keeps none.
	Reserved *regexp.Regexp
	// Entrypoint, Dump and Restore replace the Engine's from a subscription's first ask for roles on, even after it takes them all out, so the engine can drop them; Dump and Restore keep owners and grants.
	Entrypoint    []string
	Dump, Restore string
}

// GroupsVariable and LoginsVariable carry the roles into the container as space-separated name=item,item entries.
const (
	GroupsVariable      = "DB_GROUPS"
	LoginsVariable      = "DB_LOGINS"
	LoginPasswordPrefix = "DB_PASSWORD_"

	paramGroups        = "groups"
	paramLogins        = "logins"
	outputLoginSecrets = "loginSecrets"
	maxRoleNameLength  = 63

	// appUserSuffix and appPasswordSuffix follow a login's name in capitals in the variables an app reads it by.
	appUserSuffix     = "_USER"
	appPasswordSuffix = "_PASSWORD"
)

var roleNameRe = regexp.MustCompile(fmt.Sprintf(`^[a-z_][a-z0-9_]{0,%d}$`, maxRoleNameLength-1))

// role is one group with its rights, or one login with its groups, its items sorted.
type role struct {
	name  string
	items []string
}

type roles struct {
	groups, logins []role
}

func (r roles) asked() bool { return len(r.groups) > 0 || len(r.logins) > 0 }

func (db Database) readRoles(d contract.Desired, passwordSource string) (roles, error) {
	groups, err := readEntries(d.Params, paramGroups, "group", "rights")
	if err != nil {
		return roles{}, err
	}
	logins, err := readEntries(d.Params, paramLogins, "login", "groups")
	if err != nil {
		return roles{}, err
	}
	r := roles{groups: groups, logins: logins}
	if !r.asked() {
		return r, nil
	}
	if db.Engine.Roles == nil {
		return roles{}, handler.Refuse("invalid-param", "%s makes no privilege group or extra login, so it cannot take params[%q] or params[%q]",
			db.Block, paramGroups, paramLogins)
	}
	if err := db.checkRoles(r, passwordSource); err != nil {
		return roles{}, err
	}
	slices.SortFunc(r.groups, byName)
	slices.SortFunc(r.logins, byName)
	return r, nil
}

// readEntries reads a list of entries each holding a name and one comma-separated field, refusing one that asks for more by name.
func readEntries(params map[string]string, param, kind, field string) ([]role, error) {
	text := strings.TrimSpace(params[param])
	if text == "" {
		return nil, nil
	}
	var entries []map[string]any
	if err := json.Unmarshal([]byte(text), &entries); err != nil {
		return nil, handler.Refuse("invalid-param", "params[%q] does not read as a list of entries with the fields name and %s: %v", param, field, err)
	}
	var rs []role
	for i, entry := range entries {
		name, _ := entry["name"].(string)
		label := name
		if label == "" {
			label = fmt.Sprintf("#%d", i+1)
		}
		for _, key := range slices.Sorted(maps.Keys(entry)) {
			_, isText := entry[key].(string)
			switch {
			case key != "name" && key != field:
				return nil, handler.Refuse("invalid-param", "the %s %s asks for %s, and a %s holds only the fields name and %s", kind, label, key, kind, field)
			case !isText:
				return nil, handler.Refuse("invalid-param", "the %s %s gives %s as something other than text", kind, label, key)
			}
		}
		items, _ := entry[field].(string)
		rs = append(rs, role{name: name, items: listItems(items)})
	}
	return rs, nil
}

func listItems(list string) []string {
	var items []string
	for item := range strings.SplitSeq(list, ",") {
		if item = strings.TrimSpace(item); item != "" && !slices.Contains(items, item) {
			items = append(items, item)
		}
	}
	slices.Sort(items)
	return items
}

func byName(a, b role) int { return strings.Compare(a.name, b.name) }

func (db Database) checkRoles(r roles, passwordSource string) error {
	passwordSecret := passwordSource[strings.LastIndex(passwordSource, ":")+1:]
	seen := map[string]bool{}
	groups := map[string]bool{}
	for _, g := range r.groups {
		if err := db.checkName("group", g.name, seen); err != nil {
			return err
		}
		groups[g.name] = true
		for _, right := range g.items {
			if !slices.Contains(db.Engine.Roles.Rights, right) {
				return handler.Refuse("invalid-param", "the group %s asks for the right %s, and a group holds only %s", g.name, right, inWords(db.Engine.Roles.Rights))
			}
		}
	}
	for _, l := range r.logins {
		if err := db.checkName("login", l.name, seen); err != nil {
			return err
		}
		if l.name == passwordSecret {
			return handler.Refuse("invalid-param", "the login %s takes the name of the secret the database's own password is kept under", l.name)
		}
		if appVariable(l.name, appPasswordSuffix) == PasswordVariable {
			return handler.Refuse("invalid-param", "the login %s reaches the app as %s and %s, the names the app reads the database's own login by",
				l.name, appVariable(l.name, appUserSuffix), PasswordVariable)
		}
		for _, g := range l.items {
			if !groups[g] {
				return handler.Refuse("invalid-param", "the login %s joins %s, which is no group params[%q] names", l.name, g, paramGroups)
			}
		}
	}
	return nil
}

func (db Database) checkName(kind, name string, seen map[string]bool) error {
	switch {
	case !roleNameRe.MatchString(name):
		return handler.Refuse("invalid-param", "the %s %q is not a lowercase letter or underscore followed by up to %d lowercase letters, digits and underscores",
			kind, name, maxRoleNameLength-1)
	case name == DatabaseUser:
		return handler.Refuse("invalid-param", "the %s %s takes the name of the database's own login %s", kind, name, DatabaseUser)
	case db.Engine.Roles.Reserved != nil && db.Engine.Roles.Reserved.MatchString(name):
		return handler.Refuse("invalid-param", "the %s %s takes a name %s keeps for itself", kind, name, db.Block)
	case seen[name]:
		return handler.Refuse("invalid-param", "the name %s is given twice, and each group and login takes a name of its own", name)
	}
	seen[name] = true
	return nil
}

func inWords(items []string) string {
	if len(items) < 2 {
		return strings.Join(items, "")
	}
	return strings.Join(items[:len(items)-1], ", ") + " and " + items[len(items)-1]
}

func entriesText(rs []role) string {
	var entries []string
	for _, r := range rs {
		entries = append(entries, r.name+"="+strings.Join(r.items, ","))
	}
	return strings.Join(entries, " ")
}

func (db Database) loginSource(login string) string { return "generated:" + db.Block + ":" + login }

func loginPasswordVariable(login string) string { return LoginPasswordPrefix + strings.ToUpper(login) }

func appVariable(login, suffix string) string { return strings.ToUpper(login) + suffix }

func (db Database) loginNames(r request) string {
	var lines strings.Builder
	for _, l := range r.roles.logins {
		fmt.Fprintf(&lines, "%s=%s\n", loginPasswordVariable(l.name), db.loginSource(l.name))
	}
	return lines.String()
}

func (db Database) loginSecrets(logins []role) string {
	var entries []string
	for _, l := range logins {
		entries = append(entries, l.name+"="+db.loginSource(l.name))
	}
	return strings.Join(entries, ",")
}
