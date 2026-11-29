package kittest_test

// CheckBlock runs a requirement carrying when both bound, where its input includes it, and absent, where it does not, as the platform hands a block either.

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/handler"
	"github.com/mitstack-eu/block-kit/verify/kittest"
)

const backupBlockManifest = `apiVersion: mitstack/v1beta
type: block
metadata: { id: backup-block, name: Backup Block }
spec:
  version: 1.0.0
  requires:
    - { name: backup, type: hetzner.volume, when: { input: location, values: [hel1] } }
  resources:
    - { name: server, type: hetzner.server }
  lifecycle: { endpoint: https://backup-block.example/hook, operations: [subscribe, unsubscribe, upgrade, validate], contract: kit/v1 }
`

// backupBlock keeps one server and reads requires.backup at hel1, where the manifest needs it; an everywhere one reads it at every location.
type backupBlock struct {
	p                 *fakeProvider
	everywhere        bool
	serverPerLocation bool
	root              *backupBlock
	mu                sync.Mutex
	ensured           []contract.Desired
	fakes             []*backupBlock
}

func (b *backupBlock) serverID(d contract.Desired) string {
	if b.serverPerLocation {
		return "server-" + d.Params["location"]
	}
	return "server-main"
}

func (b *backupBlock) EnsureResources(_ context.Context, d contract.Desired) ([]contract.CreatedResource, error) {
	for r := b; r != nil; r = r.root {
		r.mu.Lock()
		r.ensured = append(r.ensured, d)
		r.mu.Unlock()
	}
	if (b.everywhere || atHel1(d)) && d.Bindings["backup"]["volumeId"] == "" {
		return nil, errors.New("no backup bound")
	}
	b.p.put(b.serverID(d), "hetzner.server", d.SubscriptionID)
	return []contract.CreatedResource{{Name: "server", Type: "hetzner.server", Identity: map[string]string{"id": b.serverID(d)}}}, nil
}

func (b *backupBlock) Ensure(ctx context.Context, d contract.Desired) error {
	_, err := b.EnsureResources(ctx, d)
	return err
}

func (b *backupBlock) Delete(_ context.Context, d contract.Desired) (map[string]string, error) {
	b.p.remove(b.serverID(d))
	return nil, nil
}

// atHel1 reads location as the handler does, taking hetzner.server's default nbg1 for no value.
func atHel1(d contract.Desired) bool { return d.Params["location"] == "hel1" }

// backupCheck builds each run a fresh backupBlock over a fresh provider, kept in b.fakes, which also records into b.ensured.
func backupCheck(t *testing.T, location string) (*backupBlock, kittest.Block) {
	t.Helper()
	b := &backupBlock{}
	desired := contract.Desired{Identity: contract.Identity{SubscriptionID: "sub-backup", BlockID: "backup-block", OrgID: "org-1"}, Params: map[string]string{"location": location}}
	fresh := func() (handler.Config, kittest.Provider) {
		f := &backupBlock{p: newFakeProvider(), everywhere: b.everywhere, serverPerLocation: b.serverPerLocation, root: b}
		b.fakes = append(b.fakes, f)
		return handler.Config{Resource: f, Manifest: []byte(backupBlockManifest), Types: typeSnapshot(t), Observers: map[string]handler.Observer{"server": providerObserver{p: f.p}}}, f.p
	}
	config, provider := fresh()
	return b, kittest.Block{Provider: provider, Desired: desired, Config: config, Fresh: fresh,
		Requirements: map[string]map[string]map[string]string{"backup": {"hetzner.volume": {"volumeId": "vol-1"}}},
	}
}

func TestCheckBlock_RunsAConditionalRequirementBoundWhereItsInputIncludesItAndAbsentWhereNot(t *testing.T) {
	for _, location := range []string{"fsn1", "hel1", ""} {
		t.Run(location, func(t *testing.T) {
			b, in := backupCheck(t, location)

			problems := kittest.CheckBlock(in)

			wantNoProblems(t, problems)
			bound, absent := 0, 0
			for _, d := range b.ensured {
				_, hasBinding := d.Bindings["backup"]
				_, hasType := d.RequirementTypes["backup"]
				switch {
				case atHel1(d) && hasBinding && hasType:
					bound++
				case !atHel1(d) && !hasBinding && !hasType:
					absent++
				default:
					t.Errorf("an ensure at location %q was handed Bindings %v and RequirementTypes %v, want backup bound with its type at hel1 alone",
						d.Params["location"], d.Bindings, d.RequirementTypes)
				}
			}
			if bound == 0 || absent == 0 {
				t.Errorf("CheckBlock ran %d ensures with backup bound and %d with it absent, want at least one of each", bound, absent)
			}
		})
	}
}

