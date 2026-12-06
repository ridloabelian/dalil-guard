package verify

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/extract"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// Verifier performs deterministic citation verification against a local SQLite FTS5
// corpus store and optional pluggable TurathBackend and FatwaBackend adapters.
type Verifier struct {
	store  *corpus.Store
	turath corpus.TurathBackend
	fatwa  corpus.FatwaBackend
}

// New creates a Verifier backed by store and an optional turath backend (may be nil).
func New(store *corpus.Store, turath corpus.TurathBackend) *Verifier {
	return &Verifier{
		store:  store,
		turath: turath,
	}
}

// WithFatwaBackend attaches an optional FatwaBackend to the Verifier and returns it.
func (v *Verifier) WithFatwaBackend(fb corpus.FatwaBackend) *Verifier {
	v.fatwa = fb
	return v
}

// TurathBackend returns the configured TurathBackend, or nil if none is set.
func (v *Verifier) TurathBackend() corpus.TurathBackend {
	return v.turath
}

// FatwaBackend returns the configured FatwaBackend, or nil if none is set.
func (v *Verifier) FatwaBackend() corpus.FatwaBackend {
	return v.fatwa
}

// Store returns the underlying corpus store.
func (v *Verifier) Store() *corpus.Store {
	return v.store
}

// VerifyText extracts all Islamic citations and Arabic quotes from text and
// returns a deterministic verification report.
func (v *Verifier) VerifyText(ctx context.Context, text string, opts Options) Report {
	start := time.Now()
	claims := extract.Extract(text)
	results := make([]ClaimResult, 0, len(claims))

	var summary Summary
	hasHarakatErr := false
	sumScore := 0.0

	for _, c := range claims {
		res := v.verifyClaim(ctx, c, opts)
		results = append(results, res)
		sumScore += clamp01(res.TrustScore)
		if len(res.HarakatMismatches) > 0 {
			hasHarakatErr = true
		}
		switch res.Status {
		case StatusVerifiedExact:
			summary.VerifiedExact++
		case StatusVerifiedNormalized:
			summary.VerifiedNormalized++
		case StatusPartialTruncated:
			summary.PartialTruncated++
		case StatusReferenceMismatch:
			summary.ReferenceMismatch++
		case StatusNotFoundHallucination:
			summary.NotFoundHallucination++
		case StatusUnverifiableNoCorpus:
			summary.UnverifiableNoCorpus++
		}
	}

	overallScore := 1.0
	if len(results) > 0 {
		overallScore = clamp01(sumScore / float64(len(results)))
	}

	passed := summary.ReferenceMismatch == 0 && summary.NotFoundHallucination == 0
	if !opts.AllowPartial && summary.PartialTruncated > 0 {
		passed = false
	}
	if opts.StrictUnverifiable && summary.UnverifiableNoCorpus > 0 {
		passed = false
	}
	if opts.StrictHarakat && hasHarakatErr {
		passed = false
	}

	durMS := float64(time.Since(start).Microseconds()) / 1000.0
	if math.IsNaN(durMS) || math.IsInf(durMS, 0) || durMS < 0 {
		durMS = 0
	}

	return Report{
		Passed:     passed,
		TrustScore: round4(overallScore),
		ClaimCount: len(results),
		Summary:    summary,
		Claims:     results,
		DurationMS: round4(durMS),
		Options:    opts,
	}
}

// VerifyQuranQuote directly verifies a Quran quote (and optional surah/ayah/uri)
// for the verify_quran_quote MCP tool.
func (v *Verifier) VerifyQuranQuote(ctx context.Context, quote string, surah, ayah int, rawURI string) ClaimResult {
	trimmedURI := strings.TrimSpace(rawURI)
	c := extract.Claim{
		Kind:       uri.KindQuran,
		Quote:      strings.TrimSpace(quote),
		Surah:      surah,
		Ayah:       ayah,
		ClaimedURI: trimmedURI,
	}
	if trimmedURI != "" && (surah == 0 || ayah == 0) {
		if parsed, err := uri.Parse(trimmedURI); err == nil && parsed.Kind == uri.KindQuran {
			c.Surah = parsed.Surah
			c.Ayah = parsed.Ayah
			c.ClaimedURI = parsed.String()
		} else {
			for _, ex := range extract.Extract(trimmedURI) {
				if ex.Kind == uri.KindQuran {
					c.Surah = ex.Surah
					c.Ayah = ex.Ayah
					if ex.ClaimedURI != "" {
						c.ClaimedURI = ex.ClaimedURI
					}
					break
				}
			}
		}
	} else if c.Surah > 0 && c.Ayah > 0 {
		c.ClaimedURI = uri.FormatQuran(c.Surah, c.Ayah)
	}
	if c.Surah == 0 && c.Ayah == 0 && trimmedURI == "" && c.Quote != "" {
		return v.verifyUnreferencedQuote(ctx, c)
	}
	return v.verifyQuranClaim(ctx, c)
}

// VerifyHadithCitation directly verifies a Hadith citation (and optional quote)
// for the verify_hadith_citation MCP tool.
func (v *Verifier) VerifyHadithCitation(ctx context.Context, collection, number, quote string) ClaimResult {
	col := uri.NormalizeCollection(collection)
	num := strings.TrimSpace(arabic.NormalizeDigits(number))
	c := extract.Claim{
		Kind:       uri.KindHadith,
		Collection: col,
		Number:     num,
		ClaimedURI: uri.FormatHadith(col, num),
		Quote:      strings.TrimSpace(quote),
	}
	return v.verifyHadithClaim(ctx, c)
}

