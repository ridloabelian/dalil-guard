// Package syncer downloads or ingests verified Quran and Hadith corpora into
// a single atomic local SQLite FTS5 database with SHA-256 checksum verification.
package syncer

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

const (
	DefaultQuranAPIBase      = "https://api.quran.com/api/v4"
	DefaultHadithCDNBase     = "https://cdn.jsdelivr.net/gh/fawazahmed0/hadith-api@1/editions"
	DefaultHadithFallbackURL = "https://raw.githubusercontent.com/fawazahmed0/hadith-api/1/editions"
)

var (
	kutubSittahSources = []string{"bukhari", "muslim", "abudawud", "tirmidhi", "nasai", "ibnmajah"}
	allHadithSources   = []string{"bukhari", "muslim", "abudawud", "tirmidhi", "nasai", "ibnmajah", "malik", "nawawi", "qudsi", "dehlawi"}
)

// SupportedHadithSources returns the canonical Hadith collection slugs available from fawazahmed0/hadith-api.
func SupportedHadithSources() []string {
	out := make([]string, len(allHadithSources))
	copy(out, allHadithSources)
	return out
}

// ExpandSources expands source presets ("kutub-sittah", "kutub-all", "hadith-all")
// into individual canonical source identifiers while preserving order and deduplicating.
func ExpandSources(sources []string) []string {
	seen := make(map[string]struct{}, len(sources))
	out := make([]string, 0, len(sources))
	appendUnique := func(item string) {
		if _, exists := seen[item]; !exists {
			seen[item] = struct{}{}
			out = append(out, item)
		}
	}
	for _, raw := range sources {
		s := strings.ToLower(strings.TrimSpace(raw))
		if s == "" {
			continue
		}
		switch s {
		case "kutub-sittah", "kutub_sittah", "kutubsittah":
			for _, c := range kutubSittahSources {
				appendUnique(c)
			}
		case "kutub-all", "kutub_all", "hadith-all", "hadith_all":
			for _, c := range allHadithSources {
				appendUnique(c)
			}
		case "quran":
			appendUnique("quran")
		default:
			if col := uri.NormalizeCollection(s); col != "" {
				appendUnique(col)
			} else {
				appendUnique(s)
			}
		}
	}
	return out
}

func isSupportedUpstreamHadith(col string) bool {
	for _, s := range allHadithSources {
		if s == col {
			return true
		}
	}
	return false
}

// Options configures a corpus sync operation.
type Options struct {
	DBPath             string
	Sources            []string
	QULDir             string
	FromFixture        string
	ManifestPath       string
	WriteManifestPath  string
	IncludeEnglish     bool
	HTTPClient         *http.Client
	QuranAPIBase       string
	HadithCDNBase      string
	HadithFallbackBase string
	AllowPartialQuran  bool
	Progress           io.Writer
}

// ManifestEntry holds expected or computed checksum provenance for one source payload.
type ManifestEntry struct {
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	Bytes       int64  `json:"bytes"`
	Attribution string `json:"attribution"`
}

// Manifest maps source keys (e.g., "quran_uthmani", "ara_bukhari") to checksums.
type Manifest struct {
	GeneratedAt string                   `json:"generated_at"`
	Files       map[string]ManifestEntry `json:"files"`
}

// Result reports the completed sync outcome.
type Result struct {
	DBPath   string                `json:"db_path"`
	Sources  []corpus.CorpusSource `json:"sources"`
	Stats    corpus.StoreStats     `json:"stats"`
	Manifest *Manifest             `json:"manifest"`
}

