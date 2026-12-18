package app

// Conformance with docs/formal/dm-handshake.spthy and docs/formal/dm-envelope.spthy,
// for the values the app layer
// builds: the invite code, the mailbox payload, the author signature and the
// founder group id. See internal/mbxseal/model_test.go for how these tests
// are meant to be used.

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"sort"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/identity"
)

func jsonFields(v any) []string {
	t := reflect.TypeOf(v)
	var out []string
	for i := 0; i < t.NumField(); i++ {
		out = append(out, t.Field(i).Name)
	}
	sort.Strings(out)
	return out
}

// Model, rule I_StartDM: the invite a DM pushes is the guild id and where to
// find the owner, and the guild id is its only secret. A field added here is
// a value the model does not know about.
func TestModelInviteCodeFields(t *testing.T) {
	want := []string{"Bootstrap", "GuildID", "GuildName", "OwnerAddr", "OwnerID"}
	if got := jsonFields(inviteCode{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("invite code fields are %v; docs/formal/dm-handshake.spthy models %v", got, want)
	}
	if got, want := jsonFields(dmInvite{}), []string{"Code", "Guild", "Kind"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("pushed invite fields are %v; the model has %v", got, want)
	}
}

// docs/formal/dm-envelope.spthy, rule Seal: pay = <$g, ~c, $q>, the group id, the
// MLS ciphertext and the sender's advert.
func TestModelMailboxPayloadFields(t *testing.T) {
	want := []string{"CT", "GroupID", "Q"}
	if got := jsonFields(mbxPayload{}); !reflect.DeepEqual(got, want) {
		t.Fatalf("mailbox payload fields are %v; docs/formal/dm-envelope.spthy models %v", got, want)
	}
}

// Model, rule Send: asig = sign(<'msg', mid, ch, pk(sk), h(m)>, sk). The
// signed bytes name the record kind, the message id, the channel, the
// sender's account key and the SHA-256 of the body; the rest of the row
// (name, kind, reply, direction, time) is public framing the model leaves
// out. The signature is the account key's.
func TestModelAuthorSignatureTerm(t *testing.T) {
	id, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	m := domain.Message{
		ID: "mid", ChannelID: "ch", Sender: id.PublicKey(), Name: "n", Kind: "",
		Content: "body", Sent: time.Unix(7, 9).UTC(),
	}
	var got map[string]any
	if err := json.Unmarshal(messageSigningBytes(m), &got); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range got {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := []string{"body", "ch", "dir", "id", "k", "nm", "re", "rec", "sent", "snd", "v"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("signed fields are %v, want %v", keys, want)
	}
	sum := sha256.Sum256([]byte("body"))
	if got["rec"] != "msg" || got["id"] != "mid" || got["ch"] != "ch" || got["body"] != hex.EncodeToString(sum[:]) {
		t.Fatalf("signed bytes do not bind kind, id, channel and body hash: %v", got)
	}
	var row struct {
		Snd []byte `json:"snd"`
	}
	_ = json.Unmarshal(messageSigningBytes(m), &row)
	if !bytes.Equal(row.Snd, id.PublicKey()) {
		t.Fatal("signed bytes do not name the sender's account key")
	}
	// Signed by the account key, checked against the key the row names.
	m.Sig = id.Sign(messageSigningBytes(m))
	if !verifyMessageSig(m) {
		t.Fatal("the account key's signature does not verify")
	}
	// The model's two bindings: another channel, another body.
	for _, alter := range []func(*domain.Message){
		func(x *domain.Message) { x.ChannelID = "other" },
		func(x *domain.Message) { x.Content = "other" },
		func(x *domain.Message) { x.ID = "other" },
	} {
		x := m
		alter(&x)
		if verifyMessageSig(x) {
			t.Fatal("an author signature verified on a row it was not made for")
		}
	}
}

// Model, rules I_StartDM and R_Join:
// gid = <'fgid', salt, h(<guild, pk(skA), salt>)>.
func TestModelFounderGroupIDTerm(t *testing.T) {
	founder := bytes.Repeat([]byte{7}, 32)
	salt := bytes.Repeat([]byte{9}, 16)
	gid := domain.FounderGroupIDWithSalt("guild", founder, salt)
	if len(gid) != domain.FounderGroupIDLen || !bytes.Equal(gid[1:17], salt) {
		t.Fatal("a founder group id is no longer version, salt, hash")
	}
	h := sha256.New()
	h.Write([]byte("concord founder v1"))
	h.Write([]byte{0})
	h.Write([]byte("guild"))
	h.Write([]byte{0})
	h.Write(founder)
	h.Write(salt)
	if !bytes.Equal(gid[17:], h.Sum(nil)[:16]) {
		t.Fatal("the hash in a founder group id is no longer over guild id, founder key and salt")
	}
	// The three things the joiner's check (joinWant) depends on.
	if !domain.FounderMatches(gid, "guild", founder) ||
		domain.FounderMatches(gid, "other", founder) ||
		domain.FounderMatches(gid, "guild", bytes.Repeat([]byte{8}, 32)) {
		t.Fatal("FounderMatches does not bind the guild id and the founder key")
	}
}
