package dockerhost

import (
	"context"
	"regexp"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
)

// The causes a database answers once it has read active, which its catalogue type lists word for word.
const (
	DatabaseUnhealthy  = "the database's container reads unhealthy on the host"
	DatabaseNotRunning = "the database's container is not running on the host"
)

var databaseCauses = ContainerCauses{NotRunning: DatabaseNotRunning, Unhealthy: DatabaseUnhealthy}

// Observers reads the database's resource.
func (db Database) Observers() map[string]handler.Observer {
	return map[string]handler.Observer{DatabaseResource: db}
}

// SubscriptionLogs reads the database container's lines from its host's newest node report.
func (db Database) SubscriptionLogs(ctx context.Context, d contract.Desired) ([]string, error) {
	t, err := readTarget(d)
	if err != nil {
		return nil, err
	}
	return SubscriptionLogs(ctx, db.Reports, d, t.hostSub)
}

// ObserveResource refuses an input the database cannot use before it reads the host.
func (db Database) ObserveResource(ctx context.Context, r contract.ResourceRef) (contract.Observation, error) {
	source, err := db.passwordSource(r.Desired)
	if err != nil {
		return contract.Observation{}, err
	}
	// The roles are read first so a dry run naming no app or subscription yet still refuses one the database cannot make.
	asked, err := db.readRoles(r.Desired, source)
	if err != nil {
		return contract.Observation{}, err
	}
	t, err := readTarget(r.Desired)
	if err != nil {
		return contract.Observation{}, err
	}
	repo, err := db.dial(r.Desired)
	if err != nil {
		return contract.Observation{}, err
	}
	snap, err := repo.snapshot(ctx)
	if err != nil {
		return contract.Observation{}, err
	}
	owner, err := db.owner(ctx, repo, snap, t.app)
	if err != nil {
		return contract.Observation{}, err
	}
	if heldByAnother(owner, t) {
		return contract.Observation{State: contract.Absent}, nil
	}
	obs, err := db.hosted(t).observe(ctx, r.Desired, repo, snap, databaseCauses, db.Engine.Trouble)
	if obs.State == contract.Present {
		obs.Outputs = db.outputs(t, source, asked.logins)
	}
	return obs, err
}

// DatabaseHealth judges a database's container among those listed beside it: why the answer waits while it starts or
// is being replaced, or while it is down or unhealthy before the database ever read active, and otherwise its Unhealthy.
func (c Container) DatabaseHealth(neverActive bool, trouble *regexp.Regexp, listed []Container) (*contract.Unhealthy, string) {
	return c.health("the database", databaseCauses, neverActive, trouble, listed)
}
