//go:build ignore

// gen_testdata fetches verified Quran verses and Hadith records from upstream
// open APIs, computes SHA-256 provenance, and generates testdata/corpus_fixture.json
// plus testdata/golden_cases.json with zero hand-typed scriptural text.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type FixtureCorpus struct {
	GeneratedAt string          `json:"generated_at"`
	Sources     []CorpusSource  `json:"sources"`
	Surahs      []SurahInfo     `json:"surahs"`
	QuranAyahs  []FixtureAyah   `json:"quran_ayahs"`
	Hadiths     []FixtureHadith `json:"hadiths"`
}

type CorpusSource struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	RecordCount int    `json:"record_count"`
	Attribution string `json:"attribution"`
	SyncedAt    string `json:"synced_at"`
}

type SurahInfo struct {
	ID          int    `json:"id"`
	NameSimple  string `json:"name_simple"`
	NameArabic  string `json:"name_arabic"`
	VersesCount int    `json:"verses_count"`
}

type FixtureAyah struct {
	Surah       int    `json:"surah"`
	Ayah        int    `json:"ayah"`
	TextUthmani string `json:"text_uthmani"`
	TextImlaei  string `json:"text_imlaei"`
	SHA256      string `json:"sha256"`
}

type FixtureHadith struct {
	Collection   string `json:"collection"`
	HadithNumber string `json:"hadith_number"`
	ArabicNumber string `json:"arabic_number,omitempty"`
	BookNumber   string `json:"book_number,omitempty"`
	BookName     string `json:"book_name,omitempty"`
	TextArabic   string `json:"text_arabic"`
	TextEN       string `json:"text_en,omitempty"`
	Grade        string `json:"grade,omitempty"`
}

type GoldenCase struct {
	ID                    string `json:"id"`
	Description           string `json:"description"`
	Input                 string `json:"input"`
	AllowPartial          bool   `json:"allow_partial,omitempty"`
	StrictHarakat         bool   `json:"strict_harakat,omitempty"`
	StrictUnverifiable    bool   `json:"strict_unverifiable,omitempty"`
	ExpectedPassed        bool   `json:"expected_passed"`
	ExpectedStatus        string `json:"expected_status"`
	ExpectedCanonicalURI  string `json:"expected_canonical_uri,omitempty"`
	ExpectHarakatMismatch bool   `json:"expect_harakat_mismatch,omitempty"`
}

type GoldenSuite struct {
	GeneratedAt string       `json:"generated_at"`
	Cases       []GoldenCase `json:"cases"`
}

type flexNum string

func (f *flexNum) UnmarshalJSON(b []byte) error {
	s := strings.TrimSpace(string(b))
	if s == "" || s == "null" {
		*f = ""
		return nil
	}
	if strings.HasPrefix(s, `"`) {
		var out string
		if err := json.Unmarshal(b, &out); err != nil {
			return err
		}
		*f = flexNum(strings.TrimSpace(out))
		return nil
	}
	*f = flexNum(s)
	return nil
}

