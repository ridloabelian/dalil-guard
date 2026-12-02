// Package corpus manages the local pure-Go SQLite FTS5 citation store
// and pluggable Kitab Turats backends.
package corpus

import (
	"strings"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
)

// SurahInfo holds canonical structural metadata for one Quranic surah.
type SurahInfo struct {
	ID          int
	NameSimple  string
	NameArabic  string
	VersesCount int
}

var surahCatalog = map[int]SurahInfo{
	1:   {ID: 1, NameSimple: "Al-Fatihah", NameArabic: "الفاتحة", VersesCount: 7},
	2:   {ID: 2, NameSimple: "Al-Baqarah", NameArabic: "البقرة", VersesCount: 286},
	3:   {ID: 3, NameSimple: "Ali 'Imran", NameArabic: "آل عمران", VersesCount: 200},
	4:   {ID: 4, NameSimple: "An-Nisa", NameArabic: "النساء", VersesCount: 176},
	5:   {ID: 5, NameSimple: "Al-Ma'idah", NameArabic: "المائدة", VersesCount: 120},
	6:   {ID: 6, NameSimple: "Al-An'am", NameArabic: "الأنعام", VersesCount: 165},
	7:   {ID: 7, NameSimple: "Al-A'raf", NameArabic: "الأعراف", VersesCount: 206},
	8:   {ID: 8, NameSimple: "Al-Anfal", NameArabic: "الأنفال", VersesCount: 75},
	9:   {ID: 9, NameSimple: "At-Tawbah", NameArabic: "التوبة", VersesCount: 129},
	10:  {ID: 10, NameSimple: "Yunus", NameArabic: "يونس", VersesCount: 109},
	11:  {ID: 11, NameSimple: "Hud", NameArabic: "هود", VersesCount: 123},
	12:  {ID: 12, NameSimple: "Yusuf", NameArabic: "يوسف", VersesCount: 111},
	13:  {ID: 13, NameSimple: "Ar-Ra'd", NameArabic: "الرعد", VersesCount: 43},
	14:  {ID: 14, NameSimple: "Ibrahim", NameArabic: "ابراهيم", VersesCount: 52},
	15:  {ID: 15, NameSimple: "Al-Hijr", NameArabic: "الحجر", VersesCount: 99},
	16:  {ID: 16, NameSimple: "An-Nahl", NameArabic: "النحل", VersesCount: 128},
	17:  {ID: 17, NameSimple: "Al-Isra", NameArabic: "الإسراء", VersesCount: 111},
	18:  {ID: 18, NameSimple: "Al-Kahf", NameArabic: "الكهف", VersesCount: 110},
	19:  {ID: 19, NameSimple: "Maryam", NameArabic: "مريم", VersesCount: 98},
	20:  {ID: 20, NameSimple: "Taha", NameArabic: "طه", VersesCount: 135},
	21:  {ID: 21, NameSimple: "Al-Anbya", NameArabic: "الأنبياء", VersesCount: 112},
	22:  {ID: 22, NameSimple: "Al-Hajj", NameArabic: "الحج", VersesCount: 78},
	23:  {ID: 23, NameSimple: "Al-Mu'minun", NameArabic: "المؤمنون", VersesCount: 118},
	24:  {ID: 24, NameSimple: "An-Nur", NameArabic: "النور", VersesCount: 64},
	25:  {ID: 25, NameSimple: "Al-Furqan", NameArabic: "الفرقان", VersesCount: 77},
	26:  {ID: 26, NameSimple: "Ash-Shu'ara", NameArabic: "الشعراء", VersesCount: 227},
	27:  {ID: 27, NameSimple: "An-Naml", NameArabic: "النمل", VersesCount: 93},
	28:  {ID: 28, NameSimple: "Al-Qasas", NameArabic: "القصص", VersesCount: 88},
	29:  {ID: 29, NameSimple: "Al-'Ankabut", NameArabic: "العنكبوت", VersesCount: 69},
	30:  {ID: 30, NameSimple: "Ar-Rum", NameArabic: "الروم", VersesCount: 60},
	31:  {ID: 31, NameSimple: "Luqman", NameArabic: "لقمان", VersesCount: 34},
	32:  {ID: 32, NameSimple: "As-Sajdah", NameArabic: "السجدة", VersesCount: 30},
	33:  {ID: 33, NameSimple: "Al-Ahzab", NameArabic: "الأحزاب", VersesCount: 73},
	34:  {ID: 34, NameSimple: "Saba", NameArabic: "سبإ", VersesCount: 54},
	35:  {ID: 35, NameSimple: "Fatir", NameArabic: "فاطر", VersesCount: 45},
	36:  {ID: 36, NameSimple: "Ya-Sin", NameArabic: "يس", VersesCount: 83},
	37:  {ID: 37, NameSimple: "As-Saffat", NameArabic: "الصافات", VersesCount: 182},
	38:  {ID: 38, NameSimple: "Sad", NameArabic: "ص", VersesCount: 88},
	39:  {ID: 39, NameSimple: "Az-Zumar", NameArabic: "الزمر", VersesCount: 75},
	40:  {ID: 40, NameSimple: "Ghafir", NameArabic: "غافر", VersesCount: 85},
	41:  {ID: 41, NameSimple: "Fussilat", NameArabic: "فصلت", VersesCount: 54},
	42:  {ID: 42, NameSimple: "Ash-Shuraa", NameArabic: "الشورى", VersesCount: 53},
	43:  {ID: 43, NameSimple: "Az-Zukhruf", NameArabic: "الزخرف", VersesCount: 89},
	44:  {ID: 44, NameSimple: "Ad-Dukhan", NameArabic: "الدخان", VersesCount: 59},
	45:  {ID: 45, NameSimple: "Al-Jathiyah", NameArabic: "الجاثية", VersesCount: 37},
	46:  {ID: 46, NameSimple: "Al-Ahqaf", NameArabic: "الأحقاف", VersesCount: 35},
	47:  {ID: 47, NameSimple: "Muhammad", NameArabic: "محمد", VersesCount: 38},
	48:  {ID: 48, NameSimple: "Al-Fath", NameArabic: "الفتح", VersesCount: 29},
	49:  {ID: 49, NameSimple: "Al-Hujurat", NameArabic: "الحجرات", VersesCount: 18},
	50:  {ID: 50, NameSimple: "Qaf", NameArabic: "ق", VersesCount: 45},
	51:  {ID: 51, NameSimple: "Adh-Dhariyat", NameArabic: "الذاريات", VersesCount: 60},
	52:  {ID: 52, NameSimple: "At-Tur", NameArabic: "الطور", VersesCount: 49},
	53:  {ID: 53, NameSimple: "An-Najm", NameArabic: "النجم", VersesCount: 62},
	54:  {ID: 54, NameSimple: "Al-Qamar", NameArabic: "القمر", VersesCount: 55},
	55:  {ID: 55, NameSimple: "Ar-Rahman", NameArabic: "الرحمن", VersesCount: 78},
	56:  {ID: 56, NameSimple: "Al-Waqi'ah", NameArabic: "الواقعة", VersesCount: 96},
	57:  {ID: 57, NameSimple: "Al-Hadid", NameArabic: "الحديد", VersesCount: 29},
	58:  {ID: 58, NameSimple: "Al-Mujadila", NameArabic: "المجادلة", VersesCount: 22},
	59:  {ID: 59, NameSimple: "Al-Hashr", NameArabic: "الحشر", VersesCount: 24},
	60:  {ID: 60, NameSimple: "Al-Mumtahanah", NameArabic: "الممتحنة", VersesCount: 13},
	61:  {ID: 61, NameSimple: "As-Saf", NameArabic: "الصف", VersesCount: 14},
	62:  {ID: 62, NameSimple: "Al-Jumu'ah", NameArabic: "الجمعة", VersesCount: 11},
	63:  {ID: 63, NameSimple: "Al-Munafiqun", NameArabic: "المنافقون", VersesCount: 11},
	64:  {ID: 64, NameSimple: "At-Taghabun", NameArabic: "التغابن", VersesCount: 18},
	65:  {ID: 65, NameSimple: "At-Talaq", NameArabic: "الطلاق", VersesCount: 12},
	66:  {ID: 66, NameSimple: "At-Tahrim", NameArabic: "التحريم", VersesCount: 12},
	67:  {ID: 67, NameSimple: "Al-Mulk", NameArabic: "الملك", VersesCount: 30},
	68:  {ID: 68, NameSimple: "Al-Qalam", NameArabic: "القلم", VersesCount: 52},
	69:  {ID: 69, NameSimple: "Al-Haqqah", NameArabic: "الحاقة", VersesCount: 52},
	70:  {ID: 70, NameSimple: "Al-Ma'arij", NameArabic: "المعارج", VersesCount: 44},
	71:  {ID: 71, NameSimple: "Nuh", NameArabic: "نوح", VersesCount: 28},
	72:  {ID: 72, NameSimple: "Al-Jinn", NameArabic: "الجن", VersesCount: 28},
	73:  {ID: 73, NameSimple: "Al-Muzzammil", NameArabic: "المزمل", VersesCount: 20},
	74:  {ID: 74, NameSimple: "Al-Muddaththir", NameArabic: "المدثر", VersesCount: 56},
	75:  {ID: 75, NameSimple: "Al-Qiyamah", NameArabic: "القيامة", VersesCount: 40},
	76:  {ID: 76, NameSimple: "Al-Insan", NameArabic: "الانسان", VersesCount: 31},
	77:  {ID: 77, NameSimple: "Al-Mursalat", NameArabic: "المرسلات", VersesCount: 50},
	78:  {ID: 78, NameSimple: "An-Naba", NameArabic: "النبإ", VersesCount: 40},
	79:  {ID: 79, NameSimple: "An-Nazi'at", NameArabic: "النازعات", VersesCount: 46},
	80:  {ID: 80, NameSimple: "'Abasa", NameArabic: "عبس", VersesCount: 42},
	81:  {ID: 81, NameSimple: "At-Takwir", NameArabic: "التكوير", VersesCount: 29},
	82:  {ID: 82, NameSimple: "Al-Infitar", NameArabic: "الإنفطار", VersesCount: 19},
	83:  {ID: 83, NameSimple: "Al-Mutaffifin", NameArabic: "المطففين", VersesCount: 36},
	84:  {ID: 84, NameSimple: "Al-Inshiqaq", NameArabic: "الإنشقاق", VersesCount: 25},
	85:  {ID: 85, NameSimple: "Al-Buruj", NameArabic: "البروج", VersesCount: 22},
	86:  {ID: 86, NameSimple: "At-Tariq", NameArabic: "الطارق", VersesCount: 17},
	87:  {ID: 87, NameSimple: "Al-A'la", NameArabic: "الأعلى", VersesCount: 19},
	88:  {ID: 88, NameSimple: "Al-Ghashiyah", NameArabic: "الغاشية", VersesCount: 26},
	89:  {ID: 89, NameSimple: "Al-Fajr", NameArabic: "الفجر", VersesCount: 30},
	90:  {ID: 90, NameSimple: "Al-Balad", NameArabic: "البلد", VersesCount: 20},
	91:  {ID: 91, NameSimple: "Ash-Shams", NameArabic: "الشمس", VersesCount: 15},
	92:  {ID: 92, NameSimple: "Al-Layl", NameArabic: "الليل", VersesCount: 21},
	93:  {ID: 93, NameSimple: "Ad-Duhaa", NameArabic: "الضحى", VersesCount: 11},
	94:  {ID: 94, NameSimple: "Ash-Sharh", NameArabic: "الشرح", VersesCount: 8},
	95:  {ID: 95, NameSimple: "At-Tin", NameArabic: "التين", VersesCount: 8},
	96:  {ID: 96, NameSimple: "Al-'Alaq", NameArabic: "العلق", VersesCount: 19},
	97:  {ID: 97, NameSimple: "Al-Qadr", NameArabic: "القدر", VersesCount: 5},
	98:  {ID: 98, NameSimple: "Al-Bayyinah", NameArabic: "البينة", VersesCount: 8},
	99:  {ID: 99, NameSimple: "Az-Zalzalah", NameArabic: "الزلزلة", VersesCount: 8},
	100: {ID: 100, NameSimple: "Al-'Adiyat", NameArabic: "العاديات", VersesCount: 11},
	101: {ID: 101, NameSimple: "Al-Qari'ah", NameArabic: "القارعة", VersesCount: 11},
	102: {ID: 102, NameSimple: "At-Takathur", NameArabic: "التكاثر", VersesCount: 8},
	103: {ID: 103, NameSimple: "Al-'Asr", NameArabic: "العصر", VersesCount: 3},
	104: {ID: 104, NameSimple: "Al-Humazah", NameArabic: "الهمزة", VersesCount: 9},
	105: {ID: 105, NameSimple: "Al-Fil", NameArabic: "الفيل", VersesCount: 5},
	106: {ID: 106, NameSimple: "Quraysh", NameArabic: "قريش", VersesCount: 4},
	107: {ID: 107, NameSimple: "Al-Ma'un", NameArabic: "الماعون", VersesCount: 7},
	108: {ID: 108, NameSimple: "Al-Kawthar", NameArabic: "الكوثر", VersesCount: 3},
	109: {ID: 109, NameSimple: "Al-Kafirun", NameArabic: "الكافرون", VersesCount: 6},
	110: {ID: 110, NameSimple: "An-Nasr", NameArabic: "النصر", VersesCount: 3},
	111: {ID: 111, NameSimple: "Al-Masad", NameArabic: "المسد", VersesCount: 5},
	112: {ID: 112, NameSimple: "Al-Ikhlas", NameArabic: "الإخلاص", VersesCount: 4},
	113: {ID: 113, NameSimple: "Al-Falaq", NameArabic: "الفلق", VersesCount: 5},
	114: {ID: 114, NameSimple: "An-Nas", NameArabic: "الناس", VersesCount: 6},
}