// LookupCanonicalURI resolves quran:, hadith:, shamela:, or fatwa: URIs cleanly.
func (v *Verifier) LookupCanonicalURI(ctx context.Context, rawURI string) (*LookupResult, error) {
	u, err := uri.Parse(rawURI)
	if err != nil {
		return nil, err
	}
	switch u.Kind {
	case uri.KindQuran:
		if !v.store.HasQuran(ctx) {
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindQuran,
				Note:  "Quran corpus is not loaded; run dalil-guard sync",
			}, nil
		}
		if u.AyahEnd > u.Ayah {
			if u.AyahEnd-u.Ayah > 50 {
				return &LookupResult{
					Found: false,
					URI:   u.String(),
					Kind:  uri.KindQuran,
					Note:  "Quran range exceeds maximum 50 ayahs",
				}, nil
			}
			ayahs, err := v.store.LookupQuranRange(ctx, u.Surah, u.Ayah, u.AyahEnd)
			if err != nil {
				return nil, err
			}
			if len(ayahs) != u.AyahEnd-u.Ayah+1 {
				return &LookupResult{
					Found: false,
					URI:   u.String(),
					Kind:  uri.KindQuran,
					Note:  "Surah/ayah range not found",
				}, nil
			}
			canon := combineQuranRange(ayahs, u.String())
			meta, _ := corpus.SurahMeta(u.Surah)
			return &LookupResult{
				Found:      true,
				URI:        canon.URI,
				Kind:       uri.KindQuran,
				Title:      fmt.Sprintf("%s (%s) %d:%d-%d", meta.NameSimple, meta.NameArabic, u.Surah, u.Ayah, u.AyahEnd),
				TextArabic: canon.TextUthmani,
				TextImlaei: canon.TextImlaei,
				Provenance: &Provenance{
					Source: "local-sqlite-fts5",
				},
			}, nil
		}
		q, err := v.store.LookupQuran(ctx, u.Surah, u.Ayah)
		if err != nil {
			return nil, err
		}
		if q == nil {
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindQuran,
				Note:  "Surah/ayah not found",
			}, nil
		}
		meta, _ := corpus.SurahMeta(u.Surah)
		return &LookupResult{
			Found:      true,
			URI:        q.URI,
			Kind:       uri.KindQuran,
			Title:      fmt.Sprintf("%s (%s) %d:%d", meta.NameSimple, meta.NameArabic, u.Surah, u.Ayah),
			TextArabic: q.TextUthmani,
			TextImlaei: q.TextImlaei,
			Provenance: &Provenance{
				Source: "local-sqlite-fts5",
				SHA256: q.SHA256,
			},
		}, nil

	case uri.KindHadith:
		hs, err := v.store.LookupHadith(ctx, u.Collection, u.Number)
		if err != nil {
			return nil, err
		}
		if len(hs) == 0 {
			note := "Hadith number not found"
			if !v.store.LoadedHadithCollections(ctx)[u.Collection] {
				note = fmt.Sprintf("Hadith collection %q is not loaded in local corpus", u.Collection)
			}
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindHadith,
				Note:  note,
			}, nil
		}
		h := hs[0]
		return &LookupResult{
			Found:       true,
			URI:         h.URI,
			Kind:        uri.KindHadith,
			Title:       fmt.Sprintf("%s #%s (arabic #%s)", h.Collection, h.HadithNumber, h.ArabicNumber),
			TextArabic:  h.TextArabic,
			TextEnglish: h.TextEN,
			BookName:    h.BookName,
			Provenance: &Provenance{
				Source: "local-sqlite-fts5",
				Detail: h.Grade,
			},
		}, nil

	case uri.KindShamela:
		if v.turath == nil {
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindShamela,
				Note:  "No TurathBackend configured",
			}, nil
		}
		p, err := v.turath.Lookup(ctx, u.BookID, u.Vol, u.Page)
		if err != nil {
			return nil, err
		}
		if p == nil {
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindShamela,
				Note:  "Passage not found in TurathBackend",
			}, nil
		}
		return &LookupResult{
			Found:      true,
			URI:        p.URI,
			Kind:       uri.KindShamela,
			Title:      p.Title,
			TextArabic: p.Text,
			Vol:        p.Vol,
			Page:       p.Page,
			Provenance: &Provenance{Source: p.Source},
		}, nil

	case uri.KindFatwa:
		if v.fatwa == nil {
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindFatwa,
				Note:  "No contemporary fatwa corpus loaded",
			}, nil
		}
		rec, err := v.fatwa.Lookup(ctx, u.Authority, u.ID)
		if err != nil {
			return nil, err
		}
		if rec == nil {
			return &LookupResult{
				Found: false,
				URI:   u.String(),
				Kind:  uri.KindFatwa,
				Note:  "Fatwa not found in FatwaBackend",
			}, nil
		}
		return &LookupResult{
			Found:       true,
			URI:         rec.URI,
			Kind:        uri.KindFatwa,
			Title:       fatwaDisplayTitle(rec),
			TextArabic:  rec.TitleAR,
			TextEnglish: rec.RulingSummary,
			Provenance:  fatwaProvenance(v.fatwa.Name(), rec),
		}, nil
	}
	return nil, fmt.Errorf("unsupported URI kind %q", u.Kind)
}

func (v *Verifier) verifyClaim(ctx context.Context, c extract.Claim, _ Options) ClaimResult {
	switch c.Kind {
	case uri.KindQuran:
		return v.verifyQuranClaim(ctx, c)
	case uri.KindHadith:
		return v.verifyHadithClaim(ctx, c)
	case uri.KindShamela:
		return v.verifyShamelaClaim(ctx, c)
	case uri.KindFatwa:
		return v.verifyFatwaClaim(ctx, c)
	default:
		return v.verifyUnreferencedQuote(ctx, c)
	}
}

