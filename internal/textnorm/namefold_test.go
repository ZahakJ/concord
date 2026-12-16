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
