package dockerhost

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/observe"
)

// hosted is the one container a block runs in an app's directory, with the kept volume, backups and room that go with it.
type hosted struct {
	target
	block, container string
	// what names this one, such as "shop's database" or an app's name, and kind its sort, such as "database".
	what, kind string
	// landed are the files whose presence at main decides its state.
	landed  []string
	reports observe.NodeReportsAPI
	// facts, when set, is read in place of reports, which then give a container's output and are the fallback for a host that states none yet.
	facts observe.FactsAPI
	now   time.Time
	// maxBackupAge is the MaxAge of its FinalBackup.
	maxBackupAge time.Duration
}

func (h hosted) fileRequest() string { return appPath(h.app, h.block+requestSuffix) }

func (h hosted) commitMessage(verb string) string {
	return fmt.Sprintf("%s %s %s\n\nMitstack-Subscription: %s\n", h.block, verb, h.what, h.subID)
}

func reservationFile(block string) string { return ReservationDir + "/" + block + ".json" }

// heldDisk is the disk the volume was made at, 0 when main holds no reservation, since the host makes a volume once at its first size.
func (h hosted) heldDisk(ctx context.Context, repo *hostRepo, snap snapshot) (int64, error) {
	p := appPath(h.app, reservationFile(h.block))
	if !snap.paths[p] {
		return 0, nil
	}
	text, err := repo.read(ctx, snap.head, p)
	if err != nil {
		return 0, err
	}
	var held Reservation
	if err := json.Unmarshal([]byte(text), &held); err != nil {
		return 0, fmt.Errorf("reading %s: %w", p, err)
	}
	return held.DiskBytes, nil
}

func (h hosted) hostFacts(d contract.Desired) HostFacts {
	return HostFacts{API: h.facts, Desired: d, Host: h.hostSub, Now: h.now, Fallback: h.reports}
}

// newestReport reads the host's newest node report, or the members alone from its facts when the block reads those.
func (h hosted) newestReport(ctx context.Context, d contract.Desired, members ...hostMember) (Report, bool, error) {
	if h.facts == nil {
		return NewestReport(ctx, h.reports, d, h.hostSub)
	}
	report, err := h.hostFacts(d).read(ctx, members...)
	return report, err == nil, err
}

// checkFits waits for a host that has reported no capacity, and refuses a host that takes no backups or one without
// room for size beyond what the others hold; the report it answers holds the members beside too.
func (h hosted) checkFits(ctx context.Context, d contract.Desired, repo *hostRepo, snap snapshot, size Reservation, beside ...hostMember) (Report, error) {
	others, err := otherReservations(ctx, repo, snap, appPath(h.app, reservationFile(h.block)))
	if err != nil {
		return Report{}, err
	}
	report, found, err := decodeHostReport(h.newestReport(ctx, d, append(beside, capacityMember, takesBackupsMember)...))
	if err != nil {
		return Report{}, err
	}
	ask := Ask{Part: h.what, Kind: h.kind, Size: size}
	allocatable, err := Capacity(report.Report, found, ask.Part)
	if err != nil {
		return Report{}, err
	}
	if reason := report.Host.Backups.Error; reason != nil {
		return Report{}, handler.Refuse("host-takes-no-backups",
			"the host reports %q, so a %s on it could never be backed up nor removed after a final backup; give the %s a host made with a backup public key", *reason, h.kind, h.kind)
	}
	return report.Report, fitRoom(allocatable, ask, others)
}

// land commits files, dropping what main already holds, and leaves main as it is when nothing differs.
func (h hosted) land(ctx context.Context, repo *hostRepo, snap snapshot, files map[string]string) error {
	changes, err := changedFiles(ctx, repo, snap, files)
	if err != nil {
		return err
	}
	// A request left by an unsubscribe the container outlived names a backup older than the data a later one must keep.
	if p := h.fileRequest(); snap.paths[p] {
		changes[p] = ""
	}
	if len(changes) == 0 {
		return nil
	}
	return repo.commit(ctx, snap.head, h.commitMessage("lands"), changes)
}

