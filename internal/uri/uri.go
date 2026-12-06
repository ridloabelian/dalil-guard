// Package uri defines parsing, normalization, and formatting for canonical dalil-guard URIs.
//
// Supported canonical schemes:
//   - quran:<surah>:<ayah>
//   - hadith:<collection>:<number>
//   - shamela:<book_id>:<vol>:<page>
//   - fatwa:<authority>:<id>
package uri

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// Kind identifies the category of an Islamic citation URI.
type Kind string

const (
	KindQuran   Kind = "quran"
	KindHadith  Kind = "hadith"
	KindShamela Kind = "shamela"
	KindFatwa   Kind = "fatwa"
)

// CanonicalURI represents a parsed, validated canonical citation identifier.
type CanonicalURI struct {
	Kind       Kind   `json:"kind"`
	Raw        string `json:"raw"`
	Surah      int    `json:"surah,omitempty"`
	Ayah       int    `json:"ayah,omitempty"`
	AyahEnd    int    `json:"ayah_end,omitempty"`
	Collection string `json:"collection,omitempty"`
	Number     string `json:"number,omitempty"`
	BookID     string `json:"book_id,omitempty"`
	Vol        int    `json:"vol,omitempty"`
	Page       int    `json:"page,omitempty"`
	Authority  string `json:"authority,omitempty"`
	ID         string `json:"id,omitempty"`
}

var (
	hadithNumberRe = regexp.MustCompile(`^[1-9][0-9]*(?:\.[0-9]+)?$`)
	safeSlugRe     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)
	shamelaVPRe    = regexp.MustCompile(`(?i)^v0*([0-9]+)p0*([0-9]+)$`)
	shamelaPRe     = regexp.MustCompile(`(?i)^p0*([0-9]+)$`)
	shamelaColonRe = regexp.MustCompile(`^([0-9]+):([0-9]+)$`)
)

// Parse parses and strictly validates a canonical dalil-guard URI string.
func Parse(raw string) (CanonicalURI, error) {
	trimmed := normalizeEasternDigits(strings.TrimSpace(raw))
	if trimmed == "" {
		return CanonicalURI{}, fmt.Errorf("empty canonical URI")
	}

	parts := strings.Split(trimmed, ":")
	if len(parts) < 3 {
		return CanonicalURI{}, fmt.Errorf("invalid canonical URI %q: expected scheme:part1:part2...", raw)
	}

	scheme := Kind(strings.ToLower(strings.TrimSpace(parts[0])))
	switch scheme {
	case KindQuran:
		if len(parts) != 3 {
			return CanonicalURI{}, fmt.Errorf("invalid quran URI %q: expected quran:<surah>:<ayah>[-<end>]", raw)
		}
		surah, err := strconv.Atoi(strings.TrimSpace(parts[1]))
		if err != nil || surah < 1 || surah > 114 {
			return CanonicalURI{}, fmt.Errorf("invalid quran surah in %q: must be 1..114", raw)
		}
		ayahSpec := strings.TrimSpace(parts[2])
		if sep := strings.IndexAny(ayahSpec, "-–"); sep >= 0 {
			startStr := strings.TrimSpace(ayahSpec[:sep])
			endStr := strings.TrimSpace(ayahSpec[sep+len(string([]rune(ayahSpec[sep:])[0])):])
			ayah, err1 := strconv.Atoi(startStr)
			ayahEnd, err2 := strconv.Atoi(endStr)
			if err1 != nil || err2 != nil || ayah < 1 || ayahEnd <= ayah {
				return CanonicalURI{}, fmt.Errorf("invalid quran ayah range in %q: expected <start>-<end> with 1 <= start < end", raw)
			}
			return CanonicalURI{
				Kind:    KindQuran,
				Raw:     raw,
				Surah:   surah,
				Ayah:    ayah,
				AyahEnd: ayahEnd,
			}, nil
		}
		ayah, err := strconv.Atoi(ayahSpec)
		if err != nil || ayah < 1 {
			return CanonicalURI{}, fmt.Errorf("invalid quran ayah in %q: must be >= 1", raw)
		}
		u := CanonicalURI{
			Kind:  KindQuran,
			Raw:   raw,
			Surah: surah,
			Ayah:  ayah,
		}
		return u, nil

	case KindHadith:
		if len(parts) != 3 {
			return CanonicalURI{}, fmt.Errorf("invalid hadith URI %q: expected hadith:<collection>:<number>", raw)
		}
		col := NormalizeCollection(parts[1])
		if col == "" || !safeSlugRe.MatchString(col) {
			return CanonicalURI{}, fmt.Errorf("invalid hadith collection in %q", raw)
		}
		num := strings.TrimSpace(parts[2])
		if !hadithNumberRe.MatchString(num) {
			return CanonicalURI{}, fmt.Errorf("invalid hadith number %q in %q", num, raw)
		}
		return CanonicalURI{
			Kind:       KindHadith,
			Raw:        raw,
			Collection: col,
			Number:     num,
		}, nil

	case KindShamela:
		if len(parts) != 4 {
			return CanonicalURI{}, fmt.Errorf("invalid shamela URI %q: expected shamela:<book_id>:<vol>:<page>", raw)
		}
		bookID := strings.TrimSpace(parts[1])
		if bookID == "" || !safeSlugRe.MatchString(bookID) {
			return CanonicalURI{}, fmt.Errorf("invalid shamela book_id in %q", raw)
		}
		vol, err := strconv.Atoi(strings.TrimSpace(parts[2]))
		if err != nil || vol < 1 {
			return CanonicalURI{}, fmt.Errorf("invalid shamela volume in %q: must be >= 1", raw)
		}
		page, err := strconv.Atoi(strings.TrimSpace(parts[3]))
		if err != nil || page < 1 {
			return CanonicalURI{}, fmt.Errorf("invalid shamela page in %q: must be >= 1", raw)
		}
		return CanonicalURI{
			Kind:   KindShamela,
			Raw:    raw,
			BookID: bookID,
			Vol:    vol,
			Page:   page,
		}, nil

	case KindFatwa:
		if len(parts) < 3 {
			return CanonicalURI{}, fmt.Errorf("invalid fatwa URI %q: expected fatwa:<authority>:<id>", raw)
		}
		auth := strings.ToLower(strings.TrimSpace(parts[1]))
		id := strings.TrimSpace(strings.Join(parts[2:], ":"))
		if !safeSlugRe.MatchString(auth) || !safeSlugRe.MatchString(id) {
			return CanonicalURI{}, fmt.Errorf("invalid fatwa authority or id in %q", raw)
		}
		return CanonicalURI{
			Kind:      KindFatwa,
			Raw:       raw,
			Authority: auth,
			ID:        id,
		}, nil

	default:
		return CanonicalURI{}, fmt.Errorf("unsupported URI scheme %q in %q", parts[0], raw)
	}
}

