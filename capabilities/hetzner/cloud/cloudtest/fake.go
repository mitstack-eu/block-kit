// Package cloudtest is a fake of the Hetzner Cloud API's servers, firewalls, primary IPs, SSH keys and actions that keeps state and answers as Hetzner documents.
package cloudtest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Kinds a test names in Object, Drop and Created, and finds as the keys of what Held returns.
const (
	Servers    = "servers"
	Firewalls  = "firewalls"
	PrimaryIPs = "primary_ips"
	SSHKeys    = "ssh_keys"
)

var singular = map[string]string{Servers: "server", Firewalls: "firewall", PrimaryIPs: "primary_ip", SSHKeys: "ssh_key"}

var inUseCodes = map[string]string{Firewalls: "resource_in_use", PrimaryIPs: "must_be_unassigned"}

// PrimaryIP is an address as a test seeds it, with AssigneeID 0 while no server holds it.
type PrimaryIP struct {
	Location   string
	AssigneeID int64
	AutoDelete bool
	Labels     map[string]string
}

type Fake struct {
	// Hook answers a request itself when it returns true, ahead of the fake's state, as a fault a test injects does.
	Hook func(w http.ResponseWriter, r *http.Request) bool
	// PerPage is how many resources one page of a list holds.
	PerPage int

	t       testing.TB
	srv     *httptest.Server
	token   string
	mu      sync.Mutex
	nextID  int64
	kinds   map[string]map[int64]map[string]any
	created map[string][]map[string]any
	writes  []string
	// actions run until their first read, so a caller that never waits on one is seen not to.
	actions map[int64]map[string]any
}

// actionsPath is the API's actions, which a test's Hook sees too, though they are no kind a test names.
const actionsPath = "actions"