var surahAliasIndex = buildSurahAliasIndex()

func buildSurahAliasIndex() map[string]int {
	idx := make(map[string]int, 512)
	add := func(id int, keys ...string) {
		for _, k := range keys {
			n := normalizeSurahKey(k)
			if n != "" {
				idx[n] = id
			}
			stripped := stripArticlePrefix(n)
			if stripped != "" && stripped != n {
				idx[stripped] = id
			}
		}
	}

	for id, info := range surahCatalog {
		add(id, info.NameSimple, info.NameArabic)
		arNorm := arabic.Normalize(info.NameArabic)
		if arNorm != "" {
			idx[arNorm] = id
			idx[strings.TrimPrefix(arNorm, "ال")] = id
		}
	}

	// Common Indonesian, English, and Arabic orthographic variants
	extra := map[int][]string{
		1:   {"fatiha", "fatehah", "alfatehah", "alfatiha"},
		2:   {"baqara", "baqoroh", "albaqara", "albaqoroh"},
		3:   {"aliimran", "alaimran", "alimran", "aleimran", "imran"},
		4:   {"nisa", "annisa", "nisaa"},
		5:   {"maidah", "maida", "almaidah"},
		6:   {"anam", "alanam"},
		7:   {"araf", "alaraf"},
		9:   {"taubah", "attaubah", "tawba", "baraah"},
		13:  {"rad", "arrad", "rodu"},
		17:  {"isra", "alisra", "baniisrail"},
		18:  {"kahfi", "alkahfi", "kahf"},
		20:  {"thaha", "toha"},
		21:  {"anbiya", "alanbiya", "anbia"},
		23:  {"muminun", "mukminun", "almukminun"},
		26:  {"syuara", "assyuara", "shuara"},
		32:  {"sajadah", "assajadah"},
		33:  {"ahzab", "alahzab"},
		36:  {"yasin", "yaasin", "yaseen"},
		42:  {"syura", "shura", "asyura"},
		51:  {"dzariyat", "adzdzariyat"},
		55:  {"rahman", "arrahman"},
		56:  {"waqiah", "alwaqiah"},
		58:  {"mujadilah", "almujadilah"},
		62:  {"jumat", "aljumuah", "jumah"},
		67:  {"mulk", "almulk", "tabarak"},
		76:  {"insan", "alinsan", "addahr", "dahr"},
		78:  {"naba", "annaba", "amma", "النبأ"},
		87:  {"ala", "alala"},
		91:  {"syams", "assyams"},
		92:  {"lail", "allail"},
		93:  {"duha", "dhuha", "adduha", "addhuha"},
		94:  {"insyirah", "alinsyirah", "alamnashrah", "syarh", "sharh"},
		96:  {"alaq", "alalaq", "iqra"},
		99:  {"zalzalah", "alzalzalah", "zilzal"},
		103: {"ashr", "alashr", "asr"},
		106: {"quraisy", "quraish"},
		108: {"kautsar", "alkautsar"},
		111: {"lahab", "allahab", "masad"},
		112: {"ikhlas", "alikhlas", "ikhlash", "الاخلاص"},
		113: {"falaq", "alfalaq"},
		114: {"nas", "annas"},
	}
	for id, names := range extra {
		add(id, names...)
	}
	return idx
}

