package pagestore

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/pagestore/blindrsa"
)

var (
	tokOnce    sync.Once
	tokKeys    [2]*Tokens
	tokKeysErr error
)

// testTokens is a token key for tests (i = 0), or another operator's
// (i = 1): 2048-bit keys made once for the package.
func testTokens(t testing.TB, i int) *Tokens {
	t.Helper()
	tokOnce.Do(func() {
		for j := range tokKeys {
			k, err := rsa.GenerateKey(rand.Reader, TokenBits)
			if err != nil {
				tokKeysErr = err
				return
			}
			sk, err := blindrsa.NewPrivateKey(k)
			if err != nil {
				tokKeysErr = err
				return
			}
			tokKeys[j] = NewTokens(sk)
		}
	})
	if tokKeysErr != nil {
		t.Fatal(tokKeysErr)
	}
	return tokKeys[i]
}

func tokenConfig(t *testing.T, clk *clock) Config {
	cfg := testConfig(t.TempDir(), clk)
	cfg.Token = true
	cfg.Tokens = testTokens(t, 0)
	return cfg
}

// buyToken does a device's whole side over the network: the key (under a
// session of its own, checked against the code), a code at `issue` under
// c, and Finalize, for the store's period.
func buyToken(t *testing.T, n *node, c *Client, clk *clock) []byte {
	t.Helper()
	code, err := n.st.NewCode()
	if err != nil {
		t.Fatal(err)
	}
	return buyWith(t, n, c, clk, code, -1)
}

// buyWith buys a token with code, for period (-1: the store's own).
func buyWith(t *testing.T, n *node, c *Client, clk *clock, code string, period int64) []byte {
	t.Helper()
	want, ok := CodeKeyID(code)
	if !ok {
		t.Fatalf("a code that names no key: %s", code)
	}
	pk, storePeriod, err := n.client(clk).TokenKey(ctx(t), want)
	if err != nil {
		t.Fatalf("tokenkey: %v", err)
	}
	if period < 0 {
		period = int64(storePeriod)
	}
	r, blinded, err := NewTokenRequest(pk, []byte(n.h.ID()), uint32(period))
	if err != nil {
		t.Fatal(err)
	}
	bsig, err := c.Issue(ctx(t), code, blinded)
	if err != nil {
		t.Fatalf("issue: %v", err)
	}
	tok, err := r.Finalize(bsig)
	if err != nil {
		t.Fatalf("finalize: %v", err)
	}
	return tok
}