// New serves the fake until the test ends, to a client presenting token.
func New(t testing.TB, token string) *Fake {
	t.Helper()
	f := &Fake{t: t, token: token, PerPage: 50, nextID: 1000, kinds: map[string]map[int64]map[string]any{}, created: map[string][]map[string]any{},
		actions: map[int64]map[string]any{}}
	for kind := range singular {
		f.kinds[kind] = map[int64]map[string]any{}
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// URL is the API's base, which a test passes to its client.
func (f *Fake) URL() string { return f.srv.URL + "/v1" }

// Refuse answers as the API answers an error.
func Refuse(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func success() map[string]any {
	now := time.Now().UTC().Format(time.RFC3339)
	return map[string]any{"id": 1, "command": "x", "status": "success", "progress": 100, "resources": []any{}, "error": nil, "started": now, "finished": now}
}

func (f *Fake) serve(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer "+f.token {
		Refuse(w, http.StatusUnauthorized, "unauthorized", "unable to authenticate")
		return
	}
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v1/"), "/")
	kind := parts[0]
	if _, ok := singular[kind]; !ok && kind != actionsPath {
		f.unmodelled(w, r)
		return
	}
	if f.Hook != nil && f.Hook(w, r) {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var body map[string]any
	raw, err := io.ReadAll(r.Body)
	if err == nil && len(bytes.TrimSpace(raw)) > 0 {
		err = json.Unmarshal(raw, &body)
	}
	if err != nil {
		f.t.Errorf("the Hetzner fake could not read the body of %s %s: %v", r.Method, r.URL.RequestURI(), err)
		Refuse(w, http.StatusBadRequest, "json_error", "the request body is not a JSON object")
		return
	}
	switch {
	case kind == actionsPath && r.Method == http.MethodGet && len(parts) == 2:
		f.readAction(w, parts[1])
	case kind == actionsPath:
		f.unmodelled(w, r)
	case r.Method == http.MethodGet && len(parts) == 1:
		f.list(w, r, kind)
	case len(parts) == 2:
		f.byID(w, r, kind, parts[1], body)
	case kind == Firewalls && r.Method == http.MethodPost && len(parts) == 4 && parts[2] == "actions" && parts[3] == "remove_from_resources":
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		f.removeFirewallFrom(w, parts[1], body)
	case r.Method == http.MethodPost && len(parts) == 1:
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		f.created[kind] = append(f.created[kind], body)
		f.create(w, kind, body)
	default:
		f.unmodelled(w, r)
	}
}

func (f *Fake) unmodelled(w http.ResponseWriter, r *http.Request) {
	f.t.Errorf("the Hetzner fake received an unmodelled call: %s %s", r.Method, r.URL.RequestURI())
	Refuse(w, http.StatusNotImplemented, "not_implemented", "not modelled")
}

func (f *Fake) list(w http.ResponseWriter, r *http.Request, kind string) {
	selector := r.URL.Query().Get("label_selector")
	if err := supported(selector); err != nil {
		f.t.Errorf("the Hetzner fake received %s %s: %v", r.Method, r.URL.RequestURI(), err)
		Refuse(w, http.StatusNotImplemented, "not_implemented", err.Error())
		return
	}
	matching := []any{}
	for _, id := range slices.Sorted(maps.Keys(f.kinds[kind])) {
		if labelsMatch(f.kinds[kind][id]["labels"].(map[string]any), selector) {
			matching = append(matching, f.kinds[kind][id])
		}
	}
	page := 1
	if raw := r.URL.Query().Get("page"); raw != "" {
		var err error
		if page, err = strconv.Atoi(raw); err != nil || page < 1 {
			Refuse(w, http.StatusBadRequest, "invalid_input", "page must be a whole number from 1")
			return
		}
	}
	from, to := min((page-1)*f.PerPage, len(matching)), min(page*f.PerPage, len(matching))
	var next any
	if to < len(matching) {
		next = page + 1
	}
	pagination := map[string]any{"page": page, "per_page": f.PerPage, "last_page": max(1, (len(matching)+f.PerPage-1)/f.PerPage), "total_entries": len(matching), "next_page": next}
	reply(w, http.StatusOK, map[string]any{kind: matching[from:to], "meta": map[string]any{"pagination": pagination}})
}

// supported refuses a selector term other than key=value, the one form the fake matches.
func supported(selector string) error {
	for _, term := range strings.Split(selector, ",") {
		k, v, found := strings.Cut(term, "=")
		if term != "" && (!found || k == "" || strings.ContainsAny(k, "! ()") || strings.HasPrefix(v, "=")) {
			return fmt.Errorf("label selector term %q is not of the form key=value, the only form the fake matches", term)
		}
	}
	return nil
}

func labelsMatch(labels map[string]any, selector string) bool {
	for _, term := range strings.Split(selector, ",") {
		if term == "" {
			continue
		}
		k, v, _ := strings.Cut(term, "=")
		if labels[k] != v {
			return false
		}
	}
	return true
}

// parseID answers 400 to an id that is not a number.
func parseID(w http.ResponseWriter, rawID string) (int64, bool) {
	id, err := strconv.ParseInt(rawID, 10, 64)
	if err != nil {
		Refuse(w, http.StatusBadRequest, "invalid_input", "the id must be a number")
		return 0, false
	}
	return id, true
}

func (f *Fake) byID(w http.ResponseWriter, r *http.Request, kind, rawID string, body map[string]any) {
	id, ok := parseID(w, rawID)
	if !ok {
		return
	}
	obj, ok := f.kinds[kind][id]
	if !ok {
		Refuse(w, http.StatusNotFound, "not_found", kind+" not found")
		return
	}
	switch {
	case r.Method == http.MethodGet:
		reply(w, http.StatusOK, map[string]any{singular[kind]: obj})
	case r.Method == http.MethodDelete:
		if refusal := f.inUse(kind, id); refusal != "" {
			Refuse(w, http.StatusUnprocessableEntity, inUseCodes[kind], refusal)
			return
		}
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		f.remove(kind, id)
		if kind == Servers {
			reply(w, http.StatusOK, map[string]any{"action": success()})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	case r.Method == http.MethodPut && kind == PrimaryIPs:
		f.writes = append(f.writes, r.Method+" "+r.URL.Path)
		obj["auto_delete"] = body["auto_delete"]
		reply(w, http.StatusOK, map[string]any{singular[kind]: obj})
	default:
		f.unmodelled(w, r)
	}
}

func (f *Fake) inUse(kind string, id int64) string {
	if kind == PrimaryIPs && f.kinds[kind][id]["assignee_id"] != nil {
		return "primary IP is assigned"
	}
	for _, s := range f.kinds[Servers] {
		for _, fw := range s["public_net"].(map[string]any)["firewalls"].([]any) {
			if kind == Firewalls && fw.(map[string]any)["id"] == id {
				return "firewall is applied"
			}
		}
	}
	return ""
}

func (f *Fake) remove(kind string, id int64) {
	obj := f.kinds[kind][id]
	delete(f.kinds[kind], id)
	if kind != Servers {
		return
	}
	for _, fw := range f.kinds[Firewalls] {
		fw["applied_to"] = withoutServer(fw["applied_to"].([]any), id)
	}
	ipID := obj["public_net"].(map[string]any)["ipv4"].(map[string]any)["id"].(int64)
	if ip, ok := f.kinds[PrimaryIPs][ipID]; ok {
		if ip["auto_delete"] == true {
			delete(f.kinds[PrimaryIPs], ipID)
		} else {
			ip["assignee_id"] = nil
		}
	}
}

// nameTaken leaves SSH keys out, since Hetzner's API reference asks for a name of its own from every other kind here and not from them.
func (f *Fake) nameTaken(kind string, name any) bool {
	if kind == SSHKeys || name == nil {
		return false
	}
	for _, held := range f.kinds[kind] {
		if held["name"] == name {
			return true
		}
	}
	return false
}

func (f *Fake) create(w http.ResponseWriter, kind string, body map[string]any) {
	labels, _ := body["labels"].(map[string]any)
	if labels == nil {
		labels = map[string]any{}
	}
	if f.nameTaken(kind, body["name"]) {
		Refuse(w, http.StatusConflict, "uniqueness_error", fmt.Sprintf("the project already holds a %s named %q", singular[kind], body["name"]))
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	switch kind {
	case PrimaryIPs:
		autoDelete, _ := body["auto_delete"].(bool)
		id := f.addPrimaryIP(body["name"], body["location"], autoDelete, labels, now)
		reply(w, http.StatusCreated, map[string]any{"primary_ip": f.kinds[kind][id], "action": nil})
	case Firewalls:
		f.createFirewall(w, body, labels, now)
	case Servers:
		f.nextID++
		f.createServer(w, f.nextID, body, labels, now)
	case SSHKeys:
		id := f.addSSHKey(body["name"], body["public_key"], labels, now)
		reply(w, http.StatusCreated, map[string]any{"ssh_key": f.kinds[kind][id]})
	}
}

func (f *Fake) addSSHKey(name, publicKey any, labels map[string]any, now string) int64 {
	f.nextID++
	f.kinds[SSHKeys][f.nextID] = map[string]any{"id": f.nextID, "name": name, "public_key": publicKey, "labels": labels,
		"fingerprint": fmt.Sprintf("fingerprint-%d", f.nextID), "created": now}
	return f.nextID
}

// AddSSHKey seeds a key in the project's SSH key store, as another run or a person could have left one, and returns its id.
func (f *Fake) AddSSHKey(name string, labels map[string]string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	held := map[string]any{}
	for k, v := range labels {
		held[k] = v
	}
	return f.addSSHKey(name, "ssh-ed25519 AAAAseeded "+name, held, time.Now().UTC().Format(time.RFC3339))
}

func (f *Fake) addPrimaryIP(name, location any, autoDelete bool, labels map[string]any, now string) int64 {
	f.nextID++
	id := f.nextID
	f.kinds[PrimaryIPs][id] = map[string]any{"id": id, "name": name, "type": "ipv4", "ip": fmt.Sprintf("203.0.113.%d", id%250), "labels": labels,
		"assignee_id": nil, "assignee_type": "server", "auto_delete": autoDelete, "created": now, "location": map[string]any{"name": location}}
	return id
}

// createServer takes the primary IP the body names, or as Hetzner does for a body naming none, a new address that dies with the server.
func (f *Fake) createServer(w http.ResponseWriter, id int64, body, labels map[string]any, now string) {
	fwIDs, ok := f.firewallIDs(w, asList(body["firewalls"]))
	if !ok {
		return
	}
	net, _ := body["public_net"].(map[string]any)
	ipID, named := net["ipv4"].(float64)
	if !named {
		ipID = float64(f.addPrimaryIP(fmt.Sprintf("ip-%d", id), body["location"], true, map[string]any{}, now))
	}
	ip, ok := f.kinds[PrimaryIPs][int64(ipID)]
	if !ok || ip["assignee_id"] != nil {
		Refuse(w, http.StatusUnprocessableEntity, "primary_ip_assigned", "the primary IP is missing or assigned")
		return
	}
	ip["assignee_id"] = id
	firewalls := []any{}
	for _, fwID := range fwIDs {
		firewalls = append(firewalls, map[string]any{"id": fwID, "status": "applied"})
		if held, ok := f.kinds[Firewalls][fwID]; ok {
			held["applied_to"] = append(held["applied_to"].([]any), map[string]any{"type": "server", "server": map[string]any{"id": id}})
		}
	}
	obj := map[string]any{
		"id": id, "name": body["name"], "status": "running", "created": now, "labels": labels,
		"server_type": map[string]any{"name": body["server_type"]}, "image": map[string]any{"name": body["image"]},
		"location":   map[string]any{"name": body["location"]},
		"public_net": map[string]any{"ipv4": map[string]any{"id": int64(ipID), "ip": ip["ip"]}, "firewalls": firewalls},
	}
	f.kinds[Servers][id] = obj
	reply(w, http.StatusCreated, map[string]any{"server": obj, "action": success(), "next_actions": []any{}, "root_password": "root-password-never-kept"})
}

func asList(v any) []any {
	list, _ := v.([]any)
	return list
}

func (f *Fake) firewallIDs(w http.ResponseWriter, entries []any) ([]int64, bool) {
	var ids []int64
	for _, entry := range entries {
		fw, _ := entry.(map[string]any)
		id, ok := fw["firewall"].(float64)
		if !ok {
			f.t.Errorf("the Hetzner fake received a server create whose firewalls entry %v names no firewall id", entry)
			Refuse(w, http.StatusBadRequest, "invalid_input", "each firewalls entry needs a firewall id")
			return nil, false
		}
		ids = append(ids, int64(id))
	}
	return ids, true
}

// appliedServerIDs reads the server ids of an apply_to or remove_from list, answering 404 to an unknown server and failing the test on a resource it does not model.
func (f *Fake) appliedServerIDs(w http.ResponseWriter, resources []any) ([]int64, bool) {
	var ids []int64
	for _, resource := range resources {
		entry, _ := resource.(map[string]any)
		server, _ := entry["server"].(map[string]any)
		id, ok := server["id"].(float64)
		if entry["type"] != "server" || !ok {
			f.t.Errorf("the Hetzner fake received a firewall resource it does not model: %v", resource)
			Refuse(w, http.StatusNotImplemented, "not_implemented", "only a server named by id is modelled")
			return nil, false
		}
		if _, ok := f.kinds[Servers][int64(id)]; !ok {
			Refuse(w, http.StatusNotFound, "not_found", fmt.Sprintf("server %d not found", int64(id)))
			return nil, false
		}
		ids = append(ids, int64(id))
	}
	return ids, true
}

// createFirewall applies the firewall to each server its apply_to names, through an action that runs until its first read.
func (f *Fake) createFirewall(w http.ResponseWriter, body, labels map[string]any, now string) {
	servers, ok := f.appliedServerIDs(w, asList(body["apply_to"]))
	if !ok {
		return
	}
	f.nextID++
	id := f.nextID
	obj := map[string]any{"id": id, "name": body["name"], "labels": labels, "rules": body["rules"], "applied_to": []any{}, "created": now}
	f.kinds[Firewalls][id] = obj
	actions := []any{}
	for _, serverID := range servers {
		server := f.kinds[Servers][serverID]["public_net"].(map[string]any)
		server["firewalls"] = append(server["firewalls"].([]any), map[string]any{"id": id, "status": "applied"})
		obj["applied_to"] = append(obj["applied_to"].([]any), map[string]any{"type": "server", "server": map[string]any{"id": serverID}})
		actions = append(actions, f.newAction("apply_firewall", now))
	}
	reply(w, http.StatusCreated, map[string]any{"firewall": obj, "actions": actions})
}

func (f *Fake) removeFirewallFrom(w http.ResponseWriter, rawID string, body map[string]any) {
	id, ok := parseID(w, rawID)
	if !ok {
		return
	}
	obj, ok := f.kinds[Firewalls][id]
	if !ok {
		Refuse(w, http.StatusNotFound, "not_found", "firewall not found")
		return
	}
	servers, ok := f.appliedServerIDs(w, asList(body["remove_from"]))
	if !ok {
		return
	}
	now := time.Now().UTC().Format(time.RFC3339)
	actions := []any{}
	for _, serverID := range servers {
		net := f.kinds[Servers][serverID]["public_net"].(map[string]any)
		net["firewalls"] = slices.DeleteFunc(net["firewalls"].([]any), func(fw any) bool { return fw.(map[string]any)["id"] == id })
		obj["applied_to"] = withoutServer(obj["applied_to"].([]any), serverID)
		actions = append(actions, f.newAction("remove_firewall", now))
	}
	reply(w, http.StatusCreated, map[string]any{"actions": actions})
}

func withoutServer(applied []any, serverID int64) []any {
	return slices.DeleteFunc(applied, func(entry any) bool {
		return entry.(map[string]any)["server"].(map[string]any)["id"] == serverID
	})
}

func (f *Fake) newAction(command, now string) map[string]any {
	f.nextID++
	action := map[string]any{"id": f.nextID, "command": command, "status": "running", "progress": 0, "resources": []any{}, "error": nil, "started": now, "finished": nil}
	f.actions[f.nextID] = action
	return maps.Clone(action)
}

// readAction finishes the action, which Hetzner would have done by the time a waiter reads it.
func (f *Fake) readAction(w http.ResponseWriter, rawID string) {
	id, ok := parseID(w, rawID)
	if !ok {
		return
	}
	action, ok := f.actions[id]
	if !ok {
		Refuse(w, http.StatusNotFound, "not_found", "action not found")
		return
	}
	action["status"], action["progress"], action["finished"] = "success", 100, time.Now().UTC().Format(time.RFC3339)
	reply(w, http.StatusOK, map[string]any{"action": action})
}

// AddServer seeds a running server with an address that dies with it, as another run or a person could have left one, and returns its id.
func (f *Fake) AddServer(name string, labels map[string]string) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	held := map[string]any{}
	for k, v := range labels {
		held[k] = v
	}
	f.nextID++
	id := f.nextID
	f.createServer(httptest.NewRecorder(), id, map[string]any{"name": name, "location": "nbg1"}, held, time.Now().UTC().Format(time.RFC3339))
	return id
}

// AddPrimaryIP seeds an address and returns its id.
func (f *Fake) AddPrimaryIP(ip PrimaryIP) int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	labels := map[string]any{}
	for k, v := range ip.Labels {
		labels[k] = v
	}
	id := f.addPrimaryIP(fmt.Sprintf("ip-%d", f.nextID+1), ip.Location, ip.AutoDelete, labels, time.Now().UTC().Format(time.RFC3339))
	if ip.AssigneeID != 0 {
		f.kinds[PrimaryIPs][id]["assignee_id"] = ip.AssigneeID
	}
	return id
}

// SetAutoDelete sets an address's auto_delete as a person could in Hetzner's console.
func (f *Fake) SetAutoDelete(id int64, on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kinds[PrimaryIPs][id]["auto_delete"] = on
}

// Assign marks an address as held by a server the fake need not know.
func (f *Fake) Assign(id, serverID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.kinds[PrimaryIPs][id]["assignee_id"] = serverID
}

// Held gives the ids of each kind's resources the selector matches.
func (f *Fake) Held(selector string) map[string][]int64 {
	f.t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string][]int64{}
	if err := supported(selector); err != nil {
		f.t.Errorf("Held(%q): %v", selector, err)
		return out
	}
	for kind, objs := range f.kinds {
		for id, obj := range objs {
			if labelsMatch(obj["labels"].(map[string]any), selector) {
				out[kind] = append(out[kind], id)
			}
		}
	}
	return out
}

func (f *Fake) Object(kind string, id int64) (map[string]any, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	obj, ok := f.kinds[kind][id]
	return obj, ok
}

// Drop deletes a resource behind the block's back, a server as Hetzner deletes one.
func (f *Fake) Drop(kind string, id int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if kind == Servers {
		if _, ok := f.kinds[kind][id]; ok {
			f.remove(kind, id)
		}
		return
	}
	delete(f.kinds[kind], id)
}

// Writes lists each modelled write the fake received, as "METHOD /v1/path", including one it went on to refuse, except a refused delete or update of an object.
func (f *Fake) Writes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.writes)
}

// Created gives the bodies of each create of a kind, in order.
func (f *Fake) Created(kind string) []map[string]any {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.created[kind])
}
