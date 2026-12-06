package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/verify"
)

func TestMCPToolsEndToEnd(t *testing.T) {
	ctx := context.Background()
	store, err := corpus.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	fx, err := corpus.LoadFixtureIntoStore(ctx, store, filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		t.Fatal(err)
	}

	var ayah112 string
	for _, a := range fx.QuranAyahs {
		if a.Surah == 112 && a.Ayah == 1 {
			ayah112 = a.TextImlaei
			break
		}
	}
	if ayah112 == "" {
		t.Fatal("missing 112:1 in fixture")
	}
	var targetHadith corpus.FixtureHadith
	for _, h := range fx.Hadiths {
		if h.Collection == "bukhari" {
			targetHadith = h
			break
		}
	}
	if targetHadith.HadithNumber == "" {
		t.Fatal("missing bukhari hadith in fixture")
	}

	srv := NewServer(verify.New(store, nil), "test")
	t1, t2 := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(ctx, t1, nil); err != nil {
		t.Fatalf("server connect: %v", err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "test-client", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, t2, nil)
	if err != nil {
		t.Fatalf("client connect: %v", err)
	}
	defer cs.Close()

	toolsRes, err := cs.ListTools(ctx, nil)
	if err != nil || len(toolsRes.Tools) != 5 {
		t.Fatalf("ListTools expected 5 tools, got %+v err=%v", toolsRes, err)
	}

	// 1. verify_text
	vtRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "verify_text",
		Arguments: map[string]any{
			"text": "Lihat QS. Al-Ikhlas: 1: «" + ayah112 + "»",
		},
	})
	if err != nil || vtRes.IsError {
		t.Fatalf("verify_text failed: err=%v res=%+v", err, vtRes)
	}
	var rep verify.Report
	decodeMCPResult(t, vtRes, &rep)
	if !rep.Passed || rep.ClaimCount != 1 || rep.Claims[0].Status != verify.StatusVerifiedExact {
		t.Fatalf("unexpected verify_text report: %+v", rep)
	}

	// 2. verify_quran_quote
	vqRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "verify_quran_quote",
		Arguments: map[string]any{
			"quote": ayah112,
			"surah": 2,
			"ayah":  275,
		},
	})
	if err != nil || vqRes.IsError {
		t.Fatalf("verify_quran_quote failed: err=%v res=%+v", err, vqRes)
	}
	var cr verify.ClaimResult
	decodeMCPResult(t, vqRes, &cr)
	if cr.Status != verify.StatusReferenceMismatch || cr.CanonicalURI != "quran:112:1" {
		t.Fatalf("expected REFERENCE_MISMATCH quran:112:1, got %+v", cr)
	}

	// 3. verify_hadith_citation
	vhRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "verify_hadith_citation",
		Arguments: map[string]any{
			"collection": targetHadith.Collection,
			"number":     targetHadith.HadithNumber,
		},
	})
	if err != nil || vhRes.IsError {
		t.Fatalf("verify_hadith_citation failed: err=%v res=%+v", err, vhRes)
	}
	var hr verify.ClaimResult
	decodeMCPResult(t, vhRes, &hr)
	wantHadithURI := "hadith:" + targetHadith.Collection + ":" + targetHadith.HadithNumber
	if hr.Status != verify.StatusVerifiedExact || hr.CanonicalURI != wantHadithURI {
		t.Fatalf("expected %s VERIFIED_EXACT, got %+v", wantHadithURI, hr)
	}

	// 4. lookup_canonical_uri
	luRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name: "lookup_canonical_uri",
		Arguments: map[string]any{
			"uri": "quran:2:255",
		},
	})
	if err != nil || luRes.IsError {
		t.Fatalf("lookup_canonical_uri failed: err=%v res=%+v", err, luRes)
	}
	var lr verify.LookupResult
	decodeMCPResult(t, luRes, &lr)
	if !lr.Found || lr.TextArabic == "" {
		t.Fatalf("expected found lookup result, got %+v", lr)
	}

	// 5. corpus_stats
	csRes, err := cs.CallTool(ctx, &mcp.CallToolParams{
		Name:      "corpus_stats",
		Arguments: map[string]any{},
	})
	if err != nil || csRes.IsError {
		t.Fatalf("corpus_stats failed: err=%v res=%+v", err, csRes)
	}
	var stats corpusStatsOutput
	decodeMCPResult(t, csRes, &stats)
	if stats.QuranAyahs != len(fx.QuranAyahs) || stats.HadithCount != len(fx.Hadiths) {
		t.Fatalf("unexpected corpus_stats: %+v", stats)
	}

	_ = os.Stderr
}

func TestMCPStreamableHTTP(t *testing.T) {
	ctx := context.Background()
	store, err := corpus.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if _, err := corpus.LoadFixtureIntoStore(ctx, store, filepath.Join("..", "..", "testdata", "corpus_fixture.json")); err != nil {
		t.Fatal(err)
	}

	srv := NewServer(verify.New(store, nil), "test-http")
	ts := httptest.NewServer(NewHTTPHandler(srv, "/mcp"))
	defer ts.Close()

	client := mcp.NewClient(&mcp.Implementation{Name: "test-http-client", Version: "1.0"}, nil)
	cs, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:   ts.URL + "/mcp",
		HTTPClient: ts.Client(),
	}, nil)
	if err != nil {
		t.Fatalf("StreamableClientTransport connect: %v", err)
	}
	defer cs.Close()

	toolsRes, err := cs.ListTools(ctx, nil)
	if err != nil || len(toolsRes.Tools) != 5 {
		t.Fatalf("Streamable HTTP ListTools expected 5 tools, got %+v err=%v", toolsRes, err)
	}

	// Also verify unknown route returns 404
	resp404, err := ts.Client().Get(ts.URL + "/other")
	if err != nil || resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 on /other, got err=%v resp=%+v", err, resp404)
	}
	_ = resp404.Body.Close()
}

func decodeMCPResult(t *testing.T, res *mcp.CallToolResult, dst any) {
	t.Helper()
	if res.StructuredContent != nil {
		b, err := json.Marshal(res.StructuredContent)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(b, dst); err != nil {
			t.Fatal(err)
		}
		return
	}
	if len(res.Content) > 0 {
		if tc, ok := res.Content[0].(*mcp.TextContent); ok {
			if err := json.Unmarshal([]byte(tc.Text), dst); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("no decodable content in CallToolResult: %+v", res)
}
