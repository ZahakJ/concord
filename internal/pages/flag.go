package pages

// SocialEnv is the switch for Social: every part of it (the store role
// today, the page screens later) stays off unless this is "1". It is off by
// default and stays off in a public release until the token has had its
// review (SOCIAL.md §9 item 2).
const SocialEnv = "CONCORD_SOCIAL"

// SocialEnabled reports whether Social is switched on in this environment.
func SocialEnabled(getenv func(string) string) bool { return getenv(SocialEnv) == "1" }
