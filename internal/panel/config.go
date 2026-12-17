package panel

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"unicode/utf8"
)

// Config is the panel's settings: the owner's cell in slot 0 (§3.5). Unknown
// fields are ignored here and preserved on disk, since the body is bytes.
type Config struct {
	Title string  `json:"title,omitempty"`
	Open  bool    `json:"open,omitempty"`
	Group string  `json:"group,omitempty"`
	Allow []Allow `json:"allow,omitempty"`
	// Ord places the panel in its channel's dashboard grid, lowest first,
	// ties by the anchor's Sent (docs/CHANNEL-PANELS.md §12.3). A later
	// field: decoded on its own, and one that fails is read as 0.
	Ord int64 `json:"ord,omitempty"`
	// W is the panel's widgets (§11), in the order drawn. Absent, the panel
	// is one status list. A later field: decoded on its own by
	// ParseWidgets, and one that fails is no widgets.
	W []Widget `json:"w,omitempty"`
}

// Allow lists one more writer and how many slots it has.
type Allow struct {
	A    []byte `json:"a"`
	N    int    `json:"n"`
	Name string `json:"name,omitempty"`
	// Feed marks a data source that is not a member (§12.1). Its cells are
	// drawn only while the panel's owner may bind an outside key to the
	// guild (ViewEnv.FeedsBound); admission treats it as any listed writer.
	Feed bool `json:"feed,omitempty"`
}

// MaxTitle bounds a panel's title, in characters.
const MaxTitle = 60

var errConfig = errors.New("panel: config failed validation")

