package handler

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/mitstack-eu/block-kit/contract"
)

var errNilResource = errors.New("handler: Config.Resource is required unless the manifest's only operation is verify-connection")

var errNoManifest = fmt.Errorf("handler: Config.Manifest is required: pass the bytes of the block's %s manifest", contract.ManifestAPIVersion)

// errEmptyJWKSURL stands because webhook.AuthenticateHook rejects every request on an empty JWKSURL before consulting PublicKey.
var errEmptyJWKSURL = errors.New("handler: Config.JWKSURL is required")

type manifestDeclarations struct {
	id            string
	version       string
	resources     []contract.ManifestResource
	requires      []contract.ManifestRequirement
	provided      map[string]bool
	capability    bool
	logs          bool
	logValues     bool
	logFilters    []contract.ManifestLogFilter
	leases        bool
	snapshots     bool
	snapshotUnits []string
	verifies      bool
	// verifyOnly is a manifest whose one operation is verify-connection, which needs no Resource.
	verifyOnly bool
}

// Release names the block and version the manifest declares, which a copy names when it enrols.
func (h *Handler) Release() (blockID, version string) { return h.audience, h.version }

func readManifestDeclarations(manifest []byte) (manifestDeclarations, error) {
	m, err := contract.ParseManifest(manifest)
	if err != nil {
		return manifestDeclarations{}, fmt.Errorf("handler: Config.Manifest is not a manifest the kit's parser accepts: %w", err)
	}
	var snapshotUnits []string
	for _, u := range m.Block.Spec.Continuity {
		if u.Handover == contract.HandoverSnapshot {
			snapshotUnits = append(snapshotUnits, u.Name)
		}
	}
	provided := make(map[string]bool, len(m.Block.Spec.Provides))
	for _, name := range m.Block.Spec.Provides {
		provided[name] = true
	}
	return manifestDeclarations{
		id:            m.ID(),
		version:       m.Version(),
		resources:     m.Block.Spec.Resources,
		requires:      m.Block.Spec.Requires,
		provided:      provided,
		snapshotUnits: snapshotUnits,
		capability:    m.Block.Type == contract.ManifestTypeCapability,
		logs:          slices.Contains(m.Block.Spec.Lifecycle.Operations, contract.OperationLogs),
		logValues:     slices.Contains(m.Block.Spec.Lifecycle.Operations, contract.OperationLogValues),
		logFilters:    m.Block.Spec.Lifecycle.LogFilters,
		leases:        slices.Contains(m.Block.Spec.Lifecycle.Operations, contract.OperationLease),
		snapshots:     slices.Contains(m.Block.Spec.Lifecycle.Operations, contract.OperationSnapshot) || slices.Contains(m.Block.Spec.Lifecycle.Operations, contract.OperationRestore),
		verifies:      slices.Contains(m.Block.Spec.Lifecycle.Operations, contract.OperationVerifyConnection),
		verifyOnly:    slices.Equal(m.Block.Spec.Lifecycle.Operations, []string{contract.OperationVerifyConnection}),
	}, nil
}

// checkVerifier refuses a Verifier the manifest does not list the operation for, and the operation listed with no Verifier to answer it.
func checkVerifier(cfg Config, declared manifestDeclarations) error {
	switch {
	case declared.verifies && cfg.Verifier == nil:
		return fmt.Errorf("handler: the manifest lists %s, but Config.Verifier is nil, so nothing could answer it", contract.OperationVerifyConnection)
	case !declared.verifies && cfg.Verifier != nil:
		return fmt.Errorf("handler: Config.Verifier is set, but the manifest does not list %s, so it would never be asked", contract.OperationVerifyConnection)
	case declared.verifies && !declared.capability:
		return fmt.Errorf("handler: the manifest lists %s, which only a capability manifest may", contract.OperationVerifyConnection)
	}
	return nil
}

// checkLeaser exists because a manifest that lists lease over a Resource that cannot lease would fail only when a lease arrives, so New refuses it.
func checkLeaser(cfg Config, declared manifestDeclarations) (Leaser, error) {
	if !declared.leases {
		return nil, nil
	}
	leaser, ok := cfg.Resource.(Leaser)
	if !ok {
		return nil, fmt.Errorf("handler: the manifest lists %s, but Config.Resource is not a handler.Leaser, so nothing could answer it", contract.OperationLease)
	}
	return leaser, nil
}

// checkSnapshotter exists because a manifest that lists snapshot over a Resource that cannot snapshot would fail only when a snapshot arrives, so New refuses it.
func checkSnapshotter(cfg Config, declared manifestDeclarations) (Snapshotter, error) {
	if !declared.snapshots {
		return nil, nil
	}
	snapshotter, ok := cfg.Resource.(Snapshotter)
	if !ok {
		return nil, fmt.Errorf("handler: the manifest lists %s and %s, but Config.Resource is not a handler.Snapshotter, so nothing could answer them", contract.OperationSnapshot, contract.OperationRestore)
	}
	return snapshotter, nil
}