func main() {
	client := &http.Client{Timeout: 60 * time.Second}
	now := time.Now().UTC().Format(time.RFC3339)

	// 1. Fetch Quran Uthmani, Imlaei, and Chapters
	uthRaw, uthHash := mustFetch(client, "https://api.quran.com/api/v4/quran/verses/uthmani")
	imlRaw, imlHash := mustFetch(client, "https://api.quran.com/api/v4/quran/verses/imlaei")
	chRaw, _ := mustFetch(client, "https://api.quran.com/api/v4/chapters?language=en")

	var uthResp struct {
		Verses []struct {
			VerseKey    string `json:"verse_key"`
			TextUthmani string `json:"text_uthmani"`
		} `json:"verses"`
	}
	var imlResp struct {
		Verses []struct {
			VerseKey   string `json:"verse_key"`
			TextImlaei string `json:"text_imlaei"`
		} `json:"verses"`
	}
	var chResp struct {
		Chapters []struct {
			ID          int    `json:"id"`
			NameSimple  string `json:"name_simple"`
			NameArabic  string `json:"name_arabic"`
			VersesCount int    `json:"verses_count"`
		} `json:"chapters"`
	}
	mustUnmarshal(uthRaw, &uthResp)
	mustUnmarshal(imlRaw, &imlResp)
	mustUnmarshal(chRaw, &chResp)

	uthMap := make(map[string]string, len(uthResp.Verses))
	for _, v := range uthResp.Verses {
		uthMap[v.VerseKey] = strings.TrimSpace(v.TextUthmani)
	}
	imlMap := make(map[string]string, len(imlResp.Verses))
	for _, v := range imlResp.Verses {
		imlMap[v.VerseKey] = strings.TrimSpace(v.TextImlaei)
	}

	targetKeys := []string{
		"1:1", "1:2", "1:3", "1:4", "1:5", "1:6", "1:7",
		"2:2", "2:183", "2:255", "2:275", "2:286",
		"3:103", "3:190", "4:59", "5:3", "17:23", "33:21", "49:13",
		"94:5", "94:6", "103:1", "103:2", "103:3",
		"112:1", "112:2", "112:3", "112:4", "114:6",
	}

	surahs := make([]SurahInfo, 0, len(chResp.Chapters))
	for _, c := range chResp.Chapters {
		surahs = append(surahs, SurahInfo{
			ID: c.ID, NameSimple: c.NameSimple, NameArabic: c.NameArabic, VersesCount: c.VersesCount,
		})
	}

	ayahs := make([]FixtureAyah, 0, len(targetKeys))
	for _, vk := range targetKeys {
		parts := strings.Split(vk, ":")
		s, _ := strconv.Atoi(parts[0])
		a, _ := strconv.Atoi(parts[1])
		uTxt := uthMap[vk]
		iTxt := imlMap[vk]
		if uTxt == "" || iTxt == "" {
			panic("missing verse " + vk)
		}
		ayahs = append(ayahs, FixtureAyah{
			Surah:       s,
			Ayah:        a,
			TextUthmani: uTxt,
			TextImlaei:  iTxt,
			SHA256:      shaHex([]byte(uTxt)),
		})
	}

	// 2. Fetch Bukhari & Muslim Arabic + English
	type hadithPayload struct {
		Metadata struct {
			Name     string            `json:"name"`
			Sections map[string]string `json:"sections"`
		} `json:"metadata"`
		Hadiths []struct {
			HadithNumber flexNum `json:"hadithnumber"`
			ArabicNumber flexNum `json:"arabicnumber"`
			Text         string  `json:"text"`
			Reference    struct {
				Book flexNum `json:"book"`
			} `json:"reference"`
		} `json:"hadiths"`
	}

	fetchHadiths := func(col string, targets map[string]bool) ([]FixtureHadith, string) {
		araRaw, araHash := mustFetch(client, fmt.Sprintf("https://cdn.jsdelivr.net/gh/fawazahmed0/hadith-api@1/editions/ara-%s.min.json", col))
		engRaw, _ := mustFetch(client, fmt.Sprintf("https://cdn.jsdelivr.net/gh/fawazahmed0/hadith-api@1/editions/eng-%s.min.json", col))
		var araP, engP hadithPayload
		mustUnmarshal(araRaw, &araP)
		mustUnmarshal(engRaw, &engP)
		engMap := make(map[string]string)
		for _, h := range engP.Hadiths {
			engMap[string(h.HadithNumber)] = strings.TrimSpace(h.Text)
		}
		var out []FixtureHadith
		for _, h := range araP.Hadiths {
			hn := string(h.HadithNumber)
			if !targets[hn] {
				continue
			}
			bk := string(h.Reference.Book)
			out = append(out, FixtureHadith{
				Collection:   col,
				HadithNumber: hn,
				ArabicNumber: string(h.ArabicNumber),
				BookNumber:   bk,
				BookName:     araP.Metadata.Sections[bk],
				TextArabic:   strings.TrimSpace(h.Text),
				TextEN:       engMap[hn],
			})
		}
		return out, araHash
	}

	bukTargets := map[string]bool{"1": true, "2": true, "8": true, "13": true, "52": true, "6018": true, "7563": true}
	musTargets := map[string]bool{"93": true, "123": true, "196": true, "4927": true, "6541": true, "6853": true, "7500": true}

	bukHadiths, bukHash := fetchHadiths("bukhari", bukTargets)
	musHadiths, musHash := fetchHadiths("muslim", musTargets)

	allHadiths := append(bukHadiths, musHadiths...)
	hadithByKey := make(map[string]FixtureHadith)
	for _, h := range allHadiths {
		hadithByKey[h.Collection+":"+h.HadithNumber] = h
	}

	fx := FixtureCorpus{
		GeneratedAt: now,
		Sources: []CorpusSource{
			{
				Name:        "quran",
				Version:     "v4",
				URL:         "https://api.quran.com/api/v4/quran/verses/uthmani",
				SHA256:      uthHash,
				RecordCount: len(ayahs),
				Attribution: "Quran.com API v4 (Uthmani + Imlaei golden subset, full corpus = 6236 ayahs, imlaei_sha256=" + imlHash + ")",
				SyncedAt:    now,
			},
			{
				Name:        "hadith:bukhari",
				Version:     "1",
				URL:         "https://cdn.jsdelivr.net/gh/fawazahmed0/hadith-api@1/editions/ara-bukhari.min.json",
				SHA256:      bukHash,
				RecordCount: len(bukHadiths),
				Attribution: "fawazahmed0/hadith-api (Sahih al-Bukhari golden subset)",
				SyncedAt:    now,
			},
			{
				Name:        "hadith:muslim",
				Version:     "1",
				URL:         "https://cdn.jsdelivr.net/gh/fawazahmed0/hadith-api@1/editions/ara-muslim.min.json",
				SHA256:      musHash,
				RecordCount: len(musHadiths),
				Attribution: "fawazahmed0/hadith-api (Sahih Muslim golden subset)",
				SyncedAt:    now,
			},
		},
		Surahs:     surahs,
		QuranAyahs: ayahs,
		Hadiths:    allHadiths,
	}

	if err := os.MkdirAll("testdata", 0o755); err != nil {
		panic(err)
	}
	writeJSON(filepath.Join("testdata", "corpus_fixture.json"), fx)

	// Build 40 deterministic golden cases strictly from fetched verified data + ordinary non-scriptural test strings.
	stripAll := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if (r >= '\u064B' && r <= '\u065F') || r == '\u0670' || r == '\u0640' || (r >= '\u06D6' && r <= '\u06ED') {
				continue
			}
			switch r {
			case 'أ', 'إ', 'آ', 'ٱ':
				b.WriteRune('ا')
			case 'ة':
				b.WriteRune('ه')
			case 'ى':
				b.WriteRune('ي')
			default:
				if !unicode.IsPunct(r) {
					b.WriteRune(r)
				}
			}
		}
		return strings.Join(strings.Fields(b.String()), " ")
	}
	sliceWords := func(s string, start, end int) string {
		w := strings.Fields(s)
		if start < 0 {
			start = 0
		}
		if end > len(w) {
			end = len(w)
		}
		return strings.Join(w[start:end], " ")
	}
	replaceWord := func(s string, idx int, replacement string) string {
		w := strings.Fields(s)
		if idx >= 0 && idx < len(w) {
			w[idx] = replacement
		}
		return strings.Join(w, " ")
	}
	mutateLastVowelToKasratan := func(s string) string {
		// Replace trailing dammatan U+064C or damma U+064F with kasratan U+064D for deterministic harakat test.
		rs := []rune(s)
		for i := len(rs) - 1; i >= 0; i-- {
			if rs[i] == '\u064C' || rs[i] == '\u064F' {
				rs[i] = '\u064D'
				return string(rs)
			}
		}
		return s
	}
	mutateFirstFathaToKasra := func(s string) string {
		rs := []rune(s)
		for i := 0; i < len(rs); i++ {
			if rs[i] == '\u064E' {
				rs[i] = '\u0650'
				return string(rs)
			}
		}
		return s
	}
	matanSlice := func(arText string, fromTailWords int) string {
		w := strings.Fields(arText)
		if fromTailWords >= len(w) {
			return arText
		}
		return strings.Join(w[len(w)-fromTailWords:], " ")
	}

	b1 := hadithByKey["bukhari:1"]
	b13 := hadithByKey["bukhari:13"]
	b52 := hadithByKey["bukhari:52"]
	b6018 := hadithByKey["bukhari:6018"]
	m93 := hadithByKey["muslim:93"]
	m4927 := hadithByKey["muslim:4927"]
	m6541 := hadithByKey["muslim:6541"]
	m7500 := hadithByKey["muslim:7500"]

	arabicBase := func(ar string) string {
		return strings.Split(strings.TrimSpace(ar), ".")[0]
	}
	toEasternDigits := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if r >= '0' && r <= '9' {
				b.WriteRune('\u0660' + (r - '0'))
			} else {
				b.WriteRune(r)
			}
		}
		return b.String()
	}

	cases := []GoldenCase{
		// 1-4: Exact Quran matches
		{
			ID:                   "q01_exact_uthmani_ref",
			Description:          "Exact Uthmani ayah 2:275 paired with Indonesian QS ref",
			Input:                fmt.Sprintf("Allah berfirman dalam QS. Al-Baqarah: 275: «%s»", uthMap["2:275"]),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "quran:2:275",
		},
		{
			ID:                   "q02_exact_ornate_brackets",
			Description:          "Exact Uthmani 1:1 in ornate Quran brackets",
			Input:                fmt.Sprintf("Mulailah dengan ﴿%s﴾ (Al-Fatihah: 1).", uthMap["1:1"]),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "quran:1:1",
		},
		{
			ID:                   "q03_exact_imlaei_ref",
			Description:          "Exact Imlaei 2:255 paired with Q 2:255",
			Input:                fmt.Sprintf("See Q 2:255: \"%s\"", imlMap["2:255"]),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "quran:2:255",
		},
		{
			ID:                   "q04_exact_canonical_uri",
			Description:          "Exact Imlaei 112:1 with canonical URI",
			Input:                fmt.Sprintf("Canonical reference quran:112:1 states: «%s»", imlMap["112:1"]),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "quran:112:1",
		},
		// 5-9: Normalized Quran matches
		{
			ID:                   "q05_normalized_unvowelled_2_275",
			Description:          "Unvowelled normalized 2:275 with QS. Al-Baqarah: 275",
			Input:                fmt.Sprintf("Dalil QS. Al-Baqarah: 275: \"%s\"", stripAll(imlMap["2:275"])),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "quran:2:275",
		},
		{
			ID:                   "q06_normalized_arabic_ref_eastern_digits",
			Description:          "Unvowelled 112:1 with Arabic surah ref and Eastern Arabic digit ١",
			Input:                fmt.Sprintf("سورة الإخلاص آية ١: «%s»", stripAll(imlMap["112:1"])),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "quran:112:1",
		},
		{
			ID:                   "q07_normalized_49_13",
			Description:          "Unvowelled 49:13 with English Surah ref",
			Input:                fmt.Sprintf("Surah Al-Hujurat 49:13 says \"%s\"", stripAll(imlMap["49:13"])),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "quran:49:13",
		},
		{
			ID:                   "q08_unreferenced_exact_quote",
			Description:          "Unreferenced exact quote 94:5 detected via FTS5",
			Input:                fmt.Sprintf("Sebagaimana firman-Nya: «%s».", uthMap["94:5"]),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "quran:94:5",
		},
		{
			ID:                   "q09_unreferenced_normalized_quote",
			Description:          "Unreferenced normalized quote 2:286 detected via FTS5",
			Input:                fmt.Sprintf("Ingatlah prinsip \"%s\".", stripAll(imlMap["2:286"])),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "quran:2:286",
		},
		// 10: Ref-only valid
		{
			ID:                   "q10_ref_only_valid",
			Description:          "Valid Quran reference without quoted Arabic text",
			Input:                "Pembahasan riba tercantum dalam QS. Al-Baqarah: 275.",
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "quran:2:275",
		},
		// 11-12: Mutated harakat caught deterministically
		{
			ID:                    "q11_mutated_harakat_112_1_strict",
			Description:           "Mutated ending harakat on 112:1 detected under strict_harakat",
			Input:                 fmt.Sprintf("QS. Al-Ikhlas: 1: ﴿%s﴾", mutateLastVowelToKasratan(imlMap["112:1"])),
			StrictHarakat:         true,
			ExpectedPassed:        false,
			ExpectedStatus:        "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI:  "quran:112:1",
			ExpectHarakatMismatch: true,
		},
		{
			ID:                    "q12_mutated_harakat_1_2_nonstrict",
			Description:           "Mutated fatha->kasra on 1:2 reports harakat mismatch while normalized",
			Input:                 fmt.Sprintf("QS. Al-Fatihah: 2: \"%s\"", mutateFirstFathaToKasra(imlMap["1:2"])),
			StrictHarakat:         false,
			ExpectedPassed:        true,
			ExpectedStatus:        "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI:  "quran:1:2",
			ExpectHarakatMismatch: true,
		},
		// 13-15: Partial/truncated quotes
		{
			ID:                   "q13_partial_truncated_2_255_strict",
			Description:          "Truncated slice of 2:255 rejected when allow_partial=false",
			Input:                fmt.Sprintf("QS. Al-Baqarah: 255: \"%s\"", sliceWords(imlMap["2:255"], 0, 6)),
			AllowPartial:         false,
			ExpectedPassed:       false,
			ExpectedStatus:       "PARTIAL_TRUNCATED",
			ExpectedCanonicalURI: "quran:2:255",
		},
		{
			ID:                   "q14_partial_truncated_2_275_allowed",
			Description:          "Truncated middle slice of 2:275 permitted when allow_partial=true",
			Input:                fmt.Sprintf("quran:2:275 \"%s\"", sliceWords(stripAll(imlMap["2:275"]), 12, 18)),
			AllowPartial:         true,
			ExpectedPassed:       true,
			ExpectedStatus:       "PARTIAL_TRUNCATED",
			ExpectedCanonicalURI: "quran:2:275",
		},
		{
			ID:                   "q15_partial_unreferenced_49_13",
			Description:          "Unreferenced truncated slice of 49:13 detected via FTS5",
			Input:                fmt.Sprintf("Sebagaimana ungkapan \"%s\".", sliceWords(stripAll(imlMap["49:13"]), 5, 11)),
			AllowPartial:         false,
			ExpectedPassed:       false,
			ExpectedStatus:       "PARTIAL_TRUNCATED",
			ExpectedCanonicalURI: "quran:49:13",
		},
		// 16-19: Altered 1 word & cross-ayah merged hallucinations
		{
			ID:             "q16_altered_one_word_2_275",
			Description:    "Single-word substitution in 2:275 caught as hallucination",
			Input:          fmt.Sprintf("QS. Al-Baqarah: 275: \"%s\"", replaceWord(stripAll(imlMap["2:275"]), 14, "الكتاب")),
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "q17_altered_one_word_49_13",
			Description:    "Single-word substitution in 49:13 caught as hallucination",
			Input:          fmt.Sprintf("QS. Al-Hujurat: 13: \"%s\"", replaceWord(stripAll(imlMap["49:13"]), 9, "المكتب")),
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "q18_merged_adjacent_ayahs_112",
			Description:    "Two adjacent ayahs merged into one quote cited as quran:112:1",
			Input:          fmt.Sprintf("QS. Al-Ikhlas: 1: ﴿%s %s﴾", uthMap["112:1"], uthMap["112:2"]),
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "q19_merged_adjacent_ayahs_94",
			Description:    "Merged 94:5 and 94:6 cited as quran:94:5",
			Input:          fmt.Sprintf("quran:94:5 «%s %s»", imlMap["94:5"], imlMap["94:6"]),
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		// 20-25: Reference mismatches and out-of-range references
		{
			ID:                   "q20_ref_mismatch_wrong_surah",
			Description:          "Text of 112:1 misattributed to QS. Al-Baqarah: 275",
			Input:                fmt.Sprintf("QS. Al-Baqarah: 275 berbunyi: «%s»", uthMap["112:1"]),
			ExpectedPassed:       false,
			ExpectedStatus:       "REFERENCE_MISMATCH",
			ExpectedCanonicalURI: "quran:112:1",
		},
		{
			ID:                   "q21_ref_mismatch_wrong_ayah_same_surah",
			Description:          "Text of 2:255 misattributed to quran:2:275",
			Input:                fmt.Sprintf("Q 2:275: \"%s\"", stripAll(imlMap["2:255"])),
			ExpectedPassed:       false,
			ExpectedStatus:       "REFERENCE_MISMATCH",
			ExpectedCanonicalURI: "quran:2:255",
		},
		{
			ID:                   "q22_ref_mismatch_49_13_cited_as_3_103",
			Description:          "Text of 49:13 misattributed to QS. Ali 'Imran: 103",
			Input:                fmt.Sprintf("QS. Ali 'Imran: 103: \"%s\"", stripAll(imlMap["49:13"])),
			ExpectedPassed:       false,
			ExpectedStatus:       "REFERENCE_MISMATCH",
			ExpectedCanonicalURI: "quran:49:13",
		},
		{
			ID:             "q23_nonexistent_ayah_in_fatihah",
			Description:    "Non-existent ayah 1:99",
			Input:          "Sebagaimana tercantum dalam QS. Al-Fatihah: 99.",
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "q24_nonexistent_ayah_in_ikhlas",
			Description:    "Non-existent ayah quran:112:10",
			Input:          "Lihat rujukan quran:112:10.",
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "q25_nonexistent_surah_115",
			Description:    "Non-existent surah number 115",
			Input:          "Rujukan fiktif quran:115:1.",
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		// 26-32: Valid Hadith cases (Bukhari + Muslim dual numbering + English)
		{
			ID:                   "h26_bukhari_1_exact",
			Description:          "Valid Bukhari #1 with exact matan tail slice",
			Input:                fmt.Sprintf("HR. Bukhari no. 1: «%s»", matanSlice(b1.TextArabic, 8)),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "hadith:bukhari:1",
		},
		{
			ID:                   "h27_bukhari_13_normalized",
			Description:          "Valid Bukhari #13 with unvowelled normalized matan",
			Input:                fmt.Sprintf("Hadits Riwayat Bukhari nomor 13: \"%s\"", stripAll(matanSlice(b13.TextArabic, 10))),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "hadith:bukhari:13",
		},
		{
			ID:                   "h28_bukhari_6018_ref_only",
			Description:          "Valid Bukhari #6018 ref-only",
			Input:                "Sabda Nabi dalam Sahih al-Bukhari 6018 tentang adab.",
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "hadith:bukhari:6018",
		},
		{
			ID:                   "h29_muslim_hadithnum_93_exact",
			Description:          "Valid Sahih Muslim #93 (via hadithnumber) exact matan slice",
			Input:                fmt.Sprintf("Sahih Muslim 93: «%s»", matanSlice(m93.TextArabic, 8)),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "hadith:muslim:93",
		},
		{
			ID:                   "h30_muslim_arabicnum_8_normalized",
			Description:          "Valid Sahih Muslim #8 (via arabicnumber 8.01 -> #93) normalized matan",
			Input:                fmt.Sprintf("HR. Muslim no. %s: \"%s\"", arabicBase(m93.ArabicNumber), stripAll(matanSlice(m93.TextArabic, 8))),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "hadith:muslim:93",
		},
		{
			ID:                   "h31_muslim_arabicnum_2999_exact",
			Description:          "Valid Sahih Muslim #2999 (via arabicnumber 2999 -> #7500) exact matan",
			Input:                fmt.Sprintf("صحيح مسلم رقم %s: «%s»", toEasternDigits(arabicBase(m7500.ArabicNumber)), matanSlice(m7500.TextArabic, 8)),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_EXACT",
			ExpectedCanonicalURI: "hadith:muslim:7500",
		},
		{
			ID:                   "h32_muslim_2564_english",
			Description:          "Valid Sahih Muslim #2564 matched via English matan",
			Input:                fmt.Sprintf("Sahih Muslim %s: \"%s\"", arabicBase(m6541.ArabicNumber), sliceWords(m6541.TextEN, len(strings.Fields(m6541.TextEN))-12, len(strings.Fields(m6541.TextEN)))),
			ExpectedPassed:       true,
			ExpectedStatus:       "VERIFIED_NORMALIZED",
			ExpectedCanonicalURI: "hadith:muslim:6541",
		},
		// 33-37: Hadith mismatches & fabricated hallucinations
		{
			ID:                   "h33_bukhari_wrong_number",
			Description:          "Bukhari #1 matan misattributed to HR. Bukhari no. 52",
			Input:                fmt.Sprintf("HR. Bukhari no. 52: «%s»", matanSlice(b1.TextArabic, 8)),
			ExpectedPassed:       false,
			ExpectedStatus:       "REFERENCE_MISMATCH",
			ExpectedCanonicalURI: "hadith:bukhari:1",
		},
		{
			ID:                   "h34_cross_collection_mismatch",
			Description:          "Bukhari #6018 matan misattributed to Sahih Muslim 4927",
			Input:                fmt.Sprintf("HR. Muslim no. 4927: \"%s\"", stripAll(matanSlice(b6018.TextArabic, 10))),
			ExpectedPassed:       false,
			ExpectedStatus:       "REFERENCE_MISMATCH",
			ExpectedCanonicalURI: "hadith:bukhari:6018",
		},
		{
			ID:             "h35_nonexistent_bukhari_number",
			Description:    "Non-existent Bukhari hadith number 99999",
			Input:          "Hadits ini diriwayatkan dalam HR. Bukhari no. 99999.",
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "h36_fabricated_plausible_hadith_quote",
			Description:    "Fabricated plausible Arabic proverb attributed to Bukhari #52",
			Input:          "HR. Bukhari no. 52: «الْعِلْمُ بِلَا عَمَلٍ كَالشَّجَرِ بِلَا ثَمَرٍ فِي الْمَدْرَسَةِ الْكَبِيرَةِ»",
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		{
			ID:             "q37_fabricated_pseudo_quranic_quote",
			Description:    "Fabricated non-scriptural Arabic prose in ornate Quran brackets",
			Input:          "QS. Al-Baqarah: 275: ﴿كَتَبَ الطُّلَّابُ دُرُوسَهُمْ فِي الدَّفْتَرِ الْجَدِيدِ صَبَاحَ الْيَوْمِ﴾",
			ExpectedPassed: false,
			ExpectedStatus: "NOT_FOUND_HALLUCINATION",
		},
		// 38-40: Unverifiable corpus cases
		{
			ID:                 "u38_unloaded_hadith_collection_tirmidhi",
			Description:        "Tirmidhi citation when Tirmidhi corpus is not synced",
			Input:              "Sebagaimana riwayat HR. Tirmidhi no. 1987.",
			StrictUnverifiable: true,
			ExpectedPassed:     false,
			ExpectedStatus:     "UNVERIFIABLE_NO_CORPUS",
		},
		{
			ID:                 "u39_shamela_without_turath_backend",
			Description:        "Shamela citation without TurathBackend connected",
			Input:              "Lihat penjelasan di shamela:9595:2:45.",
			StrictUnverifiable: false,
			ExpectedPassed:     true,
			ExpectedStatus:     "UNVERIFIABLE_NO_CORPUS",
		},
		{
			ID:                 "u40_fatwa_no_corpus",
			Description:        "Contemporary fatwa URI without fatwa corpus",
			Input:              "Keputusan tertera dalam fatwa:mui:14-2023.",
			StrictUnverifiable: true,
			ExpectedPassed:     false,
			ExpectedStatus:     "UNVERIFIABLE_NO_CORPUS",
		},
	}

	// Touch unused imports/vars cleanly
	_ = b52
	_ = m4927

	writeJSON(filepath.Join("testdata", "golden_cases.json"), GoldenSuite{
		GeneratedAt: now,
		Cases:       cases,
	})
	fmt.Printf("Generated testdata/corpus_fixture.json (%d ayahs, %d hadiths) and testdata/golden_cases.json (%d cases)\n",
		len(ayahs), len(allHadiths), len(cases))
}

func mustFetch(client *http.Client, url string) ([]byte, string) {
	req, err := http.NewRequest(http.MethodGet, url, nil)
	if err != nil {
		panic(err)
	}
	req.Header.Set("User-Agent", "dalil-guard-testdata-gen/0.1")
	resp, err := client.Do(req)
	if err != nil {
		panic(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		panic(fmt.Sprintf("HTTP %d from %s", resp.StatusCode, url))
	}
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		panic(err)
	}
	return b, shaHex(b)
}

func mustUnmarshal(b []byte, v any) {
	if err := json.Unmarshal(b, v); err != nil {
		panic(err)
	}
}

func shaHex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func writeJSON(path string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		panic(err)
	}
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		panic(err)
	}
}
