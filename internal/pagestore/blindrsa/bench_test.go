package blindrsa

import (
	"crypto/rand"
	"testing"
)

// The per-second numbers in HANDIN-2b come from these:
//
//	go test -run '^$' -bench . -benchtime 3s ./internal/pagestore/blindrsa/
//
// "2048" is a fresh 2048-bit key (the store's size, TokenBits); "4096" is
// the RFC 9474 Appendix A key.
func benchKeys(b *testing.B) map[string]*PrivateKey {
	b.Helper()
	sk4, err := NewPrivateKey(keyOf(b, rfcVectors(b)[0].v))
	if err != nil {
		b.Fatal(err)
	}
	return map[string]*PrivateKey{"2048": testKey(b), "4096": sk4}
}

func BenchmarkBlind(b *testing.B) {
	for name, sk := range benchKeys(b) {
		b.Run(name, func(b *testing.B) {
			prepared, _ := Prepare(rand.Reader, []byte("token message"))
			for b.Loop() {
				if _, _, err := Blind(rand.Reader, sk.Public(), prepared); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkBlindSign(b *testing.B) {
	for name, sk := range benchKeys(b) {
		b.Run(name, func(b *testing.B) {
			prepared, _ := Prepare(rand.Reader, []byte("token message"))
			blinded, _, _ := Blind(rand.Reader, sk.Public(), prepared)
			for b.Loop() {
				if _, err := sk.BlindSign(blinded); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkFinalize(b *testing.B) {
	for name, sk := range benchKeys(b) {
		b.Run(name, func(b *testing.B) {
			prepared, _ := Prepare(rand.Reader, []byte("token message"))
			blinded, inv, _ := Blind(rand.Reader, sk.Public(), prepared)
			bsig, _ := sk.BlindSign(blinded)
			for b.Loop() {
				if _, err := Finalize(sk.Public(), prepared, bsig, inv); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func BenchmarkVerify(b *testing.B) {
	for name, sk := range benchKeys(b) {
		b.Run(name, func(b *testing.B) {
			prepared, sig := issue(b, sk, []byte("token message"))
			for b.Loop() {
				if err := Verify(sk.Public(), prepared, sig); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
