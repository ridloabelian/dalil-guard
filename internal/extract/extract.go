// Package extract implements deterministic regex-based extraction and
// reference-quote pairing for Quran, Hadith, Shamela, and Fatwa citations
// across Indonesian, English, and Arabic texts.
package extract

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// Claim represents a single extracted citation reference, Arabic quotation, or paired claim.
type Claim struct {
	Kind        uri.Kind `json:"kind,omitempty"`
	RawText     string   `json:"raw_text"`
	ClaimedURI  string   `json:"claimed_uri,omitempty"`
	Surah       int      `json:"surah,omitempty"`
	Ayah        int      `json:"ayah,omitempty"`
	AyahEnd     int      `json:"ayah_end,omitempty"`
	Collection  string   `json:"collection,omitempty"`
	Number      string   `json:"number,omitempty"`
	BookID      string   `json:"book_id,omitempty"`
	Vol         int      `json:"vol,omitempty"`
	Page        int      `json:"page,omitempty"`
	Authority   string   `json:"authority,omitempty"`
	FatwaID     string   `json:"fatwa_id,omitempty"`
	Quote       string   `json:"quote,omitempty"`
	OrnateQuran bool     `json:"ornate_quran,omitempty"`
	Start       int      `json:"start"`
	End         int      `json:"end"`
}

