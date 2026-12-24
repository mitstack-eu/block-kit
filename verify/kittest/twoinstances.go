package kittest

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

// overlapRounds is how many fresh fakes take two subscribes at once, since one pair seldom meets between a block's look and its create.
const overlapRounds = 10

// tokenKind is the kind of the types a second instance may replace, since a provider can show a token's value only once.
const tokenKind = "api-token"

// onSecondInstance ends each problem and note about the repeated subscribe.
const onSecondInstance = " (the subscribe sent again, as if its answer was lost, to a second instance)"

// repeatOnSecondInstance sends the subscribe that settled again, with the record it carried, to a second server of the same Config, as when only its answer never arrived, and leaves the run on that server and its answer.
func (c *blockCheck) repeatOnSecondInstance(asked map[string]contract.RecordedResource) (contract.Response, bool) {
	label, found := c.label, len(c.problems)
	c.label += onSecondInstance
	defer func() { c.label = label }()
	first := c.desired.RecordedResources
	before, err := c.taggedIDs()
	if err != nil {
		c.problem("%v", err)
		return contract.Response{}, false
	}
	if c.server, err = newBlockServer(c.in.Config); err != nil {
		c.problem("%v", err)
		return contract.Response{}, false
	}
	c.desired.RecordedResources = asked
	c.ran[guardRepeat] = true
	resp, ok := c.converge("subscribe")
	if !ok {
		return resp, false
	}
	after, err := c.taggedIDs()
	if err != nil {
		c.problem("%v", err)
		return resp, false
	}
	var gone []string
	for _, typ := range bothKeys(before, after) {
		gone = append(gone, c.createdOnce(typ, before[typ], after[typ])...)
	}
	if len(c.problems) == found {
		c.sameIdentities(c.excused(first), gone)
	}
	return resp, len(c.problems) == found
}

// secondInstanceComplete reports whether the second instance's answer has every required output, failing each it leaves out.
func (c *blockCheck) secondInstanceComplete(resp contract.Response) bool {
	label, found := c.label, len(c.problems)
	c.label += onSecondInstance
	defer func() { c.label = label }()
	c.requiredOutputs(resp, "subscribe")
	return len(c.problems) == found
}

// createdOnce fails a type whose objects are not the ones the first subscribe left, but notes each token replaced by another, and returns the ids gone.
func (c *blockCheck) createdOnce(typ string, before, after []string) []string {
	added, gone := without(after, before), without(before, after)
	t, _ := c.in.Config.Types.Lookup(typ)
	replaced := fmt.Sprintf("%s was replaced by %s", strings.Join(gone, ", "), strings.Join(added, ", "))
	switch {
	case len(added) > len(gone):
		for _, id := range added {
			c.resourceProblem(id, "it created another %s, where the first subscribe left %s; look for what already carries the subscription's id before creating", typ, cmp.Or(strings.Join(before, ", "), "none"))
		}
	case len(added) < len(gone):
		c.resourceProblem(strings.Join(gone, ", "), "it removed this %s, which the first subscribe left; find and keep what already carries the subscription's id", typ)
	case len(gone) > 0 && t.Kind == tokenKind:
		c.notes = append(c.notes, typ+" "+replaced+c.label)
	case len(gone) > 0:
		c.resourceProblem(strings.Join(gone, ", "), "%s, both %s; find and keep what already carries the subscription's id, since only a type of kind %s may be replaced", replaced, typ, tokenKind)
	}
	return gone
}

// excused is first with the second answer's identity for each resource IdentityMayChange names whose identity changed, noting why; one that either answer leaves out stays as first has it.
func (c *blockCheck) excused(first map[string]contract.RecordedResource) map[string]contract.RecordedResource {
	out := maps.Clone(first)
	for _, entry := range c.included().Resources {
		reason, listed := c.in.IdentityMayChange[entry.Name]
		if !listed {
			continue
		}
		for _, name := range entry.Names(sortedKeys(first)) {
			was, now := first[name], c.desired.RecordedResources[name]
			if len(was.Identity) == 0 || len(now.Identity) == 0 || maps.Equal(was.Identity, now.Identity) {
				continue
			}
			out[name] = now
			c.notes = append(c.notes, fmt.Sprintf("the identity of %s changed from %v to %v, which kittest.Block.IdentityMayChange allows: %s%s", name, was.Identity, now.Identity, reason, c.label))
		}
	}
	return out
}

