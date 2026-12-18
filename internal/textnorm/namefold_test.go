package textnorm

import "testing"

func TestNameFoldCollides(t *testing.T) {
	for _, c := range []struct{ a, b string }{
		{"Malik", "malik"},
		{"Malik", "MALIK"},
		{"Malik", "MaIik"},                             // capital I for l
		{"Malik", "Ma1ik"},                             // digit one
		{"Malik", "Маlik"},                             // Cyrillic М and а
		{"Malik", "Ｍａｌｉｋ"},                             // full width
		{"Malik", "Ma​lik"},                            // zero-width space
		{"Malik", "Ma‍lik‌"},                           // joiners
		{"Malik", "‮Malik‬"},                           // override and pop
		{"Malik", "⁧Malik⁩"},                           // isolate
		{"Malik", "‏Malik‎"},                           // direction marks
		{"Malik", "  Malik  "},                         // spaces at the ends
		{"Malik", "Málik"},                             // a mark
		{"Bob", "B0b"},                                 // zero for o
		{"Layla H.", "Layla  H."},                      // a run of spaces
		{"أحمد", "احمد"},                               // alef with hamza
		{"مدرسة", "مدرسه"},                             // ta marbuta
		{"كريم", "کریم"},                               // Persian kaf and yeh
		{"علي", "علـــي"},                              // tatweel
		{"Malikovnikov's Rule", "Malikovnikov’s Rule"}, // apostrophes
		{"Malik", "Ma\u200alik"},                       // hair space
		{"Malik", "Ma\u2009lik"},                       // thin space
		{"Malik", "Ma\u202flik"},                       // narrow no-break space
		{"Malik", "Ma\u2028lik"},                       // line separator
		{"Malik", "Ma\U0001D159lik"},                   // an invisible musical symbol
		{"Malik", "Malik."},                            // trailing punctuation
		{"Malik", "...Malik!"},                         // at both ends
		{"Strauss", "Strauß"},                          // sharp s
		{"Layla H", "LaylaH"},                          // spaces are nothing
	} {
		if NameFold(c.a) != NameFold(c.b) {
			t.Errorf("NameFold(%q) = %q, NameFold(%q) = %q; want equal", c.a, NameFold(c.a), c.b, NameFold(c.b))
		}
	}
}

func TestNameFoldKeepsApart(t *testing.T) {
	for _, c := range []struct{ a, b string }{
		{"Malik", "Malika"},
		{"Sam", "Sami"},
		{"Omar", "Omer"},
		{"Layla", "Leila"},
		{"محمد", "أحمد"},
		{"Malik", ""},
		{"Neil", "Nell"}, // no blanket i and l
		{"Kai", "Kal"},
		{"NEIL", "Nell"}, // a capital I among capitals is an i
		{"สมชาย", "สมชาย\u0e34"}, // a Thai vowel mark is a letter
		{"कमल", "कमला"},
		{"कमल", "\u0915\u093f\u092e\u0932"}, // Devanagari vowel sign kept
		{"かき", "がき"},                        // the voiced mark is a letter
	} {
		if NameFold(c.a) == NameFold(c.b) {
			t.Errorf("NameFold(%q) == NameFold(%q) = %q; want different", c.a, c.b, NameFold(c.a))
		}
	}
}

func TestNameFoldEmptyAndInvisible(t *testing.T) {
	for _, s := range []string{"", " ", "​​", "‮"} {
		if got := NameFold(s); got != "" {
			t.Errorf("NameFold(%q) = %q, want empty", s, got)
		}
	}
}

func BenchmarkNameFoldASCII(b *testing.B) {
	for i := 0; i < b.N; i++ {
		NameFold("Malikovnikov's Rule")
	}
}

func BenchmarkNameFoldArabic(b *testing.B) {
	for i := 0; i < b.N; i++ {
		NameFold("أبو الفلسفة")
	}
}

func BenchmarkNameFoldSpoof(b *testing.B) {
	for i := 0; i < b.N; i++ {
		NameFold("‮Маlik​ Ｒｕｌｅ")
	}
}
