package transport

import (
	"crypto/sha256"
	"sync"
)

// Source exports a group's link secret at its current epoch: the epoch, and
// ExportLen bytes from the MLS exporter under ExportLabel.
type Source func(group []byte) (epoch uint64, secret []byte, err error)

// keepEpochs is how many epochs of one guild the ring remembers. The newest
// seals what this device sends and opens what members at its epoch send. The
// older ones open what a member still one or two commits behind sends, which
// is how this device learns that member is stranded, and seal the repeats of
// the commit that member needs. Nothing new is ever sealed under them.
const keepEpochs = 3

// Keyring holds the link keys of the last few epochs of every carried guild.
// It lives in memory only: the exporter is asked again after a restart.
type Keyring struct {
	src Source

	mu      sync.Mutex
	groups  map[string][]*EpochKey // newest first
	version uint64                 // bumped on every change, for the tag cache
}

// NewKeyring returns a ring that asks src for keys.
func NewKeyring(src Source) *Keyring {
	return &Keyring{src: src, groups: map[string][]*EpochKey{}}
}

// Capture asks the exporter for group's current epoch and files its key.
// It returns the current key.
func (r *Keyring) Capture(group []byte) (*EpochKey, error) {
	epoch, secret, err := r.src(group) // not under the lock: it reads MLS state
	if err != nil {
		return nil, err
	}
	g := string(group)
	r.mu.Lock()
	defer r.mu.Unlock()
	sum := sha256.Sum256(secret)
	var keys []*EpochKey
	for _, k := range r.groups[g] {
		if k.Epoch != epoch {
			keys = append(keys, k)
			continue
		}
		if k.sum == sum {
			return k, nil
		}
		// Same epoch number, different secret: the group was made again
		// under the same id. The old key must never seal another bundle.
	}
	k, err := NewEpochKey(epoch, secret)
	if err != nil {
		return nil, err
	}
	keys = append([]*EpochKey{k}, keys...)
	// Newest first by epoch, whatever order they were captured in.
	for i := 1; i < len(keys) && keys[i].Epoch > keys[i-1].Epoch; i++ {
		keys[i], keys[i-1] = keys[i-1], keys[i]
	}
	if len(keys) > keepEpochs {
		keys = keys[:keepEpochs]
	}
	r.groups[g] = keys
	r.version++
	return k, nil
}

// Key is the key a group had at epoch, if the ring still holds it.
func (r *Keyring) Key(group []byte, epoch uint64) *EpochKey {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range r.groups[string(group)] {
		if k.Epoch == epoch {
			return k
		}
	}
	return nil
}

// Newest is the latest epoch the ring holds for group.
func (r *Keyring) Newest(group []byte) *EpochKey {
	r.mu.Lock()
	defer r.mu.Unlock()
	if keys := r.groups[string(group)]; len(keys) > 0 {
		return keys[0]
	}
	return nil
}

// Forget drops every key of a group: the guild was left.
func (r *Keyring) Forget(group []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.groups[string(group)]; ok {
		delete(r.groups, string(group))
		r.version++
	}
}

// candidate is one key a tag could belong to.
type candidate struct {
	group string
	key   *EpochKey
}

// tagsFor returns, for day, every tag the ring's keys produce. An eight-byte
// tag can collide, so a tag maps to every key that produces it.
func (r *Keyring) tagsFor(day uint16) (map[[tagLen]byte][]candidate, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := map[[tagLen]byte][]candidate{}
	for g, keys := range r.groups {
		for _, k := range keys {
			t := k.Tag(day)
			out[t] = append(out[t], candidate{g, k})
		}
	}
	return out, r.version
}

func (r *Keyring) currentVersion() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.version
}
