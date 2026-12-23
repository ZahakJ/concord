package blindrsa

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha512"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"math/big"
	"os"
	"testing"
)

// TestBlindHidesEncoded: the issuer is never sent the encoded message
// itself (a blind of r = 1), the blind signature it returns is not the
// signature, and two blindings of one prepared message with one salt
// differ (review 2b, test gaps: a constant blind passed every test here).
func TestBlindHidesEncoded(t *testing.T) {
	sk := testKey(t)
	pk := sk.Public()
	prepared, err := Prepare(rand.Reader, []byte("m"))
	if err != nil {
		t.Fatal(err)
	}
	salt := bytes.Repeat([]byte{9}, SaltLen)
	em, err := emsaPSSEncode(prepared, pk.n.BitLen()-1, salt)
	if err != nil {
		t.Fatal(err)
	}
	emFull := append(make([]byte, pk.Size()-len(em)), em...)
	var blinded [2][]byte
	for i := range blinded {
		inv, err := randomNat(rand.Reader, pk.n)
		if err != nil {
			t.Fatal(err)
		}
		z, in, err := blind(rand.Reader, pk, prepared, salt, inv)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(z, emFull) {
			t.Fatal("the blinded message is the encoded message")
		}
		bsig, err := sk.BlindSign(z)
		if err != nil {
			t.Fatal(err)
		}
		sig, err := Finalize(pk, prepared, bsig, in)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(bsig, sig) {
			t.Fatal("the blind signature is the signature")
		}
		blinded[i] = z
	}
	if bytes.Equal(blinded[0], blinded[1]) {
		t.Fatal("two blindings with one salt are equal")
	}
	// And through Blind, with the salt it reads first fixed.
	for range 2 {
		z, _, err := Blind(io.MultiReader(bytes.NewReader(salt), rand.Reader), pk, prepared)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(z, emFull) || bytes.Equal(z, blinded[0]) {
			t.Fatal("Blind sent the encoded message, or a blind it used before")
		}
	}
}

// TestSaltIsRandom: two signatures over one prepared message differ, so
// Blind draws its salt (a zero salt passed every test here).
func TestSaltIsRandom(t *testing.T) {
	sk := testKey(t)
	pk := sk.Public()
	prepared, _ := Prepare(rand.Reader, []byte("m"))
	var sigs [2][]byte
	for i := range sigs {
		z, inv, err := Blind(rand.Reader, pk, prepared)
		if err != nil {
			t.Fatal(err)
		}
		bsig, err := sk.BlindSign(z)
		if err != nil {
			t.Fatal(err)
		}
		if sigs[i], err = Finalize(pk, prepared, bsig, inv); err != nil {
			t.Fatal(err)
		}
	}
	if bytes.Equal(sigs[0], sigs[1]) {
		t.Fatal("two signatures over one prepared message are equal")
	}
}

// TestVerifyFixesSaltLength: a PSS signature with SHA-384 and a 32-byte
// salt is refused; the same with a 48-byte salt is taken.
func TestVerifyFixesSaltLength(t *testing.T) {
	testKey(t)
	pk := testSK.Public()
	prepared, _ := Prepare(rand.Reader, []byte("m"))
	h := sha512.Sum384(prepared)
	for _, c := range []struct {
		salt int
		ok   bool
	}{{SaltLen, true}, {32, false}, {0, false}, {64, false}} {
		sig, err := rsa.SignPSS(rand.Reader, testStd, crypto.SHA384, h[:], &rsa.PSSOptions{SaltLength: c.salt, Hash: crypto.SHA384})
		if err != nil {
			t.Fatal(err)
		}
		if got := Verify(pk, prepared, sig) == nil; got != c.ok {
			t.Fatalf("a %d-byte salt: taken %v", c.salt, got)
		}
	}
}

// TestNewPrivateKeyBadCRT: a hand-built key whose Qinv, Dp or Dq does not
// fit its prime, or is negative, is an error, not a panic (review 2b I1).
func TestNewPrivateKeyBadCRT(t *testing.T) {
	testKey(t)
	for name, mut := range map[string]func(k *rsa.PrivateKey){
		"qinv too big": func(k *rsa.PrivateKey) { k.Precomputed.Qinv = new(big.Int).Lsh(big.NewInt(1), 2048) },
		"qinv neg":     func(k *rsa.PrivateKey) { k.Precomputed.Qinv = new(big.Int).Neg(k.Precomputed.Qinv) },
		"dp too big":   func(k *rsa.PrivateKey) { k.Precomputed.Dp = new(big.Int).Lsh(big.NewInt(1), 3000) },
		"dq too big":   func(k *rsa.PrivateKey) { k.Precomputed.Dq = new(big.Int).Lsh(big.NewInt(1), 3000) },
	} {
		k := *testStd
		k.Precomputed.Dp = new(big.Int).Set(testStd.Precomputed.Dp)
		k.Precomputed.Dq = new(big.Int).Set(testStd.Precomputed.Dq)
		k.Precomputed.Qinv = new(big.Int).Set(testStd.Precomputed.Qinv)
		mut(&k)
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Fatalf("%s: panic %v", name, r)
				}
			}()
			if _, err := NewPrivateKey(&k); err == nil {
				t.Fatalf("%s: taken", name)
			}
		}()
	}
}

