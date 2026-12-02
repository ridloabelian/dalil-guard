// Package verify implements the deterministic Islamic citation firewall & verifier.
// Every decision relies strictly on canonical lookups, Arabic normalization,
// harakat alignment, edit-distance similarity, and SQLite FTS5 matching — never LLM-as-a-judge.
package verify

import (
	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/extract"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// Status classifies the deterministic verification outcome of an extracted claim.
type Status string

const (
	StatusVerifiedExact         Status = "VERIFIED_EXACT"
	StatusVerifiedNormalized    Status = "VERIFIED_NORMALIZED"
	StatusPartialTruncated      Status = "PARTIAL_TRUNCATED"
	StatusReferenceMismatch     Status = "REFERENCE_MISMATCH"
	StatusNotFoundHallucination Status = "NOT_FOUND_HALLUCINATION"
	StatusUnverifiableNoCorpus  Status = "UNVERIFIABLE_NO_CORPUS"
)

// Options controls strictness policy flags during verification.
type Options struct {
	AllowPartial       bool `json:"allow_partial"`
	StrictHarakat      bool `json:"strict_harakat"`
	StrictUnverifiable bool `json:"strict_unverifiable"`
}

// Span marks the byte offset range of a claim in the analyzed input text.
type Span struct {
	Start int `json:"start"`
	End   int `json:"end"`
}

// Provenance identifies the verified source record backing a claim verdict.
type Provenance struct {
	Source      string `json:"source"`
	Attribution string `json:"attribution,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Detail      string `json:"detail,omitempty"`
}

// ClaimResult represents the deterministic verdict for a single citation or quote claim.
type ClaimResult struct {
	Status            Status                   `json:"status"`
	Kind              uri.Kind                 `json:"kind,omitempty"`
	TrustScore        float64                  `json:"trust_score"`
	ClaimedURI        string                   `json:"claimed_uri,omitempty"`
	CanonicalURI      string                   `json:"canonical_uri,omitempty"`
	RawText           string                   `json:"raw_text,omitempty"`
	Quote             string                   `json:"quote,omitempty"`
	MatchedText       string                   `json:"matched_text,omitempty"`
	Diff              string                   `json:"diff,omitempty"`
	HarakatMismatches []arabic.HarakatMismatch `json:"harakat_mismatches,omitempty"`
	Provenance        *Provenance              `json:"provenance,omitempty"`
	Span              *Span                    `json:"span,omitempty"`
	Note              string                   `json:"note,omitempty"`
}

// Summary counts verdicts across all six status categories.
type Summary struct {
	VerifiedExact         int `json:"verified_exact"`
	VerifiedNormalized    int `json:"verified_normalized"`
	PartialTruncated      int `json:"partial_truncated"`
	ReferenceMismatch     int `json:"reference_mismatch"`
	NotFoundHallucination int `json:"not_found_hallucination"`
	UnverifiableNoCorpus  int `json:"unverifiable_no_corpus"`
}

// Report is the top-level structured output returned by CLI, MCP, and HTTP proxy.
type Report struct {
	Passed     bool          `json:"passed"`
	TrustScore float64       `json:"trust_score"`
	ClaimCount int           `json:"claim_count"`
	Summary    Summary       `json:"summary"`
	Claims     []ClaimResult `json:"claims"`
	DurationMS float64       `json:"duration_ms"`
	Options    Options       `json:"options"`
}

// LookupResult holds canonical record details returned by lookup_canonical_uri.
type LookupResult struct {
	Found       bool        `json:"found"`
	URI         string      `json:"uri"`
	Kind        uri.Kind    `json:"kind"`
	Title       string      `json:"title,omitempty"`
	TextArabic  string      `json:"text_arabic,omitempty"`
	TextImlaei  string      `json:"text_imlaei,omitempty"`
	TextEnglish string      `json:"text_english,omitempty"`
	BookName    string      `json:"book_name,omitempty"`
	Vol         int         `json:"vol,omitempty"`
	Page        int         `json:"page,omitempty"`
	Provenance  *Provenance `json:"provenance,omitempty"`
	Note        string      `json:"note,omitempty"`
}

func spanPtr(c extract.Claim) *Span {
	if c.Start == 0 && c.End == 0 {
		return nil
	}
	return &Span{Start: c.Start, End: c.End}
}