var (
	// 1. Canonical URI references (allowing out-of-range surah/ayah so verifier flags hallucination).
	canonicalURIRe = regexp.MustCompile(`(?i)\b(quran|hadith|shamela|fatwa):([A-Za-z0-9_.\-]+):([0-9\x{0660}-\x{0669}A-Za-z0-9_\x{2013}-]+(?:\.[0-9\x{0660}-\x{0669}A-Za-z0-9_-]+)*)(?::([0-9\x{0660}-\x{0669}]+))?`)

	// 2. Numeric / shorthand Quran references: QS 2:275, Q.S. 2:275, Q 2:255, QS 112:1-4
	quranNumRe = regexp.MustCompile(`(?i)\b(?:Q\.?S\.?|QS|Q|Qur['’]?an|Al-Qur['’]?an)\s*[:.]?\s*([0-9\x{0660}-\x{0669}]{1,3})\s*[:\/]\s*([0-9\x{0660}-\x{0669}]{1,3})(?:\s*[-–]\s*([0-9\x{0660}-\x{0669}]{1,3}))?(?:\b|$|[^0-9\x{0660}-\x{0669}A-Za-z])`)

	// 3. Named Surah references (Latin): QS. Al-Baqarah: 275, Surah Al-Hujurat 49:13, QS. Al-Ikhlas: 1-4
	quranNamedRe = regexp.MustCompile(`(?i)\b(?:Q\.?S\.?|QS|Surah|Surat|Sura)\s+([A-Za-z][A-Za-z0-9'\-\s]{1,32}?)\s*(?:ayat|ayah|verse|v\.?|:|,)?\s*(?:([0-9\x{0660}-\x{0669}]{1,3})\s*:\s*)?([0-9\x{0660}-\x{0669}]{1,3})(?:\s*[-–]\s*([0-9\x{0660}-\x{0669}]{1,3}))?(?:\b|$|[^0-9\x{0660}-\x{0669}A-Za-z])`)

	// 4. Parenthesized/bracketed Surah:Ayah: (Al-Fatihah: 1), [الإخلاص: ١-٤]
	parenSurahRe = regexp.MustCompile(`[\(\[]\s*([^\d\(\)\[\]:\n]{2,32}?)\s*:\s*([0-9\x{0660}-\x{0669}]{1,3})(?:\s*[-–]\s*([0-9\x{0660}-\x{0669}]{1,3}))?\s*[\)\]]`)

	// 5. Explicit Arabic Surah reference: سورة الإخلاص آية ١ / سورة الإخلاص الآيات ١-٤
	arabicSurahRe = regexp.MustCompile(`سورة\s+([\p{Arabic}\s]{2,32}?)\s*(?:الآية|الآيات|آية|اية|آيات|ايات|رقم|:)?\s*([0-9\x{0660}-\x{0669}]{1,3})(?:\s*[-–]\s*([0-9\x{0660}-\x{0669}]{1,3}))?(?:\b|$|[^\p{Arabic}0-9\x{0660}-\x{0669}])`)

	// 6. Prefixed Hadith refs: HR. Bukhari no. 1, HR. Bukhari, no. 1, HR. Al-Bukhari (6018)
	hadithPrefixRe = regexp.MustCompile(`(?i)\b(?:H\.?R\.?|HR|Hadits(?:\s+Riwayat)?|Hadith|Riwayat)\s+([A-Za-z][A-Za-z\s'\-]{1,28}?)\s*(?:,\s*)?(?:\(\s*(?:no\.?|nomor|num\.?|number|hadith|#|:)?\s*([0-9\x{0660}-\x{0669}]+(?:\.[0-9\x{0660}-\x{0669}]+)?)\s*\)|(?:no\.?|nomor|num\.?|number|hadith|#|:)?\s*([0-9\x{0660}-\x{0669}]+(?:\.[0-9\x{0660}-\x{0669}]+)?)(?:\b|$|[^0-9\x{0660}-\x{0669}A-Za-z]))`)

	// 7. Named collection Hadith refs: Sahih al-Bukhari 6018, Sahih Muslim 93, Sunan ad-Darimi 12
	hadithNamedRe = regexp.MustCompile(`(?i)\b(Shahih(?:\s+al)?[\s\-]+Bukhari|Sahih(?:\s+al)?[\s\-]+Bukhari|Shahih\s+Muslim|Sahih\s+Muslim|Sunan\s+(?:Abu|Abi)\s+Dawud|Sunan\s+(?:Abu|Abi)\s+Daud|Jami['’]?\s+(?:at[\s\-]+)?Tirmidhi|Sunan\s+(?:at[\s\-]+)?Tirmidhi|Sunan\s+(?:an[\s\-]+)?Nasa['’]?i|Sunan\s+Ibn(?:u)?\s+Majah|Sunan\s+(?:ad[\s\-]+)?Darimi|Muwatta['’]?\s+Malik|Musnad\s+Ahmad|Arba['’]?in\s+(?:an[\s\-]+)?Nawawi|Hadit[hs]\s+(?:an[\s\-]+)?Nawawi)\s*(?:,\s*)?(?:\(\s*(?:no\.?|nomor|num\.?|number|hadith|#|:)?\s*([0-9\x{0660}-\x{0669}]+(?:\.[0-9\x{0660}-\x{0669}]+)?)\s*\)|(?:no\.?|nomor|num\.?|number|hadith|#|:)?\s*([0-9\x{0660}-\x{0669}]+(?:\.[0-9\x{0660}-\x{0669}]+)?)(?:\b|$|[^0-9\x{0660}-\x{0669}A-Za-z]))`)

	// 8. Arabic Hadith refs: صحيح البخاري رقم ١, سنن أبي داود رقم ١, رواه الترمذي رقم ١٩٨٧
	arabicHadithRe = regexp.MustCompile(`(صحيح\s+البخاري|صحيح\s+مسلم|سنن\s+[أا]بي\s+داود|سنن\s+الترمذي|جامع\s+الترمذي|سنن\s+النسائي|سنن\s+ابن\s+ماجه|سنن\s+الدارمي|موط[أا]\s+مالك|مسند\s+[أا]حمد|رواه\s+(?:البخاري|مسلم|(?:[أا]بو|[أا]بي)\s+داود|الترمذي|النسائي|ابن\s+ماجه|[أا]حمد|مالك))\s*(?:,\s*|،\s*)?(?:\(\s*(?:رقم|برقم|حديث|:)?\s*([0-9\x{0660}-\x{0669}]+(?:\.[0-9\x{0660}-\x{0669}]+)?)\s*\)|(?:رقم|برقم|حديث|:)?\s*([0-9\x{0660}-\x{0669}]+(?:\.[0-9\x{0660}-\x{0669}]+)?)(?:\b|$|[^\p{Arabic}0-9\x{0660}-\x{0669}]))`)

	// Quoted block extractors
	ornateRe     = regexp.MustCompile(`﴿([^﴾]+)﴾`)
	guillemetRe  = regexp.MustCompile(`«([^»]+)»`)
	straightQtRe = regexp.MustCompile(`"([^"\n]+)"`)
	smartQtRe    = regexp.MustCompile(`“([^”\n]+)”`)
	blockquoteRe = regexp.MustCompile(`(?m)^>\s*(.+)$`)
)

type refMatch struct {
	claim Claim
	prio  int
}

