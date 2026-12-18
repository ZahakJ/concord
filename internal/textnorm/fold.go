// Package textnorm folds text for search, so a query finds a word however it
// was spelled in the ways Arabic writers vary without changing the word.
//
// Fold lowercases, then for Arabic:
//   - drops the tashkeel (harakat, tanwin, shadda, sukun, the superscript and
//     Quranic marks) and the tatweel, which are optional and rarely typed;
//   - reads every alef form (أ إ آ ٱ) as the bare alef ا;
//   - reads alef maqsura ى as ya ي;
//   - reads ta marbuta ة as ha ه.
//
// Search here is decrypt-and-scan (store.SearchMessages explains why there is
// no index), so folding both the query and each message at match time needs no
// migration and nothing stored changes.
package textnorm

import (
	"strings"
	"unicode/utf8"
)

// HasArabic reports whether s holds a character from the Arabic block.
func HasArabic(s string) bool {
	for i := 0; i < len(s); i++ {
		// Every rune in U+0600–U+06FF is encoded with a lead byte 0xD8–0xDB.
		if c := s[i]; c >= 0xD8 && c <= 0xDB {
			r, _ := utf8.DecodeRuneInString(s[i:])
			if r >= 0x0600 && r <= 0x06FF {
				return true
			}
		}
	}
	return false
}

func dropped(r rune) bool {
	switch {
	case r >= 0x064B && r <= 0x065F: // harakat, tanwin, shadda, sukun, and the rest
		return true
	case r == 0x0670: // superscript alef
		return true
	case r == 0x0640: // tatweel
		return true
	case r >= 0x06D6 && r <= 0x06ED: // Quranic annotation marks
		return true
	}
	return false
}

func fold(r rune) rune {
	switch r {
	case 'أ', 'إ', 'آ', 'ٱ':
		return 'ا'
	case 'ى':
		return 'ي'
	case 'ة':
		return 'ه'
	}
	return r
}

// Fold returns s lowercased and, where it holds Arabic, with the variations
// above folded away. Text with no Arabic is only lowercased.
func Fold(s string) string {
	low := strings.ToLower(s)
	if !HasArabic(low) {
		return low
	}
	var b strings.Builder
	b.Grow(len(low))
	for _, r := range low {
		if dropped(r) {
			continue
		}
		b.WriteRune(fold(r))
	}
	return b.String()
}

// Needle prepares a query for Contains.
type Needle struct {
	q      string // folded
	arabic bool
}

// NewNeedle folds q once for many Contains calls.
func NewNeedle(q string) Needle {
	f := Fold(q)
	return Needle{q: f, arabic: HasArabic(f)}
}

// Empty reports whether the needle matches everything.
func (n Needle) Empty() bool { return n.q == "" }

// Contains reports whether s holds the needle, folding s the same way. A
// needle with no Arabic in it cannot be affected by Arabic folding, so s is
// then only lowercased, as before this package existed.
func (n Needle) Contains(s string) bool {
	if n.q == "" {
		return true
	}
	if !n.arabic {
		return strings.Contains(strings.ToLower(s), n.q)
	}
	return strings.Contains(Fold(s), n.q)
}
