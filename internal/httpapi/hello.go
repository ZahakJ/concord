package httpapi

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
)

// HandleHello lets a page that lost the core check that what answers on the
// port now is a core holding the page's key, without sending the key.
//
// While the core is down anything may bind its port, and a tab that kept
// retrying with its bearer key would hand that key to whatever answered
// first. So after a failed connect the page stops sending the key and asks
// here instead: it sends a fresh random nonce, and only a server that knows
// the key can answer HMAC-SHA256(key, helloLabel || nonce). The page checks
// the answer itself (lib/api.js proveCore) and sends the key again only when
// it matches.
//
// The answer is an oracle for HMAC under the key, but only over messages
// that begin with helloLabel, and nothing else in Concord uses an HMAC of
// the key, so it proves possession and gives nothing else away.
func (s *Server) HandleHello(w http.ResponseWriter, r *http.Request) {
	if s.applyCORS(w, r) {
		return
	}
	// A short key, pinned by hand, could be guessed offline from the answers
	// here. A generated key is 64 hex digits; a pin under minHelloKey gets no
	// oracle, and its pages simply never regain a lost core without a reload.
	if len(s.token()) < minHelloKey {
		http.NotFound(w, r)
		return
	}
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var body struct {
		Nonce string `json:"nonce"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 512)).Decode(&body); err != nil || len(body.Nonce) < 32 || len(body.Nonce) > 128 {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, map[string]string{"proof": helloProof(s.token(), body.Nonce)})
}

const helloLabel = "concord-hello-v1\x00"

// minHelloKey is the shortest key /hello answers for, in bytes.
const minHelloKey = 32

func helloProof(token, nonce string) string {
	m := hmac.New(sha256.New, []byte(token))
	m.Write([]byte(helloLabel))
	m.Write([]byte(nonce))
	return hex.EncodeToString(m.Sum(nil))
}