// sameIdentities fails each resource the two answers name differently, or only one of them names, leaving out one whose object is among gone while the other answer still reports an identity for it.
func (c *blockCheck) sameIdentities(first map[string]contract.RecordedResource, gone []string) {
	for _, name := range unitNames(c.included(), bothRecords(first, c.desired.RecordedResources)) {
		was, now := first[name].Identity, c.desired.RecordedResources[name].Identity
		replaced := len(now) > 0 && slices.ContainsFunc(gone, func(id string) bool { return slices.Contains(slices.Collect(maps.Values(was)), id) })
		if !replaced && !maps.Equal(was, now) {
			c.resourceProblem(name, "its identity is %v, but the other answer gave %v for the same resource, so an unsubscribe under one of them can miss it", now, was)
		}
	}
}

func bothRecords(a, b map[string]contract.RecordedResource) map[string]contract.RecordedResource {
	both := maps.Clone(a)
	maps.Copy(both, b)
	return both
}

func bothKeys(a, b map[string][]string) []string {
	keys := append(sortedKeys(a), sortedKeys(b)...)
	slices.Sort(keys)
	return slices.Compact(keys)
}

func without(ids, others []string) []string {
	return slices.DeleteFunc(slices.Clone(ids), func(id string) bool { return slices.Contains(others, id) })
}

func (c *blockCheck) taggedIDs() (map[string][]string, error) {
	tagged, err := c.listTagged()
	if err != nil {
		return nil, fmt.Errorf("listing what carries the subscription's id failed: %w", err)
	}
	slices.SortFunc(tagged, func(a, b observe.Tagged) int { return strings.Compare(a.ID, b.ID) })
	ids := map[string][]string{}
	for _, t := range tagged {
		ids[t.Type] = append(ids[t.Type], t.ID)
	}
	return ids, nil
}

func overlapProblems(in Block, run blockRun, spec contract.ManifestSpec) []string {
	for range overlapRounds {
		if problems := overlapRound(in, run, spec); len(problems) > 0 {
			return problems
		}
	}
	return nil
}

func overlapRound(in Block, run blockRun, spec contract.ManifestSpec) []string {
	in, err := in.fresh(run.label)
	if err != nil {
		return []string{err.Error()}
	}
	callers := make([]*blockCheck, 2)
	for i := range callers {
		server, err := newBlockServer(in.Config)
		if err != nil {
			return []string{err.Error()}
		}
		label := fmt.Sprintf("%s (one subscribe sent to two instances at once, as caller %d is answered)", run.label, i+1)
		callers[i] = &blockCheck{in: in, spec: spec, server: server, label: label, desired: run.desired, types: run.types, inputs: run.inputs, ran: map[string]bool{}, resendsFailures: true}
	}
	answers, settled := convergeAtOnce(callers)
	first, second := callers[0], callers[1]
	if settled {
		for i, c := range callers {
			c.requiredOutputs(answers[i], "subscribe")
		}
		first.commitContributions(answers[0])
		first.taggedMatchDeclared()
		second.sameIdentities(first.desired.RecordedResources, nil)
	}
	return append(first.problems, second.problems...)
}

func convergeAtOnce(callers []*blockCheck) (answers []contract.Response, settled bool) {
	answers = make([]contract.Response, len(callers))
	oks := make([]bool, len(callers))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, c := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			answers[i], oks[i] = c.converge("subscribe")
		}()
	}
	close(start)
	wg.Wait()
	return answers, !slices.Contains(oks, false)
}
