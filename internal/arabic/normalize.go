// Package arabic implements deterministic Arabic script normalization,
// harakat comparison, fuzzy edit distance, and word-level diffing.
package arabic

import (
	"fmt"
	"math"
	"strings"
	"unicode"
)

// HarakatMismatch describes a primary diacritic conflict on the same consonant
// between an input quotation and the canonical text.
type HarakatMismatch struct {
	WordIndex    int    `json:"word_index"`
	Position     int    `json:"position"`
	ExpectedWord string `json:"expected_word"`
	ActualWord   string `json:"actual_word"`
	ExpectedMark string `json:"expected_mark"`
	ActualMark   string `json:"actual_mark"`
}

// NormalizeDigits converts Eastern Arabic (٠-٩) and Extended Arabic-Indic (۰-۹)
// digits into ASCII 0-9.
func NormalizeDigits(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case r >= '\u0660' && r <= '\u0669':
			b.WriteRune('0' + (r - '\u0660'))
		case r >= '\u06F0' && r <= '\u06F9':
			b.WriteRune('0' + (r - '\u06F0'))
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// StripDiacritics removes Arabic tashkeel/harakat, superscript alif, honorifics,
// Quranic pause/waqf signs, and tatweel while preserving base letters.
func StripDiacritics(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if isStrippedMark(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// StripWaqf removes Quranic waqf/annotation marks (U+06D6..U+06ED) and invisible
// bidi format marks while normalizing whitespace, keeping primary tashkeel/harakat
// and base letters intact for exact comparison.
func StripWaqf(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if (r >= '\u06D6' && r <= '\u06ED') || isInvisibleBidi(r) {
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(r)
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

// Normalize produces canonical search/comparison text by normalizing digits,
// stripping diacritics/tatweel/waqf, folding Alif/Ta Marbutah/Alif Maqsurah,
// removing punctuation, and collapsing whitespace.
func Normalize(s string) string {
	s = NormalizeDigits(s)
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range s {
		if isStrippedMark(r) {
			continue
		}
		if isPunctOrSymbol(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		if unicode.IsSpace(r) {
			if !prevSpace {
				b.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		b.WriteRune(foldArabicLetter(r))
		prevSpace = false
	}
	return strings.TrimSpace(b.String())
}

// UthmaniFallbackNorm converts Uthmani tatweel+superscript-alif ("ـٰ") to standard
// alif ("ا") before applying Normalize. Used as an Imlaei search fallback when only
// Uthmani text is available (for example, offline --qul-dir ingestion).
func UthmaniFallbackNorm(s string) string {
	replaced := strings.ReplaceAll(s, "\u0640\u0670", "ا")
	return Normalize(replaced)
}

// HasHarakat reports whether s contains at least one primary Arabic harakat
// (U+064B..U+0652).
func HasHarakat(s string) bool {
	for _, r := range s {
		if isPrimaryHarakat(r) {
			return true
		}
	}
	return false
}

// CountHarakat returns the count of primary Arabic harakat marks (U+064B..U+0652) in s.
func CountHarakat(s string) int {
	n := 0
	for _, r := range s {
		if isPrimaryHarakat(r) {
			n++
		}
	}
	return n
}

// CompareHarakat aligns consonant skeletons of quote and canonical (after StripWaqf)
// and detects conflicting explicit harakat marks on matching consonants.
// Only positions where BOTH quote and canonical carry an explicit vowel mark are
// flagged so that partially vocalized inputs do not produce false positives.
func CompareHarakat(quote, canonical string) []HarakatMismatch {
	qWords := strings.Fields(StripWaqf(quote))
	cWords := strings.Fields(StripWaqf(canonical))
	if len(qWords) == 0 || len(cWords) == 0 {
		return nil
	}

	var mismatches []HarakatMismatch
	n := len(qWords)
	if len(cWords) < n {
		n = len(cWords)
	}
	for wi := 0; wi < n; wi++ {
		qCons := extractConsonantHarakat(qWords[wi])
		cCons := extractConsonantHarakat(cWords[wi])
		if len(qCons) != len(cCons) {
			// Skip alignment when Uthmani vs Imlaei silent alif counts differ in this word.
			continue
		}
		for ci := range qCons {
			if qCons[ci].base != cCons[ci].base {
				break
			}
			qm := qCons[ci].vowel
			cm := cCons[ci].vowel
			if qm != 0 && cm != 0 && qm != cm {
				mismatches = append(mismatches, HarakatMismatch{
					WordIndex:    wi,
					Position:     ci,
					ExpectedWord: cWords[wi],
					ActualWord:   qWords[wi],
					ExpectedMark: harakatName(cm),
					ActualMark:   harakatName(qm),
				})
			}
		}
	}
	return mismatches
}

type consonantMark struct {
	base  rune
	vowel rune
}

func extractConsonantHarakat(word string) []consonantMark {
	var out []consonantMark
	for _, r := range word {
		if isStrippedMark(r) {
			if isVowelDiacritic(r) && len(out) > 0 && out[len(out)-1].vowel == 0 {
				out[len(out)-1].vowel = r
			}
			continue
		}
		if isPunctOrSymbol(r) {
			continue
		}
		out = append(out, consonantMark{base: foldArabicLetter(r)})
	}
	return out
}

func isVowelDiacritic(r rune) bool {
	switch r {
	case '\u064B', '\u064C', '\u064D', '\u064E', '\u064F', '\u0650', '\u0652':
		return true
	default:
		return false
	}
}

func harakatName(r rune) string {
	switch r {
	case '\u064B':
		return "fathatan"
	case '\u064C':
		return "dammatan"
	case '\u064D':
		return "kasratan"
	case '\u064E':
		return "fatha"
	case '\u064F':
		return "damma"
	case '\u0650':
		return "kasra"
	case '\u0652':
		return "sukun"
	default:
		return fmt.Sprintf("U+%04X", r)
	}
}

// Tokens splits a normalized string into whitespace-delimited tokens.
func Tokens(norm string) []string {
	return strings.Fields(norm)
}

// ArabicLetterCount counts Arabic script letters (U+0621..U+064A, U+0671) in s.
func ArabicLetterCount(s string) int {
	n := 0
	for _, r := range s {
		if (r >= '\u0621' && r <= '\u064A') || r == '\u0671' {
			n++
		}
	}
	return n
}

// LevenshteinRunes computes the exact Unicode rune Levenshtein edit distance between a and b.
func LevenshteinRunes(a, b string) int {
	ra := []rune(a)
	rb := []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	if len(ra) < len(rb) {
		ra, rb = rb, ra
	}
	prev := make([]int, len(rb)+1)
	curr := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		curr[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			ins := curr[j-1] + 1
			del := prev[j] + 1
			sub := prev[j-1] + cost
			m := ins
			if del < m {
				m = del
			}
			if sub < m {
				m = sub
			}
			curr[j] = m
		}
		prev, curr = curr, prev
	}
	return prev[len(rb)]
}

// Similarity returns a normalized similarity ratio in [0.0, 1.0] based on LevenshteinRunes.
func Similarity(a, b string) float64 {
	ra := []rune(a)
	rb := []rune(b)
	maxLen := len(ra)
	if len(rb) > maxLen {
		maxLen = len(rb)
	}
	if maxLen == 0 {
		return 1.0
	}
	dist := LevenshteinRunes(a, b)
	score := 1.0 - float64(dist)/float64(maxLen)
	if math.IsNaN(score) || math.IsInf(score, 0) || score < 0 {
		return 0
	}
	if score > 1 {
		return 1
	}
	return score
}

// ContainsWordSequence checks whether needleNorm appears in haystackNorm aligned on
// word boundaries so partial-word prefixes/suffixes do not falsely match.
func ContainsWordSequence(haystackNorm, needleNorm string) bool {
	if needleNorm == "" || haystackNorm == "" {
		return false
	}
	hWords := strings.Fields(haystackNorm)
	nWords := strings.Fields(needleNorm)
	if len(nWords) == 0 || len(nWords) > len(hWords) {
		return false
	}
	for i := 0; i <= len(hWords)-len(nWords); i++ {
		match := true
		for j := 0; j < len(nWords); j++ {
			if hWords[i+j] != nWords[j] {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// BestWindowSimilarity slides a token window over haystackNorm and returns the highest
// rune-level similarity score against needleNorm together with the best matching window.
func BestWindowSimilarity(needleNorm, haystackNorm string) (float64, string) {
	nWords := strings.Fields(needleNorm)
	hWords := strings.Fields(haystackNorm)
	if len(nWords) == 0 || len(hWords) == 0 {
		return 0, ""
	}
	if len(nWords) >= len(hWords) {
		return Similarity(needleNorm, haystackNorm), haystackNorm
	}

	bestSim := -1.0
	bestWin := ""
	minW := len(nWords) - 1
	if minW < 1 {
		minW = 1
	}
	maxW := len(nWords) + 1
	if maxW > len(hWords) {
		maxW = len(hWords)
	}

	for wLen := minW; wLen <= maxW; wLen++ {
		for start := 0; start <= len(hWords)-wLen; start++ {
			cand := strings.Join(hWords[start:start+wLen], " ")
			sim := Similarity(needleNorm, cand)
			if sim > bestSim {
				bestSim = sim
				bestWin = cand
			}
		}
	}
	if bestSim < 0 {
		return 0, ""
	}
	return bestSim, bestWin
}

// WordDiff returns a concise human-readable word diff between actualNorm and expectedNorm.
func WordDiff(actualNorm, expectedNorm string) string {
	aWords := strings.Fields(actualNorm)
	eWords := strings.Fields(expectedNorm)
	if len(aWords) == 0 && len(eWords) == 0 {
		return ""
	}
	if actualNorm == expectedNorm {
		return ""
	}

	// Find first differing prefix & suffix for compact deterministic summary.
	prefix := 0
	for prefix < len(aWords) && prefix < len(eWords) && aWords[prefix] == eWords[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(aWords)-prefix && suffix < len(eWords)-prefix &&
		aWords[len(aWords)-1-suffix] == eWords[len(eWords)-1-suffix] {
		suffix++
	}

	actualDiff := strings.Join(aWords[prefix:len(aWords)-suffix], " ")
	expectedDiff := strings.Join(eWords[prefix:len(eWords)-suffix], " ")
	if actualDiff == "" && expectedDiff == "" {
		return ""
	}
	if actualDiff == "" {
		return fmt.Sprintf("missing words: %q", expectedDiff)
	}
	if expectedDiff == "" {
		return fmt.Sprintf("extra words: %q", actualDiff)
	}
	return fmt.Sprintf("got %q, expected %q", actualDiff, expectedDiff)
}

func foldArabicLetter(r rune) rune {
	switch r {
	case 'أ', 'إ', 'آ', 'ٱ':
		return 'ا'
	case 'ة':
		return 'ه'
	case 'ى':
		return 'ي'
	case 'ؤ':
		return 'و'
	case 'ئ':
		return 'ي'
	default:
		return r
	}
}

func isPrimaryHarakat(r rune) bool {
	return r >= '\u064B' && r <= '\u0652'
}

func isStrippedMark(r rune) bool {
	switch {
	case r == '\u0640': // Tatweel
		return true
	case r >= '\u064B' && r <= '\u065F': // Tashkeel & hamza marks
		return true
	case r == '\u0670': // Superscript alif
		return true
	case r >= '\u0610' && r <= '\u061A': // Arabic honorific marks
		return true
	case r >= '\u06D6' && r <= '\u06ED': // Quranic annotation & waqf marks
		return true
	case isInvisibleBidi(r):
		return true
	default:
		return false
	}
}

func isInvisibleBidi(r rune) bool {
	switch {
	case r >= '\u200B' && r <= '\u200F':
		return true
	case r >= '\u202A' && r <= '\u202E':
		return true
	case r >= '\u2066' && r <= '\u2069':
		return true
	case r == '\uFEFF':
		return true
	default:
		return false
	}
}

func isPunctOrSymbol(r rune) bool {
	switch r {
	case '،', '؛', '؟', '«', '»', '﴿', '﴾', '"', '\'', '“', '”', '‘', '’',
		'(', ')', '[', ']', '{', '}', '.', ',', ':', ';', '!', '?',
		'-', '—', '–', '_', '/', '\\', '*', '`', '•':
		return true
	default:
		return unicode.IsPunct(r) || unicode.IsSymbol(r)
	}
}
