package observe

import (
	"fmt"

	"github.com/mitstack-eu/block-kit/contract"
)

// WithMessage refuses an m that fails its Check whatever obs reads, and otherwise puts it on a present obs alone, the one state a message is read beside.
func WithMessage(obs contract.Observation, m contract.OperatorMessage) (contract.Observation, error) {
	if err := m.Check(); err != nil {
		return contract.Observation{}, fmt.Errorf("the message for the user cannot be shown: %w", err)
	}
	if obs.State == contract.Present {
		obs.OperatorMessage = &m
	}
	return obs, nil
}
