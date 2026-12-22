package ghapi

var SleepFor = sleepFor

func (p *ContentPace) PacedKeys() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.sent)
}