// String formats the canonical URI string.
func (u CanonicalURI) String() string {
	switch u.Kind {
	case KindQuran:
		return FormatQuranRange(u.Surah, u.Ayah, u.AyahEnd)
	case KindHadith:
		return fmt.Sprintf("hadith:%s:%s", u.Collection, u.Number)
	case KindShamela:
		return fmt.Sprintf("shamela:%s:%d:%d", u.BookID, u.Vol, u.Page)
	case KindFatwa:
		return fmt.Sprintf("fatwa:%s:%s", u.Authority, u.ID)
	default:
		return u.Raw
	}
}

// FormatQuran formats a canonical Quran URI.
func FormatQuran(surah, ayah int) string {
	return fmt.Sprintf("quran:%d:%d", surah, ayah)
}

// FormatQuranRange formats a canonical Quran single-ayah or range URI.
func FormatQuranRange(surah, start, end int) string {
	if end > 0 {
		return fmt.Sprintf("quran:%d:%d-%d", surah, start, end)
	}
	return FormatQuran(surah, start)
}

// FormatHadith formats a canonical Hadith URI.
func FormatHadith(collection, number string) string {
	col := NormalizeCollection(collection)
	if col == "" {
		col = strings.ToLower(strings.TrimSpace(collection))
	}
	return fmt.Sprintf("hadith:%s:%s", col, strings.TrimSpace(number))
}

// FormatShamela formats a canonical Shamela / Kitab Turats URI.
func FormatShamela(bookID string, vol, page int) string {
	return fmt.Sprintf("shamela:%s:%d:%d", strings.TrimSpace(bookID), vol, page)
}

