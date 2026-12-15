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

// botHistoryFrom is the time before which history sync serves fpr nothing of
// the channel: the from-time of the bot's grant for it, or for the granted
// parents a thread of it has (the latest of them). 0 for anyone the record
// does not hold to a time: a person, the owner, a bot of every channel, or
// any account while there is no deny record.
func (s *Service) botHistoryFrom(guildID, channelID, fpr string) int64 {
	s.mu.RLock()
	defer s.mu.RUnlock()
	st, ok := s.accessStateLocked(guildID)
	if !ok || !st.IsBot(fpr) || st.BotAccess == nil || !st.BotAccess.Deny {
		return 0
	}
	if st.owner == "" {
		st.owner = s.effectiveOwnerLocked(guildID)
	}
	if fpr == st.owner {
		return 0
	}
	g := st.BotAccess.grantOf(fpr)
	if g == nil || g.All {
		return 0
	}
	var from int64
	chans := append([]string{channelID}, st.signedParents(channelID, g)...)
	for _, c := range chans {
		if cg, ok := g.channel(c); ok && cg.From > from {
			from = cg.From
		}
	}
	return from
}

// refetchEarlierGrants is an honest bot's half of a grant whose from-time
// moved earlier (BOT-ACCESS.md §6.1, "granting it again brings history back
// from the time the grant says"): its copy of the channel, which sync filled
// only from the later time, is dropped with its sync marks, so the next sync
// serves the channel again from the new time. Only on a from-time this device
// saw before; never for a person.
func (s *Service) refetchEarlierGrants(guildID string, channels []string) {
	self := s.id.Fingerprint()
	if !s.IsMarkedBot(guildID, self) {
		return
	}
	var refetch []string
	s.exclMu.Lock()
	if s.botFrom == nil {
		s.botFrom = map[string]int64{}
	}
	for _, ch := range channels {
		if !s.canSeeChannel(guildID, ch, self) {
			delete(s.botFrom, ch)
			continue
		}
		from := s.botHistoryFrom(guildID, ch, self)
		if prev, seen := s.botFrom[ch]; seen && from < prev {
			refetch = append(refetch, ch)
		}
		s.botFrom[ch] = from
	}
	s.exclMu.Unlock()
	for _, ch := range refetch {
		_ = s.store.PurgeChannel(ch)
	}
}
