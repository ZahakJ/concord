package app

// botaccess_svc.go wires the bot rule (botaccess.go) into the service: the
// op that signs it, and the reads the lanes and screens use.

// issueBotAccess signs one bot_access op carrying text, one version past every
// bot_access this device's log holds.
func (s *Service) issueBotAccess(guildID, text string) error {
	ver := int64(1)
	s.mu.RLock()
	for _, o := range s.govOps[guildID] {
		if o.Type == "bot_access" && o.Seconds >= ver {
			ver = o.Seconds + 1
		}
	}
	s.mu.RUnlock()
	return s.issueGovOp(guildID, govOp{Type: "bot_access", Name: text, Color: guildBinding(guildID), Seconds: ver})
}
