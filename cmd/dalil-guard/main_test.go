package main

import (
	"bytes"
	"context"
	"encoding/json"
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
}