func (v *Verifier) verifyQuranClaim(ctx context.Context, c extract.Claim) ClaimResult {
	base := ClaimResult{
		Kind:       uri.KindQuran,
		ClaimedURI: c.ClaimedURI,
		RawText:    c.RawText,
		Quote:      c.Quote,
		Span:       spanPtr(c),
	}

	if !v.store.HasQuran(ctx) {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = "Quran corpus not loaded in SQLite store"
		return base
	}

	if c.AyahEnd > 0 {
		return v.verifyQuranRangeClaim(ctx, c, base)
	}

	var canon *corpus.QuranAyah
	if c.Surah >= 1 && c.Surah <= 114 && c.Ayah >= 1 {
		var err error
		canon, err = v.store.LookupQuran(ctx, c.Surah, c.Ayah)
		if err != nil {
			base.Status = StatusUnverifiableNoCorpus
			base.TrustScore = 0.5
			base.Note = err.Error()
			return base
		}
	}

	// Out-of-range surah/ayah or ayah not found in corpus.
	if canon == nil {
		if c.Quote != "" {
			if matched, matchStatus := v.findExactOrPartialQuranMatch(ctx, c.Quote); matched != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = matched.URI
				base.MatchedText = matched.TextUthmani
				base.Provenance = quranProvenance(matched)
				base.Diff = fmt.Sprintf("claimed %s does not exist; quote matches %s (%s)", c.ClaimedURI, matched.URI, matchStatus)
				return base
			}
		}
		base.Status = StatusNotFoundHallucination
		base.TrustScore = 0.0
		base.Note = fmt.Sprintf("invalid or non-existent Quran reference %s", c.ClaimedURI)
		return base
	}

	// Reference-only citation (no quote).
	if strings.TrimSpace(c.Quote) == "" {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = canon.URI
		base.MatchedText = canon.TextUthmani
		base.Provenance = quranProvenance(canon)
		return base
	}

	// Quote + Reference present: evaluate exact -> normalized -> partial -> mismatch -> hallucination.
	if isExactQuranMatch(c.Quote, canon) {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = canon.URI
		base.MatchedText = bestQuranDisplayText(c.Quote, canon)
		base.Provenance = quranProvenance(canon)
		return base
	}

	qNorm := arabic.Normalize(c.Quote)
	if isNormalizedQuranMatch(c.Quote, qNorm, canon) {
		mismatches := bestQuranHarakatMismatches(c.Quote, canon)
		score := 0.95
		if len(mismatches) > 0 {
			score = math.Max(0.55, 0.90-0.10*float64(len(mismatches)))
		}
		base.Status = StatusVerifiedNormalized
		base.TrustScore = round4(score)
		base.CanonicalURI = canon.URI
		base.MatchedText = bestQuranDisplayText(c.Quote, canon)
		base.HarakatMismatches = mismatches
		base.Provenance = quranProvenance(canon)
		if len(mismatches) > 0 {
			base.Diff = fmt.Sprintf("%d harakat mismatch(es) detected", len(mismatches))
		}
		return base
	}

	if isPartialQuranMatch(qNorm, canon, c.OrnateQuran) {
		base.Status = StatusPartialTruncated
		base.TrustScore = 0.70
		base.CanonicalURI = canon.URI
		base.MatchedText = canon.TextUthmani
		base.Provenance = quranProvenance(canon)
		base.Diff = fmt.Sprintf("partial slice (%d of %d words)", len(arabic.Tokens(qNorm)), len(arabic.Tokens(canon.TextNormImlaei)))
		return base
	}

	// Check whether the exact/normalized/partial quote belongs to a DIFFERENT Quran ayah.
	if other, matchStatus := v.findExactOrPartialQuranMatch(ctx, c.Quote); other != nil && other.URI != canon.URI {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = other.URI
		base.MatchedText = other.TextUthmani
		base.Provenance = quranProvenance(other)
		base.Diff = fmt.Sprintf("claimed %s, actual text belongs to %s (%s)", canon.URI, other.URI, matchStatus)
		return base
	}

	// Also check if the quote actually came from a Hadith instead of Quran!
	if otherH, _ := v.findExactHadithMatch(ctx, c.Quote); otherH != nil {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = otherH.URI
		base.MatchedText = otherH.TextArabic
		base.Provenance = hadithProvenance(otherH)
		base.Diff = fmt.Sprintf("claimed %s (Quran), actual text belongs to %s (Hadith)", canon.URI, otherH.URI)
		return base
	}

	base.Status = StatusNotFoundHallucination
	base.TrustScore = 0.0
	base.MatchedText = canon.TextUthmani
	base.Provenance = quranProvenance(canon)
	base.Diff = arabic.WordDiff(qNorm, canon.TextNormImlaei)
	if base.Diff == "" {
		base.Diff = "quote diverges from canonical ayah"
	}
	return base
}

func (v *Verifier) verifyQuranRangeClaim(ctx context.Context, c extract.Claim, base ClaimResult) ClaimResult {
	validBounds := c.Surah >= 1 && c.Surah <= 114 && c.Ayah >= 1 && c.AyahEnd > c.Ayah && (c.AyahEnd-c.Ayah) <= 50
	var ayahs []corpus.QuranAyah
	if validBounds {
		var err error
		ayahs, err = v.store.LookupQuranRange(ctx, c.Surah, c.Ayah, c.AyahEnd)
		if err != nil {
			base.Status = StatusUnverifiableNoCorpus
			base.TrustScore = 0.5
			base.Note = err.Error()
			return base
		}
	}

	expectedCount := c.AyahEnd - c.Ayah + 1
	if !validBounds || len(ayahs) != expectedCount {
		if strings.TrimSpace(c.Quote) != "" {
			if matched, matchStatus := v.findExactOrPartialQuranMatch(ctx, c.Quote); matched != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = matched.URI
				base.MatchedText = matched.TextUthmani
				base.Provenance = quranProvenance(matched)
				base.Diff = fmt.Sprintf("claimed %s is invalid; quote matches %s (%s)", c.ClaimedURI, matched.URI, matchStatus)
				return base
			}
		}
		base.Status = StatusNotFoundHallucination
		base.TrustScore = 0.0
		base.Note = fmt.Sprintf("invalid or incomplete Quran range %s", c.ClaimedURI)
		return base
	}

	canon := combineQuranRange(ayahs, uri.FormatQuranRange(c.Surah, c.Ayah, c.AyahEnd))
	if strings.TrimSpace(c.Quote) == "" {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = canon.URI
		base.MatchedText = canon.TextUthmani
		base.Provenance = quranProvenance(&canon)
		return base
	}

	if isExactQuranMatch(c.Quote, &canon) {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = canon.URI
		base.MatchedText = bestQuranDisplayText(c.Quote, &canon)
		base.Provenance = quranProvenance(&canon)
		return base
	}

	qNorm := arabic.Normalize(c.Quote)
	qNormStripped := stripRangeAyahNumbers(qNorm, c.Ayah, c.AyahEnd)
	rawForCompare := c.Quote
	if qNormStripped != qNorm {
		rawForCompare = stripRangeAyahTokensRaw(c.Quote, c.Ayah, c.AyahEnd)
	}
	if isNormalizedQuranMatch(c.Quote, qNorm, &canon) ||
		(qNormStripped != "" && qNormStripped != qNorm && isNormalizedQuranMatch(rawForCompare, qNormStripped, &canon)) {
		mismatches := bestQuranHarakatMismatches(rawForCompare, &canon)
		score := 0.95
		if len(mismatches) > 0 {
			score = math.Max(0.55, 0.90-0.10*float64(len(mismatches)))
		}
		base.Status = StatusVerifiedNormalized
		base.TrustScore = round4(score)
		base.CanonicalURI = canon.URI
		base.MatchedText = bestQuranDisplayText(rawForCompare, &canon)
		base.HarakatMismatches = mismatches
		base.Provenance = quranProvenance(&canon)
		if len(mismatches) > 0 {
			base.Diff = fmt.Sprintf("%d harakat mismatch(es) detected", len(mismatches))
		}
		return base
	}

	if isPartialQuranMatch(qNormStripped, &canon, c.OrnateQuran) {
		base.Status = StatusPartialTruncated
		base.TrustScore = 0.70
		base.CanonicalURI = canon.URI
		base.MatchedText = canon.TextUthmani
		base.Provenance = quranProvenance(&canon)
		base.Diff = fmt.Sprintf("partial slice (%d of %d words)", len(arabic.Tokens(qNormStripped)), len(arabic.Tokens(canon.TextNormImlaei)))
		return base
	}

	if other, matchStatus := v.findExactOrPartialQuranMatch(ctx, c.Quote); other != nil {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = other.URI
		base.MatchedText = other.TextUthmani
		base.Provenance = quranProvenance(other)
		base.Diff = fmt.Sprintf("claimed %s, actual text belongs to %s (%s)", canon.URI, other.URI, matchStatus)
		return base
	}
	if otherH, _ := v.findExactHadithMatch(ctx, c.Quote); otherH != nil {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = otherH.URI
		base.MatchedText = otherH.TextArabic
		base.Provenance = hadithProvenance(otherH)
		base.Diff = fmt.Sprintf("claimed %s (Quran), actual text belongs to %s (Hadith)", canon.URI, otherH.URI)
		return base
	}

	base.Status = StatusNotFoundHallucination
	base.TrustScore = 0.0
	base.MatchedText = canon.TextUthmani
	base.Provenance = quranProvenance(&canon)
	base.Diff = arabic.WordDiff(qNormStripped, canon.TextNormImlaei)
	if base.Diff == "" {
		base.Diff = "quote diverges from canonical ayah range"
	}
	return base
}

