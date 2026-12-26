package pages

// SocialEnv is the switch for Social: every part of it (the store role
// today, the page screens later) stays off unless this is "1". It is off by
// default and stays off in a public release until the token has had its
// review (SOCIAL.md §9 item 2).
const SocialEnv = "CONCORD_SOCIAL"

// SocialRelayEnv names relays that only Social uses, as rendezvous addresses
// parted by commas. The rendezvous list is used for much else and is written
// into invites, contact links and the codes that link a device, so a relay
// that is private to this machine does not belong on it.
const SocialRelayEnv = "CONCORD_SOCIAL_RELAY"

// SocialEnabled reports whether Social is switched on in this environment.
func SocialEnabled(getenv func(string) string) bool { return getenv(SocialEnv) == "1" }
