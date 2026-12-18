package app

import "testing"

// At the consent a new account takes the persona's name and portrait; one
// that already has a name keeps its profile.
func TestPinvConsentAdoptsPersonaOnANewAccount(t *testing.T) {
	c := newPinvCast(t)
	fresh := chronicleTestService(t, c.carol, c.owner)
	avatar := "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	fresh.adoptPersona(personalBlock{Name: "grace", Avatar: avatar})
	if p := fresh.selfProfileFields(); p.Name != "grace" || p.Avatar != avatar {
		t.Fatalf("a new account after consent: name %q avatar %d bytes", p.Name, len(p.Avatar))
	}
	named := chronicleTestService(t, c.dave, c.owner)
	if err := named.SetProfile(Profile{Name: "Dave"}); err != nil {
		t.Fatal(err)
	}
	named.adoptPersona(personalBlock{Name: "grace", Avatar: avatar})
	if p := named.selfProfileFields(); p.Name != "Dave" || p.Avatar != "" {
		t.Fatalf("an account with a profile was changed: %+v", p)
	}
}
