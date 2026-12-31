package dockerhosttest

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/mitstack-eu/block-kit/contract"
	"github.com/mitstack-eu/block-kit/observe"
)

// Facts are one host's facts by name, which answer every ask as the platform does, whatever subscription it names.
type Facts map[string]contract.Fact

func (f Facts) Fact(_ context.Context, ask observe.FactAsk) (contract.Fact, error) {
	held, stated := f[ask.Name]
	if !stated {
		return contract.Fact{}, &observe.FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: observe.FactNeverStated}
	}
	if held.LastReadAt().Before(ask.NotBefore) {
		return contract.Fact{}, &observe.FactNotReadError{Source: ask.Source, Name: ask.Name, Reason: observe.FactTooOld, At: held.LastReadAt()}
	}
	return held, nil
}

// FactsOf is what a host that sent report states as facts, each read when the report was received.
func FactsOf(t testing.TB, report observe.NodeReport) Facts {
	t.Helper()
	facts, err := factsOf(report)
	if err != nil {
		t.Fatalf("FactsOf the node report %s: %v", report.Body, err)
	}
	return facts
}

type reportedBackups struct {
	Error json.RawMessage   `json:"error"`
	Runs  []json.RawMessage `json:"runs,omitempty"`
}

func factsOf(report observe.NodeReport) (Facts, error) {
	var body struct {
		Host map[string]json.RawMessage `json:"host"`
	}
	if err := json.Unmarshal(report.Body, &body); err != nil {
		return nil, fmt.Errorf("decoding the node report: %w", err)
	}
	s := statement{at: report.ReceivedAt, facts: Facts{}}
	for _, name := range []string{contract.FactCapacity, contract.FactAgent, contract.FactProbe, contract.FactTLS, contract.FactVolumes} {
		if value, held := body.Host[name]; held {
			s.state(name, value)
		}
	}
	if err := s.stateEach(body.Host["apps"], contract.ContainersFact); err != nil {
		return nil, fmt.Errorf("decoding the apps: %w", err)
	}
	if err := s.stateEach(body.Host["releases"], contract.ReleaseFact); err != nil {
		return nil, fmt.Errorf("decoding the releases: %w", err)
	}
	return s.facts, s.stateBackups(body.Host["volumes"], body.Host["backups"])
}

type statement struct {
	at    time.Time
	facts Facts
}

func (s statement) state(name string, value json.RawMessage) {
	s.facts[name] = contract.Fact{Name: name, Value: value, At: s.at}
}

// stateEach states each app's member of byApp under the name nameOf gives it.
func (s statement) stateEach(byApp json.RawMessage, nameOf func(app string) string) error {
	var values map[string]json.RawMessage
	if err := unmarshalHeld(byApp, &values); err != nil {
		return err
	}
	for app, value := range values {
		s.state(nameOf(app), value)
	}
	return nil
}

// stateBackups states the backups of each app that holds a volume, and why the host takes none beside them.
func (s statement) stateBackups(volumes, backups json.RawMessage) error {
	var held []struct {
		App string `json:"app"`
	}
	if err := unmarshalHeld(volumes, &held); err != nil {
		return fmt.Errorf("decoding the volumes: %w", err)
	}
	var reported reportedBackups
	if err := unmarshalHeld(backups, &reported); err != nil {
		return fmt.Errorf("decoding the backups: %w", err)
	}
	runs, err := runsByApp(reported.Runs)
	if err != nil {
		return err
	}
	for _, volume := range held {
		own := reportedBackups{Error: reported.Error, Runs: runs[volume.App]}
		if err := s.stateAsJSON(contract.BackupsFact(volume.App), own); err != nil {
			return err
		}
	}
	return s.stateAsJSON(contract.FactBackups, reportedBackups{Error: reported.Error})
}

func (s statement) stateAsJSON(name string, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encoding the fact %s: %w", name, err)
	}
	s.state(name, raw)
	return nil
}

func runsByApp(runs []json.RawMessage) (map[string][]json.RawMessage, error) {
	byApp := map[string][]json.RawMessage{}
	for _, run := range runs {
		var of struct {
			App string `json:"app"`
		}
		if err := json.Unmarshal(run, &of); err != nil {
			return nil, fmt.Errorf("decoding a backup: %w", err)
		}
		byApp[of.App] = append(byApp[of.App], run)
	}
	return byApp, nil
}

// unmarshalHeld decodes a member the report holds, and leaves v as it is for one it does not.
func unmarshalHeld(member json.RawMessage, v any) error {
	if member == nil {
		return nil
	}
	return json.Unmarshal(member, v)
}

// Fact answers what the host's next node report would hold as a fact, and none while the host is Silent.
func (h *Host) Fact(ctx context.Context, ask observe.FactAsk) (contract.Fact, error) {
	reports, err := h.NodeReports(ctx, contract.Desired{}, ask.Source)
	if err != nil {
		return contract.Fact{}, err
	}
	facts := Facts{}
	for _, report := range reports {
		if facts, err = factsOf(report); err != nil {
			return contract.Fact{}, err
		}
	}
	return facts.Fact(ctx, ask)
}
