package bridge

// Shutting a contact out and letting them back (docs/SOCIAL.md §10, slice
// 6): the screen's calls. As every Social call, none is open to bots or
// passes the App Lock gate.

import appsvc "github.com/ZahakJ/concord/internal/app"

// CodeSocialUnheard is a post held back: this device may not have heard of
// a shut-out made on another. The page asks, and posts again only on a yes.
const CodeSocialUnheard = "social-unheard"

// SocialShutOut shuts a contact out. It returns once the act is saved; where
// it has got to is SocialShut.
func (b *Bridge) SocialShutOut(id string) error {
	c, err := b.social()
	if err != nil {
		return err
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	return socialError(c.PageShutOut(ctx, id))
}

// SocialLetBack lets a shut-out contact read again.
func (b *Bridge) SocialLetBack(id string) error {
	c, err := b.social()
	if err != nil {
		return err
	}
	ctx, cancel := b.socialContext()
	defer cancel()
	return socialError(c.PageLetBack(ctx, id))
}

// SocialKeepAsItIs answers the warning that another device undid an act
// made here, by letting it stand.
func (b *Bridge) SocialKeepAsItIs(id string) error {
	c, err := b.social()
	if err != nil {
		return err
	}
	return socialError(c.PageKeepAsItIs(id))
}

// SocialShut is who is shut out, and what of that is not settled yet.
func (b *Bridge) SocialShut() ([]appsvc.PageShutPerson, error) {
	c, err := b.social()
	if err != nil {
		return nil, err
	}
	out, err := c.PageShutStatus()
	return out, socialError(err)
}
