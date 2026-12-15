package app

import "testing"

// Review 37, B3. A game cover arrives in a peer's profile and loads for every
// viewer, so only the two image shapes Concord itself stores are admitted:
// the library art games.go builds and the capsule the store search returns.
// Any other path on a Steam host, the storefront above all, is refused.
func TestGameCoverAdmitsOnlyTheImagesConcordStores(t *testing.T) {
	for _, u := range []string{
		"https://cdn.cloudflare.steamstatic.com/steam/apps/620/library_600x900.jpg",
		"https://cdn.akamai.steamstatic.com/steam/apps/400/library_600x900.jpg",
		"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/400/capsule_231x87.jpg?t=1745368554",
		"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/620/bd23943dcd0280aa2cdc066e2f86d2185cfd4cce/capsule_231x87.jpg?t=1790187113",
		"https://cdn.akamai.steamstatic.com/steam/apps/620/capsule_231x87.jpg?t=1745363004",
	} {
		if !validGameCover(u) {
			t.Errorf("refused a cover Concord stores: %s", u)
		}
	}
	for _, u := range []string{
		"https://store.steampowered.com/app/620/",
		"https://store.steampowered.com/search/?term=tracker-1234",
		"https://store.steampowered.com/steam/apps/620/library_600x900.jpg",
		"https://cdn.cloudflare.steamstatic.com/steam/apps/620/library_600x900.jpg?u=viewer-1234",
		"https://cdn.cloudflare.steamstatic.com/steam/apps/620/../../anything",
		"https://cdn.cloudflare.steamstatic.com/steam/apps/620/library_600x900.png",
		"https://cdn.cloudflare.steamstatic.com/steam/apps/abc/library_600x900.jpg",
		"https://cdn.cloudflare.steamstatic.com/public/images/whatever.jpg",
		"https://cdn.cloudflare.steamstatic.com/steam/apps/620/library_600x900.jpg#x",
		"https://cdn.cloudflare.steamstatic.com.evil.example/steam/apps/620/library_600x900.jpg",
		"http://cdn.cloudflare.steamstatic.com/steam/apps/620/library_600x900.jpg",
		"https://shared.akamai.steamstatic.com/store_item_assets/steam/apps/620/XYZ/capsule_231x87.jpg",
		"",
	} {
		if validGameCover(u) {
			t.Errorf("admitted %s", u)
		}
	}
}