func (v *Verifier) verifyHadithClaim(ctx context.Context, c extract.Claim) ClaimResult {
	col := uri.NormalizeCollection(c.Collection)
	num := strings.TrimSpace(arabic.NormalizeDigits(c.Number))
	base := ClaimResult{
		Kind:       uri.KindHadith,
		ClaimedURI: c.ClaimedURI,
		RawText:    c.RawText,
		Quote:      c.Quote,
		Span:       spanPtr(c),
	}

	loaded := v.store.LoadedHadithCollections(ctx)
	if !loaded[col] {
		// Even if the cited collection is not loaded, check if the quoted text belongs to a loaded source!
		if strings.TrimSpace(c.Quote) != "" {
			if otherH, _ := v.findExactHadithMatch(ctx, c.Quote); otherH != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = otherH.URI
				base.MatchedText = otherH.TextArabic
				base.Provenance = hadithProvenance(otherH)
				base.Diff = fmt.Sprintf("claimed %s, actual text matches %s", c.ClaimedURI, otherH.URI)
				return base
			}
			if otherQ, _ := v.findExactOrPartialQuranMatch(ctx, c.Quote); otherQ != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = otherQ.URI
				base.MatchedText = otherQ.TextUthmani
				base.Provenance = quranProvenance(otherQ)
				base.Diff = fmt.Sprintf("claimed %s, actual text is Quran %s", c.ClaimedURI, otherQ.URI)
				return base
			}
		}
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = fmt.Sprintf("hadith collection %q is not loaded in local corpus", col)
		return base
	}

	records, err := v.store.LookupHadith(ctx, col, num)
	if err != nil {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = err.Error()
		return base
	}

	if len(records) == 0 {
		if strings.TrimSpace(c.Quote) != "" {
			if otherH, _ := v.findExactHadithMatch(ctx, c.Quote); otherH != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = otherH.URI
				base.MatchedText = otherH.TextArabic
				base.Provenance = hadithProvenance(otherH)
				base.Diff = fmt.Sprintf("claimed %s not found; text matches %s", c.ClaimedURI, otherH.URI)
				return base
			}
			if otherQ, _ := v.findExactOrPartialQuranMatch(ctx, c.Quote); otherQ != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = otherQ.URI
				base.MatchedText = otherQ.TextUthmani
				base.Provenance = quranProvenance(otherQ)
				base.Diff = fmt.Sprintf("claimed %s (Hadith) not found; text is Quran %s", c.ClaimedURI, otherQ.URI)
				return base
			}
		}
		base.Status = StatusNotFoundHallucination
		base.TrustScore = 0.0
		base.Note = fmt.Sprintf("hadith %s:%s not found in corpus", col, num)
		return base
	}

	// Reference-only citation.
	if strings.TrimSpace(c.Quote) == "" {
		rec := records[0]
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = rec.URI
		base.MatchedText = rec.TextArabic
		base.Provenance = hadithProvenance(&rec)
		return base
	}

	// Quote + Reference: check all candidate records (e.g. sub-narrations under same arabic_number_base).
	for i := range records {
		rec := &records[i]
		if matchHadithExact(c.Quote, rec) {
			base.Status = StatusVerifiedExact
			base.TrustScore = 1.0
			base.CanonicalURI = rec.URI
			base.MatchedText = rec.TextArabic
			base.Provenance = hadithProvenance(rec)
			return base
		}
	}
	for i := range records {
		rec := &records[i]
		if matchHadithNormalized(c.Quote, rec) {
			base.Status = StatusVerifiedNormalized
			base.TrustScore = 0.95
			base.CanonicalURI = rec.URI
			base.MatchedText = rec.TextArabic
			if base.MatchedText == "" {
				base.MatchedText = rec.TextEN
			}
			base.Provenance = hadithProvenance(rec)
			return base
		}
	}

	// Check if quote matches a DIFFERENT Hadith or Quran ayah.
	if otherH, _ := v.findExactHadithMatch(ctx, c.Quote); otherH != nil {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = otherH.URI
		base.MatchedText = otherH.TextArabic
		base.Provenance = hadithProvenance(otherH)
		base.Diff = fmt.Sprintf("claimed %s, actual matan belongs to %s", c.ClaimedURI, otherH.URI)
		return base
	}
	if otherQ, _ := v.findExactOrPartialQuranMatch(ctx, c.Quote); otherQ != nil {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = otherQ.URI
		base.MatchedText = otherQ.TextUthmani
		base.Provenance = quranProvenance(otherQ)
		base.Diff = fmt.Sprintf("claimed %s (Hadith), actual text belongs to %s (Quran)", c.ClaimedURI, otherQ.URI)
		return base
	}

	qNorm := arabic.Normalize(c.Quote)
	rec := records[0]
	base.Status = StatusNotFoundHallucination
	base.TrustScore = 0.0
	base.MatchedText = rec.TextArabic
	base.Provenance = hadithProvenance(&rec)
	if qNorm != "" && rec.TextNorm != "" {
		_, bestWin := arabic.BestWindowSimilarity(qNorm, rec.TextNorm)
		if bestWin != "" {
			base.Diff = arabic.WordDiff(qNorm, bestWin)
		} else {
			base.Diff = arabic.WordDiff(qNorm, rec.TextNorm)
		}
	}
	if base.Diff == "" {
		base.Diff = "quoted matan does not match cited hadith"
	}
	return base
}