func TestCheckBlock_NamesTheRunLeavingAConditionalRequirementAbsentWhenItFails(t *testing.T) {
	b, in := backupCheck(t, "hel1")
	b.everywhere = true

	problems := kittest.CheckBlock(in)

	wantProblemNaming(t, problems, "no backup bound", "requires.backup absent")
	for _, p := range problems {
		if !strings.Contains(p, "requires.backup absent") {
			t.Errorf("problem %q does not name the run leaving backup absent, yet the bound run passes", p)
		}
	}
}

func TestCheckBlock_BindsAConditionalRequirementForAnUpgradeWhoseInputIncludesIt(t *testing.T) {
	b, in := backupCheck(t, "fsn1")
	upgrade := in.Desired
	upgrade.Params = map[string]string{"location": "hel1"}
	in.Upgrade = &upgrade

	problems := kittest.CheckBlock(in)

	wantNoProblems(t, problems)
	if !slices.ContainsFunc(b.ensured, func(d contract.Desired) bool { return atHel1(d) && d.Bindings["backup"]["volumeId"] == "vol-1" }) {
		t.Errorf("no ensure at hel1 was handed backup bound, want the upgrade to hel1 to bind it")
	}
}

func TestAssertBlock_LogsTheConditionalRequirementGuard(t *testing.T) {
	_, in := backupCheck(t, "fsn1")

	got := runAndCollect(func(tb testing.TB) { kittest.AssertBlock(tb, in) })

	if got.failed {
		t.Fatalf("AssertBlock failed a conforming block: %q", got.logs)
	}
	ranGuard := func(l string) bool {
		return strings.Contains(l, "guards ran:") && strings.Contains(l, "conditional-requirement")
	}
	if !slices.ContainsFunc(got.logs, ranGuard) {
		t.Errorf("the conditional-requirement guard did not run: %q", got.logs)
	}
}

func TestCheckBlock_FailsAnUnboundRefusalForAConditionalRequirement(t *testing.T) {
	_, in := backupCheck(t, "fsn1")
	in.UnboundRefusals = map[string]string{"backup": "missing-backup"}

	problems := kittest.CheckBlock(in)

	wantProblemNaming(t, problems, "UnboundRefusals", "backup", "not optional")
}

func TestCheckBlock_GivesEachConditionalRunAFreshFakeAndKeepsItsInputThroughItsUpgrade(t *testing.T) {
	b, in := backupCheck(t, "hel1")
	b.serverPerLocation, in.Upgrade = true, &in.Desired

	problems := kittest.CheckBlock(in)

	wantNoProblems(t, problems)
	if len(b.fakes) < 3 {
		t.Fatalf("CheckBlock built %d fakes through Fresh after the first, want one per run and at least two runs", len(b.fakes)-1)
	}
	for i, f := range b.fakes[1:] {
		if slices.ContainsFunc(f.ensured, func(d contract.Desired) bool { return d.Params["location"] != f.ensured[0].Params["location"] }) {
			t.Errorf("fake %d was handed more than one location, want each run on its own fake and its upgrade at the location the run set: %v", i, f.ensured)
		}
	}
}

func TestCheckBlock_RefusesAConditionalRequirementWhenTheBlockBuildsNoFreshFake(t *testing.T) {
	_, in := backupCheck(t, "fsn1")
	in.Fresh = nil

	wantProblemNaming(t, kittest.CheckBlock(in), "Fresh", "requires.backup", "when")
}

func TestCheckBlock_NamesAFreshThatBuildsARunNoProvider(t *testing.T) {
	_, in := backupCheck(t, "fsn1")
	in.Fresh = func() (handler.Config, kittest.Provider) { return in.Config, nil }
	wantProblemNaming(t, kittest.CheckBlock(in), "kittest.Block.Fresh", "nil Provider")
}
