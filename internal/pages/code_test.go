package pages

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/libp2p/go-libp2p/core/crypto"
	"github.com/libp2p/go-libp2p/core/peer"
)

func testPeerID(t *testing.T) string {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	k, err := crypto.UnmarshalEd25519PublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	id, err := peer.IDFromPublicKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return id.String()
}

func TestCodeRoundTrip(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	relay := "/dns4/relay.example/tcp/4001/p2p/" + testPeerID(t)
	for _, mode := range []Mode{ModeMeet, ModeLink} {
		c, err := NewCode(mode, testPeerID(t), []string{"/ip4/192.168.1.20/tcp/4001", relay + "/p2p-circuit"}, []string{relay}, now)
		if err != nil {
			t.Fatal(err)
		}
		s := c.Encode()
		if !strings.HasPrefix(s, "CP1") {
			t.Fatalf("code %q lacks its prefix", s)
		}
		got, err := DecodeCode("  "+s+"\n", now.Add(time.Minute))
		if err != nil {
			t.Fatalf("DecodeCode: %v", err)
		}
		if got.Mode != mode || !bytes.Equal(got.Secret, c.Secret) || got.PeerID != c.PeerID || got.CreatedAt != c.CreatedAt {
			t.Fatalf("round trip changed the code: %+v vs %+v", got, c)
		}
		if strings.Join(got.Bootstrap, ",") != relay {
			t.Fatalf("bootstrap = %v", got.Bootstrap)
		}
		joined := strings.Join(got.Addrs, ",")
		if !strings.Contains(joined, "/ip4/192.168.1.20/tcp/4001") || !strings.Contains(joined, relay+"/p2p-circuit") {
			t.Fatalf("addresses lost: %v", got.Addrs)
		}
		if len(s) > 220 {
			t.Fatalf("code is %d characters; too long to scan comfortably", len(s))
		}
	}
}

func TestCodeRefusals(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	c, _ := NewCode(ModeMeet, testPeerID(t), []string{"/ip4/192.168.1.20/tcp/4001"}, nil, now)
	good := c.Encode()

	for name, s := range map[string]string{
		"empty":         "",
		"other prefix":  "CL1" + good[3:],
		"not base64":    "CP1!!!!",
		"truncated":     good[:len(good)-10],
		"trailing junk": good + "AAAA",
		"only a prefix": "CP1",
	} {
		if _, err := DecodeCode(s, now); !errors.Is(err, ErrCodeBad) {
			t.Errorf("%s: err = %v, want ErrCodeBad", name, err)
		}
	}

	// A mode this build does not know is refused, not guessed at.
	odd := *c
	odd.Mode = 9
	if _, err := DecodeCode(odd.Encode(), now); !errors.Is(err, ErrCodeBad) {
		t.Errorf("unknown mode: err = %v, want ErrCodeBad", err)
	}

	// Expiry: an in-person code is left to the issuer inside the skew
	// allowance, and refused outright beyond it.
	if _, err := DecodeCode(good, now.Add(ModeMeet.TTL()+skew-time.Second)); err != nil {
		t.Errorf("inside the allowance: %v", err)
	}
	if _, err := DecodeCode(good, now.Add(ModeMeet.TTL()+skew+time.Second)); !errors.Is(err, ErrCodeExpired) {
		t.Errorf("past the allowance: err = %v, want ErrCodeExpired", err)
	}
	link, _ := NewCode(ModeLink, c.PeerID, c.Addrs, nil, now)
	if _, err := DecodeCode(link.Encode(), now.Add(23*time.Hour)); err != nil {
		t.Errorf("a link code inside its day: %v", err)
	}
	if _, err := DecodeCode(link.Encode(), now.Add(25*time.Hour)); !errors.Is(err, ErrCodeExpired) {
		t.Errorf("a link code past its day: err = %v, want ErrCodeExpired", err)
	}
	// A code dated in the future would never expire: refused beyond the
	// skew, accepted inside it (review 1358 N2).
	if _, err := DecodeCode(good, now.Add(-skew+time.Second)); err != nil {
		t.Errorf("a code a little ahead of this clock: %v", err)
	}
	if _, err := DecodeCode(good, now.Add(-skew-time.Second)); !errors.Is(err, ErrCodeBad) {
		t.Errorf("a code from the future: err = %v, want ErrCodeBad", err)
	}
}

func TestProofsAreBoundToRoleDevicesAndNonces(t *testing.T) {
	secret := bytes.Repeat([]byte{7}, SecretSize)
	sn, _ := Challenge()
	in, _ := Challenge()
	issuer, scanner := "issuer-device", "scanner-device"

	ip := IssuerProof(secret, ModeLink, sn, in, issuer, scanner)
	sp := ScannerProof(secret, ModeLink, sn, in, issuer, scanner)
	if !ProofEqual(ip, IssuerProof(secret, ModeLink, sn, in, issuer, scanner)) {
		t.Fatal("a proof does not equal itself")
	}
	if ProofEqual(ip, sp) {
		t.Fatal("the issuer's proof passes as the scanner's")
	}
	other, _ := Challenge()
	for name, p := range map[string][]byte{
		"another secret":         IssuerProof(bytes.Repeat([]byte{8}, SecretSize), ModeLink, sn, in, issuer, scanner),
		"another scanner nonce":  IssuerProof(secret, ModeLink, other, in, issuer, scanner),
		"another issuer nonce":   IssuerProof(secret, ModeLink, sn, other, issuer, scanner),
		"another scanner device": IssuerProof(secret, ModeLink, sn, in, issuer, "someone-else"),
		"another issuer device":  IssuerProof(secret, ModeLink, sn, in, "someone-else", scanner),
		"devices swapped":        IssuerProof(secret, ModeLink, sn, in, scanner, issuer),
		"truncated":              ip[:16],
		"empty":                  nil,
	} {
		if ProofEqual(ip, p) || ProofEqual(p, ip) {
			t.Errorf("%s: proof accepted", name)
		}
	}
	// Moving a byte between two adjacent parts must change the proof.
	if ProofEqual(proof(secret, roleIssuer, []byte("ab"), []byte("c")), proof(secret, roleIssuer, []byte("a"), []byte("bc"))) {
		t.Fatal("parts are not length-separated")
	}
}

func TestKIDDoesNotRevealTheSecret(t *testing.T) {
	a := bytes.Repeat([]byte{1}, SecretSize)
	b := bytes.Repeat([]byte{2}, SecretSize)
	if bytes.Equal(KID(a), KID(b)) {
		t.Fatal("two secrets share an id")
	}
	if !bytes.Equal(KID(a), KID(a)) {
		t.Fatal("id is not stable")
	}
	if bytes.Contains(KID(a), a[:4]) || len(KID(a)) != 8 {
		t.Fatal("id looks like the secret")
	}
}

// FuzzDecodeCode: a code is typed, scanned or pasted by anybody.
func FuzzDecodeCode(f *testing.F) {
	now := time.Unix(1_800_000_000, 0)
	c, _ := NewCode(ModeLink, "12D3KooWRBy97UB99e3J6hiPesre1MZeuNQvfan4gBziswrRJsNK", []string{"/ip4/192.168.1.20/tcp/4001"}, nil, now)
	f.Add(c.Encode())
	f.Add("CP1")
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		got, err := DecodeCode(s, now)
		if err != nil {
			return
		}
		if len(got.Secret) != SecretSize || got.PeerID == "" || !got.Mode.valid() {
			t.Fatalf("accepted a malformed code: %+v", got)
		}
	})
}
