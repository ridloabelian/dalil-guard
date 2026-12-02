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