type quoteMatch struct {
	text        string
	start       int
	end         int
	ornate      bool
	arabicWords int
	totalWords  int
}

// Extract parses text and returns deterministic citation claims, pairing explicit
// references with nearby quoted matan/verses when present.
func Extract(text string) []Claim {
	if strings.TrimSpace(text) == "" {
		return nil
	}

	refs := extractRefs(text)
	quotes := extractQuotes(text)

	usedQuote := make([]bool, len(quotes))
	claims := make([]Claim, 0, len(refs)+len(quotes))

	for i, r := range refs {
		c := r.claim

		var nextRefStart = len(text)
		if i+1 < len(refs) {
			nextRefStart = refs[i+1].claim.Start
		}
		var prevRefEnd = 0
		if i > 0 {
			prevRefEnd = refs[i-1].claim.End
		}

		// Pair with closest unused quote in the same paragraph without crossing another ref.
		bestIdx := -1
		bestDist := 1 << 30

		for qi, q := range quotes {
			if usedQuote[qi] {
				continue
			}
			// Do not pair quotes from unrelated claims.
			if q.arabicWords == 0 && !((c.Kind == uri.KindHadith && q.totalWords >= 4) || (c.Kind == uri.KindFatwa && q.totalWords >= 3)) {
				continue
			}
			// Forward pairing: Ref followed by Quote within 140 bytes without crossing sentence/paragraph breaks.
			if q.start >= c.End && q.end <= nextRefStart {
				gap := q.start - c.End
				if gap <= 140 && !hasBreakBeforeQuote(text[c.End:q.start]) && gap < bestDist {
					bestIdx = qi
					bestDist = gap
				}
			}
			// Backward pairing: Quote followed by Ref within 80 bytes, e.g. ﴿...﴾ (Al-Fatihah: 1).
			if q.end <= c.Start && q.start >= prevRefEnd {
				gap := c.Start - q.end
				if gap <= 80 && !hasBreakAfterQuote(text[q.end:c.Start]) && gap < bestDist {
					bestIdx = qi
					bestDist = gap
				}
			}
		}

		if bestIdx >= 0 {
			q := quotes[bestIdx]
			usedQuote[bestIdx] = true
			c.Quote = q.text
			c.OrnateQuran = q.ornate
			if q.start < c.Start {
				c.Start = q.start
			}
			if q.end > c.End {
				c.End = q.end
			}
			c.RawText = text[c.Start:c.End]
		}
		claims = append(claims, c)
	}

	// Remaining unpaired Arabic quotes become standalone unreferenced claims.
	for qi, q := range quotes {
		if usedQuote[qi] {
			continue
		}
		if q.ornate && q.arabicWords >= 1 || q.arabicWords >= 2 {
			claims = append(claims, Claim{
				RawText:     text[q.start:q.end],
				Quote:       q.text,
				OrnateQuran: q.ornate,
				Start:       q.start,
				End:         q.end,
			})
		}
	}

	sort.Slice(claims, func(i, j int) bool {
		if claims[i].Start != claims[j].Start {
			return claims[i].Start < claims[j].Start
		}
		return claims[i].End < claims[j].End
	})
	return claims
}

