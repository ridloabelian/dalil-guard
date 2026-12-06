package corpus

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	_ "modernc.org/sqlite"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// QuranAyah represents a canonical Quran verse record stored in SQLite.
type QuranAyah struct {
	URI             string `json:"uri"`
	Surah           int    `json:"surah"`
	Ayah            int    `json:"ayah"`
	TextUthmani     string `json:"text_uthmani"`
	TextImlaei      string `json:"text_imlaei"`
	TextNormUthmani string `json:"text_norm_uthmani"`
	TextNormImlaei  string `json:"text_norm_imlaei"`
	SHA256          string `json:"sha256,omitempty"`
}

// HadithRecord represents a canonical Hadith record stored in SQLite.
type HadithRecord struct {
	ID               int64  `json:"id"`
	URI              string `json:"uri"`
	Collection       string `json:"collection"`
	HadithNumber     string `json:"hadith_number"`
	ArabicNumber     string `json:"arabic_number,omitempty"`
	ArabicNumberBase string `json:"arabic_number_base,omitempty"`
	BookNumber       string `json:"book_number,omitempty"`
	BookName         string `json:"book_name,omitempty"`
	TextArabic       string `json:"text_arabic"`
	TextEN           string `json:"text_en,omitempty"`
	TextNorm         string `json:"text_norm"`
	Grade            string `json:"grade,omitempty"`
}

// CorpusSource records provenance and checksum verification metadata for an ingested source.
type CorpusSource struct {
	Name        string `json:"name"`
	Version     string `json:"version"`
	URL         string `json:"url"`
	SHA256      string `json:"sha256"`
	RecordCount int    `json:"record_count"`
	Attribution string `json:"attribution"`
	SyncedAt    string `json:"synced_at"`
}

// StoreStats summarizes loaded local corpus counts.
type StoreStats struct {
	QuranAyahs        int            `json:"quran_ayahs"`
	HadithCount       int            `json:"hadith_count"`
	HadithCollections map[string]int `json:"hadith_collections"`
	Sources           []CorpusSource `json:"sources,omitempty"`
}

// Store wraps a pure-Go SQLite FTS5 corpus database.
type Store struct {
	db   *sql.DB
	path string
}

// Open opens (or creates) a read-write SQLite corpus database at path.
func Open(path string) (*Store, error) {
	if path != ":memory:" && !strings.HasPrefix(path, "file:") {
		if dir := filepath.Dir(path); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return nil, fmt.Errorf("create db dir %s: %w", dir, err)
			}
		}
	}
	dsn := path
	if path == ":memory:" {
		dsn = "file::memory:?cache=shared&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)"
	} else if !strings.HasPrefix(path, "file:") {
		dsn = fmt.Sprintf("file:%s?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)", path)
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	// SQLite in-memory shared or single-writer benefits from modest connection limits.
	if path == ":memory:" {
		db.SetMaxOpenConns(1)
	} else {
		db.SetMaxOpenConns(4)
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping sqlite %s: %w", path, err)
	}
	return &Store{db: db, path: path}, nil
}

// OpenReadOnly opens an existing SQLite corpus database in read-only mode.
func OpenReadOnly(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("corpus db %s: %w", path, err)
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open readonly sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(4)
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping readonly sqlite %s: %w", path, err)
	}
	return &Store{db: db, path: path}, nil
}

// DB exposes the underlying *sql.DB handle for transactional batch loaders.
func (s *Store) DB() *sql.DB {
	return s.db
}

// Close closes the SQLite connection pool.
func (s *Store) Close() error {
	if s.db != nil {
		return s.db.Close()
	}
	return nil
}

// InitSchema creates all relational tables, indexes, and FTS5 virtual tables if missing.
func (s *Store) InitSchema(ctx context.Context) error {
	if _, err := s.db.ExecContext(ctx, schemaDDL); err != nil {
		return fmt.Errorf("init schema: %w", err)
	}
	return nil
}

// LookupQuran fetches a single Quran ayah by surah (1..114) and ayah number.
func (s *Store) LookupQuran(ctx context.Context, surah, ayah int) (*QuranAyah, error) {
	var q QuranAyah
	err := s.db.QueryRowContext(ctx, `
		SELECT uri, surah, ayah, text_uthmani, text_imlaei, text_norm_uthmani, text_norm_imlaei, sha256
		FROM quran_ayahs
		WHERE surah = ? AND ayah = ?
		LIMIT 1`, surah, ayah,
	).Scan(&q.URI, &q.Surah, &q.Ayah, &q.TextUthmani, &q.TextImlaei, &q.TextNormUthmani, &q.TextNormImlaei, &q.SHA256)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &q, nil
}

