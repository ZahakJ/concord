package app

import (
	"crypto/sha256"
	"encoding/base64"
	"os"
	"regexp"
	"strings"
	"testing"
)

// landingVector is a code this build mints; the landing page's browser test
// (scripts/e2e/specs/landing-page.spec.mjs) decodes the same string.
const landingVector = "CP1AQEGah8AwP_uB0JlbnplbmUBJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AQEIBH8AAAEGuiwBATEEfwAAAQa6LaUDJgAkCAESIMKXFPlO7M_w7BMi4Pmg-mdT1Hs1YPNPIqRlXAIMZvs3AAABAgMEBQYHCAkKCwwNDg8QERITFBUWFxgZGhscHR4fgMOl2gY"

func TestLandingVectorIsAPersonalCode(t *testing.T) {
	pc, err := decodePersonalCode(landingVector)
	if err != nil || pc.Invite.GuildName != "Benzene" || pc.Expires != 1799971200 {
		t.Fatalf("the landing page's vector: %+v %v", pc, err)
	}
}

// The landing page (PERSONAL-INVITES 4.1) is one static file whose policy
// admits only its own inline script and style, by hash, and nothing from
// anywhere. An edit that changes either without the hash is a page that does
// nothing; an edit that loads anything is a page that can leak the fragment.
func TestLandingPagePolicy(t *testing.T) {
	raw, err := os.ReadFile("../../docs/j/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(raw)
	hash := func(s string) string {
		sum := sha256.Sum256([]byte(s))
		return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
	}
	one := func(re string) string {
		m := regexp.MustCompile(re).FindAllStringSubmatch(page, -1)
		if len(m) != 1 {
			t.Fatalf("%d matches of %s, want one", len(m), re)
		}
		return m[0][1]
	}
	style := one(`(?s)<style>(.*?)</style>`)
	script := one(`(?s)<script>(.*?)</script>`)
	want := "default-src 'none'; script-src " + hash(script) + "; style-src " + hash(style) +
		"; img-src data:; base-uri 'none'; form-action 'none'"
	if got := one(`<meta http-equiv="Content-Security-Policy" content="([^"]*)">`); got != want {
		t.Fatalf("the page's policy is stale; set it to:\n%s", want)
	}
	if !strings.Contains(page, `<meta name="referrer" content="no-referrer">`) {
		t.Fatal("the page does not withhold the referrer")
	}
	// Nothing loads: no src at all, and no href but anchors a person presses
	// and the data: icon that stops the browser asking for /favicon.ico. A url(#id)
	// is the mark's own gradient, inside the page.
	if strings.Contains(page, " src=") || strings.Contains(page, "<iframe") || strings.Contains(page, "@import") || regexp.MustCompile(`[^0-9a-z]url\([^#]`).MatchString(page) {
		t.Fatal("the page loads something")
	}
	for _, m := range regexp.MustCompile(`<link [^>]*>`).FindAllString(page, -1) {
		if m != `<link rel="icon" href="data:,">` {
			t.Fatalf("the page links %s", m)
		}
	}
}