func (v *Verifier) verifyShamelaClaim(ctx context.Context, c extract.Claim) ClaimResult {
	base := ClaimResult{
		Kind:       uri.KindShamela,
		ClaimedURI: c.ClaimedURI,
		RawText:    c.RawText,
		Quote:      c.Quote,
		Span:       spanPtr(c),
	}
	if v.turath == nil {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = "No TurathBackend configured (--turath-db or --turath-url)"
		return base
	}

	p, err := v.turath.Lookup(ctx, c.BookID, c.Vol, c.Page)
	if err != nil {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = err.Error()
		return base
	}
	if p == nil {
		if strings.TrimSpace(c.Quote) != "" {
			if other, _ := v.findTurathMatch(ctx, c.Quote); other != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = other.URI
				base.MatchedText = other.Text
				base.Provenance = &Provenance{Source: other.Source, Attribution: other.Title}
				base.Diff = fmt.Sprintf("claimed %s not found; text found in %s", c.ClaimedURI, other.URI)
				return base
			}
		}
		base.Status = StatusNotFoundHallucination
		base.TrustScore = 0.0
		base.Note = fmt.Sprintf("passage %s not found in TurathBackend", c.ClaimedURI)
		return base
	}

	if strings.TrimSpace(c.Quote) == "" {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = p.URI
		base.MatchedText = p.Text
		base.Provenance = &Provenance{Source: p.Source, Attribution: p.Title}
		return base
	}

	if p.Text != "" && arabic.HasHarakat(c.Quote) && strings.Contains(arabic.StripWaqf(p.Text), arabic.StripWaqf(c.Quote)) {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = p.URI
		base.MatchedText = p.Text
		base.Provenance = &Provenance{Source: p.Source, Attribution: p.Title}
		return base
	}

	qNorm := arabic.Normalize(c.Quote)
	pNorm := p.TextNorm
	if pNorm == "" {
		pNorm = arabic.Normalize(p.Text)
	}
	if qNorm != "" && arabic.ContainsWordSequence(pNorm, qNorm) {
		base.Status = StatusVerifiedNormalized
		base.TrustScore = 0.95
		base.CanonicalURI = p.URI
		base.MatchedText = p.Text
		base.Provenance = &Provenance{Source: p.Source, Attribution: p.Title}
		return base
	}

	if other, _ := v.findTurathMatch(ctx, c.Quote); other != nil && other.URI != p.URI {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = other.URI
		base.MatchedText = other.Text
		base.Provenance = &Provenance{Source: other.Source, Attribution: other.Title}
		base.Diff = fmt.Sprintf("claimed %s, actual text belongs to %s", p.URI, other.URI)
		return base
	}

	base.Status = StatusNotFoundHallucination
	base.TrustScore = 0.0
	base.MatchedText = p.Text
	base.Provenance = &Provenance{Source: p.Source, Attribution: p.Title}
	base.Diff = "quoted text does not match Turats passage"
	return base
}

func (v *Verifier) verifyFatwaClaim(ctx context.Context, c extract.Claim) ClaimResult {
	base := ClaimResult{
		Kind:       uri.KindFatwa,
		ClaimedURI: c.ClaimedURI,
		RawText:    c.RawText,
		Quote:      c.Quote,
		Span:       spanPtr(c),
	}
	if v.fatwa == nil {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = "No contemporary fatwa authority corpus loaded"
		return base
	}

	rec, err := v.fatwa.Lookup(ctx, c.Authority, c.FatwaID)
	if err != nil {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = err.Error()
		return base
	}
	if rec == nil {
		if strings.TrimSpace(c.Quote) != "" {
			if other := v.findFatwaMatch(ctx, c.Quote); other != nil {
				base.Status = StatusReferenceMismatch
				base.TrustScore = 0.25
				base.CanonicalURI = other.URI
				base.MatchedText = fatwaMatchedText(other)
				base.Provenance = fatwaProvenance(v.fatwa.Name(), other)
				base.Diff = fmt.Sprintf("claimed %s not found; quote matches %s", c.ClaimedURI, other.URI)
				return base
			}
		}
		base.Status = StatusNotFoundHallucination
		base.TrustScore = 0.0
		base.Note = fmt.Sprintf("fatwa %s not found in %s", c.ClaimedURI, v.fatwa.Name())
		return base
	}

	if strings.TrimSpace(c.Quote) == "" {
		base.Status = StatusVerifiedExact
		base.TrustScore = 1.0
		base.CanonicalURI = rec.URI
		base.MatchedText = fatwaMatchedText(rec)
		base.Provenance = fatwaProvenance(v.fatwa.Name(), rec)
		return base
	}

	if matchFatwaQuote(c.Quote, rec) {
		base.Status = StatusVerifiedNormalized
		base.TrustScore = 0.95
		base.CanonicalURI = rec.URI
		base.MatchedText = fatwaMatchedText(rec)
		base.Provenance = fatwaProvenance(v.fatwa.Name(), rec)
		return base
	}

	if other := v.findFatwaMatch(ctx, c.Quote); other != nil && other.URI != rec.URI {
		base.Status = StatusReferenceMismatch
		base.TrustScore = 0.25
		base.CanonicalURI = other.URI
		base.MatchedText = fatwaMatchedText(other)
		base.Provenance = fatwaProvenance(v.fatwa.Name(), other)
		base.Diff = fmt.Sprintf("claimed %s, quote matches %s", rec.URI, other.URI)
		return base
	}

	base.Status = StatusNotFoundHallucination
	base.TrustScore = 0.0
	base.MatchedText = fatwaMatchedText(rec)
	base.Provenance = fatwaProvenance(v.fatwa.Name(), rec)
	base.Diff = "quoted text does not match cited fatwa"
	return base
}