// LookupQuranRange fetches contiguous Quran ayahs [startAyah..endAyah] for surah ordered by ayah.
func (s *Store) LookupQuranRange(ctx context.Context, surah, startAyah, endAyah int) ([]QuranAyah, error) {
	if surah < 1 || surah > 114 || startAyah < 1 || endAyah < startAyah {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT uri, surah, ayah, text_uthmani, text_imlaei, text_norm_uthmani, text_norm_imlaei, sha256
		FROM quran_ayahs
		WHERE surah = ? AND ayah >= ? AND ayah <= ?
		ORDER BY ayah ASC`, surah, startAyah, endAyah)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []QuranAyah
	for rows.Next() {
		var q QuranAyah
		if err := rows.Scan(&q.URI, &q.Surah, &q.Ayah, &q.TextUthmani, &q.TextImlaei, &q.TextNormUthmani, &q.TextNormImlaei, &q.SHA256); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// SearchQuranFTS queries quran_fts using safe quoted tokens ranked by BM25.
// If strict AND matching yields zero rows for multi-token input, it falls back
// to an OR query so callers can identify altered/mismatched candidate ayahs.
func (s *Store) SearchQuranFTS(ctx context.Context, queryNorm string, limit int) ([]QuranAyah, error) {
	if limit <= 0 {
		limit = 5
	}
	tokens := arabic.Tokens(arabic.Normalize(queryNorm))
	if len(tokens) == 0 {
		return nil, nil
	}
	res, err := s.queryQuranFTS(ctx, buildFTSMatchQuery(tokens, false), limit)
	if err != nil {
		return nil, err
	}
	if len(res) == 0 && len(tokens) >= 2 {
		res, err = s.queryQuranFTS(ctx, buildFTSMatchQuery(tokens, true), limit)
	}
	return res, err
}

func (s *Store) queryQuranFTS(ctx context.Context, matchExpr string, limit int) ([]QuranAyah, error) {
	if matchExpr == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT a.uri, a.surah, a.ayah, a.text_uthmani, a.text_imlaei, a.text_norm_uthmani, a.text_norm_imlaei, a.sha256
		FROM quran_fts f
		JOIN quran_ayahs a ON a.uri = f.uri
		WHERE quran_fts MATCH ?
		ORDER BY bm25(quran_fts)
		LIMIT ?`, matchExpr, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []QuranAyah
	for rows.Next() {
		var q QuranAyah
		if err := rows.Scan(&q.URI, &q.Surah, &q.Ayah, &q.TextUthmani, &q.TextImlaei, &q.TextNormUthmani, &q.TextNormImlaei, &q.SHA256); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

// LookupHadith retrieves all Hadith records matching collection and number across
// hadith_number, arabic_number, and arabic_number_base (supporting dual Muslim numbering).
func (s *Store) LookupHadith(ctx context.Context, collection, number string) ([]HadithRecord, error) {
	col := uri.NormalizeCollection(collection)
	num := strings.TrimSpace(arabic.NormalizeDigits(number))
	if col == "" || num == "" {
		return nil, nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, uri, collection, hadith_number, arabic_number, arabic_number_base,
		       book_number, book_name, text_arabic, text_en, text_norm, grade
		FROM hadiths
		WHERE collection = ?
		  AND (hadith_number = ? OR arabic_number = ? OR arabic_number_base = ?)
		ORDER BY id ASC`, col, num, num, num)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []HadithRecord
	for rows.Next() {
		var h HadithRecord
		if err := rows.Scan(
			&h.ID, &h.URI, &h.Collection, &h.HadithNumber, &h.ArabicNumber, &h.ArabicNumberBase,
			&h.BookNumber, &h.BookName, &h.TextArabic, &h.TextEN, &h.TextNorm, &h.Grade,
		); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// SearchHadithFTS searches hadiths_fts ranked by BM25, optionally scoped to collection.
func (s *Store) SearchHadithFTS(ctx context.Context, queryNorm string, collection string, limit int) ([]HadithRecord, error) {
	if limit <= 0 {
		limit = 5
	}
	col := uri.NormalizeCollection(collection)
	tokens := arabic.Tokens(arabic.Normalize(queryNorm))
	if len(tokens) == 0 {
		return nil, nil
	}
	res, err := s.queryHadithFTS(ctx, buildFTSMatchQuery(tokens, false), col, limit)
	if err != nil {
		return nil, err
	}
	if len(res) == 0 && len(tokens) >= 2 {
		res, err = s.queryHadithFTS(ctx, buildFTSMatchQuery(tokens, true), col, limit)
	}
	return res, err
}

func (s *Store) queryHadithFTS(ctx context.Context, matchExpr, collection string, limit int) ([]HadithRecord, error) {
	if matchExpr == "" {
		return nil, nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	if collection != "" {
		rows, err = s.db.QueryContext(ctx, `
			SELECT h.id, h.uri, h.collection, h.hadith_number, h.arabic_number, h.arabic_number_base,
			       h.book_number, h.book_name, h.text_arabic, h.text_en, h.text_norm, h.grade
			FROM hadiths_fts f
			JOIN hadiths h ON h.id = f.hadith_id
			WHERE hadiths_fts MATCH ? AND h.collection = ?
			ORDER BY bm25(hadiths_fts)
			LIMIT ?`, matchExpr, collection, limit)
	} else {
		rows, err = s.db.QueryContext(ctx, `
			SELECT h.id, h.uri, h.collection, h.hadith_number, h.arabic_number, h.arabic_number_base,
			       h.book_number, h.book_name, h.text_arabic, h.text_en, h.text_norm, h.grade
			FROM hadiths_fts f
			JOIN hadiths h ON h.id = f.hadith_id
			WHERE hadiths_fts MATCH ?
			ORDER BY bm25(hadiths_fts)
			LIMIT ?`, matchExpr, limit)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []HadithRecord
	for rows.Next() {
		var h HadithRecord
		if err := rows.Scan(
			&h.ID, &h.URI, &h.Collection, &h.HadithNumber, &h.ArabicNumber, &h.ArabicNumberBase,
			&h.BookNumber, &h.BookName, &h.TextArabic, &h.TextEN, &h.TextNorm, &h.Grade,
		); err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// HasQuran reports whether at least one Quran ayah is loaded.
func (s *Store) HasQuran(ctx context.Context) bool {
	var cnt int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM quran_ayahs`).Scan(&cnt); err != nil {
		return false
	}
	return cnt > 0
}

// LoadedHadithCollections returns the set of collection slugs present in the hadiths table.
func (s *Store) LoadedHadithCollections(ctx context.Context) map[string]bool {
	out := make(map[string]bool)
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT collection FROM hadiths`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err == nil && col != "" {
			out[col] = true
		}
	}
	return out
}

// Sources returns provenance records from corpus_sources.
func (s *Store) Sources(ctx context.Context) ([]CorpusSource, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT name, version, url, sha256, record_count, attribution, synced_at
		FROM corpus_sources
		ORDER BY name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []CorpusSource
	for rows.Next() {
		var src CorpusSource
		if err := rows.Scan(&src.Name, &src.Version, &src.URL, &src.SHA256, &src.RecordCount, &src.Attribution, &src.SyncedAt); err != nil {
			return nil, err
		}
		out = append(out, src)
	}
	return out, rows.Err()
}

// Stats returns record counts and loaded collections for diagnostics and health checks.
func (s *Store) Stats(ctx context.Context) (StoreStats, error) {
	st := StoreStats{
		HadithCollections: make(map[string]int),
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM quran_ayahs`).Scan(&st.QuranAyahs); err != nil {
		return st, err
	}
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(1) FROM hadiths`).Scan(&st.HadithCount); err != nil {
		return st, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT collection, COUNT(1) FROM hadiths GROUP BY collection`)
	if err != nil {
		return st, err
	}
	defer rows.Close()
	for rows.Next() {
		var col string
		var cnt int
		if err := rows.Scan(&col, &cnt); err != nil {
			return st, err
		}
		st.HadithCollections[col] = cnt
	}
	if err := rows.Err(); err != nil {
		return st, err
	}
	sources, err := s.Sources(ctx)
	if err == nil {
		st.Sources = sources
	}
	return st, nil
}

func buildFTSMatchQuery(tokens []string, orMode bool) string {
	seen := make(map[string]struct{}, len(tokens))
	quoted := make([]string, 0, len(tokens))
	for _, t := range tokens {
		clean := strings.ReplaceAll(t, `"`, "")
		if clean == "" {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		quoted = append(quoted, `"`+clean+`"`)
	}
	if len(quoted) == 0 {
		return ""
	}
	if orMode {
		return strings.Join(quoted, " OR ")
	}
	return strings.Join(quoted, " ")
}