func extractRefs(text string) []refMatch {
	var all []refMatch

	// 1. Canonical URIs (priority 10)
	for _, m := range canonicalURIRe.FindAllStringSubmatchIndex(text, -1) {
		raw := text[m[0]:m[1]]
		scheme := strings.ToLower(text[m[2]:m[3]])
		p1 := text[m[4]:m[5]]
		p2 := arabic.NormalizeDigits(text[m[6]:m[7]])
		p3 := ""
		if m[8] >= 0 && m[9] >= 0 {
			p3 = arabic.NormalizeDigits(text[m[8]:m[9]])
		}

		switch uri.Kind(scheme) {
		case uri.KindQuran:
			s, err1 := strconv.Atoi(p1)
			a, aEnd, ok := parseAyahOrRange(p2)
			if err1 == nil && ok {
				all = append(all, refMatch{
					prio: 10,
					claim: Claim{
						Kind:       uri.KindQuran,
						RawText:    raw,
						ClaimedURI: uri.FormatQuranRange(s, a, aEnd),
						Surah:      s,
						Ayah:       a,
						AyahEnd:    aEnd,
						Start:      m[0],
						End:        m[1],
					},
				})
			}
		case uri.KindHadith:
			col := uri.NormalizeCollection(p1)
			all = append(all, refMatch{
				prio: 10,
				claim: Claim{
					Kind:       uri.KindHadith,
					RawText:    raw,
					ClaimedURI: fmt.Sprintf("hadith:%s:%s", col, p2),
					Collection: col,
					Number:     p2,
					Start:      m[0],
					End:        m[1],
				},
			})
		case uri.KindShamela:
			if p3 != "" {
				v, err1 := strconv.Atoi(p2)
				p, err2 := strconv.Atoi(p3)
				if err1 == nil && err2 == nil {
					all = append(all, refMatch{
						prio: 10,
						claim: Claim{
							Kind:       uri.KindShamela,
							RawText:    raw,
							ClaimedURI: uri.FormatShamela(p1, v, p),
							BookID:     p1,
							Vol:        v,
							Page:       p,
							Start:      m[0],
							End:        m[1],
						},
					})
				}
			}
		case uri.KindFatwa:
			auth := strings.ToLower(p1)
			all = append(all, refMatch{
				prio: 10,
				claim: Claim{
					Kind:       uri.KindFatwa,
					RawText:    raw,
					ClaimedURI: fmt.Sprintf("fatwa:%s:%s", auth, p2),
					Authority:  auth,
					FatwaID:    p2,
					Start:      m[0],
					End:        m[1],
				},
			})
		}
	}

	// 2. Numeric Quran refs (priority 8)
	for _, m := range quranNumRe.FindAllStringSubmatchIndex(text, -1) {
		s, err1 := strconv.Atoi(arabic.NormalizeDigits(text[m[2]:m[3]]))
		a, err2 := strconv.Atoi(arabic.NormalizeDigits(text[m[4]:m[5]]))
		if err1 != nil || err2 != nil {
			continue
		}
		ayahEnd := 0
		end := m[5]
		if m[6] >= 0 && m[7] >= 0 {
			if eVal, err := strconv.Atoi(arabic.NormalizeDigits(text[m[6]:m[7]])); err == nil {
				ayahEnd = eVal
				end = m[7]
			}
		}
		all = append(all, refMatch{
			prio: 8,
			claim: Claim{
				Kind:       uri.KindQuran,
				RawText:    text[m[0]:end],
				ClaimedURI: uri.FormatQuranRange(s, a, ayahEnd),
				Surah:      s,
				Ayah:       a,
				AyahEnd:    ayahEnd,
				Start:      m[0],
				End:        end,
			},
		})
	}

	// 3. Named Surah refs (Latin, priority 7)
	for _, m := range quranNamedRe.FindAllStringSubmatchIndex(text, -1) {
		name := strings.TrimSpace(text[m[2]:m[3]])
		explicitSurah := 0
		if m[4] >= 0 && m[5] >= 0 {
			explicitSurah, _ = strconv.Atoi(arabic.NormalizeDigits(text[m[4]:m[5]]))
		}
		ayah, err := strconv.Atoi(arabic.NormalizeDigits(text[m[6]:m[7]]))
		if err != nil {
			continue
		}
		ayahEnd := 0
		end := m[7]
		if m[8] >= 0 && m[9] >= 0 {
			if eVal, err := strconv.Atoi(arabic.NormalizeDigits(text[m[8]:m[9]])); err == nil {
				ayahEnd = eVal
				end = m[9]
			}
		}
		surah, ok := corpus.ResolveSurahName(name)
		if !ok {
			if explicitSurah > 0 {
				surah = explicitSurah
			} else {
				continue
			}
		}
		all = append(all, refMatch{
			prio: 7,
			claim: Claim{
				Kind:       uri.KindQuran,
				RawText:    text[m[0]:end],
				ClaimedURI: uri.FormatQuranRange(surah, ayah, ayahEnd),
				Surah:      surah,
				Ayah:       ayah,
				AyahEnd:    ayahEnd,
				Start:      m[0],
				End:        end,
			},
		})
	}

	// 4. Parenthesized / bracketed Surah:Ayah (priority 6)
	for _, m := range parenSurahRe.FindAllStringSubmatchIndex(text, -1) {
		name := strings.TrimSpace(text[m[2]:m[3]])
		ayah, err := strconv.Atoi(arabic.NormalizeDigits(text[m[4]:m[5]]))
		if err != nil {
			continue
		}
		ayahEnd := 0
		if m[6] >= 0 && m[7] >= 0 {
			ayahEnd, _ = strconv.Atoi(arabic.NormalizeDigits(text[m[6]:m[7]]))
		}
		surah, ok := corpus.ResolveSurahName(name)
		if !ok {
			continue
		}
		all = append(all, refMatch{
			prio: 6,
			claim: Claim{
				Kind:       uri.KindQuran,
				RawText:    text[m[0]:m[1]],
				ClaimedURI: uri.FormatQuranRange(surah, ayah, ayahEnd),
				Surah:      surah,
				Ayah:       ayah,
				AyahEnd:    ayahEnd,
				Start:      m[0],
				End:        m[1],
			},
		})
	}

	// 5. Arabic Surah ref (priority 7)
	for _, m := range arabicSurahRe.FindAllStringSubmatchIndex(text, -1) {
		name := strings.TrimSpace(text[m[2]:m[3]])
		ayah, err := strconv.Atoi(arabic.NormalizeDigits(text[m[4]:m[5]]))
		if err != nil {
			continue
		}
		ayahEnd := 0
		end := m[5]
		if m[6] >= 0 && m[7] >= 0 {
			if eVal, err := strconv.Atoi(arabic.NormalizeDigits(text[m[6]:m[7]])); err == nil {
				ayahEnd = eVal
				end = m[7]
			}
		}
		surah, ok := corpus.ResolveSurahName(name)
		if !ok {
			continue
		}
		all = append(all, refMatch{
			prio: 7,
			claim: Claim{
				Kind:       uri.KindQuran,
				RawText:    text[m[0]:end],
				ClaimedURI: uri.FormatQuranRange(surah, ayah, ayahEnd),
				Surah:      surah,
				Ayah:       ayah,
				AyahEnd:    ayahEnd,
				Start:      m[0],
				End:        end,
			},
		})
	}

	// 6. Prefixed Hadith refs (priority 8)
	for _, m := range hadithPrefixRe.FindAllStringSubmatchIndex(text, -1) {
		rawCol := strings.TrimSpace(text[m[2]:m[3]])
		if !uri.IsKnownCollection(rawCol) {
			continue
		}
		col := uri.NormalizeCollection(rawCol)
		num, end := extractHadithNumAndEnd(text, m)
		if num == "" {
			continue
		}
		all = append(all, refMatch{
			prio: 8,
			claim: Claim{
				Kind:       uri.KindHadith,
				RawText:    text[m[0]:end],
				ClaimedURI: uri.FormatHadith(col, num),
				Collection: col,
				Number:     num,
				Start:      m[0],
				End:        end,
			},
		})
	}

	// 7. Named collection Hadith refs (priority 7)
	for _, m := range hadithNamedRe.FindAllStringSubmatchIndex(text, -1) {
		rawCol := strings.TrimSpace(text[m[2]:m[3]])
		col := uri.NormalizeCollection(rawCol)
		if col == "" {
			continue
		}
		num, end := extractHadithNumAndEnd(text, m)
		if num == "" {
			continue
		}
		all = append(all, refMatch{
			prio: 7,
			claim: Claim{
				Kind:       uri.KindHadith,
				RawText:    text[m[0]:end],
				ClaimedURI: uri.FormatHadith(col, num),
				Collection: col,
				Number:     num,
				Start:      m[0],
				End:        end,
			},
		})
	}

	// 8. Arabic Hadith refs (priority 7)
	for _, m := range arabicHadithRe.FindAllStringSubmatchIndex(text, -1) {
		rawCol := strings.TrimSpace(text[m[2]:m[3]])
		col := uri.NormalizeCollection(rawCol)
		if col == "" {
			continue
		}
		num, end := extractHadithNumAndEnd(text, m)
		if num == "" {
			continue
		}
		all = append(all, refMatch{
			prio: 7,
			claim: Claim{
				Kind:       uri.KindHadith,
				RawText:    text[m[0]:end],
				ClaimedURI: uri.FormatHadith(col, num),
				Collection: col,
				Number:     num,
				Start:      m[0],
				End:        end,
			},
		})
	}

	// Deduplicate overlapping references, keeping highest priority then longest span.
	sort.Slice(all, func(i, j int) bool {
		if all[i].prio != all[j].prio {
			return all[i].prio > all[j].prio
		}
		li := all[i].claim.End - all[i].claim.Start
		lj := all[j].claim.End - all[j].claim.Start
		if li != lj {
			return li > lj
		}
		return all[i].claim.Start < all[j].claim.Start
	})

	var kept []refMatch
	for _, cand := range all {
		overlaps := false
		for _, k := range kept {
			if cand.claim.Start < k.claim.End && cand.claim.End > k.claim.Start {
				overlaps = true
				break
			}
		}
		if !overlaps {
			kept = append(kept, cand)
		}
	}

	sort.Slice(kept, func(i, j int) bool {
		return kept[i].claim.Start < kept[j].claim.Start
	})
	return kept
}

