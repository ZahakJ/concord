package app

import (
	"regexp"
	"testing"
)

func TestLowerHexMatchesItsRegexp(t *testing.T) {
	re := regexp.MustCompile(`^[0-9a-f]{4}$`)
	for _, s := range []string{"", "0123", "abcf", "abcg", "ABCD", "012", "01234", "01 3", "0a9f\n", "é12"} {
		if got, want := lowerHex(4).MatchString(s), re.MatchString(s); got != want {
			t.Errorf("%q: %v, the regexp says %v", s, got, want)
		}
	}
}
