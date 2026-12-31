package dockerhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/helpers/statesender"
	"github.com/mitstack-eu/block-kit/observe"
)

// HostFacts reads a Docker host from the facts it states, each method only the facts it needs, and answers a wait holding an *observe.FactNotReadError for one that is missing, too old or unreadable.
type HostFacts struct {
	API observe.FactsAPI
	// Desired is the request, whose attestation of an absent Host is taken without reading a fact.
	Desired contract.Desired
	// Host is the host's subscription.
	Host string
	// Now is the time a fact's age is counted from, and its zero value the present.
	Now time.Time
	// Fallback, when set, is read for a host that never stated its agent, as one whose release still sends node reports alone.
	Fallback observe.NodeReportsAPI
}

// hostMember is one fact and the path under the node report's host member that holds the same value.
type hostMember struct {
	fact string
	path []string
	read func(context.Context, observe.FactsAPI, observe.FactAsk) (json.RawMessage, time.Time, error)
}

func member[T any](fact string, path ...string) hostMember {
	return hostMember{fact: fact, path: path, read: func(ctx context.Context, api observe.FactsAPI, ask observe.FactAsk) (json.RawMessage, time.Time, error) {
		value, at, err := observe.ReadFact[shaped[T]](ctx, api, ask)
		return value.raw, at, err
	}}
}

// shaped keeps a value as it was sent once it reads as a T, so a value of another shape is unreadable and never an empty one.
type shaped[T any] struct{ raw json.RawMessage }

func (s *shaped[T]) UnmarshalJSON(raw []byte) error {
	var value T
	if err := json.Unmarshal(raw, &value); err != nil {
		return err
	}
	s.raw = bytes.Clone(raw)
	return nil
}

type anyObject = map[string]json.RawMessage

var (
	capacityMember = member[anyObject](contract.FactCapacity, "capacity")
	agentMember    = member[anyObject](contract.FactAgent, "agent")
	probeMember    = member[anyObject](contract.FactProbe, "probe")
	volumesMember  = member[[]anyObject](contract.FactVolumes, "volumes")
	// takesBackupsMember says why the host takes no backup of any app, if it takes none.
	takesBackupsMember = member[anyObject](contract.FactBackups, "backups")
)

func containersMember(app string) hostMember {
	return member[[]Container](contract.ContainersFact(app), "apps", app)
}

func releaseMember(app string) hostMember {
	return member[releaseOutput](contract.ReleaseFact(app), "releases", app)
}

func backupsMember(app string) hostMember {
	return member[anyObject](contract.BackupsFact(app), "backups")
}

// factWait is a wait for the host's next facts that still tells which fact could not be read and why.
type factWait struct{ wait, notRead error }

func (w *factWait) Error() string      { return w.wait.Error() }
func (w *factWait) Unwrap() error      { return w.wait }
func (w *factWait) As(target any) bool { return errors.As(w.notRead, target) }

// read answers a report holding the members alone, so a caller asks it for nothing it did not name here.
func (h HostFacts) read(ctx context.Context, members ...hostMember) (Report, error) {
	if h.Host == "" {
		return Report{}, handler.Refuse("host-binding", "the host binding carries no subscriptionId, so the host's facts cannot be read")
	}
	if absent, ok := absentHost(h.Desired, h.Host); ok {
		return absent, nil
	}
	host, readAt := map[string]any{}, map[string]time.Time{}
	for _, m := range members {
		value, at, err := m.read(ctx, h.API, observe.FactAsk{Source: h.Host, Name: m.fact, NotBefore: h.oldest()})
		if err != nil {
			return h.withoutFact(ctx, err)
		}
		place(host, m.path, value)
		readAt[m.fact] = at
	}
	body, err := json.Marshal(map[string]any{"host": host})
	if err != nil {
		return Report{}, fmt.Errorf("putting the host's facts together: %w", err)
	}
	return Report{body: body, state: body, readAt: readAt}, nil
}

func place(host map[string]any, path []string, value json.RawMessage) {
	if len(path) == 1 {
		host[path[0]] = value
		return
	}
	host[path[0]] = map[string]any{path[1]: value}
}

func (h HostFacts) oldest() time.Time {
	now := h.Now
	if now.IsZero() {
		now = time.Now()
	}
	return now.Add(-statesender.FactsFreshFor)
}

