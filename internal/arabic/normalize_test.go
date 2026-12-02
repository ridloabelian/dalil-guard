package arabic

import (
	"strings"
	"testing"
)

func TestNormalizeDigits(t *testing.T) {
	in := "سورة رقم ٢:٢٧٥ — ١٤٤٧ / ۰۱۲۳"
	want := "سورة رقم 2:275 — 1447 / 0123"
	if got := NormalizeDigits(in); got != want {
		t.Fatalf("NormalizeDigits(%q) = %q, want %q", in, got, want)
	}
}

func TestNormalizeArabicText(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"كِتَابٌ جَدِيدٌ، مَدْرَسَةٌ!", "كتاب جديد مدرسه"},
		{"أَحْمَدُ وَإِبْرَاهِيمُ وَآدَمُ وَٱسْمٌ", "احمد وابراهيم وادم واسم"},
		{"مُوسَىٰ وَعِيسَى — عَلَىْهِمَا السَّلَامُ؛", "موسي وعيسي عليهما السلام"},
		{"مَـٰلِكِ", "ملك"},
		{"الْقَــلَمُ", "القلم"},
	}
	for _, tc := range cases {
		if got := Normalize(tc.in); got != tc.want {
			t.Errorf("Normalize(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestUthmaniFallbackNorm(t *testing.T) {
	got := UthmaniFallbackNorm("مَـٰلِكِ")
	if got != "مالك" {
		t.Errorf("UthmaniFallbackNorm = %q, want %q", got, "مالك")
	}
}

func TestCompareHarakat(t *testing.T) {
	canonical := "كِتَابٌ مَكْتُوبٌ"
	// Same harakat -> no mismatch.
	if m := CompareHarakat(canonical, canonical); len(m) != 0 {
		t.Errorf("expected 0 mismatches for identical string, got %+v", m)
	}
	// Unvowelled input -> no false positive.
	if m := CompareHarakat("كتاب مكتوب", canonical); len(m) != 0 {
		t.Errorf("expected 0 mismatches for unvowelled input, got %+v", m)
	}
	// Mutated kasratan instead of dammatan -> mismatch caught.
	mutated := "كِتَابٍ مَكْتُوبٌ"
	m := CompareHarakat(mutated, canonical)
	if len(m) != 1 {
		t.Fatalf("expected 1 harakat mismatch, got %+v", m)
	}
	if m[0].ExpectedMark != "dammatan" || m[0].ActualMark != "kasratan" {
		t.Errorf("unexpected marks: %+v", m[0])
	}
}

func TestContainsWordSequenceAndWindowSimilarity(t *testing.T) {
	haystack := Normalize("كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ الْكَبِيرَةِ")
	if !ContainsWordSequence(haystack, "جديد في المكتبه") {
		t.Errorf("expected word sequence match")
	}
	if ContainsWordSequence(haystack, "جديد في المكتب") {
		t.Errorf("expected word-boundary mismatch on partial word")
	}
	sim, win := BestWindowSimilarity("جديد علي المكتبه", haystack)
	if sim < 0.7 || !strings.Contains(win, "جديد") {
		t.Errorf("unexpected BestWindowSimilarity: sim=%f win=%q", sim, win)
	}
}

func TestWordDiff(t *testing.T) {
	diff := WordDiff("كتاب قديم في المكتبه", "كتاب جديد في المكتبه")
	if !strings.Contains(diff, "قديم") || !strings.Contains(diff, "جديد") {
		t.Errorf("unexpected diff: %q", diff)
	}
}

func BenchmarkNormalize(b *testing.B) {
	sample := "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ الْكَبِيرَةِ، يَقْرَأُ فِيهِ الطُّلَّابُ عُلُومَ الشَّرِيعَةِ وَاللُّغَةِ الْعَرَبِيَّةِ"
	for i := 0; i < b.N; i++ {
		_ = Normalize(sample)
	}
}