type namedResource struct {
	name        string
	observer    Observer
	declaration contract.ManifestResource
}

// named is nr under name, which is nr's own name or one of its members'.
func (nr namedResource) named(name string) namedResource {
	nr.name = name
	return nr
}

// units lists what a block-level verb observes, in manifest order, putting in each entry's place the names contract.ManifestResource.Names gives it among held.
func units[V any](declared []namedResource, held map[string]V) []namedResource {
	names := slices.Collect(maps.Keys(held))
	out := make([]namedResource, 0, len(declared))
	for _, nr := range declared {
		for _, name := range nr.declaration.Names(names) {
			out = append(out, nr.named(name))
		}
	}
	return out
}

// classInputValue refuses a request whose inputs cannot tell which resource entries the block holds.
const classInputValue = "input-value"

// included keeps the declared entries the request's inputs include, judged over every declared entry since the block's inputs are merged across them.
func (h *Handler) included(params map[string]string) ([]namedResource, error) {
	all := make([]contract.ManifestResource, len(h.declared))
	for i, nr := range h.declared {
		all[i] = nr.declaration
	}
	keep, err := contract.IncludedResources(all, h.types, params)
	if err != nil {
		return nil, Refuse(classInputValue, "%v", err)
	}
	return slices.DeleteFunc(slices.Clone(h.declared), func(nr namedResource) bool {
		return !slices.ContainsFunc(keep, func(r contract.ManifestResource) bool { return r.Name == nr.declaration.Name })
	}), nil
}

// checkConditions refuses a resource or requirement condition Config.Types cannot judge, since the handler could not tell which entries a request includes.
func checkConditions(cfg Config, declared manifestDeclarations) error {
	if err := contract.CheckResourceConditions(declared.resources, cfg.Types); err != nil {
		return fmt.Errorf("handler: Config.Types: %w", err)
	}
	if err := contract.CheckRequirementConditions(declared.requires, declared.resources, cfg.Types); err != nil {
		return fmt.Errorf("handler: Config.Types: %w", err)
	}
	return nil
}

// observedResources refuses a declared resource with no observer, an observer under an undeclared name, and an entry marked many whose members the block cannot report.
func observedResources(cfg Config, declared manifestDeclarations) ([]namedResource, error) {
	declaredSet := make(map[string]bool, len(declared.resources))
	out := make([]namedResource, 0, len(declared.resources))
	_, reports := cfg.Resource.(ResourceReporter)
	_, owning := cfg.Resource.(OwnSecretsReporter)
	for _, decl := range declared.resources {
		if decl.Many && !reports && !owning {
			return nil, fmt.Errorf("handler: the manifest marks resource %q many, but Config.Resource is neither a handler.ResourceReporter nor a handler.OwnSecretsReporter, so it cannot report the entry's members", decl.Name)
		}
		declaredSet[decl.Name] = true
		o := cfg.Observers[decl.Name]
		kitObserved, err := kitObservedDeclaration(cfg, decl)
		if err != nil {
			return nil, err
		}
		if o == nil && !kitObserved {
			return nil, fmt.Errorf("handler: the manifest declares resource %q, but Config.Observers has no observe for it; every declared resource is observed through its own Observer", decl.Name)
		}
		out = append(out, namedResource{name: decl.Name, observer: o, declaration: decl})
	}
	if undeclared := undeclaredKeys(cfg.Observers, declaredSet); undeclared != "" {
		return nil, fmt.Errorf("handler: Config.Observers has an observer for %s, which the manifest's spec.resources does not declare", undeclared)
	}
	return out, nil
}

func validateTypeObservers(observers map[string]Observer) error {
	keys := make([]string, 0, len(observers))
	for typ := range observers {
		keys = append(keys, typ)
	}
	sort.Strings(keys)
	for _, typ := range keys {
		if _, _, _, err := contract.ParseResourceTypeID(typ); err != nil {
			return fmt.Errorf("handler: Config.TypeObservers has an observer under %q, which is not a resource type id: %w", typ, err)
		}
		if observers[typ] == nil {
			return fmt.Errorf("handler: Config.TypeObservers has a nil observer under %q, so a resource of that type could never be observed", typ)
		}
	}
	return nil
}

func undeclaredKeys[V any](m map[string]V, declared map[string]bool) string {
	var undeclared []string
	for name := range m {
		if !declared[name] {
			undeclared = append(undeclared, strconv.Quote(name))
		}
	}
	sort.Strings(undeclared)
	return strings.Join(undeclared, ", ")
}
