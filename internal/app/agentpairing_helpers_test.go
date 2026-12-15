package app

import "time"

// backdatePairing makes a pairing this device started look older by d.
func backdatePairing(s *Service, guildID string, d time.Duration) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	a := s.agentsLocked()
	if at, ok := a.pending[guildID]; ok {
		a.pending[guildID] = at - d.Milliseconds()
	}
}

// sealOf is the seal this device holds for a pairing DM.
func sealOf(s *Service, guildID string) (string, bool) {
	s.agentMu.Lock()
	defer s.agentMu.Unlock()
	agent, ok := s.agentsLocked().sealed[guildID]
	return agent, ok
}