func (v *Verifier) verifyUnreferencedQuote(ctx context.Context, c extract.Claim) ClaimResult {
	base := ClaimResult{
		RawText: c.RawText,
		Quote:   c.Quote,
		Span:    spanPtr(c),
	}
	hasQuran := v.store.HasQuran(ctx)
	hasHadith := len(v.store.LoadedHadithCollections(ctx)) > 0
	if !hasQuran && !hasHadith && v.turath == nil {
		base.Status = StatusUnverifiableNoCorpus
		base.TrustScore = 0.5
		base.Note = "No local corpus loaded"
		return base
	}

	qNorm := arabic.Normalize(c.Quote)
	qWords := arabic.Tokens(qNorm)

	// 1. Search Quran FTS5
	var bestCandidate *corpus.QuranAyah
	var bestSim float64
	if hasQuran && qNorm != "" {
		cands, err := v.store.SearchQuranFTS(ctx, qNorm, 8)
		if err == nil {
			for i := range cands {
				cand := &cands[i]
				if isExactQuranMatch(c.Quote, cand) {
					base.Kind = uri.KindQuran
					base.Status = StatusVerifiedExact
					base.TrustScore = 1.0
					base.CanonicalURI = cand.URI
					base.MatchedText = bestQuranDisplayText(c.Quote, cand)
					base.Provenance = quranProvenance(cand)
					return base
				}
				if isNormalizedQuranMatch(c.Quote, qNorm, cand) {
					mismatches := bestQuranHarakatMismatches(c.Quote, cand)
					score := 0.95
					if len(mismatches) > 0 {
						score = math.Max(0.55, 0.90-0.10*float64(len(mismatches)))
					}
					base.Kind = uri.KindQuran
					base.Status = StatusVerifiedNormalized
					base.TrustScore = round4(score)
					base.CanonicalURI = cand.URI
					base.MatchedText = bestQuranDisplayText(c.Quote, cand)
					base.HarakatMismatches = mismatches
					base.Provenance = quranProvenance(cand)
					return base
				}
				sim := arabic.Similarity(qNorm, cand.TextNormImlaei)
				if sim > bestSim {
					bestSim = sim
					bestCandidate = cand
				}
			}
			for i := range cands {
				cand := &cands[i]
				if isPartialQuranMatch(qNorm, cand, c.OrnateQuran) {
					base.Kind = uri.KindQuran
					base.Status = StatusPartialTruncated
					base.TrustScore = 0.70
					base.CanonicalURI = cand.URI
					base.MatchedText = cand.TextUthmani
					base.Provenance = quranProvenance(cand)
					base.Diff = fmt.Sprintf("partial unreferenced slice (%d of %d words)", len(qWords), len(arabic.Tokens(cand.TextNormImlaei)))
					return base
				}
			}
		}
	}

	// 2. Search Hadith FTS5
	if hasHadith && qNorm != "" {
		if hMatch, exact := v.findExactHadithMatch(ctx, c.Quote); hMatch != nil {
			base.Kind = uri.KindHadith
			base.CanonicalURI = hMatch.URI
			base.MatchedText = hMatch.TextArabic
			base.Provenance = hadithProvenance(hMatch)
			if exact {
				base.Status = StatusVerifiedExact
				base.TrustScore = 1.0
			} else {
				base.Status = StatusVerifiedNormalized
				base.TrustScore = 0.95
			}
			return base
		}
	}

	// 3. Search TurathBackend
	if v.turath != nil && qNorm != "" {
		if pMatch, exact := v.findTurathMatch(ctx, c.Quote); pMatch != nil {
			base.Kind = uri.KindShamela
			base.CanonicalURI = pMatch.URI
			base.MatchedText = pMatch.Text
			base.Provenance = &Provenance{Source: pMatch.Source, Attribution: pMatch.Title}
			if exact {
				base.Status = StatusVerifiedExact
				base.TrustScore = 1.0
			} else {
				base.Status = StatusVerifiedNormalized
				base.TrustScore = 0.90
			}
			return base
		}
	}

	base.Status = StatusNotFoundHallucination
	base.TrustScore = 0.0
	if bestCandidate != nil && bestSim >= 0.70 {
		base.MatchedText = bestCandidate.TextUthmani
		base.Diff = fmt.Sprintf("near %s (sim=%.2f): %s", bestCandidate.URI, bestSim, arabic.WordDiff(qNorm, bestCandidate.TextNormImlaei))
	} else {
		base.Diff = "no matching passage found in verified local corpora"
	}
	return base
}

func (v *Verifier) findExactOrPartialQuranMatch(ctx context.Context, quote string) (*corpus.QuranAyah, Status) {
	if !v.store.HasQuran(ctx) {
		return nil, ""
	}
	qNorm := arabic.Normalize(quote)
	if qNorm == "" {
		return nil, ""
	}
	cands, err := v.store.SearchQuranFTS(ctx, qNorm, 8)
	if err != nil {
		return nil, ""
	}
	for i := range cands {
		if isExactQuranMatch(quote, &cands[i]) {
			return &cands[i], StatusVerifiedExact
		}
	}
	for i := range cands {
		if isNormalizedQuranMatch(quote, qNorm, &cands[i]) {
			return &cands[i], StatusVerifiedNormalized
		}
	}
	for i := range cands {
		if isPartialQuranMatch(qNorm, &cands[i], false) {
			return &cands[i], StatusPartialTruncated
		}
	}
	return nil, ""
}

