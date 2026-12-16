package textnorm

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/cases"
	"golang.org/x/text/unicode/norm"
)

// NameFold is the fold two names are compared under when the question is
// whether a reader could take one for the other (docs/MIGRATION-DISCORD.md
// 2.16, DISCORD-BRIDGE 8.4). It is not a search fold and not a display form:
// its output is only ever compared for equality, so it may drop anything a
// reader cannot see or would not notice.
//
//   - characters that show nothing are dropped: format characters (zero-width
//     spaces and joiners, the direction marks, embeddings, overrides and
//     isolates, the soft hyphen, tags), default-ignorable ones, variation
//     selectors, the blank "letters" and invisible symbols, and every kind of
//     space, thin, hair and narrow no-break spaces and line separators
//     included;
//   - NFKC, so full-width, circled, superscript and ligature forms read as
//     the letters they show;
//   - a capital I after a lowercase letter is an l (MaIik); anywhere else it
//     is the letter i, so NEIL is not Nell;
//   - every character is replaced by its prototype in Unicode's confusables
//     table (the UTS 39 skeleton), before and again after case folding: a
//     capital Cyrillic М is an M only before, and an m is an "rn" only
//     after. So a Cyrillic а and a Latin a, a zero and an o end the same;
//   - case is folded fully, so ß is ss;
//   - combining marks are dropped after Latin, Greek, Cyrillic, Arabic and
//     common bases, where they are accents a reader passes over, and kept
//     after the scripts whose marks are letters (Thai, Devanagari, kana);
//   - the Arabic letters writers vary without changing a name (alef forms,
//     alef maqsura, ta marbuta, the Persian kaf and yeh) and the tatweel;
//   - punctuation and symbols at either end (Malik.) are dropped.
//
// The cost is under a microsecond for a short name, paid once per name
// string, never per row drawn.
func NameFold(s string) string {
	if s == "" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if blankRune(r) || unicode.IsSpace(r) || unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp) {
			return -1
		}
		return r
	}, s)
	if s == "" {
		return ""
	}
	s = capitalIs(norm.NFKC.String(s))
	s = dropMarks(skeleton(s))
	s = dropMarks(skeleton(foldCase(s)))
	s = foldCase(s)
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if blankRune(r) || unicode.IsSpace(r) || unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp) {
			continue
		}
		b.WriteRune(nameRune(r))
	}
	return strings.TrimFunc(b.String(), func(r rune) bool { return unicode.IsPunct(r) || unicode.IsSymbol(r) })
}

var caser = cases.Fold()

// foldCase is full case folding (ß is ss). A cases.Caser keeps state, so
// each call takes a fresh copy of the folder.
func foldCase(s string) string {
	c := caser
	return c.String(s)
}

// capitalIs turns a capital I that follows a lowercase letter into an l,
// and every other capital I into the letter i it is, before the confusables
// table (which reads every I as an l) sees it.
func capitalIs(s string) string {
	if strings.IndexByte(s, 'I') < 0 {
		return s
	}
	rs := []rune(s)
	for i, r := range rs {
		if r != 'I' {
			continue
		}
		if i > 0 && unicode.IsLower(rs[i-1]) {
			rs[i] = 'l'
		} else {
			rs[i] = 'i'
		}
	}
	return string(rs)
}

// blankRune: a character that shows nothing on its own.
func blankRune(r rune) bool {
	switch r {
	case 'ᅟ', 'ᅠ', 'ㅤ', 'ﾠ', '⠀', 'ـ', '\u034f', '\u180e', '\u17b4', '\u17b5', '\U0001D159':
		return true
	}
	return unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Variation_Selector, r) ||
		unicode.Is(unicode.Other_Default_Ignorable_Code_Point, r) ||
		(r >= 0x1D173 && r <= 0x1D17A) || (r < 0x20 || (r >= 0x7f && r < 0xa0))
}

// markScripts are the scripts whose combining marks are accents a reader
// passes over; after any other base a mark is part of the letter.
var markScripts = []*unicode.RangeTable{unicode.Latin, unicode.Greek, unicode.Cyrillic, unicode.Arabic, unicode.Common}

// dropMarks drops the combining marks that follow a base of markScripts (or
// begin the string).
func dropMarks(s string) string {
	has := false
	for _, r := range s {
		if unicode.In(r, unicode.Mn, unicode.Me) {
			has = true
			break
		}
	}
	if !has {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	drop := true
	for _, r := range s {
		if unicode.In(r, unicode.Mn, unicode.Me) {
			if !drop {
				b.WriteRune(r)
			}
			continue
		}
		drop = unicode.In(r, markScripts...)
		b.WriteRune(r)
	}
	return b.String()
}

// nameRune is the last per-letter step: the Arabic letters of fold.
func nameRune(r rune) rune {
	switch r {
	case 'ک':
		return 'ك'
	case 'ی', 'ى':
		return 'ي'
	}
	return fold(r)
}

// skeleton is UTS 39's: decomposed, each character replaced by its
// prototype, decomposed again. Marks are left to dropMarks.
func skeleton(s string) string {
	s = norm.NFD.String(s)
	var b strings.Builder
	changed := false
	for i, r := range s {
		d, ok := "", false
		if r < utf8.RuneSelf {
			d = asciiProto[r]
			ok = d != ""
		} else {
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