// ParseConfig reads a config body. A body that is not a config within its
// caps is no config at all: the panel shows its skeleton and the owner's
// items, as before the first config arrived. Keys listed twice count once, at
// their first entry; their slots still count against the total.
//
// FROZEN. Admission, standing, pruning and rendering all read the config, so
// two builds that read one config differently fold the same cells into
// different panels and prune different cells. Version 1's fields and their
// checks are fixed here as they stand:
//
//   - the body is a JSON object, at most 4 KiB, keys matched exactly;
//   - "title": a string of at most 60 characters;
//   - "open": a boolean;
//   - "group": a string; a value other than "status" or "release" is read as
//     the default;
//   - "allow": an array of at most 32 objects, each with "a", a 32-byte key
//     in base64, and "n", an integer from 1 to 256, totalling at most 1,024.
//
// A v1 field of the wrong type, or outside its check, voids the config.
// Within an allow entry, "name" and "feed" are advisory: decoded on their own,
// ignored if they fail. Every field added later ("w" in phase 2, and anything
// after) is decoded on its own from the raw object, and one that fails is
// ignored by itself: it never voids the config. TestConfigGolden holds the
// accepted and refused bodies every later build must keep reading alike.
func ParseConfig(body []byte) (*Config, error) {
	if len(body) == 0 || len(body) > MaxOtherBody {
		return nil, errConfig
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil || raw == nil {
		return nil, errConfig
	}
	var c Config
	field := func(name string, into any) bool {
		v, ok := raw[name]
		return !ok || json.Unmarshal(v, into) == nil
	}
	if !field("title", &c.Title) || !field("open", &c.Open) || !field("group", &c.Group) {
		return nil, errConfig
	}
	if !utf8.ValidString(c.Title) || utf8.RuneCountInString(c.Title) > MaxTitle {
		return nil, errConfig
	}
	var entries []map[string]json.RawMessage
	if !field("allow", &entries) || len(entries) > MaxAllow {
		return nil, errConfig
	}
	total := 0
	for _, e := range entries {
		if e == nil {
			return nil, errConfig
		}
		var a Allow
		ka, okA := e["a"]
		kn, okN := e["n"]
		if !okA || !okN || json.Unmarshal(ka, &a.A) != nil || json.Unmarshal(kn, &a.N) != nil {
			return nil, errConfig
		}
		if len(a.A) != ed25519.PublicKeySize || a.N < 1 || a.N > MaxSlotsAllow {
			return nil, errConfig
		}
		if v, ok := e["name"]; ok && json.Unmarshal(v, &a.Name) != nil {
			a.Name = ""
		}
		if v, ok := e["feed"]; ok && json.Unmarshal(v, &a.Feed) != nil {
			a.Feed = false
		}
		total += a.N
		c.Allow = append(c.Allow, a)
	}
	if total > MaxAllowTotal {
		return nil, errConfig
	}
	switch c.Group {
	case "", "status", "release":
	default:
		c.Group = "" // advisory: an unknown grouping falls back to the default
	}
	if v, ok := raw["ord"]; ok && json.Unmarshal(v, &c.Ord) != nil {
		c.Ord = 0
	}
	if v, ok := raw["w"]; ok {
		c.W = ParseWidgets(v)
	}
	return &c, nil
}

// Listed returns the allow entry for author, if the config lists it.
func (c *Config) Listed(author []byte) (Allow, bool) {
	if c == nil {
		return Allow{}, false
	}
	for _, a := range c.Allow {
		if bytes.Equal(a.A, author) {
			return a, true
		}
	}
	return Allow{}, false
}

// SlotRange is the data slots author may write (§8), inclusive, and whether
// author may write any. The owner has 16–271; a listed author 16 up to
// 16+n−1; an unlisted member of an open panel 16–31. Nobody else has any.
func SlotRange(cfg *Config, owner, author []byte, member bool) (lo, hi uint16, ok bool) {
	switch {
	case bytes.Equal(owner, author):
		return FirstDataSlot, FirstDataSlot + MaxSlotsOwner - 1, true
	}
	if a, listed := cfg.Listed(author); listed {
		return FirstDataSlot, FirstDataSlot + uint16(a.N) - 1, true
	}
	if cfg != nil && cfg.Open && member {
		return FirstDataSlot, FirstDataSlot + SlotsOpen - 1, true
	}
	return 0, 0, false
}

// AdmitEnv is what admission knows besides the cell: where the frame came
// from, the panel's owner (its anchor's sender), the config this device holds
// now, and two governance questions asked of the device's own state.
type AdmitEnv struct {
	Guild, Chan string
	Owner       []byte
	Config      *Config
	// IsMember: the key is a member account of the guild now.
	IsMember func(author []byte) bool
	// MayRemove: the key holds Manage Messages now (a marked bot included).
	// Only asked for slot 1; rendering asks again (§4).
	MayRemove func(author []byte) bool
}

// Admit decides whether a cell may be stored (§3.3), short of the fold: the
// envelope, the signature, and the slot against the author's standing. It
// never parses the cell's own body and never refuses a kind.
func Admit(env AdmitEnv, c Cell) error {
	if err := CheckEnvelope(c); err != nil {
		return err
	}
	if !Verify(env.Guild, env.Chan, c) {
		return ErrSig
	}
	return Standing(env, c)
}

// Standing is the part of admission that changes with the config and the
// governance a device holds: whether c's slot is its author's to write now.
// It reads no signature, so it is what a device asks again of a cell it has
// already verified and stored, to decide whether it would serve it.
func Standing(env AdmitEnv, c Cell) error {
	isOwner := len(env.Owner) == ed25519.PublicKeySize && bytes.Equal(env.Owner, c.Author)
	switch {
	case c.Slot == SlotConfig:
		if !isOwner {
			return ErrSlot
		}
		return nil
	case c.Slot == SlotRemovals:
		if isOwner || (env.MayRemove != nil && env.MayRemove(c.Author)) {
			return nil
		}
		return ErrSlot
	case c.Slot < FirstDataSlot:
		return ErrSlot
	}
	member := env.IsMember != nil && env.IsMember(c.Author)
	lo, hi, ok := SlotRange(env.Config, env.Owner, c.Author, member)
	if !ok {
		return ErrNotAdmitted
	}
	if c.Slot < lo || c.Slot > hi {
		return ErrSlot
	}
	return nil
}

// Removal hides a register at a revision or lower (§4).
type Removal struct {
	A []byte `json:"a"`
	S uint16 `json:"s"`
	R uint64 `json:"r"`
}

// Removals is the body of an rm cell.
type Removals struct {
	Rm []Removal `json:"rm"`
}

// ParseRemovals reads an rm body. Over the cap, or malformed, it removes
// nothing. Entries naming a reserved slot are ignored.
func ParseRemovals(body []byte) []Removal {
	if len(body) == 0 {
		return nil
	}
	var r Removals
	if json.Unmarshal(body, &r) != nil || len(r.Rm) > MaxRmEntries {
		return nil
	}
	out := r.Rm[:0]
	for _, e := range r.Rm {
		if len(e.A) == ed25519.PublicKeySize && e.S >= FirstDataSlot && e.R > 0 {
			out = append(out, e)
		}
	}
	return out
}
