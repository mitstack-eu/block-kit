package dockerhost

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mitstack-eu/block-kit/capabilities/github/ghapi"
	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

const (
	// maxCommitAttempts bounds the re-reads when another app lands on the host between a read and its commit.
	maxCommitAttempts = 3
	// foreignOwner stands for the owner of a compose file without the block's subscription label.
	foreignOwner = "a compose file this block did not write"
)

// EnsureResources writes the database's files into its app's directory on subscribe and upgrade, once every check
// passes, so a refusal writes nothing.
func (db Database) EnsureResources(ctx context.Context, d contract.Desired) ([]contract.CreatedResource, error) {
	r, err := db.readRequest(d)
	if err != nil {
		return nil, err
	}
	repo, err := db.dial(d)
	if err != nil {
		return nil, err
	}
	if err := retryOnMovedMain(func() error { return db.land(ctx, d, repo, r) }); err != nil {
		return nil, err
	}
	log.Printf("%s: subscription %s holds %s's database in %s, reserving %s", db.Block, r.subID, r.app, repo.fullName, Describe(r.size))
	return []contract.CreatedResource{{Name: DatabaseResource, Type: db.Type, Identity: db.identity(repo, r.target)}}, nil
}

// Ensure completes handler.Resource, and the handler calls EnsureResources in its place.
func (db Database) Ensure(ctx context.Context, d contract.Desired) error {
	_, err := db.EnsureResources(ctx, d)
	return err
}

// retryOnMovedMain reruns a read-then-commit whose commit found main moved, so every check reads the newest state.
func retryOnMovedMain(run func() error) error {
	var err error
	for range maxCommitAttempts {
		if err = run(); !errors.Is(err, ghapi.ErrNotFastForward) {
			return err
		}
	}
	return fmt.Errorf("main of the host's repository moved under each of %d attempts: %w", maxCommitAttempts, err)
}

func (db Database) land(ctx context.Context, d contract.Desired, repo *hostRepo, r request) error {
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return err
	}
	held, err := db.held(ctx, repo, snap, r.app)
	if err != nil {
		return err
	}
	r.makesRoles = db.Engine.Roles != nil && (r.roles.asked() || held.makesRoles())
	if heldByAnother(held.owner, r.target) {
		return handler.Refuse("app-taken", "%s/%s belongs to the subscription %s, so %s cannot give the app a second database", r.app, db.fileCompose(), held.owner, r.subID)
	}
	if err := db.refuseResize(ctx, repo, snap, r); err != nil {
		return err
	}
	if err := db.refuseVersionChange(ctx, d, r, held, snap.head); err != nil {
		return err
	}
	others, err := otherReservations(ctx, repo, snap, appPath(r.app, db.fileReservation()))
	if err != nil {
		return err
	}
	if err := db.checkFits(ctx, d, r, others); err != nil {
		return err
	}
	files, err := db.renderFiles(r)
	if err != nil {
		return err
	}
	changes, err := changedFiles(ctx, repo, snap, files)
	if err != nil {
		return err
	}
	// A request left by an unsubscribe the database outlived names a backup older than the data a later one must keep.
	if p := appPath(r.app, db.fileRequest()); snap.paths[p] {
		changes[p] = ""
	}
	if len(changes) == 0 {
		return nil
	}
	return repo.commit(ctx, snap.head, db.commitMessage("lands", r.target), changes)
}

// changedFiles keeps the files whose content differs from what main holds, so an unchanged upgrade commits nothing.
func changedFiles(ctx context.Context, repo *hostRepo, snap snapshot, files map[string]string) (map[string]string, error) {
	changes := map[string]string{}
	for p, content := range files {
		if !snap.paths[p] {
			changes[p] = content
			continue
		}
		held, err := repo.read(ctx, snap.head, p)
		if err != nil {
			return nil, err
		}
		if held != content {
			changes[p] = content
		}
	}
	return changes, nil
}

func heldByAnother(owner string, t target) bool { return owner != "" && owner != t.subID }

func (db Database) commitMessage(verb string, t target) string {
	return fmt.Sprintf("%s %s %s's database\n\nMitstack-Subscription: %s\n", db.Block, verb, t.app, t.subID)
}

