package corpus

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestStoreQuranHadithAndFTS(t *testing.T) {
	ctx := context.Background()
	store, err := Open(":memory:")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer store.Close()

	// Use ordinary non-scriptural synthetic sentences to verify FTS5 + dual numbering.
	fx := &FixtureCorpus{
		GeneratedAt: "2026-12-03T00:00:00Z",
		Sources: []CorpusSource{
			{Name: "test-quran", Version: "1", URL: "https://example.test", SHA256: "abc", RecordCount: 1, Attribution: "test", SyncedAt: "2026-12-03"},
		},
		Surahs: []SurahInfo{
			{ID: 1, NameSimple: "Al-Fatihah", NameArabic: "الفاتحة", VersesCount: 7},
		},
		QuranAyahs: []FixtureAyah{
			{Surah: 1, Ayah: 1, TextUthmani: "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ", TextImlaei: "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ", SHA256: "h1"},
		},
		Hadiths: []FixtureHadith{
			{Collection: "muslim", HadithNumber: "93", ArabicNumber: "8.01", TextArabic: "دَرْسٌ فِي قَوَاعِدِ اللُّغَةِ الْعَرَبِيَّةِ", TextEN: "A lesson in Arabic grammar"},
		},
	}
	if err := PopulateStoreFromFixture(ctx, store, fx); err != nil {
		t.Fatalf("PopulateStoreFromFixture: %v", err)
	}

	q, err := store.LookupQuran(ctx, 1, 1)
	if err != nil || q == nil || q.URI != "quran:1:1" {
		t.Fatalf("LookupQuran failed: q=%+v err=%v", q, err)
	}

	// FTS query with punctuation/quotes & unvowelled Arabic must succeed cleanly.
	hits, err := store.SearchQuranFTS(ctx, `كتاب "جديد" OR NOT في المكتبة`, 5)
	if err != nil || len(hits) != 1 || hits[0].URI != "quran:1:1" {
		t.Fatalf("SearchQuranFTS failed: hits=%+v err=%v", hits, err)
	}

	// Hadith dual lookup: both hadith_number "93", arabic_number "8.01", and base "8" must resolve.
	for _, num := range []string{"93", "8.01", "8"} {
		hs, err := store.LookupHadith(ctx, "muslim", num)
		if err != nil || len(hs) != 1 {
			t.Fatalf("LookupHadith(muslim, %q) failed: hs=%+v err=%v", num, hs, err)
		}
	}

	st, err := store.Stats(ctx)
	if err != nil || st.QuranAyahs != 1 || st.HadithCount != 1 {
		t.Fatalf("Stats unexpected: %+v err=%v", st, err)
	}

	if err := PopulateStoreFromFixture(ctx, store, &FixtureCorpus{
		QuranAyahs: []FixtureAyah{
			{Surah: 1, Ayah: 2, TextUthmani: "دَرْسٌ ثَانٍ", TextImlaei: "دَرْسٌ ثَانٍ", SHA256: "h2"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	qRange, err := store.LookupQuranRange(ctx, 1, 1, 2)
	if err != nil || len(qRange) != 2 || qRange[0].Ayah != 1 || qRange[1].Ayah != 2 {
		t.Fatalf("LookupQuranRange failed: range=%+v err=%v", qRange, err)
	}

	// Re-populating an existing ayah must replace its FTS5 row without creating duplicates.
	if err := PopulateStoreFromFixture(ctx, store, &FixtureCorpus{
		QuranAyahs: []FixtureAyah{
			{Surah: 1, Ayah: 1, TextUthmani: "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ", TextImlaei: "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ", SHA256: "h1"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	var ftsRows int
	if err := store.DB().QueryRowContext(ctx, `SELECT COUNT(1) FROM quran_fts WHERE uri = 'quran:1:1'`).Scan(&ftsRows); err != nil || ftsRows != 1 {
		t.Fatalf("expected 1 quran_fts row after upsert, got %d err=%v", ftsRows, err)
	}

	// Long query (>20 tokens) must NOT truncate trailing tokens.
	longHadith := &FixtureCorpus{
		Hadiths: []FixtureHadith{
			{
				Collection:   "bukhari",
				HadithNumber: "777",
				TextArabic:   "واحد اثنان ثلاثه اربعه خمسه سته سبعه ثمانيه تسعه عشره احد عشر اثنا عشر ثلاثه عشر اربعه عشر خمسه عشر سته عشر سبعه عشر ثمانيه عشر الخاتمه الفريده",
			},
		},
	}
	if err := PopulateStoreFromFixture(ctx, store, longHadith); err != nil {
		t.Fatal(err)
	}
	longHits, err := store.SearchHadithFTS(ctx, "واحد اثنان ثلاثه اربعه خمسه سته سبعه ثمانيه تسعه عشره احد عشر اثنا عشر ثلاثه عشر اربعه عشر خمسه عشر سته عشر سبعه عشر ثمانيه عشر الخاتمه الفريده", "bukhari", 5)
	if err != nil || len(longHits) != 1 || longHits[0].HadithNumber != "777" {
		t.Fatalf("long >20-token FTS5 query failed: hits=%+v err=%v", longHits, err)
	}
}

func TestSurahResolution(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"Al-Baqarah", 2},
		{"baqoroh", 2},
		{"Ali 'Imran", 3},
		{"Al-Ikhlas", 112},
		{"البقرة", 2},
		{"الإخلاص", 112},
		{"Al-'Asr", 103},
	}
	for _, tc := range cases {
		got, ok := ResolveSurahName(tc.raw)
		if !ok || got != tc.want {
			t.Errorf("ResolveSurahName(%q) = (%d, %v), want (%d, true)", tc.raw, got, ok, tc.want)
		}
	}
}

func TestSQLiteTurathBothSchemas(t *testing.T) {
	ctx := context.Background()

	// 1. Maktabati shamela-bm25 schema (`chunks` FTS5 table)
	bm25Path := filepath.Join(t.TempDir(), "bm25.db")
	db1, err := sql.Open("sqlite", bm25Path)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db1.Exec(`
		CREATE VIRTUAL TABLE chunks USING fts5(
			text_norm,
			point_id UNINDEXED,
			book_id UNINDEXED,
			title UNINDEXED,
			author UNINDEXED,
			page UNINDEXED,
			category_ar UNINDEXED,
			tokenize = 'unicode61'
		);
		INSERT INTO chunks (text_norm, point_id, book_id, title, author, page, category_ar)
		VALUES ('العلم نور والجهل ظلام في كل زمان', 'uuid-1', '9595', 'مجموع الفتاوى', 'ابن تيمية', 'V02P045', 'العقيدة');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db1.Close()

	b1, err := OpenSQLiteTurath(ctx, bm25Path)
	if err != nil {
		t.Fatalf("OpenSQLiteTurath bm25: %v", err)
	}
	defer b1.Close()
	if b1.Name() != "sqlite:shamela-bm25" {
		t.Fatalf("unexpected backend name: %s", b1.Name())
	}
	p, err := b1.Lookup(ctx, "9595", 2, 45)
	if err != nil || p == nil || p.URI != "shamela:9595:2:45" || !strings.Contains(p.TextNorm, "العلم نور") {
		t.Fatalf("bm25 Lookup unexpected: p=%+v err=%v", p, err)
	}
	sr, err := b1.Search(ctx, "العلم نور", 3)
	if err != nil || len(sr) != 1 || sr[0].URI != "shamela:9595:2:45" {
		t.Fatalf("bm25 Search unexpected: sr=%+v err=%v", sr, err)
	}

	// 2. Standard shamela-engine schema (`shamela_pages` + `shamela_pages_fts`)
	engPath := filepath.Join(t.TempDir(), "engine.db")
	db2, err := sql.Open("sqlite", engPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db2.Exec(`
		CREATE TABLE shamela_pages (
			id INTEGER PRIMARY KEY,
			book_id TEXT NOT NULL,
			vol INTEGER NOT NULL,
			page INTEGER NOT NULL,
			title TEXT,
			author TEXT,
			text TEXT,
			text_norm TEXT
		);
		CREATE VIRTUAL TABLE shamela_pages_fts USING fts5(
			page_row_id UNINDEXED,
			text_norm,
			tokenize = 'unicode61'
		);
		INSERT INTO shamela_pages (id, book_id, vol, page, title, author, text, text_norm)
		VALUES (1, '1234', 3, 120, 'فتح الباري', 'ابن حجر', 'بَابُ بَدْءِ الْوَحْيِ', 'باب بدء الوحي');
		INSERT INTO shamela_pages_fts (page_row_id, text_norm) VALUES (1, 'باب بدء الوحي');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db2.Close()

	b2, err := OpenSQLiteTurath(ctx, engPath)
	if err != nil {
		t.Fatalf("OpenSQLiteTurath engine: %v", err)
	}
	defer b2.Close()
	if b2.Name() != "sqlite:shamela-engine" {
		t.Fatalf("unexpected backend name: %s", b2.Name())
	}
	p2, err := b2.Lookup(ctx, "1234", 3, 120)
	if err != nil || p2 == nil || p2.URI != "shamela:1234:3:120" {
		t.Fatalf("engine Lookup unexpected: p2=%+v err=%v", p2, err)
	}
	sr2, err := b2.Search(ctx, "بدء الوحي", 3)
	if err != nil || len(sr2) != 1 {
		t.Fatalf("engine Search unexpected: sr2=%+v err=%v", sr2, err)
	}

	// 3. Native shamela-engine relational+FTS5 schema (`books` + `pages` + `pages_fts`)
	nativePath := filepath.Join(t.TempDir(), "shamela_native.db")
	db3, err := sql.Open("sqlite", nativePath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db3.Exec(`
		CREATE TABLE books (
			book_id INTEGER PRIMARY KEY,
			shamela_id INTEGER,
			title_ar TEXT NOT NULL,
			title_norm TEXT NOT NULL,
			category_name_ar TEXT,
			main_author_name_ar TEXT
		);
		CREATE TABLE pages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			book_id INTEGER NOT NULL,
			vol INTEGER NOT NULL DEFAULT 1,
			page_num INTEGER NOT NULL DEFAULT 1,
			sequence_num INTEGER NOT NULL DEFAULT 1,
			body TEXT NOT NULL,
			text_norm TEXT NOT NULL,
			text_stemmed TEXT NOT NULL
		);
		CREATE VIRTUAL TABLE pages_fts USING fts5(
			text_norm,
			text_stemmed,
			content='pages',
			content_rowid='id',
			tokenize='unicode61'
		);
		INSERT INTO books (book_id, shamela_id, title_ar, title_norm, category_name_ar, main_author_name_ar)
		VALUES (1446, 1655, 'المجموع شرح المهذب', 'المجموع شرح المهذب', 'الفقه الشافعي', 'النووي');
		INSERT INTO pages (id, book_id, vol, page_num, sequence_num, body, text_norm, text_stemmed)
		VALUES (1, 1446, 2, 143, 1, 'كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ الْكَبِيرَةِ', 'كتاب جديد في المكتبه الكبيره', 'كتاب جديد في مكتبه كبيره');
		INSERT INTO pages_fts (rowid, text_norm, text_stemmed)
		VALUES (1, 'كتاب جديد في المكتبه الكبيره', 'كتاب جديد في مكتبه كبيره');
	`)
	if err != nil {
		t.Fatal(err)
	}
	_ = db3.Close()

	b3, err := OpenSQLiteTurath(ctx, nativePath)
	if err != nil {
		t.Fatalf("OpenSQLiteTurath native: %v", err)
	}
	defer b3.Close()
	if b3.Name() != "sqlite:shamela-engine" {
		t.Fatalf("unexpected native backend name: %s", b3.Name())
	}
	// Lookup by primary book_id and by shamela_id alias
	for _, bid := range []string{"1446", "1655"} {
		p3, err := b3.Lookup(ctx, bid, 2, 143)
		if err != nil || p3 == nil || p3.URI != "shamela:1446:2:143" || p3.Author != "النووي" {
			t.Fatalf("native Lookup(%q) unexpected: p3=%+v err=%v", bid, p3, err)
		}
	}
	sr3, err := b3.Search(ctx, "كتاب جديد في المكتبه", 3)
	if err != nil || len(sr3) != 1 || sr3[0].URI != "shamela:1446:2:143" {
		t.Fatalf("native Search unexpected: sr3=%+v err=%v", sr3, err)
	}
}

func TestHTTPTurathBackend(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/lookup":
			_ = json.NewEncoder(w).Encode(TurathPassage{
				BookID: "77",
				Vol:    1,
				Page:   10,
				Title:  "Al-Risalah",
				Text:   "أَصْلُ الْفِقْهِ",
			})
		case "/v1/search":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"results": []TurathPassage{
					{BookID: "77", Vol: 1, Page: 10, Title: "Al-Risalah", Text: "أَصْلُ الْفِقْهِ"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	b, err := NewHTTPTurathBackend(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p, err := b.Lookup(ctx, "77", 1, 10)
	if err != nil || p == nil || p.URI != "shamela:77:1:10" {
		t.Fatalf("HTTP Lookup failed: p=%+v err=%v", p, err)
	}
	res, err := b.Search(ctx, "اصل الفقه", 3)
	if err != nil || len(res) != 1 {
		t.Fatalf("HTTP Search failed: res=%+v err=%v", res, err)
	}
}

func TestHTTPTurathShamelaEngineREST(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/books/{book_id}/pages/{page}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("book_id") == "1446" && r.PathValue("page") == "143" && r.URL.Query().Get("vol") == "2" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"canonical_uri": "shamela:1446:2:143",
				"page": map[string]any{
					"canonical_uri": "shamela:1446:2:143",
					"book_id":       1446,
					"title":         "المجموع",
					"author":        "النووي",
					"vol":           2,
					"page":          143,
					"body":          "كِتَابٌ جَدِيدٌ فِي الْمَكْتَبَةِ الْكَبِيرَةِ",
				},
			})
			return
		}
		http.NotFound(w, r)
	})
	mux.HandleFunc("GET /v1/search", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("q") == "" {
			http.Error(w, "missing q", http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"hits": []map[string]any{
				{
					"canonical_uri": "quran:1:1",
					"kind":          "quran",
					"book_id":       0,
					"snippet":       "skip quran hit",
				},
				{
					"canonical_uri": "shamela:1446:2:143",
					"kind":          "book_page",
					"book_id":       1446,
					"title":         "المجموع",
					"author":        "النووي",
					"category":      "الفقه الشافعي",
					"vol":           2,
					"page":          143,
					"snippet":       "...<mark>كِتَابٌ</mark> <mark>جَدِيدٌ</mark>...",
				},
			},
		})
	})

	srv := httptest.NewServer(mux)
	defer srv.Close()

	b, err := NewHTTPTurathBackend(srv.URL, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	p, err := b.Lookup(ctx, "1446", 2, 143)
	if err != nil || p == nil || p.URI != "shamela:1446:2:143" || !strings.Contains(p.TextNorm, "المكتبه الكبيره") {
		t.Fatalf("shamela-engine REST Lookup failed: p=%+v err=%v", p, err)
	}

	miss, err := b.Lookup(ctx, "9999", 1, 1)
	if err != nil || miss != nil {
		t.Fatalf("expected (nil, nil) on missing page, got miss=%+v err=%v", miss, err)
	}

	// Query longer than snippet should trigger full-page fetch via Lookup and skip quran hits.
	hits, err := b.Search(ctx, "كتاب جديد في المكتبه الكبيره", 5)
	if err != nil || len(hits) != 1 || hits[0].URI != "shamela:1446:2:143" || !strings.Contains(hits[0].TextNorm, "المكتبه الكبيره") {
		t.Fatalf("shamela-engine REST Search failed: hits=%+v err=%v", hits, err)
	}
}
