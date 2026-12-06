package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/verify"
)

func boolPtr(v bool) *bool { return &v }

func readOnlyAnnotations() *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{
		ReadOnlyHint:    true,
		DestructiveHint: boolPtr(false),
		IdempotentHint:  true,
		OpenWorldHint:   boolPtr(false),
	}
}

func registerTools(server *mcp.Server, verifier *verify.Verifier) {
	registerVerifyText(server, verifier)
	registerVerifyQuranQuote(server, verifier)
	registerVerifyHadithCitation(server, verifier)
	registerLookupCanonicalURI(server, verifier)
	registerCorpusStats(server, verifier)
}

// --- 1. verify_text ---

type verifyTextInput struct {
	Text               string `json:"text" jsonschema:"Text or LLM output containing Quran, Hadith, or Turath citations/quotes to verify deterministically."`
	AllowPartial       bool   `json:"allow_partial,omitempty" jsonschema:"When true, partial/truncated Quranic excerpts do not fail overall verification."`
	StrictHarakat      bool   `json:"strict_harakat,omitempty" jsonschema:"When true, fail verification if explicit diacritic/harakat mismatches are detected."`
	StrictUnverifiable bool   `json:"strict_unverifiable,omitempty" jsonschema:"When true, fail verification if any citation targets an unloaded corpus."`
}

func registerVerifyText(server *mcp.Server, verifier *verify.Verifier) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "verify_text",
		Description: "Extract and deterministically verify all Quran, Hadith, Shamela, and Fatwa citations in a block of text against the local SQLite FTS5 corpus.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in verifyTextInput) (*mcp.CallToolResult, verify.Report, error) {
		if strings.TrimSpace(in.Text) == "" {
			return nil, verify.Report{}, fmt.Errorf("text is required")
		}
		rep := verifier.VerifyText(ctx, in.Text, verify.Options{
			AllowPartial:       in.AllowPartial,
			StrictHarakat:      in.StrictHarakat,
			StrictUnverifiable: in.StrictUnverifiable,
		})
		return nil, rep, nil
	})
}

// --- 2. verify_quran_quote ---

type verifyQuranQuoteInput struct {
	Quote string `json:"quote,omitempty" jsonschema:"Arabic Quran verse text (Uthmani, Imlaei, or unvowelled)."`
	Surah int    `json:"surah,omitempty" jsonschema:"Optional Surah number (1..114)."`
	Ayah  int    `json:"ayah,omitempty" jsonschema:"Optional Ayah number (>= 1)."`
	URI   string `json:"uri,omitempty" jsonschema:"Optional canonical URI (e.g. quran:2:275)."`
}

func registerVerifyQuranQuote(server *mcp.Server, verifier *verify.Verifier) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "verify_quran_quote",
		Description: "Deterministically verify a Quranic quote and/or Surah:Ayah reference against canonical Uthmani and Imlaei texts.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in verifyQuranQuoteInput) (*mcp.CallToolResult, verify.ClaimResult, error) {
		if strings.TrimSpace(in.Quote) == "" && in.Surah == 0 && strings.TrimSpace(in.URI) == "" {
			return nil, verify.ClaimResult{}, fmt.Errorf("quote, surah/ayah, or uri is required")
		}
		res := verifier.VerifyQuranQuote(ctx, in.Quote, in.Surah, in.Ayah, in.URI)
		return nil, res, nil
	})
}

// --- 3. verify_hadith_citation ---

type verifyHadithCitationInput struct {
	Collection string `json:"collection" jsonschema:"Hadith collection name or canonical slug (e.g. bukhari, muslim, Sahih Muslim)."`
	Number     string `json:"number" jsonschema:"Hadith number (supports both hadithnumber and arabicnumber for Sahih Muslim)."`
	Quote      string `json:"quote,omitempty" jsonschema:"Optional Arabic or English matan excerpt to check against the cited hadith."`
}

func registerVerifyHadithCitation(server *mcp.Server, verifier *verify.Verifier) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "verify_hadith_citation",
		Description: "Deterministically verify a Hadith collection citation and optional Arabic/English matan quote.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in verifyHadithCitationInput) (*mcp.CallToolResult, verify.ClaimResult, error) {
		if strings.TrimSpace(in.Collection) == "" || strings.TrimSpace(in.Number) == "" {
			return nil, verify.ClaimResult{}, fmt.Errorf("collection and number are required")
		}
		res := verifier.VerifyHadithCitation(ctx, in.Collection, in.Number, in.Quote)
		return nil, res, nil
	})
}

// --- 4. lookup_canonical_uri ---

type lookupCanonicalURIInput struct {
	URI string `json:"uri" jsonschema:"Canonical dalil-guard URI: quran:<surah>:<ayah>, hadith:<collection>:<number>, shamela:<book_id>:<vol>:<page>, or fatwa:<authority>:<id>."`
}

func registerLookupCanonicalURI(server *mcp.Server, verifier *verify.Verifier) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "lookup_canonical_uri",
		Description: "Resolve a canonical dalil-guard URI (quran:, hadith:, shamela:, fatwa:) directly from verified local corpora.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, in lookupCanonicalURIInput) (*mcp.CallToolResult, verify.LookupResult, error) {
		if strings.TrimSpace(in.URI) == "" {
			return nil, verify.LookupResult{}, fmt.Errorf("uri is required")
		}
		res, err := verifier.LookupCanonicalURI(ctx, in.URI)
		if err != nil {
			return nil, verify.LookupResult{}, err
		}
		return nil, *res, nil
	})
}

// --- 5. corpus_stats ---

type corpusStatsInput struct{}

type corpusStatsOutput struct {
	QuranAyahs        int                   `json:"quran_ayahs"`
	HadithCount       int                   `json:"hadith_count"`
	HadithCollections map[string]int        `json:"hadith_collections"`
	Sources           []corpus.CorpusSource `json:"sources,omitempty"`
	TurathBackend     string                `json:"turath_backend,omitempty"`
	FatwaBackend      string                `json:"fatwa_backend,omitempty"`
	FatwaCount        int                   `json:"fatwa_count,omitempty"`
}

func registerCorpusStats(server *mcp.Server, verifier *verify.Verifier) {
	mcp.AddTool(server, &mcp.Tool{
		Name:        "corpus_stats",
		Description: "Return counts, SHA-256 provenance, and connected Turath/Fatwa backends for the loaded dalil-guard corpus.",
		Annotations: readOnlyAnnotations(),
	}, func(ctx context.Context, _ *mcp.CallToolRequest, _ corpusStatsInput) (*mcp.CallToolResult, corpusStatsOutput, error) {
		st, err := verifier.Store().Stats(ctx)
		if err != nil {
			return nil, corpusStatsOutput{}, err
		}
		out := corpusStatsOutput{
			QuranAyahs:        st.QuranAyahs,
			HadithCount:       st.HadithCount,
			HadithCollections: st.HadithCollections,
			Sources:           st.Sources,
		}
		if tb := verifier.TurathBackend(); tb != nil {
			out.TurathBackend = tb.Name()
		}
		if fb := verifier.FatwaBackend(); fb != nil {
			out.FatwaBackend = fb.Name()
			out.FatwaCount = fb.Count()
		}
		return nil, out, nil
	})
}
