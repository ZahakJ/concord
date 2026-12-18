package app

import (
	"context"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/ZahakJ/concord/internal/domain"
	"github.com/ZahakJ/concord/internal/filecrypt"
)

// RC review L6: a member who posts many messages naming the same file id
// with other tokens, before or after the real one, does not push the real
// message out of the window holdsToken looks at, so the file still opens.
func TestHoldsTokenSurvivesSpamNamingTheSameFile(t *testing.T) {
	smallLargeFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	s := startService(t, ctx)
	ch := ownChannel(t, s)
	waitFor(t, 30*time.Second, s.store.BlobRefsComplete, "blob index backfill")
	m, tok := sendLarge(t, s, ch, randomBytes(41, 4096), "text/plain", "a.txt", "clean")
	id := fileIDOf(tok)
	for i := 0; i < 80; i++ {
		forged := tok
		forged.Key[0] ^= byte(i + 1)
		spam, err := domain.NewMessage(ch, []byte("mallory"), "copy "+forged.String())
		if err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			spam.Sent = m.Sent.Add(-time.Duration(i+1) * time.Minute)
		}
		if _, err := s.store.SaveMessage(spam); err != nil {
			t.Fatal(err)
		}
	}
	if !s.holdsToken(ch, id, tok.String()) {
		t.Fatal("80 messages naming the same file kept the real one out of the window")
	}
	var other filecrypt.Token = tok
	other.Key[1] ^= 0xff
	if s.holdsToken(ch, id, other.String()) {
		t.Fatal("a token no message carries was held")
	}
}

// RC review L3: the Android save picks a media collection from the same
// list of types the core renders inline, not by prefix.
func TestSaveTargetTypesAreInlineTypes(t *testing.T) {
	b, err := os.ReadFile("../../apps/mobile/android/app/src/main/java/app/concord/mobile/SaveTarget.java")
	if err != nil {
		t.Fatal(err)
	}
	var java []string
	for _, m := range regexp.MustCompile(`"((?:video|audio|image)/[a-z0-9.+-]+)"`).FindAllStringSubmatch(string(b), -1) {
		java = append(java, m[1])
	}
	var core []string
	for k := range inlineTypes {
		core = append(core, k)
	}
	sort.Strings(java)
	sort.Strings(core)
	if strings.Join(java, " ") != strings.Join(core, " ") {
		t.Fatalf("SaveTarget.java %v\ninlineTypes      %v", java, core)
	}
}