func (v *Verifier) findExactHadithMatch(ctx context.Context, quote string) (*corpus.HadithRecord, bool) {
	qNorm := arabic.Normalize(quote)
	if qNorm == "" {
		return nil, false
	}
	cands, err := v.store.SearchHadithFTS(ctx, qNorm, "", 8)
	if err != nil {
		return nil, false
	}
	for i := range cands {
		if matchHadithExact(quote, &cands[i]) {
			return &cands[i], true
		}
	}
	for i := range cands {
		if matchHadithNormalized(quote, &cands[i]) {
			return &cands[i], false
		}
	}
	return nil, false
}

func (v *Verifier) findTurathMatch(ctx context.Context, quote string) (*corpus.TurathPassage, bool) {
	if v.turath == nil {
		return nil, false
	}
	qNorm := arabic.Normalize(quote)
	if qNorm == "" {
		return nil, false
	}
	cands, err := v.turath.Search(ctx, qNorm, 5)
	if err != nil {
		return nil, false
	}
	for i := range cands {
		if cands[i].Text != "" && strings.Contains(arabic.StripWaqf(cands[i].Text), arabic.StripWaqf(quote)) {
			return &cands[i], true
		}
	}
	for i := range cands {
		pNorm := cands[i].TextNorm
		if pNorm == "" {
			pNorm = arabic.Normalize(cands[i].Text)
		}
		if arabic.ContainsWordSequence(pNorm, qNorm) {
			return &cands[i], false
		}
	}
	return nil, false
}

func isExactQuranMatch(quote string, canon *corpus.QuranAyah) bool {
	qClean := arabic.StripWaqf(quote)
	if qClean == "" {
		return false
	}
	if qClean == arabic.StripWaqf(canon.TextUthmani) {
		return true
	}
	if canon.TextImlaei != "" && qClean == arabic.StripWaqf(canon.TextImlaei) {
		return true
	}
	return false
}

func isNormalizedQuranMatch(rawQuote, qNorm string, canon *corpus.QuranAyah) bool {
	if qNorm == "" {
		return false
	}
	if qNorm == canon.TextNormImlaei || qNorm == canon.TextNormUthmani {
		return true
	}
	fallback := arabic.UthmaniFallbackNorm(rawQuote)
	return fallback != "" && (fallback == canon.TextNormImlaei || fallback == canon.TextNormUthmani)
}

func isPartialQuranMatch(qNorm string, canon *corpus.QuranAyah, ornate bool) bool {
	qWords := arabic.Tokens(qNorm)
	minWords := 3
	if ornate {
		minWords = 2
	}
	if len(qWords) < minWords {
		return false
	}
	cImlWords := arabic.Tokens(canon.TextNormImlaei)
	cUthWords := arabic.Tokens(canon.TextNormUthmani)
	if len(qWords) >= len(cImlWords) && len(qWords) >= len(cUthWords) {
		return false
	}
	return arabic.ContainsWordSequence(canon.TextNormImlaei, qNorm) ||
		arabic.ContainsWordSequence(canon.TextNormUthmani, qNorm)
}

func bestQuranDisplayText(quote string, canon *corpus.QuranAyah) string {
	if canon.TextImlaei != "" && arabic.StripWaqf(quote) == arabic.StripWaqf(canon.TextImlaei) {
		return canon.TextImlaei
	}
	return canon.TextUthmani
}

func bestQuranHarakatMismatches(quote string, canon *corpus.QuranAyah) []arabic.HarakatMismatch {
	if !arabic.HasHarakat(quote) {
		return nil
	}
	mU := arabic.CompareHarakat(quote, canon.TextUthmani)
	if len(mU) == 0 {
		return nil
	}
	if canon.TextImlaei != "" {
		mI := arabic.CompareHarakat(quote, canon.TextImlaei)
		if len(mI) == 0 {
			return nil
		}
		if len(mI) < len(mU) {
			return mI
		}
	}
	return mU
}

func matchHadithExact(quote string, rec *corpus.HadithRecord) bool {
	qClean := arabic.StripWaqf(quote)
	if qClean == "" || rec.TextArabic == "" {
		return false
	}
	if !arabic.HasHarakat(qClean) {
		return false
	}
	cClean := arabic.StripWaqf(rec.TextArabic)
	qNorm := arabic.Normalize(quote)
	qWords := arabic.Tokens(qNorm)
	if len(qWords) == 0 {
		return false
	}
	if qClean == cClean {
		return true
	}
	if len(qWords) < 3 {
		return false
	}
	return containsExactWordSlice(cClean, qClean)
}