func extractQuotes(text string) []quoteMatch {
	type rawQuote struct {
		inner  string
		start  int
		end    int
		ornate bool
		prio   int
	}
	var all []rawQuote

	collect := func(re *regexp.Regexp, ornate bool, prio int) {
		for _, m := range re.FindAllStringSubmatchIndex(text, -1) {
			inner := strings.TrimSpace(text[m[2]:m[3]])
			if inner == "" {
				continue
			}
			all = append(all, rawQuote{
				inner:  inner,
				start:  m[0],
				end:    m[1],
				ornate: ornate,
				prio:   prio,
			})
		}
	}

	collect(ornateRe, true, 10)
	collect(guillemetRe, false, 9)
	collect(smartQtRe, false, 8)
	collect(straightQtRe, false, 7)
	collect(blockquoteRe, false, 5)

	sort.Slice(all, func(i, j int) bool {
		if all[i].prio != all[j].prio {
			return all[i].prio > all[j].prio
		}
		return all[i].start < all[j].start
	})

	var out []quoteMatch
	for _, rq := range all {
		overlaps := false
		for _, k := range out {
			if rq.start < k.end && rq.end > k.start {
				overlaps = true
				break
			}
		}
		if overlaps {
			continue
		}
		arWords := 0
		for _, w := range arabic.Tokens(arabic.Normalize(rq.inner)) {
			if arabic.ArabicLetterCount(w) > 0 {
				arWords++
			}
		}
		totalWords := len(strings.Fields(rq.inner))
		out = append(out, quoteMatch{
			text:        rq.inner,
			start:       rq.start,
			end:         rq.end,
			ornate:      rq.ornate,
			arabicWords: arWords,
			totalWords:  totalWords,
		})
	}

	sort.Slice(out, func(i, j int) bool {
		return out[i].start < out[j].start
	})
	return out
}

