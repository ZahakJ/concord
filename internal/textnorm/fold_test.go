package textnorm

import (
	"strings"
	"testing"
)

func TestFoldArabicVariants(t *testing.T) {
	for _, c := range []struct{ a, b string }{
		{"أحمد", "احمد"},
		{"إسلام", "اسلام"},
		{"آمال", "امال"},
		{"ٱلله", "الله"},
		{"مستشفى", "مستشفي"},
		{"مدرسة", "مدرسه"},
		{"مُحَمَّدٌ", "محمد"},
		{"كتـــاب", "كتاب"},
		{"Hello WORLD", "hello world"},
	} {
		if got := Fold(c.a); got != Fold(c.b) {
			t.Errorf("Fold(%q) = %q, Fold(%q) = %q; want equal", c.a, got, c.b, Fold(c.b))
		}
	}
}

func TestNeedleMatchesAcrossSpellings(t *testing.T) {
	msg := "ذهبنا إلى المدرسة مع أحمد يوم الأربعاء، وقرأنا القُرْآن"
	for _, q := range []string{"الى المدرسه", "احمد", "أحمد", "الاربعاء", "القران", "مدرسة"} {
		if !NewNeedle(q).Contains(msg) {
			t.Errorf("%q not found in %q", q, msg)
		}
	}
	if NewNeedle("سيارة").Contains(msg) {
		t.Error("a word that is not there matched")
	}
	if !NewNeedle("CONCORD").Contains("I use Concord daily") {
		t.Error("Latin case folding broke")
	}
	if !NewNeedle("").Contains("anything") {
		t.Error("an empty needle must match")
	}
}

var benchMsg = strings.Repeat("ذهبنا إلى المدرسة مع أحمد يوم الأربعاء and then we went home ", 4)

func BenchmarkContainsArabicNeedle(b *testing.B) {
	n := NewNeedle("احمد")
	for i := 0; i < b.N; i++ {
		n.Contains(benchMsg)
	}
}

func BenchmarkContainsLatinNeedle(b *testing.B) {
	n := NewNeedle("home")
	for i := 0; i < b.N; i++ {
		n.Contains(benchMsg)
	}
}

func BenchmarkLowerOnly(b *testing.B) {
	for i := 0; i < b.N; i++ {
		strings.Contains(strings.ToLower(benchMsg), "احمد")
	}
}