// remove takes the landed files and any backup request off the host, after the final backup when held says the container is this subscription's.
func (h hosted) remove(ctx context.Context, d contract.Desired, repo *hostRepo, snap snapshot, held bool) error {
	if held {
		done, err := h.backedUp(ctx, d, h.finalBackup(repo, snap))
		if err != nil || !done {
			return err
		}
	}
	removals := map[string]string{}
	for _, name := range append([]string{h.block + requestSuffix}, h.landed...) {
		if p := appPath(h.app, name); snap.paths[p] {
			removals[p] = ""
		}
	}
	if len(removals) == 0 {
		return nil
	}
	if err := repo.commit(ctx, snap.head, h.commitMessage("removes"), removals); err != nil {
		return err
	}
	log.Printf("%s: subscription %s holds no file of %s in %s", h.block, h.subID, h.what, repo.fullName)
	return nil
}

func (h hosted) backedUp(ctx context.Context, d contract.Desired, final FinalBackup) (bool, error) {
	if h.facts == nil {
		return final.Done(ctx, h.reports, d, h.hostSub)
	}
	return final.DoneByFacts(ctx, h.hostFacts(d))
}

func (h hosted) finalBackup(repo *hostRepo, snap snapshot) FinalBackup {
	p := h.fileRequest()
	return FinalBackup{
		App: h.app, Block: h.block, Kept: h.what, Now: h.now, MaxAge: h.maxBackupAge,
		Held: func(ctx context.Context) (string, error) {
			if !snap.paths[p] {
				return "", nil
			}
			return repo.read(ctx, snap.head, p)
		},
		Ask: func(ctx context.Context, request string) error {
			return repo.commit(ctx, snap.head, h.commitMessage("asks for a final backup of"), map[string]string{p: request + "\n"})
		},
	}
}

// observe waits on the host's newest node report, since files at main's head show only intent, and a container that
// has read active stays present, carrying Unhealthy, when it stops or turns unhealthy.
func (h hosted) observe(ctx context.Context, d contract.Desired, repo *hostRepo, snap snapshot, causes ContainerCauses, trouble *regexp.Regexp) (contract.Observation, error) {
	var missing []string
	for _, name := range h.landed {
		if !snap.paths[appPath(h.app, name)] {
			missing = append(missing, name)
		}
	}
	switch len(missing) {
	case 0:
	case len(h.landed):
		return contract.Observation{State: contract.Absent}, nil
	default:
		return unknown("the host's repository holds %s without %s", h.what, strings.Join(missing, " and ")), nil
	}
	report, found, err := decodeHostReport(h.newestReport(ctx, d, agentMember, containersMember(h.app)))
	var notRead *observe.FactNotReadError
	if errors.As(err, &notRead) {
		return unknown("whether the host runs %s cannot be read: %v", h.what, err), nil
	}
	if err != nil {
		return contract.Observation{}, err
	}
	if !found {
		return unknown("the host has sent no node report, so its pull agent's sync of %s cannot be read", snap.head), nil
	}
	if waits := h.behind(ctx, repo, report.Report, snap.head); waits != "" {
		return unknown("%s", waits), nil
	}
	c, ok := report.container(h.container, h.app)
	if !ok {
		return unknown("the host synced main's head %s, and its newest node report shows no %s", snap.head, h.container), nil
	}
	if report.readAt != nil && h.reports != nil && c.Read() != ContainerHealthy {
		c = h.withOutput(ctx, d, c)
	}
	unhealthy, waits := c.health("the "+h.kind, causes, d.NeverActive, trouble, report.Host.Apps[h.app])
	if waits != "" {
		return unknown("the host synced main's head %s, and %s", snap.head, waits), nil
	}
	runs := fmt.Sprintf("%s runs %s, %s", c.Name, c.Digest, c.Health)
	if c.Read() == ContainerNotRunning {
		runs = c.Name + " reads " + c.State
	}
	return contract.Observation{
		State: contract.Present, Identity: hostedIdentity(repo, h.target),
		StatusDetail: fmt.Sprintf("the host synced %s as main's head %s holds it, and %s", h.what, snap.head, runs),
		Unhealthy:    unhealthy,
	}, nil
}

