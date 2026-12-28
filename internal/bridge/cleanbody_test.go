package bridge

import (
	"testing"

	"github.com/ZahakJ/concord/internal/domain"
)

// Every message the page is handed (history, search, saved, live) passes
// messageView, and leaves it without control characters whoever sent it and
// whenever it was stored: a hostile or older peer does not run our send path.
func TestMessageViewCleansStoredBodies(t *testing.T) {
	for _, kind := range []string{"", "guest", "system"} {
		v := messageView(domain.Message{ID: "m1", Kind: kind, Content: "`&`[\x000\x00](https://a.example)\x010\x01\x1b\r\nok\tend"})
		if v.Content != "`&`[0](https://a.example)0\nok\tend" {
			t.Errorf("kind %q: view content %q", kind, v.Content)
		}
	}
	if v := messageView(domain.Message{ID: "m2", Content: "plain 😀 عربي"}); v.Content != "plain 😀 عربي" {
		t.Errorf("a clean body is untouched: %q", v.Content)
	}
}
