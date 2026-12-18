package bridge

// Agents: bots with an owner (app/agentlink.go). These are the owner's side
// of it, for the Add an agent dialog and the Agents page.

// AgentInviteView is a pairing just started: the one-time code to type on
// the agent's machine, and the DM it leads to.
type AgentInviteView struct {
	Code    string `json:"code"`
	GuildID string `json:"guildId"`
}

// AgentPendingView is the account that used a pairing code and waits to be
// approved.
type AgentPendingView struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	DeclaresBot bool   `json:"declaresBot"` // only an account that says it is a bot can be approved
}

// AgentView is one agent this device paired.
type AgentView struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"name"`
	Since       int64  `json:"since"` // unix milliseconds
	DM          string `json:"dm"`    // the pairing DM's id
	// Channels: channel id -> "off", "owner", "anyone" or "all", as this device
	// last told the agent. A channel not named does what Default says.
	Channels map[string]string `json:"channels"`
	// Default: "anyone" (it answers @mentions like any member) or "off" (an
	// older pairing whose owner had chosen channels before the default).
	Default string `json:"default"`
	// Guilds: the guilds and groups of ours it is a member of.
	Guilds []string `json:"guilds"`
}

func (b *Bridge) AgentInvite() (AgentInviteView, error) {
	svc, err := b.service()
	if err != nil {
		return AgentInviteView{}, err
	}
	code, guildID, err := svc.NewAgentInvite()
	return AgentInviteView{Code: code, GuildID: guildID}, err
}

func (b *Bridge) CancelAgentInvite(guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.CancelAgentInvite(guildID)
}

// AgentPending returns who is waiting in a pairing, or nil while nobody is.
func (b *Bridge) AgentPending(guildID string) (*AgentPendingView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	fpr, declaresBot, ok, err := svc.PendingAgent(guildID)
	if err != nil || !ok {
		return nil, err
	}
	return &AgentPendingView{Fingerprint: fpr, Name: svc.ProfileName(fpr), DeclaresBot: declaresBot}, nil
}

func (b *Bridge) ApproveAgent(guildID, fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.ApproveAgent(guildID, fingerprint)
}

func (b *Bridge) Agents() ([]AgentView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	// A pairing whose dialog never got to cancel it (the app was quit) is
	// dropped here once its time is up.
	svc.ExpireAgentPairings()
	owned := svc.Agents()
	out := make([]AgentView, 0, len(owned))
	if len(owned) == 0 {
		return out, nil
	}
	// Who is where, read once for all of them.
	in := map[string][]string{}
	for _, g := range svc.Guilds() {
		creds, err := svc.GuildMembers(g.ID)
		if err != nil {
			continue
		}
		for _, c := range creds {
			f := svc.AccountFingerprintOf(c)
			in[f] = append(in[f], g.ID)
		}
	}
	for _, o := range owned {
		guilds := []string{}
		for _, id := range in[o.Fingerprint] {
			if id != o.Guild {
				guilds = append(guilds, id)
			}
		}
		out = append(out, AgentView{
			Fingerprint: o.Fingerprint, Name: svc.ProfileName(o.Fingerprint), Since: o.Since,
			DM: o.Guild, Channels: o.Channels, Default: o.Default, Guilds: guilds,
		})
	}
	return out, nil
}

func (b *Bridge) AgentJoin(fingerprint, guildID string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.AgentJoin(fingerprint, guildID)
}

func (b *Bridge) SetAgentChannel(fingerprint, channelID, mode string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetAgentChannel(fingerprint, channelID, mode)
}

func (b *Bridge) RevokeAgent(fingerprint string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RevokeAgent(fingerprint)
}