// localToken makes a token in process, with any key, node and period.
func localToken(t testing.TB, tk *Tokens, node []byte, period uint32) []byte {
	t.Helper()
	r, blinded, err := NewTokenRequest(tk.Public(), node, period)
	if err != nil {
		t.Fatal(err)
	}
	bsig, err := tk.sk.BlindSign(blinded)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := r.Finalize(bsig)
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

// TestTokenAdmission: with the token on, a device buys a token with a
// code under one identity and opens an allocation with it under another;
// the allocation then works as any other.
func TestTokenAdmission(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	buyer, writer := n.client(clk), n.client(clk)
	code, _ := n.st.NewCode()
	want, _ := CodeKeyID(code)
	pk, period, err := buyer.TokenKey(ctx(t), want)
	if err != nil || !pk.Equal(testTokens(t, 0).Public()) || period != Period(clk.Now()) {
		t.Fatalf("tokenkey: %v", err)
	}
	tok := buyToken(t, n, buyer, clk)
	if len(tok) != tokenFixed+256 {
		t.Fatalf("a token of %d bytes", len(tok))
	}
	o := newOwner(t, []byte(n.h.ID()))
	if err := writer.Open(ctx(t), o.A, "token", tok, 1); err != nil {
		t.Fatalf("open with a token: %v", err)
	}
	if err := writer.AddSlot(ctx(t), o.A, o.W, 2); err != nil {
		t.Fatal(err)
	}
	if err := writer.PutHead(ctx(t), o.W, o.room(t, 1), 1); err != nil {
		t.Fatal(err)
	}
}

// TestSpentTokenRefused: a token opens once. The same token is refused for
// another allocation, after a restart too (the spent set is on the disk),
// and refused again after the first allocation is gone.
func TestSpentTokenRefused(t *testing.T) {
	clk := newClock()
	cfg := tokenConfig(t, clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	tok := buyToken(t, n, c, clk)
	o1, o2 := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	if err := c.Open(ctx(t), o1.A, "token", tok, 1); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.Open(ctx(t), o2.A, "token", tok, 1), CodeRefused)
	n.stop()
	n = startNode(t, cfg)
	c = n.client(clk)
	wantCode(t, c.Open(ctx(t), o2.A, "token", tok, 1), CodeRefused)
	if err := n.st.Remove(idHex(o1)); err != nil {
		t.Fatal(err)
	}
	wantCode(t, c.Open(ctx(t), o2.A, "token", tok, 1), CodeRefused)
	// A fresh token still opens.
	if err := c.Open(ctx(t), o2.A, "token", buyToken(t, n, c, clk), 1); err != nil {
		t.Fatal(err)
	}
}

// TestTokenPeriod: a token is taken only in the period it names. One for
// the next or the last period is refused and not spent; when the period
// ends, an unspent token of it is refused, and the GC drops the spent set
// of the period that ended.
func TestTokenPeriod(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	c := n.client(clk)
	now := Period(clk.Now())
	o := newOwner(t, []byte(n.h.ID()))
	for _, p := range []uint32{now - 1, now + 1, 0, ^uint32(0)} {
		code, _ := n.st.NewCode()
		wantCode(t, c.Open(ctx(t), o.A, "token", buyWith(t, n, c, clk, code, int64(p)), 1), CodeRefused)
	}
	if spentRows(t, n.st) != 0 {
		t.Fatal("a refused token was spent")
	}
	used := buyToken(t, n, c, clk)
	if err := c.Open(ctx(t), o.A, "token", used, 1); err != nil {
		t.Fatal(err)
	}
	kept := buyToken(t, n, c, clk)
	if spentRows(t, n.st) != 1 {
		t.Fatal("no spent row")
	}
	// To the first second of the next period: a token of the last one is
	// refused, and the last one's spent set is kept a period more, so a
	// clock stepped back into it finds it (review 2b F4).
	next := time.Unix(int64(now+1)*TokenPeriod, 0)
	clk.Add(next.Sub(clk.Now()))
	o2 := newOwner(t, []byte(n.h.ID()))
	wantCode(t, c.Open(ctx(t), o2.A, "token", kept, 1), CodeRefused)
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	if spentRows(t, n.st) != 1 {
		t.Fatal("the spent set of the last period was dropped as it ended")
	}
	clk.Add(-time.Second)
	wantCode(t, c.Open(ctx(t), o2.A, "token", used, 1), CodeRefused)
	clk.Add(time.Second)
	if err := c.Open(ctx(t), o2.A, "token", buyToken(t, n, c, clk), 1); err != nil {
		t.Fatal(err)
	}
	// When the period after it begins, it goes, and the floor keeps it
	// closed: stepped back into it, even a token never spent is refused.
	clk.Add(TokenPeriod * time.Second)
	if err := n.st.GC(); err != nil {
		t.Fatal(err)
	}
	if spentRows(t, n.st) != 1 {
		t.Fatalf("spent rows %d after the second boundary, want the last period's 1", spentRows(t, n.st))
	}
	var floor int64
	if err := n.st.db.QueryRow(`SELECT period FROM tokenfloor`).Scan(&floor); err != nil || floor != int64(now+1) {
		t.Fatalf("floor %d %v, want %d", floor, err, now+1)
	}
	clk.Add(-TokenPeriod * time.Second * 2)
	o3 := newOwner(t, []byte(n.h.ID()))
	wantCode(t, c.Open(ctx(t), o3.A, "token", kept, 1), CodeRefused)
	clk.Add(TokenPeriod * time.Second * 2)
	if err := c.Open(ctx(t), o3.A, "token", buyToken(t, n, c, clk), 1); err != nil {
		t.Fatal(err)
	}
}

func spentRows(t *testing.T, st *Store) int {
	t.Helper()
	var k int
	if err := st.db.QueryRow(`SELECT COUNT(*) FROM spent`).Scan(&k); err != nil {
		t.Fatal(err)
	}
	return k
}

// TestTokenOtherKeyRefused: a token another operator's key signed is
// refused, whether it names that key or this store's.
func TestTokenOtherKeyRefused(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	other := testTokens(t, 1)
	wantCode(t, c.Open(ctx(t), o.A, "token", localToken(t, other, []byte(n.h.ID()), Period(clk.Now())), 1), CodeRefused)
	// The other key's signature over a message that names this store's key.
	mine := testTokens(t, 0)
	nonce := blob(t, tokenNonceLen)
	prepared, err := blindrsa.Prepare(rand.Reader, tokenMessage(mine.id, []byte(n.h.ID()), Period(clk.Now()), nonce))
	if err != nil {
		t.Fatal(err)
	}
	blinded, inv, err := blindrsa.Blind(rand.Reader, other.Public(), prepared)
	if err != nil {
		t.Fatal(err)
	}
	bsig, _ := other.sk.BlindSign(blinded)
	sig, err := blindrsa.Finalize(other.Public(), prepared, bsig, inv)
	if err != nil {
		t.Fatal(err)
	}
	tok := binary.BigEndian.AppendUint32(nil, Period(clk.Now()))
	tok = append(append(append(tok, prepared[:32]...), nonce...), sig...)
	wantCode(t, c.Open(ctx(t), o.A, "token", tok, 1), CodeRefused)
	// This store's own token, in process, opens.
	if err := c.Open(ctx(t), o.A, "token", localToken(t, mine, []byte(n.h.ID()), Period(clk.Now())), 1); err != nil {
		t.Fatal(err)
	}
}

// TestTokenTampered: a token with any field changed is refused, and not
// spent.
func TestTokenTampered(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	tok := buyToken(t, n, c, clk)
	for _, i := range []int{3, 4, 4 + 31, 4 + 32, tokenFixed - 1, tokenFixed, len(tok) - 1} {
		bad := bytes.Clone(tok)
		bad[i] ^= 1
		wantCode(t, c.Open(ctx(t), o.A, "token", bad, 1), CodeRefused)
	}
	wantCode(t, c.Open(ctx(t), o.A, "token", tok[:len(tok)-1], 1), CodeRefused)
	wantCode(t, c.Open(ctx(t), o.A, "token", append(bytes.Clone(tok), 0), 1), CodeRefused)
	if err := c.Open(ctx(t), o.A, "token", tok, 1); err != nil {
		t.Fatal(err)
	}
}

// TestTokenOnCodeAloneRefused: with the token on, a code opens nothing, as
// either kind, and is not spent by trying; it still buys its token.
func TestTokenOnCodeAloneRefused(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	c := n.client(clk)
	o := newOwner(t, []byte(n.h.ID()))
	code, _ := n.st.NewCode()
	wantCode(t, c.Open(ctx(t), o.A, "code", []byte(code), 1), CodeRefused)
	wantCode(t, c.Open(ctx(t), o.A, "token", []byte(code), 1), CodeRefused)
	if err := c.Open(ctx(t), o.A, "token", buyWith(t, n, c, clk, code, -1), 1); err != nil {
		t.Fatal(err)
	}
}

// TestTokenOffNoIssuer: with the token off, codes admit at `open` as in
// slice 2a, and `issue` and `tokenkey` are refused and spend no code.
func TestTokenOffNoIssuer(t *testing.T) {
	clk := newClock()
	cfg := testConfig(t.TempDir(), clk)
	cfg.Tokens = testTokens(t, 0) // a key, and the switch off
	n := startNode(t, cfg)
	c := n.client(clk)
	if _, _, err := c.TokenKey(ctx(t), [16]byte(testTokens(t, 0).id[:16])); err != ErrRefused {
		t.Fatalf("tokenkey with the token off: %v", err)
	}
	code, _ := n.st.NewCode()
	r, blinded, err := NewTokenRequest(testTokens(t, 0).Public(), []byte(n.h.ID()), Period(clk.Now()))
	if err != nil || r == nil {
		t.Fatal(err)
	}
	if _, err := c.Issue(ctx(t), code, blinded); err != ErrRefused {
		t.Fatalf("issue with the token off: %v", err)
	}
	o := newOwner(t, []byte(n.h.ID()))
	wantCode(t, c.Open(ctx(t), o.A, "token", localToken(t, testTokens(t, 0), []byte(n.h.ID()), Period(clk.Now())), 1), CodeRefused)
	if err := c.Open(ctx(t), o.A, "code", []byte(code), 1); err != nil {
		t.Fatalf("the code after a refused issue: %v", err)
	}
}

// TestIssueSpendsCodeOnce: a code buys one blind signature. A second issue
// with it, an expired code, an unknown code, and a blinded message out of
// range or of the wrong size are refused; the last two spend nothing.
func TestIssueSpendsCodeOnce(t *testing.T) {
	clk := newClock()
	n := startNode(t, tokenConfig(t, clk))
	c := n.client(clk)
	pk := testTokens(t, 0).Public()
	_, blinded, _ := NewTokenRequest(pk, []byte(n.h.ID()), Period(clk.Now()))
	code, _ := n.st.NewCode()
	nb := pk.Bytes()[4:]
	if _, err := c.Issue(ctx(t), code, nb); err != ErrRefused {
		t.Fatalf("n as a blinded message: %v", err)
	}
	if _, err := c.Issue(ctx(t), code, blinded[1:]); err == nil {
		t.Fatal("a blinded message under the smallest key's size")
	}
	if _, err := c.Issue(ctx(t), code, append(bytes.Clone(blinded), 0)); err != ErrRefused {
		t.Fatalf("a blinded message one byte long: %v", err)
	}
	// A code that names another key, or carries another expiry, is
	// refused and spends nothing.
	raw, _ := codeBytes(code)
	for _, i := range []int{codeSecretLen, codeSecretLen + codeKeyIDLen - 1, tokenCodeLen - 1} {
		bad := bytes.Clone(raw)
		bad[i] ^= 1
		if _, err := c.Issue(ctx(t), encodeCode(bad), blinded); err != ErrRefused {
			t.Fatalf("a code changed at byte %d: %v", i, err)
		}
	}
	first, err := c.Issue(ctx(t), code, blinded)
	if err != nil {
		t.Fatalf("the code after refused issues: %v", err)
	}
	// A lost reply: the same code and the same blinded message are
	// answered again, with the same bytes, for issueRepeat (review 2b F5);
	// another blinded message is refused: a code buys one signature.
	_, other, _ := NewTokenRequest(pk, []byte(n.h.ID()), Period(clk.Now()))
	if _, err := c.Issue(ctx(t), code, other); err != ErrRefused {
		t.Fatalf("a code twice, for another message: %v", err)
	}
	again, err := c.Issue(ctx(t), code, blinded)
	if err != nil || !bytes.Equal(again, first) {
		t.Fatalf("the same issue again: %v", err)
	}
	clk.Add(issueRepeat)
	if _, err := c.Issue(ctx(t), code, blinded); err != ErrRefused {
		t.Fatalf("the same issue after the window: %v", err)
	}
	unknownRaw, _ := codeBytes(code)
	unknown := encodeCode(append(blob(t, codeSecretLen), unknownRaw[codeSecretLen:]...))
	if _, err := c.Issue(ctx(t), unknown, blinded); err != ErrRefused {
		t.Fatalf("an unknown code: %v", err)
	}
	old, _ := n.st.NewCode()
	late, _ := n.st.NewCode()
	clk.Add(30*24*time.Hour - time.Minute)
	_, lateBlinded, _ := NewTokenRequest(pk, []byte(n.h.ID()), Period(clk.Now()))
	if _, err := c.Issue(ctx(t), late, lateBlinded); err != nil {
		t.Fatalf("a code a minute before its expiry: %v", err)
	}
	clk.Add(time.Minute + time.Second)
	if _, err := c.Issue(ctx(t), old, blinded); err != ErrRefused {
		t.Fatalf("an expired code: %v", err)
	}
	// Past the expiry the code carries, not even a repeat is answered.
	if _, err := c.Issue(ctx(t), late, lateBlinded); err != ErrRefused {
		t.Fatalf("a repeat past the code's expiry: %v", err)
	}
}

// TestFullStoreKeepsToken: a full store refuses the open, evicts nothing
// and does not spend the token, which opens once there is room.
func TestFullStoreKeepsToken(t *testing.T) {
	clk := newClock()
	cfg := tokenConfig(t, clk)
	cfg.MaxDisk = AllocBytes
	n := startNode(t, cfg)
	c := n.client(clk)
	o1, o2 := newOwner(t, []byte(n.h.ID())), newOwner(t, []byte(n.h.ID()))
	if err := c.Open(ctx(t), o1.A, "token", buyToken(t, n, c, clk), 1); err != nil {
		t.Fatal(err)
	}
	tok := buyToken(t, n, c, clk)
	wantCode(t, c.Open(ctx(t), o2.A, "token", tok, 1), CodeFull)
	if spentRows(t, n.st) != 1 {
		t.Fatal("a full store spent the token")
	}
	if err := c.Renew(ctx(t), o1.A, 2); err != nil {
		t.Fatalf("the first allocation was evicted: %v", err)
	}
	if err := n.st.Remove(idHex(o1)); err != nil {
		t.Fatal(err)
	}
	if err := c.Open(ctx(t), o2.A, "token", tok, 1); err != nil {
		t.Fatal(err)
	}
}

// TestIssuerSeesNoToken: what the issuer is shown (the blinded message)
// and what it answers (the blind signature) share nothing with the token
// the store is shown, and a seized store holds no code, token, blinded
// message or blind signature: only the spent set's hashes.
func TestIssuerSeesNoToken(t *testing.T) {
	clk := newClock()
	cfg := tokenConfig(t, clk)
	n := startNode(t, cfg)
	c := n.client(clk)
	pk := testTokens(t, 0).Public()
	code, _ := n.st.NewCode()
	r, blinded, err := NewTokenRequest(pk, []byte(n.h.ID()), Period(clk.Now()))
	if err != nil {
		t.Fatal(err)
	}
	bsig, err := c.Issue(ctx(t), code, blinded)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := r.Finalize(bsig)
	if err != nil {
		t.Fatal(err)
	}
	o := newOwner(t, []byte(n.h.ID()))
	if err := c.Open(ctx(t), o.A, "token", tok, 1); err != nil {
		t.Fatal(err)
	}
	for _, chunk := range [][]byte{blinded[:16], blinded[100:116], bsig[:16], bsig[200:216]} {
		if bytes.Contains(tok, chunk) {
			t.Fatal("the token shares bytes with what the issuer saw")
		}
	}
	// The spent set has no row id, so the disk keeps no order of spending
	// to lay beside the allocations'.
	if _, err := n.st.db.Exec(`SELECT rowid FROM spent`); err == nil {
		t.Error("the spent set keeps a row id")
	}
	settle(t, n.st)
	secret, _ := decodeCode(code)
	running := diskOf(t, cfg.Dir)
	nodeID := []byte(n.h.ID())
	n.stop()
	for _, disk := range [][]byte{running, diskOf(t, cfg.Dir)} {
		for what, b := range map[string][]byte{
			"the code's secret":       secret,
			"the blinded message":     blinded[:32],
			"the blind signature":     bsig[:32],
			"the token's prefix":      tok[4:36],
			"the token's nonce":       tok[36:68],
			"the token's signature":   tok[68:100],
			"the token's message":     tokenMessage(testTokens(t, 0).id, nodeID, Period(clk.Now()), tok[36:68]),
			"the token key's modulus": pk.Bytes()[4:36],
		} {
			if bytes.Contains(disk, b) {
				t.Errorf("a seized store holds %s", what)
			}
		}
	}
}

// TestLoadTokens: the key is made once, 0600, and read back the same; a
// key file others can read, or that is not a key, is refused.
func TestLoadTokens(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadTokens(dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, tokenKeyFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token.key: %v %v", fi, err)
	}
	b, err := LoadTokens(dir)
	if err != nil || !a.Public().Equal(b.Public()) || a.ID() != b.ID() || len(a.ID()) != 64 {
		t.Fatalf("a second load: %v", err)
	}
	if a.Public().Size() != TokenBits/8 {
		t.Fatalf("a key of %d bytes", a.Public().Size())
	}
	tok := localToken(t, a, []byte("node"), 5)
	if p, ok := parseToken(tok, a.Public().Size()); !ok || blindrsa.Verify(b.Public(), p.prepared(b.id, []byte("node")), p.sig) != nil {
		t.Fatal("the reloaded key does not verify the first's token")
	}
	if err := os.Chmod(filepath.Join(dir, tokenKeyFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokens(dir); err == nil {
		t.Fatal("a key others can read was taken")
	}
	if err := os.WriteFile(filepath.Join(dir, tokenKeyFile), []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadTokens(dir); err == nil {
		t.Fatal("a file that is not a key was taken")
	}
}

func FuzzParseToken(f *testing.F) {
	f.Add(make([]byte, tokenFixed+256))
	f.Add([]byte{1, 2, 3})
	f.Fuzz(func(t *testing.T, b []byte) {
		tok, ok := parseToken(b, 256)
		if !ok {
			if len(b) == tokenFixed+256 {
				t.Fatal("a token of the right size was refused")
			}
			return
		}
		back := binary.BigEndian.AppendUint32(nil, tok.period)
		back = append(append(append(back, tok.prefix...), tok.nonce...), tok.sig...)
		if !bytes.Equal(back, b) || len(tok.prefix) != 32 || len(tok.nonce) != 32 || len(tok.sig) != 256 {
			t.Fatal("no round trip")
		}
	})
}

func FuzzParseIssue(f *testing.F) {
	f.Add(make([]byte, tokenCodeLen+256))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		code, blinded, ok := parseIssue(b, 256)
		if ok != (len(b) == tokenCodeLen+256) {
			t.Fatal("size")
		}
		if ok && (!bytes.Equal(append(bytes.Clone(code), blinded...), b) || len(code) != tokenCodeLen) {
			t.Fatal("no round trip")
		}
	})
}

// FuzzTokenAdmit: no credential but an issued token is admitted, and none
// panics.
func FuzzTokenAdmit(f *testing.F) {
	clk := newClock()
	tk := testTokens(f, 0)
	good := localToken(f, tk, []byte("node"), Period(clk.Now()))
	f.Add(good)
	f.Add(good[:100])
	f.Add([]byte("CS1-AAAA"))
	cfg := testConfig(f.TempDir(), clk)
	cfg.Token, cfg.Tokens = true, tk
	st, err := open(cfg, []byte("node"))
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { st.Close() })
	f.Fuzz(func(t *testing.T, cred []byte) {
		tx, err := st.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if tk.Admit(tx, cred, []byte("node"), clk.Now()) == nil && !bytes.Equal(cred, good) {
			t.Fatal("a credential that is not an issued token was admitted")
		}
	})
}

// TestTokenMessageFormat pins what a token signs and how it travels:
// message = label ‖ key id 32 ‖ SHA-256(node id) 32 ‖ period 4 ‖ nonce
// 32, the key id is
// SHA-256(label ‖ e 4 ‖ n), and the token is period 4 ‖ prefix 32 ‖
// nonce 32 ‖ signature.
func TestTokenMessageFormat(t *testing.T) {
	tk := testTokens(t, 0)
	id := sha256.Sum256(append([]byte("concord store token key v1\x00"), tk.Public().Bytes()...))
	if TokenKeyID(tk.Public()) != id || tk.id != id {
		t.Fatal("key id")
	}
	nonce := bytes.Repeat([]byte{7}, 32)
	want := append([]byte("concord store token v1\x00"), id[:]...)
	nh := sha256.Sum256([]byte("node"))
	want = append(want, nh[:]...)
	want = append(want, 0, 0, 1, 2)
	want = append(want, nonce...)
	if !bytes.Equal(tokenMessage(id, []byte("node"), 258, nonce), want) {
		t.Fatal("message")
	}
	tok := localToken(t, tk, []byte("node"), 258)
	p, ok := parseToken(tok, 256)
	if !ok || p.period != 258 || binary.BigEndian.Uint32(tok[:4]) != 258 {
		t.Fatal("token layout")
	}
	prepared := append(bytes.Clone(tok[4:36]), tokenMessage(id, []byte("node"), 258, tok[36:68])...)
	if blindrsa.Verify(tk.Public(), prepared, tok[68:]) != nil {
		t.Fatal("the signature is not over prefix ‖ message")
	}
	sum := sha256.Sum256(append([]byte("concord store token spent v1\x00"), prepared...))
	if !bytes.Equal(spentHash(p.prepared(id, []byte("node"))), sum[:]) {
		t.Fatal("spent hash")
	}
	if Period(time.Unix(35*86400*258, 0)) != 258 || Period(time.Unix(35*86400*258-1, 0)) != 257 {
		t.Fatal("period")
	}
}