func normalizeSurahKey(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	// Try Arabic script first
	if arabic.ArabicLetterCount(raw) > 0 {
		ar := arabic.Normalize(raw)
		return strings.ReplaceAll(ar, " ", "")
	}
	var b strings.Builder
	b.Grow(len(raw))
	for _, r := range strings.ToLower(raw) {
		if r >= 'a' && r <= 'z' {
			b.WriteRune(r)
		} else if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func stripArticlePrefix(norm string) string {
	prefixes := []string{"ash", "adh", "ath", "al", "an", "ar", "as", "at", "az", "ad"}
	for _, p := range prefixes {
		if strings.HasPrefix(norm, p) && len(norm) > len(p)+2 {
			return norm[len(p):]
		}
	}
	return norm
}

// ResolveSurahName resolves a Latin or Arabic surah name to its canonical surah number (1..114).
func ResolveSurahName(raw string) (int, bool) {
	n := normalizeSurahKey(raw)
	if n == "" {
		return 0, false
	}
	if id, ok := surahAliasIndex[n]; ok {
		return id, true
	}
	stripped := stripArticlePrefix(n)
	if id, ok := surahAliasIndex[stripped]; ok {
		return id, true
	}
	return 0, false
}

// SurahMeta returns structural metadata for surah ID (1..114).
func SurahMeta(id int) (SurahInfo, bool) {
	info, ok := surahCatalog[id]
	return info, ok
}