// owner is the subscription the database's compose file names, "" when the directory holds none.
func (db Database) owner(ctx context.Context, repo *hostRepo, snap snapshot, app string) (string, error) {
	held, err := db.held(ctx, repo, snap, app)
	return held.owner, err
}

// heldCompose is the database's service in the compose file main holds, with its owner, "" when main holds none.
type heldCompose struct {
	owner   string
	service ComposeService
}

func (h heldCompose) makesRoles() bool {
	_, makes := h.service.Environment[LoginsVariable]
	return makes
}

func (db Database) held(ctx context.Context, repo *hostRepo, snap snapshot, app string) (heldCompose, error) {
	p := appPath(app, db.fileCompose())
	if !snap.paths[p] {
		return heldCompose{}, nil
	}
	text, err := repo.read(ctx, snap.head, p)
	if err != nil {
		return heldCompose{}, err
	}
	var c Compose
	if err := json.Unmarshal([]byte(text), &c); err != nil || c.Services[db.Engine.Service].Labels[labelSub] == "" {
		return heldCompose{owner: foreignOwner}, nil
	}
	s := c.Services[db.Engine.Service]
	return heldCompose{owner: s.Labels[labelSub], service: s}, nil
}

// refuseVersionChange lets a database change version only once its health check reports the app's database holding no
// table, since the other version starts on empty data.
func (db Database) refuseVersionChange(ctx context.Context, d contract.Desired, r request, held heldCompose, head string) error {
	v := db.Engine.Versions
	if v == nil || held.owner == "" {
		return nil
	}
	from, to := cmp.Or(held.service.Labels[labelVersion], v.Default), cmp.Or(r.version, v.Default)
	if from == to {
		return nil
	}
	if !slices.Equal(held.service.Healthcheck.Test, v.Tables) {
		return handler.Refuse("version-unchecked",
			"%s's database runs version %s, whose health check does not count its tables, so it cannot change to version %s yet; set params[%q] to %s first, which makes %s's database report how many tables it holds, and to %s once it reads active",
			r.app, from, to, v.Input, from, r.app, to)
	}
	tables, err := db.heldTables(ctx, d, r, head)
	if err != nil {
		return err
	}
	if tables > 0 {
		return handler.Refuse("version-holds-data", "%s's database holds %s on version %s, whose data version %s cannot read, so params[%q] stays %s while it holds one",
			r.app, tableCount(tables), from, to, v.Input, from)
	}
	return nil
}

// countFresh is how old a report's count may be: the host's report interval, and a minute for the report to arrive.
const countFresh = agentReportInterval + time.Minute

// heldTables reads how many tables the app's database holds from the newest output of its health check, taking it only
// from a recent report of the head's database running healthy, since an older count may miss what the app wrote since.
func (db Database) heldTables(ctx context.Context, d contract.Desired, r request, head string) (int, error) {
	report, found, err := db.readReport(ctx, d, r.hostSub)
	if err != nil {
		return 0, err
	}
	name := db.container(r.target)
	c, listed := report.database(name, r.app)
	said := strings.TrimSpace(c.HealthCheck.Output)
	tables, err := strconv.Atoi(said)
	synced, unsynced := report.SyncedCommit()
	age := db.now().Sub(report.receivedAt)
	if !found || !listed || err != nil || tables < 0 || unsynced != nil || synced != head || c.Read() != ContainerHealthy || age > countFresh {
		return 0, handler.WaitForSignal("%s's database waits for a report, newer than %s, of %s running healthy on main's head %s and counting the tables it holds before it changes version; the newest report is %s old and synced %q, the container reads %q and its health check last printed %q",
			r.app, countFresh, name, head, age.Round(time.Second), synced, c.Health, said)
	}
	return tables, nil
}

func tableCount(n int) string {
	if n == 1 {
		return "1 table"
	}
	return strconv.Itoa(n) + " tables"
}

