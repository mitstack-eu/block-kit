package contract

import (
	"encoding/json"
	"time"
)

// Fact is one thing a program on a user's machine last read there, At when it began that reading.
type Fact struct {
	Name  string          `json:"name"`
	Value json.RawMessage `json:"value"`
	At    time.Time       `json:"at"`
}

// The names of the facts a Docker host states about itself, beside those it states for each app.
const (
	FactCapacity = "capacity"
	FactAgent    = "agent"
	FactProbe    = "probe"
	FactTLS      = "tls"
	FactInstall  = "install"
	FactVolumes  = "volumes"
	// FactBackups says in its value's error why the host takes no backups, which is null on a host that takes them.
	FactBackups = "backups"
)

// The names of the facts a server states about itself.
const (
	FactReady     = "ready"
	FactFirstBoot = "first-boot"
)

// The names of the facts a cluster states about itself, beside those it states for each subscription, each Application and each namespace.
const (
	FactNodes = "nodes"
	// FactIngresses is every Ingress of the cluster in one value, since a block refuses a hostname that any other namespace serves.
	FactIngresses      = "ingresses"
	FactIngressAnswers = "ingress-answers"
	FactGateways       = "gateways"
	FactRunners        = "runners"
	FactEtcdMembers    = "etcd-members"
)

// The names of the indexes, each a FactIndex of a list whose things have a fact of their own, named after the index, a slash and the thing.
const (
	FactSubscriptionObjects = "subscription-objects"
	FactAppliedObjects      = "applied-objects"
	FactPods                = "pods"
	FactStorageClaims       = "storage-claims"
	FactDatabases           = "databases"
)

// FactIndex names every thing that has an entry in a list, from the same reading as the facts of the things themselves.
type FactIndex struct {
	// Names holds the subscriptions, Applications or namespaces, empty and never nil once the list was read and holds nothing.
	Names []string `json:"names"`
	// Complete is whether the list was read whole, so a thing Names lacks has no entry of any kind.
	Complete bool `json:"complete"`
	// Kinds are the object kinds that were read whole when Complete is false.
	Kinds []string `json:"kinds,omitempty"`
}

func ContainersFact(app string) string { return "containers/" + app }

func ReleaseFact(app string) string { return "release/" + app }

func BackupsFact(app string) string { return FactBackups + "/" + app }

func HostnamesFact(app string) string { return "hostnames/" + app }

func SubscriptionObjectsFact(subscription string) string {
	return FactSubscriptionObjects + "/" + subscription
}

func AppliedObjectsFact(application string) string { return FactAppliedObjects + "/" + application }

func PodsFact(namespace string) string { return FactPods + "/" + namespace }

func StorageClaimsFact(namespace string) string { return FactStorageClaims + "/" + namespace }

func DatabasesFact(namespace string) string { return FactDatabases + "/" + namespace }

func BackupWindowsFact(namespace string) string { return "backup-windows/" + namespace }