func hasBreakBeforeQuote(gap string) bool {
	if strings.Contains(gap, "\n\n") {
		return true
	}
	if idx := strings.IndexByte(gap, '\n'); idx >= 0 {
		before := strings.TrimSpace(gap[:idx])
		after := strings.TrimSpace(gap[idx+1:])
		if before != "" && !strings.HasSuffix(before, ":") {
			return true
		}
		if after != "" && after != ">" {
			return true
		}
	}
	if idx := strings.IndexAny(gap, ".!?؟"); idx >= 0 {
		rest := strings.TrimSpace(gap[idx+1:])
		if len(rest) > 25 || strings.ContainsRune(rest, '\n') {
			return true
		}
	}
	return false
}

func hasBreakAfterQuote(gap string) bool {
	if strings.Contains(gap, "\n\n") || strings.ContainsRune(gap, '\n') {
		return true
	}
	return strings.ContainsAny(gap, ".!?؟")
}

func parseAyahOrRange(spec string) (start, end int, ok bool) {
	if idx := strings.IndexAny(spec, "-–"); idx >= 0 {
		_, sz := utf8.DecodeRuneInString(spec[idx:])
		a, err1 := strconv.Atoi(strings.TrimSpace(spec[:idx]))
		e, err2 := strconv.Atoi(strings.TrimSpace(spec[idx+sz:]))
		if err1 != nil || err2 != nil {
			return 0, 0, false
		}
		return a, e, true
	}
	a, err := strconv.Atoi(strings.TrimSpace(spec))
	if err != nil {
		return 0, 0, false
	}
	return a, 0, true
}

func extractHadithNumAndEnd(text string, m []int) (string, int) {
	if m[4] >= 0 && m[5] >= 0 {
		return arabic.NormalizeDigits(text[m[4]:m[5]]), m[1]
	}
	if m[6] >= 0 && m[7] >= 0 {
		return arabic.NormalizeDigits(text[m[6]:m[7]]), m[7]
	}
	return "", 0
}
