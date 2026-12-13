package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The proof is HMAC-SHA256(key, label || nonce): what the page computes with
// WebCrypto. A known vector, so the two sides cannot drift apart unnoticed.
func TestHelloProofVector(t *testing.T) {
	key := strings.Repeat("k", 64)
	nonce := strings.Repeat("n", 32)
	m := hmac.New(sha256.New, []byte(key))
	m.Write([]byte("concord-hello-v1\x00" + nonce))
	if want := hex.EncodeToString(m.Sum(nil)); helloProof(key, nonce) != want {
		t.Fatal("proof is not HMAC(key, label||nonce)")
	}
	if helloProof(key, nonce) == helloProof(key+"x", nonce) {
		t.Fatal("the proof does not depend on the key")
	}
}

// Answers without a key, never echoes the key, and refuses a short nonce.
func TestHandleHello(t *testing.T) {
	key := strings.Repeat("ab", 32)
	s := &Server{authToken: key}
	post := func(body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		s.HandleHello(w, httptest.NewRequest(http.MethodPost, "/hello", strings.NewReader(body)))
		return w
	}
	nonce := strings.Repeat("0f", 16)
	w := post(`{"nonce":"` + nonce + `"}`)
	if w.Code != 200 {
		t.Fatalf("status %d", w.Code)
	}
	if strings.Contains(w.Body.String(), key) {
		t.Fatal("the answer carries the key")
	}
	var out struct{ Proof string }
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.Proof != helloProof(key, nonce) {
		t.Fatalf("proof %q", out.Proof)
	}
	if post(`{"nonce":"short"}`).Code != 400 {
		t.Fatal("a short nonce was answered")
	}
	if post(`{"nonce":"`+strings.Repeat("a", 200)+`"}`).Code != 400 {
		t.Fatal("a long nonce was answered")
	}
}
