package app

import (
	"errors"

	"github.com/ZahakJ/concord/internal/crypto/mls"
)

// GuildPostQuantum reports whether a recording of a guild's or a direct
// conversation's traffic is closed to a quantum computer, as far as this
// device knows, and why not when it is not. See mls.PQState and
// docs/POST-QUANTUM.md.
func (s *Service) GuildPostQuantum(guildID string) (mls.PQState, error) {
	s.mu.RLock()
	g, ok := s.guilds[guildID]
	var gid []byte
	if ok {
		gid = append([]byte(nil), g.GroupID...)
	}
	s.mu.RUnlock()
	if !ok {
		return mls.PQState{}, errors.New("app: unknown guild")
	}
	return s.mls.PQ(s.ctx, gid)
}
