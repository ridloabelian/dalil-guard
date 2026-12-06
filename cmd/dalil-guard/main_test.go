package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/verify"
)

func TestCLISyncVerifyAndVersion(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "corpus.db")
	fixturePath := filepath.Join("..", "..", "testdata", "corpus_fixture.json")

	// 1. version
	var out, errOut bytes.Buffer
	code := run(ctx, []string{"version"}, strings.NewReader(""), &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "dalil-guard") {
		t.Fatalf("version failed: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// 2. sync --from-fixture
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"sync", "--from-fixture", fixturePath, "--db", dbPath}, strings.NewReader(""), &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "Quran ayahs: 29") {
		t.Fatalf("sync failed: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	// Load exact verified 112:1 directly from corpus.db (no hardcoded scripture).
	st, err := corpus.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	ayah112, err := st.LookupQuran(ctx, 112, 1)
	_ = st.Close()
	if err != nil || ayah112 == nil {
		t.Fatalf("missing 112:1 in synced DB: %v", err)
	}

	// 3. verify valid citation via stdin (--json -> exit 0)
	out.Reset()
	errOut.Reset()
	validInput := "QS. Al-Ikhlas: 1: «" + ayah112.TextUthmani + "»"
	code = run(ctx, []string{"verify", "--db", dbPath, "--json"}, strings.NewReader(validInput), &out, &errOut)
	if code != 0 {
		t.Fatalf("verify valid failed: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	var rep verify.Report
	if err := json.Unmarshal(out.Bytes(), &rep); err != nil {
		t.Fatalf("unmarshal verify json: %v", err)
	}
	if !rep.Passed || rep.Summary.VerifiedExact != 1 {
		t.Fatalf("unexpected verify report: %+v", rep)
	}

	// 4. verify hallucinated citation (--json -> exit 2)
	out.Reset()
	errOut.Reset()
	badInput := "Lihat QS. Al-Fatihah: 99 dan HR. Bukhari no. 99999."
	code = run(ctx, []string{"verify", "--db", dbPath, "--json"}, strings.NewReader(badInput), &out, &errOut)
	if code != 2 {
		t.Fatalf("verify hallucination expected exit 2, got %d out=%q err=%q", code, out.String(), errOut.String())
	}
	var badRep verify.Report
	if err := json.Unmarshal(out.Bytes(), &badRep); err != nil {
		t.Fatalf("unmarshal bad verify json: %v", err)
	}
	if badRep.Passed || badRep.Summary.NotFoundHallucination != 2 {
		t.Fatalf("unexpected hallucination report: %+v", badRep)
	}

	// 5. proxy --upstream missing returns exit 1
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"proxy", "--db", dbPath}, strings.NewReader(""), &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "--upstream URL is required") {
		t.Fatalf("proxy missing upstream expected exit 1, got %d err=%q", code, errOut.String())
	}

	// 6. mcp with missing DB path returns exit 1
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"mcp", "--db", filepath.Join(tmp, "missing.db")}, strings.NewReader(""), &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "failed to open corpus") {
		t.Fatalf("mcp missing DB expected exit 1, got %d err=%q", code, errOut.String())
	}

	// 7. verify --fatwa-dir passes valid fatwa and fails hallucinated fatwa
	fatwaDir := filepath.Join(tmp, "fatwas")
	if err := os.MkdirAll(fatwaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fatwaDir, "dsn-mui.jsonl"), []byte(
		`{"canonical_uri":"fatwa:dsn-mui:004-2000","authority":"dsn-mui","official_number":"04/DSN-MUI/IV/2000","title_id":"Murabahah","ruling_position":"permitted_with_conditions","ruling_summary":"Pembiayaan akad jual beli murabahah."}`+"\n",
	), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"verify", "--db", dbPath, "--fatwa-dir", fatwaDir, "--json"}, strings.NewReader("Lihat fatwa:dsn-mui:004-2000."), &out, &errOut)
	if code != 0 {
		t.Fatalf("verify valid fatwa failed: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}
	var fPass verify.Report
	if err := json.Unmarshal(out.Bytes(), &fPass); err != nil {
		t.Fatal(err)
	}
	if !fPass.Passed || fPass.Summary.VerifiedExact != 1 {
		t.Fatalf("unexpected valid fatwa report: %+v", fPass)
	}

	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"verify", "--db", dbPath, "--fatwa-dir", fatwaDir, "--json"}, strings.NewReader("Lihat fatwa:mui:999-2099."), &out, &errOut)
	if code != 2 {
		t.Fatalf("verify bad fatwa expected exit 2, got %d out=%q err=%q", code, out.String(), errOut.String())
	}

	// 8. status (human and --json)
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"status", "--db", dbPath, "--fatwa-dir", fatwaDir}, strings.NewReader(""), &out, &errOut)
	if code != 0 || !strings.Contains(out.String(), "Quran ayahs: 29") || !strings.Contains(out.String(), "Fatwas:      1") {
		t.Fatalf("status human failed: code=%d out=%q err=%q", code, out.String(), errOut.String())
	}

	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"status", "--db", dbPath, "--fatwa-dir", fatwaDir, "--json"}, strings.NewReader(""), &out, &errOut)
	if code != 0 {
		t.Fatalf("status json failed: code=%d err=%q", code, errOut.String())
	}
	var stRep statusReport
	if err := json.Unmarshal(out.Bytes(), &stRep); err != nil {
		t.Fatalf("unmarshal status json: %v", err)
	}
	if stRep.Stats.QuranAyahs != 29 || stRep.FatwaCount != 1 || stRep.FatwaBackend != "jsonl:fiqh-muashir" {
		t.Fatalf("unexpected status json: %+v", stRep)
	}

	// 9. mcp with invalid --transport returns exit 1
	out.Reset()
	errOut.Reset()
	code = run(ctx, []string{"mcp", "--db", dbPath, "--transport", "grpc"}, strings.NewReader(""), &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "unsupported --transport") {
		t.Fatalf("mcp invalid transport expected exit 1, got %d err=%q", code, errOut.String())
	}
}
