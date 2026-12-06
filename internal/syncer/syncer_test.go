package syncer

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
)

func TestSyncNetworkAndChecksumVerification(t *testing.T) {
	quranUth := `{"verses":[{"id":1,"verse_key":"1:1","text_uthmani":"كِتَابٌ جَدِيدٌ"}]}`
	quranIml := `{"verses":[{"id":1,"verse_key":"1:1","text_imlaei":"كِتَابٌ جَدِيدٌ"}]}`
	chapters := `{"chapters":[{"id":1,"name_simple":"Al-Fatihah","name_arabic":"الفاتحة","verses_count":7}]}`
	araBukhari := `{"metadata":{"name":"Sahih al Bukhari","sections":{"1":"Revelation"}},"hadiths":[{"hadithnumber":1,"arabicnumber":1,"text":"دَرْسٌ فِي قَوَاعِدِ اللُّغَةِ الْعَرَبِيَّةِ","reference":{"book":1,"hadith":1}},{"hadithnumber":402.2,"arabicnumber":402,"text":"مَقَالَةٌ ثَانِيَةٌ","reference":{"book":8,"hadith":50}}]}`
	engBukhari := `{"metadata":{"name":"Sahih al Bukhari","sections":{"1":"Revelation"}},"hadiths":[{"hadithnumber":1,"arabicnumber":1,"text":"A sample English test passage for parser verification","reference":{"book":1,"hadith":1}}]}`
	araMuslim := `{"metadata":{"name":"Sahih Muslim","sections":{"0":"Intro","1":"Faith"}},"hadiths":[{"hadithnumber":1,"text":"","reference":{"book":0,"hadith":1}},{"hadithnumber":93,"arabicnumber":"8.01","text":"بُنِيَ الْمَنْهَجُ","reference":{"book":1,"hadith":1}}]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/quran/verses/uthmani":
			_, _ = w.Write([]byte(quranUth))
		case "/quran/verses/imlaei":
			_, _ = w.Write([]byte(quranIml))
		case "/chapters":
			_, _ = w.Write([]byte(chapters))
		case "/editions/ara-bukhari.min.json":
			_, _ = w.Write([]byte(araBukhari))
		case "/editions/eng-bukhari.min.json":
			_, _ = w.Write([]byte(engBukhari))
		case "/editions/ara-muslim.min.json":
			_, _ = w.Write([]byte(araMuslim))
		case "/editions/eng-muslim.min.json":
			http.NotFound(w, r)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	dbPath := filepath.Join(dir, "corpus.db")
	manifestPath := filepath.Join(dir, "manifest.json")

	res, err := Sync(context.Background(), Options{
		DBPath:             dbPath,
		Sources:            []string{"quran", "bukhari", "muslim"},
		IncludeEnglish:     true,
		WriteManifestPath:  manifestPath,
		HTTPClient:         srv.Client(),
		QuranAPIBase:       srv.URL,
		HadithCDNBase:      srv.URL + "/editions",
		HadithFallbackBase: srv.URL + "/editions",
		AllowPartialQuran:  true,
	})
	if err != nil {
		t.Fatalf("Sync failed: %v", err)
	}
	if res.Stats.QuranAyahs != 1 || res.Stats.HadithCollections["bukhari"] != 2 || res.Stats.HadithCollections["muslim"] != 1 {
		t.Fatalf("unexpected sync stats: %+v", res.Stats)
	}

	// Verify DB persists and resolves dual Muslim numbering + float Bukhari hadithnumber.
	st, err := corpus.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	defer st.Close()
	hs, err := st.LookupHadith(context.Background(), "muslim", "8")
	if err != nil || len(hs) != 1 || hs[0].HadithNumber != "93" {
		t.Fatalf("LookupHadith muslim 8 failed: hs=%+v err=%v", hs, err)
	}
	hsB, err := st.LookupHadith(context.Background(), "bukhari", "402.2")
	if err != nil || len(hsB) != 1 {
		t.Fatalf("LookupHadith bukhari 402.2 failed: hs=%+v err=%v", hsB, err)
	}

	// Tamper manifest checksum and verify Sync rejects before modifying target DB.
	rawMan, err := os.ReadFile(manifestPath)
	if err != nil {
		t.Fatal(err)
	}
	var m Manifest
	if err := json.Unmarshal(rawMan, &m); err != nil {
		t.Fatal(err)
	}
	entry := m.Files["quran_uthmani"]
	entry.SHA256 = strings.Repeat("0", 64)
	m.Files["quran_uthmani"] = entry
	badManPath := filepath.Join(dir, "bad-manifest.json")
	badBytes, _ := json.Marshal(m)
	_ = os.WriteFile(badManPath, badBytes, 0o644)

	_, err = Sync(context.Background(), Options{
		DBPath:            filepath.Join(dir, "should-not-exist.db"),
		Sources:           []string{"quran"},
		ManifestPath:      badManPath,
		HTTPClient:        srv.Client(),
		QuranAPIBase:      srv.URL,
		AllowPartialQuran: true,
	})
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected sha256 mismatch error, got: %v", err)
	}

	// Missing manifest key must fail rather than silently bypassing verification.
	incompleteManPath := filepath.Join(dir, "incomplete-manifest.json")
	_ = os.WriteFile(incompleteManPath, []byte(`{"generated_at":"2026-12-03T00:00:00Z","files":{}}`), 0o644)
	_, err = Sync(context.Background(), Options{
		DBPath:            filepath.Join(dir, "should-not-exist-2.db"),
		Sources:           []string{"quran"},
		ManifestPath:      incompleteManPath,
		HTTPClient:        srv.Client(),
		QuranAPIBase:      srv.URL,
		AllowPartialQuran: true,
	})
	if err == nil || !strings.Contains(err.Error(), "missing non-empty sha256") {
		t.Fatalf("expected missing sha256 error on incomplete manifest, got: %v", err)
	}

	// Tampered eng_bukhari checksum must abort Sync even though English edition is optional.
	var engBad Manifest
	if err := json.Unmarshal(rawMan, &engBad); err != nil {
		t.Fatal(err)
	}
	eb := engBad.Files["eng_bukhari"]
	eb.SHA256 = strings.Repeat("f", 64)
	engBad.Files["eng_bukhari"] = eb
	engBadPath := filepath.Join(dir, "eng-bad-manifest.json")
	engBadBytes, _ := json.Marshal(engBad)
	_ = os.WriteFile(engBadPath, engBadBytes, 0o644)

	_, err = Sync(context.Background(), Options{
		DBPath:             filepath.Join(dir, "should-not-exist-3.db"),
		Sources:            []string{"bukhari"},
		IncludeEnglish:     true,
		ManifestPath:       engBadPath,
		HTTPClient:         srv.Client(),
		HadithCDNBase:      srv.URL + "/editions",
		HadithFallbackBase: srv.URL + "/editions",
	})
	if err == nil || !strings.Contains(err.Error(), "sha256") {
		t.Fatalf("expected eng_bukhari sha256 mismatch to abort Sync, got: %v", err)
	}
}

func TestSyncQULDirAndFromFixture(t *testing.T) {
	dir := t.TempDir()
	qulDir := filepath.Join(dir, "qul")
	if err := os.MkdirAll(filepath.Join(qulDir, "surah"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(qulDir, "index.json"), []byte(`{
		"source": "QUL Test",
		"surahs": [{"id": 1, "nameSimple": "Al-Fatihah", "nameArabic": "الفاتحة", "versesCount": 1}]
	}`), 0o644)
	_ = os.WriteFile(filepath.Join(qulDir, "surah", "1.json"), []byte(`{
		"ayahs": [{"surahId": 1, "ayahNumber": 1, "verseKey": "1:1", "textUthmani": "مَـٰلِكِ", "sha256": "abc"}]
	}`), 0o644)

	dbPath := filepath.Join(dir, "qul.db")
	res, err := Sync(context.Background(), Options{
		DBPath:            dbPath,
		Sources:           []string{"quran"},
		QULDir:            qulDir,
		AllowPartialQuran: true,
	})
	if err != nil {
		t.Fatalf("Sync QULDir failed: %v", err)
	}
	if res.Stats.QuranAyahs != 1 {
		t.Fatalf("expected 1 ayah from QULDir, got %d", res.Stats.QuranAyahs)
	}

	st, err := corpus.OpenReadOnly(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	q, err := st.LookupQuran(context.Background(), 1, 1)
	if err != nil || q == nil || q.TextNormImlaei != "مالك" {
		t.Fatalf("expected UthmaniFallbackNorm 'مالك', got %+v err=%v", q, err)
	}
}

func TestExpandSourcesAndUnsupportedUpstreamCollection(t *testing.T) {
	sittah := ExpandSources([]string{"quran", "kutub-sittah", "bukhari"})
	wantSittah := []string{"quran", "bukhari", "muslim", "abudawud", "tirmidhi", "nasai", "ibnmajah"}
	if strings.Join(sittah, ",") != strings.Join(wantSittah, ",") {
		t.Fatalf("ExpandSources(kutub-sittah) = %v, want %v", sittah, wantSittah)
	}

	all := ExpandSources([]string{"kutub-all", "hadith-all", "malik"})
	wantAll := SupportedHadithSources()
	if strings.Join(all, ",") != strings.Join(wantAll, ",") {
		t.Fatalf("ExpandSources(kutub-all) = %v, want %v", all, wantAll)
	}

	_, err := Sync(context.Background(), Options{
		DBPath:  filepath.Join(t.TempDir(), "bad.db"),
		Sources: []string{"ahmad"},
	})
	if err == nil || !strings.Contains(err.Error(), "not available on upstream") {
		t.Fatalf("expected clear unsupported upstream error for ahmad, got: %v", err)
	}
}
