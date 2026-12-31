package statesender

import (
	"encoding/json"
	"time"
)

func (s *Sender) Wall() time.Time { return s.wall() }

func (s *Sender) SetHooks(wall func() time.Time, random func() float64, limits json.RawMessage) error {
	s.wall, s.random = wall, random
	if limits == nil {
		return nil
	}
	return json.Unmarshal(limits, &s.ledger.limits)
}