// refuseResize refuses a disk other than the volume's, since the host makes the volume once at its first size.
func (db Database) refuseResize(ctx context.Context, repo *hostRepo, snap snapshot, r request) error {
	p := appPath(r.app, db.fileReservation())
	if !snap.paths[p] {
		return nil
	}
	text, err := repo.read(ctx, snap.head, p)
	if err != nil {
		return err
	}
	var held Reservation
	if err := json.Unmarshal([]byte(text), &held); err != nil {
		return fmt.Errorf("reading %s: %w", p, err)
	}
	if held.DiskBytes != 0 && held.DiskBytes != r.size.DiskBytes {
		return handler.Refuse("disk-fixed", "%s's database volume was made at %s, and the host cannot resize it to %s; keep params[%q] at %s",
			r.app, sizeText(held.DiskBytes), sizeText(r.size.DiskBytes), paramDisk, strings.TrimSuffix(sizeText(held.DiskBytes), "B"))
	}
	return nil
}

func otherReservations(ctx context.Context, repo *hostRepo, snap snapshot, own string) (Reservation, error) {
	files := map[string][]byte{}
	for p := range snap.paths {
		if p == own || path.Base(path.Dir(p)) != ReservationDir {
			continue
		}
		text, err := repo.read(ctx, snap.head, p)
		if err != nil {
			return Reservation{}, err
		}
		files[p] = []byte(text)
	}
	return SumReservations(files, own)
}

// checkFits waits for a host that has reported no capacity, and refuses a host that takes no backups or a database
// whose reservation does not fit in what the host can give its apps less what the others hold.
func (db Database) checkFits(ctx context.Context, d contract.Desired, r request, others Reservation) error {
	report, found, err := db.readReport(ctx, d, r.hostSub)
	if err != nil {
		return err
	}
	ask := Ask{Part: r.app + "'s database", Kind: "database", Size: r.size}
	allocatable, err := Capacity(report.Report, found, ask.Part)
	if err != nil {
		return err
	}
	if reason := report.Host.Backups.Error; reason != nil {
		return handler.Refuse("host-takes-no-backups",
			"the host reports %q, so a database on it could never be backed up nor removed after a final backup; give the database a host made with a backup public key", *reason)
	}
	return fitRoom(allocatable, ask, others)
}

// Delete asks the host for a final backup of a database that holds data, waits for the host to report it uploaded,
// and only then removes the database's files, which takes its container and volume off the host. It deletes no backup.
func (db Database) Delete(ctx context.Context, d contract.Desired) (map[string]string, error) {
	t, err := readTarget(d)
	if err != nil {
		return nil, err
	}
	repo, err := db.dial(d)
	if err != nil {
		return nil, err
	}
	return nil, retryOnMovedMain(func() error { return db.remove(ctx, d, repo, t) })
}

func (db Database) remove(ctx context.Context, d contract.Desired, repo *hostRepo, t target) error {
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return err
	}
	owner, err := db.owner(ctx, repo, snap, t.app)
	if err != nil || heldByAnother(owner, t) {
		return err
	}
	if owner != "" {
		done, err := db.finalBackup(repo, snap, t).Done(ctx, db.Reports, d, t.hostSub)
		if err != nil || !done {
			return err
		}
	}
	removals := map[string]string{}
	for _, name := range db.ownedFiles() {
		if p := appPath(t.app, name); snap.paths[p] {
			removals[p] = ""
		}
	}
	if len(removals) == 0 {
		return nil
	}
	if err := repo.commit(ctx, snap.head, db.commitMessage("removes", t), removals); err != nil {
		return err
	}
	log.Printf("%s: subscription %s holds no file of %s's database in %s", db.Block, t.subID, t.app, repo.fullName)
	return nil
}

func (db Database) finalBackup(repo *hostRepo, snap snapshot, t target) FinalBackup {
	p := appPath(t.app, db.fileRequest())
	return FinalBackup{
		App: t.app, Block: db.Block, Kept: t.app + "'s database", Now: db.now(),
		Held: func(ctx context.Context) (string, error) {
			if !snap.paths[p] {
				return "", nil
			}
			return repo.read(ctx, snap.head, p)
		},
		Ask: func(ctx context.Context, request string) error {
			return repo.commit(ctx, snap.head, db.commitMessage("asks for a final backup of", t), map[string]string{p: request + "\n"})
		},
	}
}
