package observe

import (
	"fmt"

	"github.com/mitstack-eu/block-kit/contract"
)

// WithMessage puts m beside obs, which an observer then returns, and leaves an obs that is not present as it is, since a message is read beside a present resource alone.
func WithMessage(obs contract.Observation, m contract.OperatorMessage) (contract.Observation, error) {
	if err := m.Check(); err != nil {
		return contract.Observation{}, fmt.Errorf("the message for the user cannot be shown: %w", err)
	}
	if obs.State == contract.Present {
		obs.OperatorMessage = &m
	}
	return obs, nil
}
