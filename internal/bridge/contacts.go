package bridge

import appsvc "github.com/ZahakJ/concord/internal/app"

// Contact links (docs/CONTACT-LINKS.md): thin calls over the core.

func (b *Bridge) ContactLinks() ([]appsvc.ContactLinkView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ContactLinks(), nil
}

func (b *Bridge) MintContactLink(once bool, label string) (appsvc.ContactLinkView, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ContactLinkView{}, err
	}
	return svc.MintContactLink(once, label)
}

func (b *Bridge) RevokeContactLink(id string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RevokeContactLink(id)
}

func (b *Bridge) RenameContactLink(id, label string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.RenameContactLink(id, label)
}

func (b *Bridge) ContactRequests() ([]appsvc.ContactRequestView, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ContactRequests(), nil
}

func (b *Bridge) AcceptContactRequest(nonce string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.AcceptContactRequest(nonce)
}

func (b *Bridge) DeclineContactRequest(nonce string, block bool) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.DeclineContactRequest(nonce, block)
}

func (b *Bridge) PreviewContactLink(text string) (appsvc.ContactPreview, error) {
	svc, err := b.service()
	if err != nil {
		return appsvc.ContactPreview{}, err
	}
	return svc.PreviewContactLink(text)
}

func (b *Bridge) SendContactRequest(text, note string) (bool, error) {
	svc, err := b.service()
	if err != nil {
		return false, err
	}
	return svc.SendContactRequest(text, note)
}

func (b *Bridge) ContactAliases() (map[string]string, error) {
	svc, err := b.service()
	if err != nil {
		return nil, err
	}
	return svc.ContactAliases(), nil
}

func (b *Bridge) SetContactAlias(fingerprint, alias string) error {
	svc, err := b.service()
	if err != nil {
		return err
	}
	return svc.SetContactAlias(fingerprint, alias)
}
