package textnorm

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

// NameFold is the fold two names are compared under when the question is
// whether a reader could take one for the other (docs/MIGRATION-DISCORD.md
// 2.16, DISCORD-BRIDGE 8.4). It is not a search fold and not a display form:
// its output is only ever compared for equality.
//
//   - format characters (zero-width spaces and joiners, the direction marks,
//     embeddings, overrides and isolates, the soft hyphen) and the blank
//     "letters" that look like nothing are dropped;
//   - NFKC, so full-width, circled, superscript and ligature forms read as
//     the letters they show;
//   - case, and the combining marks, are dropped;
//   - every character is replaced by its prototype in Unicode's confusables
//     table (the UTS 39 skeleton), before and again after lowercasing: a
//     capital Cyrillic М is an M only before, and an m is an "rn" only
//     after. So a capital I and a lowercase l, a Cyrillic а and a Latin a, a
//     zero and an o end the same;
//   - i and l are one letter: the table makes I and l one, and lowercasing
//     would otherwise part them again;
//   - the Arabic letters writers vary without changing a name (alef forms,
//     alef maqsura, ta marbuta, the Persian kaf and yeh) and the tatweel;
//   - runs of space are one space, and none at the ends.
//
// The cost is a few hundred nanoseconds for a short name, paid once per name
// when a guild's map is built, never per row drawn.
func NameFold(s string) string {
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if blankRune(r) {
			return -1
		}
		return r
	}, s)
	s = norm.NFKC.String(s)
	s = skeleton(strings.ToLower(skeleton(s)))
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case blankRune(r) || unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r):
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(nameRune(r))
	}
	return b.String()
}

// blankRune: a character that occupies no visible space on its own.
func blankRune(r rune) bool {
	switch r {
	case 'ᅟ', 'ᅠ', 'ㅤ', 'ﾠ', '⠀', 'ـ':
		return true
	}
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) ||
		(r < 0x20 || (r >= 0x7f && r < 0xa0))
}

// nameRune is the last per-letter step: i and l as one, and the Arabic
// letters of fold.
func nameRune(r rune) rune {
	switch r {
	case 'i':
		return 'l'
	case 'ک':
		return 'ك'
	case 'ی', 'ى':
		return 'ي'
	}
	return fold(r)
}

// skeleton is UTS 39's: decomposed, each character replaced by its
// prototype, decomposed again; combining marks go with the decomposition.
func skeleton(s string) string {
	s = norm.NFD.String(s)
	var b strings.Builder
	changed := false
	for i, r := range s {
		d, ok := "", false
		switch {
		case r < utf8.RuneSelf:
			d = asciiProto[r]
			ok = d != ""
		case unicode.Is(unicode.Mn, r):
			ok = true
		default:
			d, ok = confusable(r)
		}
		if !ok {
			if changed {
				b.WriteRune(r)
			}
			continue
		}
		if !changed {
			changed = true
			b.Grow(len(s) + 8)
			b.WriteString(s[:i])
		}
		b.WriteString(d)
	}
	if !changed {
		return s
	}
	return norm.NFD.String(b.String())
}

// asciiProto is the table's entry for each ASCII character, so a plain name
// is mapped without a search.
var asciiProto = func() (t [utf8.RuneSelf]string) {
	for r := rune(0); r < utf8.RuneSelf; r++ {
		t[r], _ = confusable(r)
	}
	return t
}()

func confusable(r rune) (string, bool) {
	i := sort.Search(len(confusableSrc), func(i int) bool { return confusableSrc[i] >= r })
	if i < len(confusableSrc) && confusableSrc[i] == r {
		return confusableDst[i], true
	}
	return "", false
}