// TestSourceGuards reads blindrsa.go: bigmod's variable-time steps are
// called only in the places reviewed (InverseVarTime in ctInverse, on a
// masked value; GCDVarTime in blind, on the blinded message), and math/big
// only where the doc says (the public key for crypto/rsa, the key's values
// at load). A change that puts a secret through either fails here first.
func TestSourceGuards(t *testing.T) {
	src, err := os.ReadFile("blindrsa.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "blindrsa.go", src, 0)
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]map[string]int{
		"InverseVarTime": {"ctInverse": 1},
		"GCDVarTime":     {"blind": 1},
	}
	// And on what: the masked value t, and the blinded message z (review
	// 2b F6: it ran on the encoded message m).
	argOf := map[string]string{"InverseVarTime": "t", "GCDVarTime": "z"}
	// math/big's package and the *big.Int methods that touch a key's values.
	bigOK := map[string]bool{"NewPublicKey": true, "NewPrivateKey": true}
	seen := map[string]map[string]int{}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok {
			continue
		}
		name := fn.Name.Name
		ast.Inspect(fn, func(n ast.Node) bool {
			if call, ok := n.(*ast.CallExpr); ok {
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && argOf[sel.Sel.Name] != "" {
					var arg *ast.Ident
					if len(call.Args) > 0 {
						arg, _ = call.Args[0].(*ast.Ident)
					}
					if arg == nil || arg.Name != argOf[sel.Sel.Name] {
						t.Errorf("%s in %s is not called on %s", sel.Sel.Name, name, argOf[sel.Sel.Name])
					}
				}
			}
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if _, ok := allowed[sel.Sel.Name]; ok {
				if seen[sel.Sel.Name] == nil {
					seen[sel.Sel.Name] = map[string]int{}
				}
				seen[sel.Sel.Name][name]++
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "big" && !bigOK[name] {
				t.Errorf("math/big in %s", name)
			}
			switch sel.Sel.Name {
			case "FillBytes", "BitLen", "Sign":
				if x, ok := sel.X.(*ast.SelectorExpr); ok && !bigOK[name] {
					t.Errorf("a *big.Int method (%s.%s) in %s", x.Sel.Name, sel.Sel.Name, name)
				}
			}
			return true
		})
	}
	for fnName, want := range allowed {
		if len(seen[fnName]) != len(want) {
			t.Errorf("%s is called in %v, want %v", fnName, seen[fnName], want)
		}
		for where, n := range want {
			if seen[fnName][where] != n {
				t.Errorf("%s is called in %v, want %v", fnName, seen[fnName], want)
			}
		}
	}
}

// TestVarTimeValues (fix check 2b, b04b): the values bigmod's
// variable-time steps run on, not their names. The inverse runs on a value
// that is neither inv nor the same twice for one inv (it is masked afresh);
// the GCD runs on the blinded message the issuer is sent, never on the
// encoded message.
func TestVarTimeValues(t *testing.T) {
	sk := testKey(t)
	pk := sk.Public()
	prepared, err := Prepare(rand.Reader, []byte("m"))
	if err != nil {
		t.Fatal(err)
	}
	salt := bytes.Repeat([]byte{7}, SaltLen)
	em, err := emsaPSSEncode(prepared, pk.n.BitLen()-1, salt)
	if err != nil {
		t.Fatal(err)
	}
	emFull := append(make([]byte, pk.Size()-len(em)), em...)
	inv, err := randomNat(rand.Reader, pk.n)
	if err != nil {
		t.Fatal(err)
	}
	invBytes := inv.Bytes(pk.n)
	seen := map[string][][]byte{}
	varTimeSeen = func(op string, v []byte) { seen[op] = append(seen[op], bytes.Clone(v)) }
	defer func() { varTimeSeen = nil }()
	var zs [][]byte
	for range 2 {
		z, _, err := blind(rand.Reader, pk, prepared, salt, inv)
		if err != nil {
			t.Fatal(err)
		}
		zs = append(zs, z)
	}
	ins, gcds := seen["InverseVarTime"], seen["GCDVarTime"]
	if len(ins) != 2 || len(gcds) != 2 || len(seen) != 2 {
		t.Fatalf("variable-time steps seen: %d inverses, %d GCDs, %d kinds", len(ins), len(gcds), len(seen))
	}
	for i := range 2 {
		if bytes.Equal(ins[i], invBytes) {
			t.Error("the variable-time inverse ran on inv itself")
		}
		if !bytes.Equal(gcds[i], zs[i]) {
			t.Error("the GCD did not run on the blinded message")
		}
		if bytes.Equal(gcds[i], emFull) {
			t.Error("the GCD ran on the encoded message")
		}
	}
	if bytes.Equal(ins[0], ins[1]) {
		t.Error("the inverse's input is the same twice for one inv: not masked afresh")
	}
}
