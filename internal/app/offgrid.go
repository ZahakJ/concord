package app

import (
	"bytes"
	"context"
	"time"

	"github.com/ZahakJ/concord/internal/crypto/mls"
	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/transport"
)

// offgridFactories builds this platform's off-grid links. Each link lives in
// its own file (offgrid_<name>.go) and appends itself here from init, so a
// link behind a build tag is simply absent from a build without it.
var offgridFactories []func(dataDir string) transport.Transport

// newOffGrid registers every link and keys them from engine's exporter. None
// starts until the user enables it in Settings.
func newOffGrid(ctx context.Context, dataDir string, engine mls.Engine) *transport.Manager {
	m := transport.NewManager(dataDir, func(group []byte) (uint64, []byte, error) {
		return engine.Export(ctx, group, transport.ExportLabel, transport.ExportLen)
	})
	for _, f := range offgridFactories {
		if t := f(dataDir); t != nil {
			m.Register(t)
		}
	}
	return m
}

// OffGrid returns the off-grid link manager.
func (s *Service) OffGrid() *transport.Manager { return s.offgrid }

// startOffGrid connects the links to the app and starts the ones the user
// switched on.
func (s *Service) startOffGrid() {
	s.offgrid.SetHooks(transport.Hooks{
		Accept:  s.acceptOffGrid,
		Publish: func(topic string, payload []byte) { _ = s.ps.Publish(s.ctx, topic, payload) },
		EpochOf: mls.MessageEpoch,
	})
	s.offgrid.Start(s.ctx)
}

// acceptOffGrid hands one MLS ciphertext that arrived on a link to the path
// gossip would have taken, and reports whether MLS accepted it. Unlike the
// gossip path, a channel message that does not decrypt is dropped rather than
// stashed for a retry: a link copy of something gossip already delivered
// fails exactly so, and must not start a recovery.
func (s *Service) acceptOffGrid(topic string, kind transport.Kind, groupID, payload []byte) bool {
	guildID := ""
	s.mu.RLock()
	for id, g := range s.guilds {
		if g.Kind == "" && bytes.Equal(g.GroupID, groupID) {
			guildID = id
			break
		}
	}
	s.mu.RUnlock()
	if guildID == "" {
		return false
	}
	switch kind {
	case transport.KindCommit:
		if topic != domain.ControlTopicID(groupID) {
			return false
		}
		// A commit for an epoch this device has passed is a repeat or a
		// replay: refused before the commit gate, which would otherwise
		// start a sync for it.
		e, err := mls.MessageEpoch(payload)
		cur, cerr := s.mls.Epoch(s.ctx, groupID)
		if err != nil || cerr != nil || e < cur {
			return false
		}
		return s.receiveCommit(guildID, groupID, payload)
	case transport.KindMessage:
		msg, err := s.mls.Decrypt(s.ctx, groupID, payload)
		if err != nil {
			return false
		}
		s.deliverDecrypted(groupID, msg, nil)
		return true
	}
	return false
}

// StrandedGuild is a guild in which a member was seen a commit or more
// behind on an off-grid link.
type StrandedGuild struct {
	GuildID string    `json:"guildId"`
	Name    string    `json:"name"`
	Behind  uint64    `json:"behind"`
	At      time.Time `json:"at"`
}

// OffGridStranded names the guilds the links have seen a stranded member in.
func (s *Service) OffGridStranded() []StrandedGuild {
	var out []StrandedGuild
	for _, st := range s.offgrid.Stranded() {
		s.mu.RLock()
		for id, g := range s.guilds {
			if bytes.Equal(g.GroupID, st.Group) {
				out = append(out, StrandedGuild{GuildID: id, Name: g.Name, Behind: st.Behind, At: st.At})
				break
			}
		}
		s.mu.RUnlock()
	}
	return out
}

// offgridEngine files a guild's link key on both sides of every epoch change
// this device makes or takes, so a commit can be sealed under the epoch it was
// made in, which is the one its recipients are still at. It does nothing
// while no link is on.
type offgridEngine struct {
	mls.Engine
	m *transport.Manager
}

func (e offgridEngine) Invite(ctx context.Context, gid mls.GroupID, kp []byte) ([]byte, []byte, error) {
	e.m.Capture(gid)
	commit, welcome, err := e.Engine.Invite(ctx, gid, kp)
	e.m.Capture(gid)
	return commit, welcome, err
}

func (e offgridEngine) AddMembers(ctx context.Context, gid mls.GroupID, kps [][]byte) ([]byte, []byte, []int, error) {
	e.m.Capture(gid)
	commit, welcome, accepted, err := e.Engine.AddMembers(ctx, gid, kps)
	e.m.Capture(gid)
	return commit, welcome, accepted, err
}

func (e offgridEngine) Remove(ctx context.Context, gid mls.GroupID, member []byte) ([]byte, error) {
	e.m.Capture(gid)
	commit, err := e.Engine.Remove(ctx, gid, member)
	e.m.Capture(gid)
	return commit, err
}

func (e offgridEngine) RemoveLeaf(ctx context.Context, gid mls.GroupID, index uint32, expectedKey []byte) ([]byte, error) {
	e.m.Capture(gid)
	commit, err := e.Engine.RemoveLeaf(ctx, gid, index, expectedKey)
	e.m.Capture(gid)
	return commit, err
}

func (e offgridEngine) ApplyCommit(ctx context.Context, gid mls.GroupID, commit []byte) error {
	e.m.Capture(gid)
	err := e.Engine.ApplyCommit(ctx, gid, commit)
	e.m.Capture(gid)
	return err
}
