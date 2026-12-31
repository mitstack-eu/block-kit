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
	FactNodes          = "nodes"
	FactIngressAnswers = "ingress-answers"
	FactGateways       = "gateways"
	FactRunners        = "runners"
	FactEtcdMembers    = "etcd-members"
)

func ContainersFact(app string) string { return "containers/" + app }

func ReleaseFact(app string) string { return "release/" + app }

func BackupsFact(app string) string { return FactBackups + "/" + app }

func HostnamesFact(app string) string { return "hostnames/" + app }

func SubscriptionObjectsFact(subscription string) string {
	return "subscription-objects/" + subscription
}

func AppliedObjectsFact(application string) string { return "applied-objects/" + application }

func PodsFact(namespace string) string { return "pods/" + namespace }

func IngressesFact(namespace string) string { return "ingresses/" + namespace }

func StorageClaimsFact(namespace string) string { return "storage-claims/" + namespace }

func DatabasesFact(namespace string) string { return "databases/" + namespace }

func BackupWindowsFact(namespace string) string { return "backup-windows/" + namespace }
