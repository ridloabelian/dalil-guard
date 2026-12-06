package verify

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/corpus"
)

type goldenCase struct {
	ID                    string `json:"id"`
	Description           string `json:"description"`
	Input                 string `json:"input"`
	AllowPartial          bool   `json:"allow_partial"`
	StrictHarakat         bool   `json:"strict_harakat"`
	StrictUnverifiable    bool   `json:"strict_unverifiable"`
	ExpectedPassed        bool   `json:"expected_passed"`
	ExpectedStatus        Status `json:"expected_status"`
	ExpectedCanonicalURI  string `json:"expected_canonical_uri"`
	ExpectHarakatMismatch bool   `json:"expect_harakat_mismatch"`
}

type goldenSuite struct {
	Cases []goldenCase `json:"cases"`
}

func openGoldenVerifier(t *testing.T, turath corpus.TurathBackend) *Verifier {
	t.Helper()
	ctx := context.Background()
	store, err := corpus.Open(":memory:")
	if err != nil {
		t.Fatalf("Open memory store: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })

	fixturePath := filepath.Join("..", "..", "testdata", "corpus_fixture.json")
	if _, err := corpus.LoadFixtureIntoStore(ctx, store, fixturePath); err != nil {
		t.Fatalf("LoadFixtureIntoStore: %v", err)
	}
	return New(store, turath)
}

func TestAdversarialGoldenSuite(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden_cases.json"))
	if err != nil {
		t.Fatalf("read golden_cases.json: %v", err)
	}
	var suite goldenSuite
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("parse golden_cases.json: %v", err)
	}
	if len(suite.Cases) < 30 {
		t.Fatalf("expected >= 30 golden cases, got %d", len(suite.Cases))
	}

	v := openGoldenVerifier(t, nil)
	ctx := context.Background()

	for _, tc := range suite.Cases {
		t.Run(tc.ID, func(t *testing.T) {
			rep := v.VerifyText(ctx, tc.Input, Options{
				AllowPartial:       tc.AllowPartial,
				StrictHarakat:      tc.StrictHarakat,
				StrictUnverifiable: tc.StrictUnverifiable,
			})
			if rep.ClaimCount == 0 {
				t.Fatalf("expected at least 1 extracted claim for %q", tc.Input)
			}
			got := rep.Claims[0]
			if got.Status != tc.ExpectedStatus {
				t.Errorf("%s: status = %s, want %s (note=%q diff=%q uri=%q)",
					tc.ID, got.Status, tc.ExpectedStatus, got.Note, got.Diff, got.CanonicalURI)
			}
			if rep.Passed != tc.ExpectedPassed {
				t.Errorf("%s: passed = %v, want %v (status=%s summary=%+v)",
					tc.ID, rep.Passed, tc.ExpectedPassed, got.Status, rep.Summary)
			}
			if tc.ExpectedCanonicalURI != "" && got.CanonicalURI != tc.ExpectedCanonicalURI {
				t.Errorf("%s: canonical_uri = %q, want %q", tc.ID, got.CanonicalURI, tc.ExpectedCanonicalURI)
			}
			if tc.ExpectHarakatMismatch && len(got.HarakatMismatches) == 0 {
				t.Errorf("%s: expected harakat mismatch to be detected", tc.ID)
			}
			if !tc.ExpectHarakatMismatch && len(got.HarakatMismatches) > 0 && tc.ExpectedStatus == StatusVerifiedNormalized {
				t.Errorf("%s: unexpected harakat mismatch: %+v", tc.ID, got.HarakatMismatches)
			}
		})
	}
}

func TestVerifyWithTurathBackend(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "shamela_bm25.db")
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`
		CREATE VIRTUAL TABLE chunks USING fts5(
			text_norm, point_id UNINDEXED, book_id UNINDEXED, title UNINDEXED,
			author UNINDEXED, page UNINDEXED, category_ar UNINDEXED, tokenize = 'unicode61'
		);
		INSERT INTO chunks (text_norm, point_id, book_id, title, author, page, category_ar)
		VALUES ('شرح باب المعاملات الماليه والبيوع في الفقه', 'p1', '9595', 'مجموع الفتاوى', 'ابن تيمية', 'V02P045', 'الفتاوى');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	tb, err := corpus.OpenSQLiteTurath(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer tb.Close()

	v := openGoldenVerifier(t, tb)

	repOK := v.VerifyText(ctx, `Lihat shamela:9595:2:45: "المعاملات الماليه والبيوع في الفقه"`, Options{})
	if !repOK.Passed || repOK.ClaimCount != 1 || repOK.Claims[0].Status != StatusVerifiedNormalized {
		t.Fatalf("expected Turath VERIFIED_NORMALIZED, got %+v", repOK)
	}

	repMiss := v.VerifyText(ctx, `Lihat shamela:9595:9:99: "المعاملات الماليه والبيوع في الفقه"`, Options{})
	if repMiss.Passed || repMiss.Claims[0].Status != StatusReferenceMismatch || repMiss.Claims[0].CanonicalURI != "shamela:9595:2:45" {
		t.Fatalf("expected Turath REFERENCE_MISMATCH pointing to 9595:2:45, got %+v", repMiss)
	}

	// Also verify vowelled shamela-engine VERIFIED_EXACT.
	engPath := filepath.Join(t.TempDir(), "shamela_engine.db")
	engDB, err := sql.Open("sqlite", engPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = engDB.Exec(`
		CREATE TABLE shamela_pages (
			id INTEGER PRIMARY KEY, book_id TEXT NOT NULL, vol INTEGER NOT NULL,
			page INTEGER NOT NULL, title TEXT, author TEXT, text TEXT, text_norm TEXT
		);
		CREATE VIRTUAL TABLE shamela_pages_fts USING fts5(page_row_id UNINDEXED, text_norm, tokenize = 'unicode61');
		INSERT INTO shamela_pages (id, book_id, vol, page, title, author, text, text_norm)
		VALUES (1, '700', 1, 12, 'الرسالة', 'الشافعي', 'دَرْسٌ فِي قَوَاعِدِ اللُّغَةِ الْعَرَبِيَّةِ', 'درس في قواعد اللغه العربيه');
		INSERT INTO shamela_pages_fts (page_row_id, text_norm) VALUES (1, 'درس في قواعد اللغه العربيه');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = engDB.Close()

	tbEng, err := corpus.OpenSQLiteTurath(ctx, engPath)
	if err != nil {
		t.Fatal(err)
	}
	defer tbEng.Close()
	vEng := openGoldenVerifier(t, tbEng)
	repExact := vEng.VerifyText(ctx, `Lihat shamela:700:1:12: "دَرْسٌ فِي قَوَاعِدِ اللُّغَةِ الْعَرَبِيَّةِ"`, Options{})
	if !repExact.Passed || repExact.Claims[0].Status != StatusVerifiedExact {
		t.Fatalf("expected Turath shamela-engine VERIFIED_EXACT, got %+v", repExact)
	}

	// Verify native shamela-engine relational+FTS5 schema (books + pages + pages_fts).
	nativePath := filepath.Join(t.TempDir(), "shamela_native.db")
	nativeDB, err := sql.Open("sqlite", nativePath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = nativeDB.Exec(`
		CREATE TABLE books (
			book_id INTEGER PRIMARY KEY, shamela_id INTEGER, title_ar TEXT NOT NULL,
			title_norm TEXT NOT NULL, category_name_ar TEXT, main_author_name_ar TEXT
		);
		CREATE TABLE pages (
			id INTEGER PRIMARY KEY AUTOINCREMENT, book_id INTEGER NOT NULL, vol INTEGER NOT NULL,
			page_num INTEGER NOT NULL, sequence_num INTEGER NOT NULL, body TEXT NOT NULL,
			text_norm TEXT NOT NULL, text_stemmed TEXT NOT NULL
		);
		CREATE VIRTUAL TABLE pages_fts USING fts5(
			text_norm, text_stemmed, content='pages', content_rowid='id', tokenize='unicode61'
		);
		INSERT INTO books (book_id, shamela_id, title_ar, title_norm, category_name_ar, main_author_name_ar)
		VALUES (1446, 1655, 'المجموع', 'المجموع', 'الفقه الشافعي', 'النووي');
		INSERT INTO pages (id, book_id, vol, page_num, sequence_num, body, text_norm, text_stemmed)
		VALUES (1, 1446, 2, 143, 1, 'كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ الْكَبِيرَةِ', 'كتاب جديد في المكتبه الكبيره', 'كتاب جديد في مكتبه كبيره');
		INSERT INTO pages_fts (rowid, text_norm, text_stemmed)
		VALUES (1, 'كتاب جديد في المكتبه الكبيره', 'كتاب جديد في مكتبه كبيره');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = nativeDB.Close()

	tbNative, err := corpus.OpenSQLiteTurath(ctx, nativePath)
	if err != nil {
		t.Fatal(err)
	}
	defer tbNative.Close()
	vNative := openGoldenVerifier(t, tbNative)

	repNativeExact := vNative.VerifyText(ctx, `Lihat shamela:1446:2:143: "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ"`, Options{})
	if !repNativeExact.Passed || repNativeExact.Claims[0].Status != StatusVerifiedExact {
		t.Fatalf("expected native shamela-engine VERIFIED_EXACT, got %+v", repNativeExact)
	}
	repNativeNorm := vNative.VerifyText(ctx, `Lihat shamela:1655:2:143: "كتاب جديد في المكتبه"`, Options{})
	if !repNativeNorm.Passed || repNativeNorm.Claims[0].Status != StatusVerifiedNormalized || repNativeNorm.Claims[0].CanonicalURI != "shamela:1446:2:143" {
		t.Fatalf("expected native shamela-engine alias VERIFIED_NORMALIZED, got %+v", repNativeNorm)
	}
	repNativeMiss := vNative.VerifyText(ctx, `Lihat shamela:1446:9:99: "كتاب جديد في المكتبه"`, Options{})
	if repNativeMiss.Passed || repNativeMiss.Claims[0].Status != StatusReferenceMismatch || repNativeMiss.Claims[0].CanonicalURI != "shamela:1446:2:143" {
		t.Fatalf("expected native shamela-engine REFERENCE_MISMATCH, got %+v", repNativeMiss)
	}
}

func TestLookupCanonicalURIAndDirectHelpers(t *testing.T) {
	v := openGoldenVerifier(t, nil)
	ctx := context.Background()

	l1, err := v.LookupCanonicalURI(ctx, "quran:2:255")
	if err != nil || !l1.Found || l1.TextArabic == "" {
		t.Fatalf("LookupCanonicalURI quran:2:255 failed: %+v err=%v", l1, err)
	}
	l2, err := v.LookupCanonicalURI(ctx, "hadith:muslim:8")
	if err != nil || !l2.Found || l2.TextArabic == "" {
		t.Fatalf("LookupCanonicalURI hadith:muslim:8 failed: %+v err=%v", l2, err)
	}
	if _, err := v.LookupCanonicalURI(ctx, "bad-uri"); err == nil {
		t.Fatalf("expected parse error for invalid URI")
	}

	l112, err := v.LookupCanonicalURI(ctx, "quran:112:1")
	if err != nil || !l112.Found || l112.TextImlaei == "" {
		t.Fatalf("LookupCanonicalURI quran:112:1 failed: %+v err=%v", l112, err)
	}
	res := v.VerifyQuranQuote(ctx, l112.TextImlaei, 112, 1, "")
	if res.Status != StatusVerifiedExact || res.CanonicalURI != "quran:112:1" {
		t.Fatalf("VerifyQuranQuote unexpected: %+v", res)
	}

	// Out-of-range or cross-scheme rawURI must NOT silently fall back to unreferenced verification.
	badSurahRes := v.VerifyQuranQuote(ctx, l112.TextImlaei, 0, 0, "quran:115:1")
	if badSurahRes.Status != StatusReferenceMismatch || badSurahRes.CanonicalURI != "quran:112:1" {
		t.Fatalf("expected REFERENCE_MISMATCH for quran:115:1 with valid quote, got %+v", badSurahRes)
	}
	wrongKindRes := v.VerifyQuranQuote(ctx, l112.TextImlaei, 0, 0, "hadith:bukhari:1")
	if wrongKindRes.Status != StatusReferenceMismatch || wrongKindRes.CanonicalURI != "quran:112:1" {
		t.Fatalf("expected REFERENCE_MISMATCH for hadith URI in VerifyQuranQuote, got %+v", wrongKindRes)
	}
	emptyBadRef := v.VerifyQuranQuote(ctx, "", 0, 0, "quran:115:1")
	if emptyBadRef.Status != StatusNotFoundHallucination {
		t.Fatalf("expected NOT_FOUND_HALLUCINATION for empty quote + quran:115:1, got %+v", emptyBadRef)
	}

	// Load Bukhari test target dynamically from fixture instead of hardcoding a hadith number.
	fxBytes, err := os.ReadFile(filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var fx corpus.FixtureCorpus
	if err := json.Unmarshal(fxBytes, &fx); err != nil {
		t.Fatal(err)
	}
	var targetNum string
	for _, h := range fx.Hadiths {
		if h.Collection == "bukhari" {
			targetNum = h.HadithNumber
			break
		}
	}
	if targetNum == "" {
		t.Fatal("missing bukhari hadith in fixture")
	}
	hRes := v.VerifyHadithCitation(ctx, "bukhari", targetNum, "")
	if hRes.Status != StatusVerifiedExact || hRes.CanonicalURI != "hadith:bukhari:"+targetNum {
		t.Fatalf("VerifyHadithCitation unexpected: %+v", hRes)
	}
}

func TestVerifyWithFatwaBackend(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	jsonlPath := filepath.Join(dir, "fatwas.jsonl")
	content := `{"canonical_uri":"fatwa:dsn-mui:004-2000","authority":"dsn-mui","official_number":"04/DSN-MUI/IV/2000","year":2000,"title_id":"Murabahah","title_en":"Murabahah (Cost-Plus Sale Financing)","title_ar":"المرابحة","domain":"perbankan_syariah","ruling_position":"permitted_with_conditions","ruling_summary":"Lembaga keuangan syariah dapat membiayai pengadaan barang melalui akad jual beli murabahah dengan menyebutkan harga perolehan dan margin keuntungan.","official_source_url":"https://dsnmui.or.id/kategori/fatwa/","verification_status":"verified_official"}
{"canonical_uri":"fatwa:aaoifi:ss-2","authority":"aaoifi","official_number":"Shari'ah Standard No. 2","year":2000,"title_id":"Kartu Debit dan Kredit","title_en":"Debit Card and Credit Card","title_ar":"بطاقة الحسم","domain":"muamalah_fintech","ruling_position":"distinguished","ruling_summary":"Penerbitan debit card dan charge card dibolehkan selama tanpa bunga dan dilunasi penuh.","official_source_url":"https://aaoifi.com","verification_status":"verified_official"}
`
	if err := os.WriteFile(jsonlPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	fb, err := corpus.OpenJSONLFatwa(dir)
	if err != nil {
		t.Fatalf("OpenJSONLFatwa: %v", err)
	}
	defer fb.Close()

	v := openGoldenVerifier(t, nil).WithFatwaBackend(fb)

	// 1. LookupCanonicalURI
	lu, err := v.LookupCanonicalURI(ctx, "fatwa:dsn-mui:004-2000")
	if err != nil || !lu.Found || lu.URI != "fatwa:dsn-mui:004-2000" || lu.TextArabic != "المرابحة" {
		t.Fatalf("LookupCanonicalURI fatwa failed: lu=%+v err=%v", lu, err)
	}

	// 2. Ref-only valid fatwa
	repRef := v.VerifyText(ctx, "Lihat ketentuan akad dalam fatwa:dsn-mui:004-2000.", Options{})
	if !repRef.Passed || repRef.ClaimCount != 1 || repRef.Claims[0].Status != StatusVerifiedExact {
		t.Fatalf("expected fatwa ref VERIFIED_EXACT, got %+v", repRef)
	}

	// 3. Valid quote matched against summary
	repQuote := v.VerifyText(ctx, `Berdasarkan fatwa:dsn-mui:004-2000: "Lembaga keuangan syariah dapat membiayai pengadaan barang melalui akad jual beli murabahah"`, Options{})
	if !repQuote.Passed || repQuote.Claims[0].Status != StatusVerifiedNormalized {
		t.Fatalf("expected fatwa quote VERIFIED_NORMALIZED, got %+v", repQuote)
	}

	// 4. Mismatched fatwa quote attributed to wrong fatwa URI
	repMiss := v.VerifyText(ctx, `Menurut fatwa:dsn-mui:004-2000: "Penerbitan debit card dan charge card dibolehkan selama tanpa bunga"`, Options{})
	if repMiss.Passed || repMiss.Claims[0].Status != StatusReferenceMismatch || repMiss.Claims[0].CanonicalURI != "fatwa:aaoifi:ss-2" {
		t.Fatalf("expected fatwa REFERENCE_MISMATCH pointing to aaoifi:ss-2, got %+v", repMiss)
	}

	// 5. Non-existent fatwa URI
	repFake := v.VerifyText(ctx, "Rujukan fiktif fatwa:mui:999-2099.", Options{})
	if repFake.Passed || repFake.Claims[0].Status != StatusNotFoundHallucination {
		t.Fatalf("expected fatwa NOT_FOUND_HALLUCINATION, got %+v", repFake)
	}
}

func TestVerifyQuranRangesAndShortHadithGuard(t *testing.T) {
	ctx := context.Background()
	v := openGoldenVerifier(t, nil)

	// Load canonical ayahs 112:1..4, 94:5..6, and bukhari:1 dynamically from store (zero hand-typing).
	var uth112, iml112 []string
	for a := 1; a <= 4; a++ {
		rec, err := v.Store().LookupQuran(ctx, 112, a)
		if err != nil || rec == nil {
			t.Fatalf("missing 112:%d in fixture store: %v", a, err)
		}
		uth112 = append(uth112, rec.TextUthmani)
		iml112 = append(iml112, rec.TextImlaei)
	}
	a94_5, err := v.Store().LookupQuran(ctx, 94, 5)
	if err != nil || a94_5 == nil {
		t.Fatal(err)
	}
	a94_6, err := v.Store().LookupQuran(ctx, 94, 6)
	if err != nil || a94_6 == nil {
		t.Fatal(err)
	}

	// 1. Exact range match
	repExact := v.VerifyText(ctx, "QS. Al-Ikhlas: 1-4: ﴿"+strings.Join(uth112, " ")+"﴾", Options{})
	if !repExact.Passed || repExact.ClaimCount != 1 || repExact.Claims[0].Status != StatusVerifiedExact || repExact.Claims[0].CanonicalURI != "quran:112:1-4" {
		t.Fatalf("expected range VERIFIED_EXACT quran:112:1-4, got %+v", repExact)
	}

	// 2. Normalized range match with inline verse numbers and stripped harakat
	unvowelledWithNums := arabic.StripDiacritics(iml112[0]) + " (1) " +
		arabic.StripDiacritics(iml112[1]) + " (2) " +
		arabic.StripDiacritics(iml112[2]) + " (3) " +
		arabic.StripDiacritics(iml112[3]) + " (4)"
	repNorm := v.VerifyText(ctx, `Baca quran:112:1-4: "`+unvowelledWithNums+`"`, Options{})
	if !repNorm.Passed || repNorm.Claims[0].Status != StatusVerifiedNormalized || repNorm.Claims[0].CanonicalURI != "quran:112:1-4" {
		t.Fatalf("expected range VERIFIED_NORMALIZED quran:112:1-4, got %+v", repNorm)
	}

	// 3. Exact 94:5-6 range match
	rep94 := v.VerifyText(ctx, "Q 94:5-6: «"+a94_5.TextUthmani+" "+a94_6.TextUthmani+"»", Options{})
	if !rep94.Passed || rep94.Claims[0].Status != StatusVerifiedExact || rep94.Claims[0].CanonicalURI != "quran:94:5-6" {
		t.Fatalf("expected quran:94:5-6 VERIFIED_EXACT, got %+v", rep94)
	}

	// 4. Invalid out-of-range end (112:1-9) fails as hallucination
	repInvalid := v.VerifyText(ctx, "Lihat QS. Al-Ikhlas: 1-9.", Options{})
	if repInvalid.Passed || repInvalid.Claims[0].Status != StatusNotFoundHallucination {
		t.Fatalf("expected invalid range 112:1-9 NOT_FOUND_HALLUCINATION, got %+v", repInvalid)
	}

	// 5. LookupCanonicalURI supports range quran:112:1-4
	lu, err := v.LookupCanonicalURI(ctx, "quran:112:1-4")
	if err != nil || !lu.Found || lu.URI != "quran:112:1-4" || !strings.Contains(lu.TextArabic, uth112[3]) {
		t.Fatalf("LookupCanonicalURI quran:112:1-4 failed: lu=%+v err=%v", lu, err)
	}

	// 6. Short 2-word diacritized fragment from Bukhari #1 must NOT falsely pass VERIFIED_EXACT
	b1, err := v.Store().LookupHadith(ctx, "bukhari", "1")
	if err != nil || len(b1) == 0 {
		t.Fatalf("missing bukhari:1 in fixture: %v", err)
	}
	b1Words := strings.Fields(b1[0].TextArabic)
	if len(b1Words) < 4 {
		t.Fatalf("unexpected short bukhari:1 fixture text")
	}
	twoWordVowelled := strings.Join(b1Words[:2], " ")
	shortRes := v.VerifyHadithCitation(ctx, "bukhari", "1", twoWordVowelled)
	if shortRes.Status != StatusNotFoundHallucination {
		t.Fatalf("expected 2-word diacritized fragment NOT_FOUND_HALLUCINATION, got %+v", shortRes)
	}
}

func BenchmarkVerifyText(b *testing.B) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "golden_cases.json"))
	if err != nil {
		b.Fatal(err)
	}
	var suite goldenSuite
	if err := json.Unmarshal(raw, &suite); err != nil {
		b.Fatal(err)
	}
	store, err := corpus.Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	if _, err := corpus.LoadFixtureIntoStore(context.Background(), store, filepath.Join("..", "..", "testdata", "corpus_fixture.json")); err != nil {
		b.Fatal(err)
	}
	v := New(store, nil)
	ctx := context.Background()
	sample := suite.Cases[0].Input + "\n" + suite.Cases[25].Input

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = v.VerifyText(ctx, sample, Options{})
	}
}

func BenchmarkVerifyQuranQuote(b *testing.B) {
	store, err := corpus.Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	fx, err := corpus.LoadFixtureIntoStore(context.Background(), store, filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		b.Fatal(err)
	}
	var q string
	for _, a := range fx.QuranAyahs {
		if a.Surah == 2 && a.Ayah == 275 {
			q = a.TextImlaei
			break
		}
	}
	v := New(store, nil)
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = v.VerifyQuranQuote(ctx, q, 2, 275, "")
	}
}

func BenchmarkVerifyHadithCitation(b *testing.B) {
	store, err := corpus.Open(":memory:")
	if err != nil {
		b.Fatal(err)
	}
	defer store.Close()
	fx, err := corpus.LoadFixtureIntoStore(context.Background(), store, filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		b.Fatal(err)
	}
	var hQuote string
	for _, h := range fx.Hadiths {
		if h.Collection == "bukhari" && h.HadithNumber == "1" {
			hQuote = h.TextArabic
			break
		}
	}
	v := New(store, nil)
	ctx := context.Background()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = v.VerifyHadithCitation(ctx, "bukhari", "1", hQuote)
	}
}