var collectionAliases = map[string]string{
	// Sahih al-Bukhari
	"bukhari":         "bukhari",
	"albukhari":       "bukhari",
	"sahihbukhari":    "bukhari",
	"shahihbukhari":   "bukhari",
	"sahihalbukhari":  "bukhari",
	"shahihalbukhari": "bukhari",
	"arabukhari":      "bukhari",
	"engbukhari":      "bukhari",
	"indbukhari":      "bukhari",
	"البخاري":         "bukhari",
	"صحيحالبخاري":     "bukhari",
	"رواهالبخاري":     "bukhari",

	// Sahih Muslim
	"muslim":       "muslim",
	"sahihmuslim":  "muslim",
	"shahihmuslim": "muslim",
	"imuslim":      "muslim",
	"aramuslim":    "muslim",
	"engmuslim":    "muslim",
	"indmuslim":    "muslim",
	"مسلم":         "muslim",
	"صحيحمسلم":     "muslim",
	"رواهمسلم":     "muslim",

	// Sunan Abi Dawud
	"abudawud":      "abudawud",
	"abudaud":       "abudawud",
	"abidawud":      "abudawud",
	"sunanabudawud": "abudawud",
	"sunanabidawud": "abudawud",
	"sunanabudaud":  "abudawud",
	"ابوداود":       "abudawud",
	"أبوداود":       "abudawud",
	"سننأبيداود":    "abudawud",
	"سننابيداود":    "abudawud",
	"رواهابوداود":   "abudawud",
	"رواهأبوداود":   "abudawud",

	// Jami` at-Tirmidhi
	"tirmidhi":      "tirmidhi",
	"attirmidhi":    "tirmidhi",
	"tirmidzi":      "tirmidhi",
	"attirmidzi":    "tirmidhi",
	"jamitirmidhi":  "tirmidhi",
	"sunantirmidhi": "tirmidhi",
	"الترمذي":       "tirmidhi",
	"سننالترمذي":    "tirmidhi",
	"جامعالترمذي":   "tirmidhi",
	"رواهالترمذي":   "tirmidhi",

	// Sunan an-Nasa'i
	"nasai":       "nasai",
	"annasai":     "nasai",
	"sunannasai":  "nasai",
	"النسائي":     "nasai",
	"سننالنسائي":  "nasai",
	"رواهالنسائي": "nasai",

	// Sunan Ibn Majah
	"ibnmajah":      "ibnmajah",
	"ibnumajah":     "ibnmajah",
	"sunanibnmajah": "ibnmajah",
	"ابنهاجه":       "ibnmajah",
	"ابنماجه":       "ibnmajah",
	"سننابنماجه":    "ibnmajah",
	"رواهابنماجه":   "ibnmajah",

	// Muwatta Malik
	"malik":        "malik",
	"imammalik":    "malik",
	"muwatta":      "malik",
	"muwattamalik": "malik",
	"مالك":         "malik",
	"موطأمالك":     "malik",
	"موطامالك":     "malik",
	"رواهمالك":     "malik",

	// Musnad Ahmad
	"ahmad":       "ahmad",
	"musnadahmad": "ahmad",
	"imamahmad":   "ahmad",
	"أحمد":        "ahmad",
	"احمد":        "ahmad",
	"مسندأحمد":    "ahmad",
	"مسنداحمد":    "ahmad",
	"رواهأحمد":    "ahmad",
	"رواهاحمد":    "ahmad",

	// Forty Hadith Nawawi / Qudsi / Dehlawi
	"nawawi":            "nawawi",
	"nawawi40":          "nawawi",
	"arbain":            "nawawi",
	"arbainnawawi":      "nawawi",
	"arbainannawawi":    "nawawi",
	"hadithnawawi":      "nawawi",
	"haditsnawawi":      "nawawi",
	"hadithannawawi":    "nawawi",
	"haditsannawawi":    "nawawi",
	"fortyhadithnawawi": "nawawi",
	"الأربعين":          "nawawi",
	"النووية":           "nawawi",
	"الأربعون":          "nawawi",
	"qudsi":             "qudsi",
	"hadithqudsi":       "qudsi",
	"القدسي":            "qudsi",
	"الحديثالقدسي":      "qudsi",
	"dehlawi":           "dehlawi",

	// Sunan ad-Darimi
	"darimi":        "darimi",
	"addarimi":      "darimi",
	"sunandarimi":   "darimi",
	"sunanaddarimi": "darimi",
	"الدارمي":       "darimi",
	"سننالدارمي":    "darimi",
}

// NormalizeCollection maps multi-lingual Hadith collection names to canonical slugs.
func NormalizeCollection(name string) string {
	compact := compactCollectionKey(name)
	if compact == "" {
		return ""
	}
	if canonical, ok := collectionAliases[compact]; ok {
		return canonical
	}
	return compact
}

// IsKnownCollection reports whether name maps to a recognized Hadith collection alias.
func IsKnownCollection(name string) bool {
	compact := compactCollectionKey(name)
	if compact == "" {
		return false
	}
	_, ok := collectionAliases[compact]
	return ok
}

func compactCollectionKey(name string) string {
	s := strings.TrimSpace(strings.ToLower(name))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch r {
		case ' ', '-', '_', '.', '\'', '`', '’', '‘', '\u0640':
			continue
		// Strip Arabic diacritics if present
		case '\u064B', '\u064C', '\u064D', '\u064E', '\u064F', '\u0650', '\u0651', '\u0652', '\u0670':
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// ParseShamelaPage parses page references from Maktabati ("V02P045", "P045") or "vol:page" formats.
func ParseShamelaPage(raw string) (vol, page int, ok bool) {
	s := normalizeEasternDigits(strings.TrimSpace(raw))
	if m := shamelaVPRe.FindStringSubmatch(s); len(m) == 3 {
		v, err1 := strconv.Atoi(m[1])
		p, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil && v >= 1 && p >= 1 {
			return v, p, true
		}
	}
	if m := shamelaPRe.FindStringSubmatch(s); len(m) == 2 {
		p, err := strconv.Atoi(m[1])
		if err == nil && p >= 1 {
			return 1, p, true
		}
	}
	if m := shamelaColonRe.FindStringSubmatch(s); len(m) == 3 {
		v, err1 := strconv.Atoi(m[1])
		p, err2 := strconv.Atoi(m[2])
		if err1 == nil && err2 == nil && v >= 1 && p >= 1 {
			return v, p, true
		}
	}
	if p, err := strconv.Atoi(s); err == nil && p >= 1 {
		return 1, p, true
	}
	return 0, 0, false
}

func normalizeEasternDigits(s string) string {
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