// withOutput is c with its log lines and its health check's words, which no fact holds, from the host's newest node report.
// It answers c as it is when that report cannot be read, since they only add to why c is not healthy.
func (h hosted) withOutput(ctx context.Context, d contract.Desired, c Container) Container {
	report, _, err := decodeHostReport(NewestReport(ctx, h.reports, d, h.hostSub))
	if err != nil {
		log.Printf("%s: subscription %s: the output of %s cannot be read: %v", h.block, h.subID, c.Name, err)
		return c
	}
	if reported, ok := report.container(c.Name, h.app); ok {
		c.Logs, c.HealthCheck = reported.Logs, reported.HealthCheck
	}
	return c
}

func hostedIdentity(repo *hostRepo, t target) map[string]string {
	return map[string]string{"repo": repo.fullName, "app": t.app}
}

// behind says why the host does not yet run the landed files as main's head holds them, "" when it does, since a
// commit elsewhere in the repository leaves what the host runs current.
func (h hosted) behind(ctx context.Context, repo *hostRepo, report Report, head string) string {
	last, err := report.SyncedCommit()
	if err != nil {
		return fmt.Sprintf("%s, so whether it runs main's head %s cannot be read", err, head)
	}
	if last == head {
		return ""
	}
	changed, err := h.changedSince(ctx, repo, last, head)
	if err != nil {
		return fmt.Sprintf("the host's pull agent last synced %q, not main's head %s, and whether the %s's files changed since cannot be read: %v",
			last, head, h.kind, err)
	}
	if changed != "" {
		return fmt.Sprintf("the host's pull agent last synced %q, whose %s differs from main's head %s", last, changed, head)
	}
	return ""
}

// changedSince names the first landed file that differs between the commit the agent synced and main's head, "" when none does.
func (h hosted) changedSince(ctx context.Context, repo *hostRepo, synced, head string) (string, error) {
	for _, name := range h.landed {
		then, heldThen, err := repo.client.ReadFileAt(ctx, repo.fullName, synced, appPath(h.app, name))
		if err != nil {
			return "", err
		}
		now, heldNow, err := repo.client.ReadFileAt(ctx, repo.fullName, head, appPath(h.app, name))
		if err != nil {
			return "", err
		}
		if heldThen != heldNow || !bytes.Equal(then, now) {
			return name, nil
		}
	}
	return "", nil
}

// hostReport is the host's newest node report as a hosted container reads it.
type hostReport struct {
	Report
	Host struct {
		Apps    map[string][]Container `json:"apps"`
		Backups struct {
			Error *string `json:"error"`
		} `json:"backups"`
	} `json:"host"`
}

// decodeHostReport takes what NewestReport answers.
func decodeHostReport(report Report, found bool, err error) (hostReport, bool, error) {
	if err != nil || !found {
		return hostReport{}, found, err
	}
	body := hostReport{Report: report}
	if err := report.Decode(&body); err != nil {
		return hostReport{}, false, fmt.Errorf("decoding the host's newest node report: %w", err)
	}
	if err := report.withContainerOutput(body.Host.Apps); err != nil {
		return hostReport{}, false, fmt.Errorf("decoding the host's newest node report: %w", err)
	}
	return body, true, nil
}

func (r hostReport) container(name, app string) (Container, bool) {
	for _, c := range r.Host.Apps[app] {
		if c.Name == name {
			return c, true
		}
	}
	return Container{}, false
}

func unknown(format string, args ...any) contract.Observation {
	return contract.Observation{State: contract.Unknown, StatusDetail: fmt.Sprintf(format, args...)}
}
