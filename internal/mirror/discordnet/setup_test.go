package discordnet

import (
	"context"
	"errors"
	"net/url"
	"testing"

	"github.com/ZahakJ/concord/internal/discord"
)

type fakeProber struct {
	meErr error
	flags int64
	gs    []discord.Guild
}

func (f fakeProber) Me(context.Context) (*discord.User, error) {
	if f.meErr != nil {
		return nil, f.meErr
	}
	return &discord.User{ID: "1100000000000000001", Username: "bridge", GlobalName: "Concord Bridge", Bot: true}, nil
}
func (f fakeProber) MyApplication(context.Context) (*discord.Application, error) {
	return &discord.Application{ID: "1100000000000000009", Flags: f.flags}, nil
}
func (f fakeProber) MyGuilds(context.Context) ([]discord.Guild, error) { return f.gs, nil }

func TestInviteLinkPermissionsExact(t *testing.T) {
	u, err := url.Parse(InviteURL("1100000000000000009"))
	if err != nil || u.Scheme != "https" || u.Host != "discord.com" || u.Path != "/oauth2/authorize" {
		t.Fatalf("invite link %v (%v)", u, err)
	}
	q := u.Query()
	if q.Get("permissions") != "66560" || InvitePermissions != 66560 || q.Get("scope") != "bot" || q.Get("client_id") != "1100000000000000009" || len(q) != 3 {
		t.Fatalf("invite asks for %v; want View Channels and Read Message History only", q)
	}
	if InviteURL("1100&permissions=8") != "" {
		t.Fatal("an application id that is not an id went into the link")
	}
}

func TestProbeTellsIntentAndServers(t *testing.T) {
	p, err := probe(context.Background(), fakeProber{flags: 1 << 18, gs: []discord.Guild{{ID: "1300000000000000001", Name: "Benzene"}}})
	if err != nil {
		t.Fatal(err)
	}
	if p.Name != "Concord Bridge" || !p.Content || len(p.Servers) != 1 || p.Invite != InviteURL("1100000000000000009") {
		t.Fatalf("%+v", p)
	}
	p, _ = probe(context.Background(), fakeProber{})
	if p.Content || p.Servers == nil {
		t.Fatalf("intent off, no servers: %+v", p)
	}
}

func TestSetupBadToken(t *testing.T) {
	_, err := probe(context.Background(), fakeProber{meErr: discord.ErrUnauthorized})
	if SetupProblem(err, "") != "token-invalid" {
		t.Fatalf("a refused token: %v", err)
	}
	_, err = probe(context.Background(), fakeProber{meErr: discord.ErrUserToken})
	if SetupProblem(err, "") != "token-user" {
		t.Fatalf("a personal account: %v", err)
	}
	for pasted, want := range map[string]string{
		"1100000000000000009":              "token-app-id",
		"abcdefghijklmnopqrstuvwxyz012345": "token-secret",
		"hello":                            "token-shape",
	} {
		_, err := ParseToken(pasted)
		if got := SetupProblem(err, pasted); got != want {
			t.Errorf("%q: %s, want %s", pasted, got, want)
		}
	}
	if SetupProblem(errors.New("boom"), "") != "unexpected" {
		t.Fatal("an unknown error")
	}
}

func TestSetupWrongServer(t *testing.T) {
	tok, err := ParseToken("MTEwMDAwMDAwMDAwMDAwMDAwMQ.GabcdE.abcdefghijklmnopqrstuvwxyz0123456789ABCD")
	if err != nil {
		t.Fatal(err)
	}
	p := Probe{Servers: []Server{{ID: "1300000000000000001", Name: "Benzene"}}}
	// Refused before anything is asked of Discord: this test has no network.
	_, err = ServerRooms(context.Background(), tok, p, "1300000000000000002")
	if !errors.Is(err, ErrNotInServer) || SetupProblem(err, "") != "not-in-server" {
		t.Fatalf("a server the bot is not in: %v", err)
	}
}