// withoutFact answers the newest node report of a host that states no facts yet, and otherwise a wait for the fact that err says cannot be read.
func (h HostFacts) withoutFact(ctx context.Context, err error) (Report, error) {
	var notRead *observe.FactNotReadError
	if !errors.As(err, &notRead) {
		return Report{}, fmt.Errorf("reading the host's facts: %w", err)
	}
	if h.Fallback != nil && notRead.Reason == observe.FactNeverStated {
		states, err := h.statesFacts(ctx)
		if err != nil {
			return Report{}, err
		}
		if !states {
			report, found, err := NewestReport(ctx, h.Fallback, h.Desired, h.Host)
			if err != nil || found {
				return report, err
			}
		}
	}
	return Report{}, &factWait{wait: handler.WaitForSignal("%v, so this waits until the host states it", notRead), notRead: notRead}
}

// statesFacts reports whether the host ever stated its agent, however long ago, since one that did may have a fact missing its node report no longer tells.
func (h HostFacts) statesFacts(ctx context.Context) (bool, error) {
	_, err := h.API.Fact(ctx, observe.FactAsk{Source: h.Host, Name: contract.FactAgent})
	var notRead *observe.FactNotReadError
	if errors.As(err, &notRead) {
		return notRead.Reason != observe.FactNeverStated, nil
	}
	if err != nil {
		return false, fmt.Errorf("reading the host's facts: %w", err)
	}
	return true, nil
}

// Capacity is the allocatable capacity the host states, for part, which a refusal or a wait names.
func (h HostFacts) Capacity(ctx context.Context, part string) (Allocatable, error) {
	report, err := h.read(ctx, capacityMember)
	if err != nil {
		return Allocatable{}, err
	}
	return Capacity(report, true, part)
}

// CheckRoom answers what the package's CheckRoom does, from the capacity the host states.
func (h HostFacts) CheckRoom(ctx context.Context, ask Ask, others Reservation) error {
	allocatable, err := h.Capacity(ctx, ask.Part)
	if err != nil {
		return err
	}
	return fitRoom(allocatable, ask, others)
}

// SyncedCommit is the commit the host's agent last synced, as Report.SyncedCommit reads it.
func (h HostFacts) SyncedCommit(ctx context.Context) (string, error) {
	report, err := h.read(ctx, agentMember)
	if err != nil {
		return "", err
	}
	return report.SyncedCommit()
}

// ProbeDir is the directory of the host's health probe, as Report.ProbeDir reads it.
func (h HostFacts) ProbeDir(ctx context.Context) (string, error) {
	report, err := h.read(ctx, probeMember)
	if err != nil {
		return "", err
	}
	return report.ProbeDir()
}

// AppContainers lists app's containers, whose Logs and HealthCheck are empty, since a fact holds no output.
func (h HostFacts) AppContainers(ctx context.Context, app string) ([]Container, error) {
	report, err := h.read(ctx, containersMember(app))
	if err != nil {
		return nil, err
	}
	return report.AppContainers(app)
}

// AppHealth judges app's containers labelled sub, as Report.AppHealth does.
func (h HostFacts) AppHealth(ctx context.Context, app, sub string, causes ContainerCauses) (*contract.Unhealthy, string, error) {
	report, err := h.read(ctx, containersMember(app))
	if err != nil {
		return nil, "", err
	}
	return report.AppHealth(app, sub, causes)
}

// AppRelease reads app's newest release command and the digest it serves, as Report.AppRelease does.
func (h HostFacts) AppRelease(ctx context.Context, app, sub string) (AppRelease, error) {
	report, err := h.read(ctx, releaseMember(app), containersMember(app))
	if err != nil {
		return AppRelease{}, err
	}
	return report.AppRelease(app, sub)
}

// ReleaseAgainst judges app's newest release command against the image asked for, as Report.ReleaseAgainst does.
func (h HostFacts) ReleaseAgainst(ctx context.Context, app, sub, asked string) (AskedRelease, error) {
	report, err := h.read(ctx, releaseMember(app), containersMember(app))
	if err != nil {
		return AskedRelease{}, err
	}
	return report.ReleaseAgainst(app, sub, asked)
}