// Sync builds a verified SQLite FTS5 corpus database atomically via a temporary file.
func Sync(ctx context.Context, opts Options) (*Result, error) {
	if strings.TrimSpace(opts.DBPath) == "" {
		return nil, fmt.Errorf("db path is required")
	}
	if opts.HTTPClient == nil {
		opts.HTTPClient = &http.Client{Timeout: 60 * time.Second}
	}
	if opts.QuranAPIBase == "" {
		opts.QuranAPIBase = DefaultQuranAPIBase
	}
	if opts.HadithCDNBase == "" {
		opts.HadithCDNBase = DefaultHadithCDNBase
	}
	if opts.HadithFallbackBase == "" {
		opts.HadithFallbackBase = DefaultHadithFallbackURL
	}
	if len(opts.Sources) == 0 {
		opts.Sources = []string{"quran", "bukhari", "muslim"}
	}
	expandedSources := ExpandSources(opts.Sources)

	var expectedManifest *Manifest
	if opts.ManifestPath != "" {
		m, err := loadManifest(opts.ManifestPath)
		if err != nil {
			return nil, err
		}
		expectedManifest = m
	}

	outManifest := &Manifest{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Files:       make(map[string]ManifestEntry),
	}

	if dir := filepath.Dir(opts.DBPath); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, fmt.Errorf("create db directory %s: %w", dir, err)
		}
	}

	tmpPath := fmt.Sprintf("%s.tmp.%d", opts.DBPath, time.Now().UnixNano())
	cleanupTmp := func() {
		_ = os.Remove(tmpPath)
		_ = os.Remove(tmpPath + "-wal")
		_ = os.Remove(tmpPath + "-shm")
	}
	defer cleanupTmp()

	store, err := corpus.Open(tmpPath)
	if err != nil {
		return nil, err
	}
	closed := false
	defer func() {
		if !closed {
			_ = store.Close()
		}
	}()

	if err := store.InitSchema(ctx); err != nil {
		return nil, err
	}

	if opts.FromFixture != "" {
		logProgress(opts.Progress, "Loading verified fixture %s...\n", opts.FromFixture)
		raw, err := os.ReadFile(opts.FromFixture)
		if err != nil {
			return nil, fmt.Errorf("read fixture: %w", err)
		}
		sum := sha256Hex(raw)
		if err := checkManifestChecksum(expectedManifest, "fixture", sum); err != nil {
			return nil, err
		}
		outManifest.Files["fixture"] = ManifestEntry{
			URL:         "file://" + opts.FromFixture,
			SHA256:      sum,
			Bytes:       int64(len(raw)),
			Attribution: "dalil-guard verified golden fixture",
		}
		if _, err := corpus.LoadFixtureIntoStore(ctx, store, opts.FromFixture); err != nil {
			return nil, err
		}
	} else {
		for _, src := range expandedSources {
			normSrc := strings.ToLower(strings.TrimSpace(src))
			if normSrc == "" {
				continue
			}
			if normSrc == "quran" {
				if opts.QULDir != "" {
					if err := ingestQuranFromQULDir(ctx, store, opts.QULDir, expectedManifest, outManifest, opts); err != nil {
						return nil, err
					}
				} else {
					if err := ingestQuranFromAPI(ctx, store, expectedManifest, outManifest, opts); err != nil {
						return nil, err
					}
				}
				continue
			}
			col := uri.NormalizeCollection(normSrc)
			if col == "" {
				return nil, fmt.Errorf("unsupported source %q", src)
			}
			if opts.HadithCDNBase == DefaultHadithCDNBase && !isSupportedUpstreamHadith(col) {
				return nil, fmt.Errorf("hadith collection %q is not available on upstream fawazahmed0/hadith-api (supported: %s)",
					col, strings.Join(SupportedHadithSources(), ", "))
			}
			if err := ingestHadithCollection(ctx, store, col, expectedManifest, outManifest, opts); err != nil {
				return nil, err
			}
		}
	}

	// Consolidate WAL back into main SQLite file so atomic rename yields a single clean file.
	if _, err := store.DB().ExecContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE); PRAGMA journal_mode=DELETE;`); err != nil {
		return nil, fmt.Errorf("checkpoint sqlite: %w", err)
	}

	stats, err := store.Stats(ctx)
	if err != nil {
		return nil, err
	}
	sources, err := store.Sources(ctx)
	if err != nil {
		return nil, err
	}

	if err := store.Close(); err != nil {
		return nil, err
	}
	closed = true

	// Clean up any stale sidecar files on destination before atomic swap.
	_ = os.Remove(opts.DBPath + "-wal")
	_ = os.Remove(opts.DBPath + "-shm")
	if err := os.Rename(tmpPath, opts.DBPath); err != nil {
		return nil, fmt.Errorf("atomic replace %s: %w", opts.DBPath, err)
	}

	if opts.WriteManifestPath != "" {
		if err := writeManifest(opts.WriteManifestPath, outManifest); err != nil {
			return nil, err
		}
	}

	return &Result{
		DBPath:   opts.DBPath,
		Sources:  sources,
		Stats:    stats,
		Manifest: outManifest,
	}, nil
}

// --- Quran API ingestion ---

type quranVersesResp struct {
	Verses []struct {
		ID          int    `json:"id"`
		VerseKey    string `json:"verse_key"`
		TextUthmani string `json:"text_uthmani"`
		TextImlaei  string `json:"text_imlaei"`
	} `json:"verses"`
}

type quranChaptersResp struct {
	Chapters []struct {
		ID          int    `json:"id"`
		NameSimple  string `json:"name_simple"`
		NameArabic  string `json:"name_arabic"`
		VersesCount int    `json:"verses_count"`
	} `json:"chapters"`
}

func ingestQuranFromAPI(ctx context.Context, store *corpus.Store, expected *Manifest, out *Manifest, opts Options) error {
	base := strings.TrimRight(opts.QuranAPIBase, "/")
	uthURL := base + "/quran/verses/uthmani"
	imlURL := base + "/quran/verses/imlaei"
	chURL := base + "/chapters?language=en"

	logProgress(opts.Progress, "Fetching Quran Uthmani from %s...\n", uthURL)
	uthBytes, uthSum, err := fetchVerified(ctx, opts.HTTPClient, uthURL, "", expected, "quran_uthmani")
	if err != nil {
		return err
	}
	out.Files["quran_uthmani"] = ManifestEntry{
		URL:         uthURL,
		SHA256:      uthSum,
		Bytes:       int64(len(uthBytes)),
		Attribution: "Quran.com API v4 / King Fahd Glorious Quran Printing Complex (Uthmani)",
	}

	logProgress(opts.Progress, "Fetching Quran Imlaei from %s...\n", imlURL)
	imlBytes, imlSum, err := fetchVerified(ctx, opts.HTTPClient, imlURL, "", expected, "quran_imlaei")
	if err != nil {
		return err
	}
	out.Files["quran_imlaei"] = ManifestEntry{
		URL:         imlURL,
		SHA256:      imlSum,
		Bytes:       int64(len(imlBytes)),
		Attribution: "Quran.com API v4 (Imlaei)",
	}

	logProgress(opts.Progress, "Fetching Quran chapters metadata from %s...\n", chURL)
	chBytes, chSum, err := fetchVerified(ctx, opts.HTTPClient, chURL, "", expected, "quran_chapters")
	if err != nil {
		return err
	}
	out.Files["quran_chapters"] = ManifestEntry{
		URL:         chURL,
		SHA256:      chSum,
		Bytes:       int64(len(chBytes)),
		Attribution: "Quran.com API v4 Chapters Metadata",
	}

	var uthResp, imlResp quranVersesResp
	if err := json.Unmarshal(uthBytes, &uthResp); err != nil {
		return fmt.Errorf("parse uthmani response: %w", err)
	}
	if err := json.Unmarshal(imlBytes, &imlResp); err != nil {
		return fmt.Errorf("parse imlaei response: %w", err)
	}
	var chResp quranChaptersResp
	if err := json.Unmarshal(chBytes, &chResp); err != nil {
		return fmt.Errorf("parse chapters response: %w", err)
	}

	if !opts.AllowPartialQuran && len(uthResp.Verses) != 6236 {
		return fmt.Errorf("expected 6236 uthmani ayahs, got %d", len(uthResp.Verses))
	}

	imlaeiByKey := make(map[string]string, len(imlResp.Verses))
	for _, v := range imlResp.Verses {
		imlaeiByKey[v.VerseKey] = strings.TrimSpace(v.TextImlaei)
	}

	surahs := make([]corpus.SurahInfo, 0, len(chResp.Chapters))
	for _, c := range chResp.Chapters {
		surahs = append(surahs, corpus.SurahInfo{
			ID:          c.ID,
			NameSimple:  c.NameSimple,
			NameArabic:  c.NameArabic,
			VersesCount: c.VersesCount,
		})
	}

	ayahs := make([]corpus.FixtureAyah, 0, len(uthResp.Verses))
	for _, v := range uthResp.Verses {
		surah, ayah, err := parseVerseKey(v.VerseKey)
		if err != nil {
			return err
		}
		uthText := strings.TrimSpace(v.TextUthmani)
		imlText := imlaeiByKey[v.VerseKey]
		if imlText == "" {
			imlText = uthText
		}
		ayahs = append(ayahs, corpus.FixtureAyah{
			Surah:       surah,
			Ayah:        ayah,
			TextUthmani: uthText,
			TextImlaei:  imlText,
			SHA256:      sha256Hex([]byte(uthText)),
		})
	}

	fx := &corpus.FixtureCorpus{
		Surahs:     surahs,
		QuranAyahs: ayahs,
		Sources: []corpus.CorpusSource{
			{
				Name:        "quran",
				Version:     "v4",
				URL:         uthURL,
				SHA256:      uthSum,
				RecordCount: len(ayahs),
				Attribution: "Quran.com API v4 (Uthmani + Imlaei)",
				SyncedAt:    time.Now().UTC().Format(time.RFC3339),
			},
		},
	}
	return corpus.PopulateStoreFromFixture(ctx, store, fx)
}

// --- QUL offline directory ingestion (compatible with quran.uno public/qul layout) ---

type qulIndexFile struct {
	Source        string `json:"source"`
	DatasetSHA256 string `json:"datasetSha256"`
	Surahs        []struct {
		ID          int    `json:"id"`
		NameSimple  string `json:"nameSimple"`
		NameArabic  string `json:"nameArabic"`
		VersesCount int    `json:"versesCount"`
	} `json:"surahs"`
}

type qulSurahFile struct {
	Ayahs []struct {
		SurahID     int    `json:"surahId"`
		AyahNumber  int    `json:"ayahNumber"`
		VerseKey    string `json:"verseKey"`
		TextUthmani string `json:"textUthmani"`
		SHA256      string `json:"sha256"`
	} `json:"ayahs"`
}

func ingestQuranFromQULDir(ctx context.Context, store *corpus.Store, dir string, expected *Manifest, out *Manifest, opts Options) error {
	indexPath := filepath.Join(dir, "index.json")
	idxRaw, err := os.ReadFile(indexPath)
	if err != nil {
		return fmt.Errorf("read QUL index.json: %w", err)
	}
	var idx qulIndexFile
	if err := json.Unmarshal(idxRaw, &idx); err != nil {
		return fmt.Errorf("parse QUL index.json: %w", err)
	}

	h := sha256.New()
	h.Write(idxRaw)

	surahs := make([]corpus.SurahInfo, 0, len(idx.Surahs))
	ayahs := make([]corpus.FixtureAyah, 0, 6236)

	for _, s := range idx.Surahs {
		surahs = append(surahs, corpus.SurahInfo{
			ID:          s.ID,
			NameSimple:  s.NameSimple,
			NameArabic:  s.NameArabic,
			VersesCount: s.VersesCount,
		})
		sPath := filepath.Join(dir, "surah", fmt.Sprintf("%d.json", s.ID))
		sRaw, err := os.ReadFile(sPath)
		if err != nil {
			return fmt.Errorf("read QUL surah file %s: %w", sPath, err)
		}
		h.Write(sRaw)
		var sf qulSurahFile
		if err := json.Unmarshal(sRaw, &sf); err != nil {
			return fmt.Errorf("parse QUL surah %s: %w", sPath, err)
		}
		for _, a := range sf.Ayahs {
			txt := strings.TrimSpace(a.TextUthmani)
			aySum := a.SHA256
			if aySum == "" {
				aySum = sha256Hex([]byte(txt))
			}
			ayahs = append(ayahs, corpus.FixtureAyah{
				Surah:       a.SurahID,
				Ayah:        a.AyahNumber,
				TextUthmani: txt,
				TextImlaei:  "",
				SHA256:      aySum,
			})
		}
	}

	if !opts.AllowPartialQuran && len(ayahs) != 6236 {
		return fmt.Errorf("QUL dir %s yielded %d ayahs, expected 6236", dir, len(ayahs))
	}

	dirSum := hex.EncodeToString(h.Sum(nil))
	if err := checkManifestChecksum(expected, "quran_qul_dir", dirSum); err != nil {
		return err
	}
	out.Files["quran_qul_dir"] = ManifestEntry{
		URL:         "file://" + dir,
		SHA256:      dirSum,
		Bytes:       int64(len(ayahs)),
		Attribution: idx.Source,
	}

	fx := &corpus.FixtureCorpus{
		Surahs:     surahs,
		QuranAyahs: ayahs,
		Sources: []corpus.CorpusSource{
			{
				Name:        "quran",
				Version:     "qul-local",
				URL:         "file://" + dir,
				SHA256:      dirSum,
				RecordCount: len(ayahs),
				Attribution: idx.Source,
				SyncedAt:    time.Now().UTC().Format(time.RFC3339),
			},
		},
	}
	return corpus.PopulateStoreFromFixture(ctx, store, fx)
}

// --- Hadith API ingestion (fawazahmed0/hadith-api) ---

type flexNumber string

func (f *flexNumber) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		*f = ""
		return nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return err
		}
		*f = flexNumber(strings.TrimSpace(s))
		return nil
	}
	*f = flexNumber(string(trimmed))
	return nil
}

type hadithEditionPayload struct {
	Metadata struct {
		Name     string            `json:"name"`
		Sections map[string]string `json:"sections"`
	} `json:"metadata"`
	Hadiths []struct {
		HadithNumber flexNumber `json:"hadithnumber"`
		ArabicNumber flexNumber `json:"arabicnumber"`
		Text         string     `json:"text"`
		Grades       []struct {
			Grade string `json:"grade"`
		} `json:"grades"`
		Reference struct {
			Book   flexNumber `json:"book"`
			Hadith flexNumber `json:"hadith"`
		} `json:"reference"`
	} `json:"hadiths"`
}

func ingestHadithCollection(ctx context.Context, store *corpus.Store, col string, expected *Manifest, out *Manifest, opts Options) error {
	cdnBase := strings.TrimRight(opts.HadithCDNBase, "/")
	fbBase := strings.TrimRight(opts.HadithFallbackBase, "/")

	araPrimary := fmt.Sprintf("%s/ara-%s.min.json", cdnBase, col)
	araFallback := fmt.Sprintf("%s/ara-%s.min.json", fbBase, col)
	araKey := "ara_" + col

	logProgress(opts.Progress, "Fetching %s Arabic edition from %s...\n", col, araPrimary)
	araBytes, araSum, err := fetchVerified(ctx, opts.HTTPClient, araPrimary, araFallback, expected, araKey)
	if err != nil {
		return fmt.Errorf("fetch %s arabic: %w", col, err)
	}
	out.Files[araKey] = ManifestEntry{
		URL:         araPrimary,
		SHA256:      araSum,
		Bytes:       int64(len(araBytes)),
		Attribution: fmt.Sprintf("fawazahmed0/hadith-api (ara-%s)", col),
	}

	var araPayload hadithEditionPayload
	if err := json.Unmarshal(araBytes, &araPayload); err != nil {
		return fmt.Errorf("parse %s arabic JSON: %w", col, err)
	}

	engTextByNum := make(map[string]string)
	engGradeByNum := make(map[string]string)
	if opts.IncludeEnglish {
		engPrimary := fmt.Sprintf("%s/eng-%s.min.json", cdnBase, col)
		engFallback := fmt.Sprintf("%s/eng-%s.min.json", fbBase, col)
		engKey := "eng_" + col
		logProgress(opts.Progress, "Fetching %s English edition from %s...\n", col, engPrimary)
		engBytes, engSum, engErr := fetchVerified(ctx, opts.HTTPClient, engPrimary, engFallback, expected, engKey)
		if engErr == nil {
			out.Files[engKey] = ManifestEntry{
				URL:         engPrimary,
				SHA256:      engSum,
				Bytes:       int64(len(engBytes)),
				Attribution: fmt.Sprintf("fawazahmed0/hadith-api (eng-%s)", col),
			}
			var engPayload hadithEditionPayload
			if err := json.Unmarshal(engBytes, &engPayload); err == nil {
				for _, h := range engPayload.Hadiths {
					hn := string(h.HadithNumber)
					if hn == "" {
						continue
					}
					if txt := strings.TrimSpace(h.Text); txt != "" {
						engTextByNum[hn] = txt
					}
					if len(h.Grades) > 0 && h.Grades[0].Grade != "" {
						engGradeByNum[hn] = h.Grades[0].Grade
					}
				}
			}
		} else {
			if errors.Is(engErr, errChecksumMismatch) {
				return engErr
			}
			if expected != nil {
				if _, pinned := expected.Files[engKey]; pinned {
					return fmt.Errorf("fetch pinned %s: %w", engKey, engErr)
				}
			}
			logProgress(opts.Progress, "Warning: skipping English edition for %s: %v\n", col, engErr)
		}
	}

	records := make([]corpus.FixtureHadith, 0, len(araPayload.Hadiths))
	for _, h := range araPayload.Hadiths {
		hn := strings.TrimSpace(string(h.HadithNumber))
		an := strings.TrimSpace(string(h.ArabicNumber))
		arText := strings.TrimSpace(h.Text)
		enText := engTextByNum[hn]

		// Skip empty placeholder rows (e.g. Sahih Muslim intro gaps).
		if arText == "" && enText == "" {
			continue
		}
		if hn == "" {
			continue
		}
		bookNum := string(h.Reference.Book)
		bookName := araPayload.Metadata.Sections[bookNum]
		grade := ""
		if len(h.Grades) > 0 {
			grade = h.Grades[0].Grade
		}
		if grade == "" {
			grade = engGradeByNum[hn]
		}
		records = append(records, corpus.FixtureHadith{
			Collection:   col,
			HadithNumber: hn,
			ArabicNumber: an,
			BookNumber:   bookNum,
			BookName:     bookName,
			TextArabic:   arText,
			TextEN:       enText,
			Grade:        grade,
		})
	}

	if len(records) == 0 {
		return fmt.Errorf("hadith collection %s produced zero non-empty records", col)
	}

	fx := &corpus.FixtureCorpus{
		Hadiths: records,
		Sources: []corpus.CorpusSource{
			{
				Name:        "hadith:" + col,
				Version:     "1",
				URL:         araPrimary,
				SHA256:      araSum,
				RecordCount: len(records),
				Attribution: fmt.Sprintf("fawazahmed0/hadith-api (%s)", araPayload.Metadata.Name),
				SyncedAt:    time.Now().UTC().Format(time.RFC3339),
			},
		},
	}
	return corpus.PopulateStoreFromFixture(ctx, store, fx)
}

func fetchVerified(ctx context.Context, client *http.Client, primaryURL, fallbackURL string, expected *Manifest, key string) ([]byte, string, error) {
	data, err := fetchBytes(ctx, client, primaryURL)
	if err != nil && fallbackURL != "" {
		data, err = fetchBytes(ctx, client, fallbackURL)
	}
	if err != nil {
		return nil, "", err
	}
	sum := sha256Hex(data)
	if err := checkManifestChecksum(expected, key, sum); err != nil {
		return nil, "", err
	}
	return data, sum, nil
}

func fetchBytes(ctx context.Context, client *http.Client, rawURL string) ([]byte, error) {
	var lastErr error
	for attempt := 1; attempt <= 3; attempt++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "dalil-guard-sync/0.2.0")
		resp, err := client.Do(req)
		if err == nil {
			body, readErr := io.ReadAll(io.LimitReader(resp.Body, 128<<20))
			_ = resp.Body.Close()
			if resp.StatusCode >= 200 && resp.StatusCode < 300 && readErr == nil {
				return body, nil
			}
			if readErr != nil {
				lastErr = readErr
			} else {
				lastErr = fmt.Errorf("HTTP %d from %s", resp.StatusCode, rawURL)
			}
		} else {
			lastErr = err
		}
		if attempt < 3 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(attempt*300) * time.Millisecond):
			}
		}
	}
	return nil, lastErr
}

var errChecksumMismatch = errors.New("sha256 checksum mismatch")

func checkManifestChecksum(expected *Manifest, key, actual string) error {
	if expected == nil {
		return nil
	}
	entry, ok := expected.Files[key]
	if !ok || strings.TrimSpace(entry.SHA256) == "" {
		return fmt.Errorf("%w: manifest missing non-empty sha256 for %s", errChecksumMismatch, key)
	}
	want := strings.ToLower(strings.TrimSpace(entry.SHA256))
	if want != strings.ToLower(actual) {
		return fmt.Errorf("%w for %s: got %s, want %s", errChecksumMismatch, key, actual, want)
	}
	return nil
}

func loadManifest(path string) (*Manifest, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read manifest %s: %w", path, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("parse manifest %s: %w", path, err)
	}
	return &m, nil
}

func writeManifest(path string, m *Manifest) error {
	// Sort map keys cleanly via standard MarshalIndent.
	keys := make([]string, 0, len(m.Files))
	for k := range m.Files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func parseVerseKey(vk string) (int, int, error) {
	parts := strings.Split(strings.TrimSpace(vk), ":")
	if len(parts) != 2 {
		return 0, 0, fmt.Errorf("invalid verse_key %q", vk)
	}
	s, err1 := strconv.Atoi(parts[0])
	a, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || s < 1 || s > 114 || a < 1 {
		return 0, 0, fmt.Errorf("invalid verse_key %q", vk)
	}
	return s, a, nil
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func logProgress(w io.Writer, format string, args ...any) {
	if w != nil {
		_, _ = fmt.Fprintf(w, format, args...)
	}
}