func containsExactWordSlice(haystack, needle string) bool {
	hTokens := splitExactArabicWords(haystack)
	nTokens := splitExactArabicWords(needle)
	if len(nTokens) == 0 || len(nTokens) > len(hTokens) {
		return false
	}
	for i := 0; i <= len(hTokens)-len(nTokens); i++ {
		match := true
		for j := 0; j < len(nTokens); j++ {
			if hTokens[i+j] != nTokens[j] {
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

func splitExactArabicWords(s string) []string {
	fields := strings.Fields(s)
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		cleaned := strings.TrimFunc(f, func(r rune) bool {
			return unicode.IsPunct(r) || unicode.IsSymbol(r)
		})
		if cleaned != "" {
			out = append(out, cleaned)
		}
	}
	return out
}

func combineQuranRange(ayahs []corpus.QuranAyah, rangeURI string) corpus.QuranAyah {
	uth := make([]string, 0, len(ayahs))
	iml := make([]string, 0, len(ayahs))
	normU := make([]string, 0, len(ayahs))
	normI := make([]string, 0, len(ayahs))
	allHaveImlaei := true
	for _, a := range ayahs {
		uth = append(uth, a.TextUthmani)
		if a.TextImlaei == "" {
			allHaveImlaei = false
		}
		iml = append(iml, a.TextImlaei)
		normU = append(normU, a.TextNormUthmani)
		normI = append(normI, a.TextNormImlaei)
	}
	joinedIml := ""
	if allHaveImlaei {
		joinedIml = strings.Join(iml, " ")
	}
	return corpus.QuranAyah{
		URI:             rangeURI,
		Surah:           ayahs[0].Surah,
		Ayah:            ayahs[0].Ayah,
		TextUthmani:     strings.Join(uth, " "),
		TextImlaei:      joinedIml,
		TextNormUthmani: strings.Join(normU, " "),
		TextNormImlaei:  strings.Join(normI, " "),
	}
}

func stripRangeAyahNumbers(qNorm string, start, end int) string {
	tokens := strings.Fields(qNorm)
	kept := make([]string, 0, len(tokens))
	for _, tok := range tokens {
		if n, err := strconv.Atoi(tok); err == nil && n >= start && n <= end {
			continue
		}
		kept = append(kept, tok)
	}
	return strings.Join(kept, " ")
}

var rangeMarkerRe = regexp.MustCompile(`[﴿\(\[]\s*([0-9\x{0660}-\x{0669}]+)\s*[﴾\)\]]`)

func stripRangeAyahTokensRaw(raw string, start, end int) string {
	cleaned := rangeMarkerRe.ReplaceAllStringFunc(raw, func(m string) string {
		sub := rangeMarkerRe.FindStringSubmatch(m)
		if len(sub) == 2 {
			if n, err := strconv.Atoi(arabic.NormalizeDigits(sub[1])); err == nil && n >= start && n <= end {
				return " "
			}
		}
		return m
	})
	fields := strings.Fields(cleaned)
	kept := make([]string, 0, len(fields))
	for _, f := range fields {
		normNum := arabic.NormalizeDigits(strings.Trim(f, "()[]{}﴿﴾.,،"))
		if n, err := strconv.Atoi(normNum); err == nil && n >= start && n <= end {
			continue
		}
		kept = append(kept, f)
	}
	return strings.Join(kept, " ")
}

func matchHadithNormalized(quote string, rec *corpus.HadithRecord) bool {
	qNorm := arabic.Normalize(quote)
	if qNorm != "" && rec.TextNorm != "" {
		qWords := arabic.Tokens(qNorm)
		if len(qWords) >= 3 && arabic.ContainsWordSequence(rec.TextNorm, qNorm) {
			return true
		}
		if qNorm == rec.TextNorm {
			return true
		}
	}
	// English matan verification (when English edition was synced).
	if rec.TextEN != "" {
		qEn := normalizeLatinWords(quote)
		if len(strings.Fields(qEn)) >= 4 && strings.Contains(normalizeLatinWords(rec.TextEN), qEn) {
			return true
		}
	}
	return false
}

func normalizeLatinWords(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func quranProvenance(q *corpus.QuranAyah) *Provenance {
	return &Provenance{
		Source: "quran",
		SHA256: q.SHA256,
		Detail: q.URI,
	}
}

func hadithProvenance(h *corpus.HadithRecord) *Provenance {
	detail := fmt.Sprintf("%s #%s", h.Collection, h.HadithNumber)
	if h.ArabicNumber != "" {
		detail += fmt.Sprintf(" (arabic #%s)", h.ArabicNumber)
	}
	if h.BookName != "" {
		detail += " - " + h.BookName
	}
	return &Provenance{
		Source: "hadith:" + h.Collection,
		Detail: detail,
	}
}

func (v *Verifier) findFatwaMatch(ctx context.Context, quote string) *corpus.FatwaRecord {
	if v.fatwa == nil || strings.TrimSpace(quote) == "" {
		return nil
	}
	cands, err := v.fatwa.Search(ctx, quote, 5)
	if err != nil {
		return nil
	}
	for i := range cands {
		if matchFatwaQuote(quote, &cands[i]) {
			return &cands[i]
		}
	}
	return nil
}

func matchFatwaQuote(quote string, rec *corpus.FatwaRecord) bool {
	trimmed := strings.TrimSpace(quote)
	if trimmed == "" || rec == nil {
		return false
	}
	if arabic.ArabicLetterCount(trimmed) > 0 {
		qAr := arabic.Normalize(trimmed)
		if qAr != "" {
			qWords := arabic.Tokens(qAr)
			tAr := arabic.Normalize(rec.TitleAR)
			if tAr != "" && (qAr == tAr || (len(qWords) >= 2 && arabic.ContainsWordSequence(tAr, qAr))) {
				return true
			}
			sAr := arabic.Normalize(rec.RulingSummary)
			if sAr != "" && len(qWords) >= 2 && arabic.ContainsWordSequence(sAr, qAr) {
				return true
			}
		}
	}
	if !hasLatinAlnum(trimmed) {
		return false
	}
	qLat := normalizeLatinWords(trimmed)
	if qLat == "" {
		return false
	}
	for _, exactField := range []string{rec.TitleID, rec.TitleEN, rec.OfficialNumber} {
		fLat := normalizeLatinWords(exactField)
		if fLat != "" && qLat == fLat {
			return true
		}
	}
	if len(strings.Fields(qLat)) >= 3 {
		paddedQ := " " + qLat + " "
		for _, field := range []string{rec.TitleID, rec.TitleEN, rec.RulingSummary, rec.OfficialNumber} {
			fLat := normalizeLatinWords(field)
			if fLat != "" && strings.Contains(" "+fLat+" ", paddedQ) {
				return true
			}
		}
	}
	return false
}

func hasLatinAlnum(s string) bool {
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			return true
		}
	}
	return false
}

func fatwaDisplayTitle(rec *corpus.FatwaRecord) string {
	title := rec.TitleID
	if title == "" {
		title = rec.TitleEN
	} else if rec.TitleEN != "" && rec.TitleEN != rec.TitleID {
		title = rec.TitleID + " / " + rec.TitleEN
	}
	if rec.OfficialNumber != "" {
		if title != "" {
			return rec.OfficialNumber + " — " + title
		}
		return rec.OfficialNumber
	}
	return title
}

func fatwaMatchedText(rec *corpus.FatwaRecord) string {
	if rec.RulingSummary != "" {
		return rec.RulingSummary
	}
	if rec.TitleID != "" {
		return rec.TitleID
	}
	return rec.TitleEN
}

func fatwaProvenance(source string, rec *corpus.FatwaRecord) *Provenance {
	if source == "" {
		source = "fatwa"
	}
	detail := rec.RulingPosition
	if rec.OfficialNumber != "" {
		if detail != "" {
			detail = rec.OfficialNumber + " (" + detail + ")"
		} else {
			detail = rec.OfficialNumber
		}
	}
	return &Provenance{
		Source:      source,
		Attribution: rec.OfficialSourceURL,
		Detail:      detail,
	}
}

func clamp01(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func round4(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}
