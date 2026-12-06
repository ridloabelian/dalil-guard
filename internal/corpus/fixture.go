package corpus

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// FixtureCorpus is the JSON representation of a small verified test/golden corpus
// fetched from real upstream sources with SHA-256 provenance.
type FixtureCorpus struct {
	GeneratedAt string          `json:"generated_at"`
	Sources     []CorpusSource  `json:"sources"`
	Surahs      []SurahInfo     `json:"surahs"`
	QuranAyahs  []FixtureAyah   `json:"quran_ayahs"`
	Hadiths     []FixtureHadith `json:"hadiths"`
}

// FixtureAyah represents one verified Quran ayah in a fixture file.
type FixtureAyah struct {
	Surah       int    `json:"surah"`
	Ayah        int    `json:"ayah"`
	TextUthmani string `json:"text_uthmani"`
	TextImlaei  string `json:"text_imlaei"`
	SHA256      string `json:"sha256,omitempty"`
}

// FixtureHadith represents one verified Hadith record in a fixture file.
type FixtureHadith struct {
	Collection   string `json:"collection"`
	HadithNumber string `json:"hadith_number"`
	ArabicNumber string `json:"arabic_number,omitempty"`
	BookNumber   string `json:"book_number,omitempty"`
	BookName     string `json:"book_name,omitempty"`
	TextArabic   string `json:"text_arabic"`
	TextEN       string `json:"text_en,omitempty"`
	Grade        string `json:"grade,omitempty"`
}

// LoadFixtureIntoStore hydrates a Store from a JSON fixture file inside a transaction.
func LoadFixtureIntoStore(ctx context.Context, store *Store, path string) (*FixtureCorpus, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read fixture %s: %w", path, err)
	}
	var fx FixtureCorpus
	if err := json.Unmarshal(raw, &fx); err != nil {
		return nil, fmt.Errorf("parse fixture %s: %w", path, err)
	}
	if err := PopulateStoreFromFixture(ctx, store, &fx); err != nil {
		return nil, err
	}
	return &fx, nil
}

// PopulateStoreFromFixture inserts a parsed FixtureCorpus into store atomically.
func PopulateStoreFromFixture(ctx context.Context, store *Store, fx *FixtureCorpus) error {
	if err := store.InitSchema(ctx); err != nil {
		return err
	}

	tx, err := store.DB().BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	if len(fx.Sources) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT OR REPLACE INTO corpus_sources (name, version, url, sha256, record_count, attribution, synced_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		for _, src := range fx.Sources {
			if _, err := stmt.ExecContext(ctx, src.Name, src.Version, src.URL, src.SHA256, src.RecordCount, src.Attribution, src.SyncedAt); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}

	if len(fx.Surahs) > 0 {
		stmt, err := tx.PrepareContext(ctx, `
			INSERT OR REPLACE INTO surahs (id, name_simple, name_arabic, verses_count)
			VALUES (?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		for _, s := range fx.Surahs {
			if _, err := stmt.ExecContext(ctx, s.ID, s.NameSimple, s.NameArabic, s.VersesCount); err != nil {
				_ = stmt.Close()
				return err
			}
		}
		_ = stmt.Close()
	}

	if len(fx.QuranAyahs) > 0 {
		qStmt, err := tx.PrepareContext(ctx, `
			INSERT OR REPLACE INTO quran_ayahs (uri, surah, ayah, text_uthmani, text_imlaei, text_norm_uthmani, text_norm_imlaei, sha256)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		delFTSStmt, err := tx.PrepareContext(ctx, `DELETE FROM quran_fts WHERE uri = ?`)
		if err != nil {
			_ = qStmt.Close()
			return err
		}
		ftsStmt, err := tx.PrepareContext(ctx, `
			INSERT INTO quran_fts (uri, text_norm_imlaei, text_norm_uthmani)
			VALUES (?, ?, ?)`)
		if err != nil {
			_ = qStmt.Close()
			_ = delFTSStmt.Close()
			return err
		}
		for _, a := range fx.QuranAyahs {
			u := uri.FormatQuran(a.Surah, a.Ayah)
			uthmani := strings.TrimSpace(a.TextUthmani)
			imlaei := strings.TrimSpace(a.TextImlaei)
			normU := arabic.Normalize(uthmani)
			normI := arabic.Normalize(imlaei)
			if normI == "" {
				normI = arabic.UthmaniFallbackNorm(uthmani)
			}
			if _, err := qStmt.ExecContext(ctx, u, a.Surah, a.Ayah, uthmani, imlaei, normU, normI, a.SHA256); err != nil {
				_ = qStmt.Close()
				_ = delFTSStmt.Close()
				_ = ftsStmt.Close()
				return err
			}
			if _, err := delFTSStmt.ExecContext(ctx, u); err != nil {
				_ = qStmt.Close()
				_ = delFTSStmt.Close()
				_ = ftsStmt.Close()
				return err
			}
			if _, err := ftsStmt.ExecContext(ctx, u, normI, normU); err != nil {
				_ = qStmt.Close()
				_ = delFTSStmt.Close()
				_ = ftsStmt.Close()
				return err
			}
		}
		_ = qStmt.Close()
		_ = delFTSStmt.Close()
		_ = ftsStmt.Close()
	}

	if len(fx.Hadiths) > 0 {
		hStmt, err := tx.PrepareContext(ctx, `
			INSERT INTO hadiths (uri, collection, hadith_number, arabic_number, arabic_number_base, book_number, book_name, text_arabic, text_en, text_norm, grade)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
		if err != nil {
			return err
		}
		ftsStmt, err := tx.PrepareContext(ctx, `
			INSERT INTO hadiths_fts (hadith_id, uri, collection, text_norm, text_en)
			VALUES (?, ?, ?, ?, ?)`)
		if err != nil {
			_ = hStmt.Close()
			return err
		}
		for _, h := range fx.Hadiths {
			col := uri.NormalizeCollection(h.Collection)
			u := uri.FormatHadith(col, h.HadithNumber)
			arText := strings.TrimSpace(h.TextArabic)
			enText := strings.TrimSpace(h.TextEN)
			norm := arabic.Normalize(arText)
			arBase := ArabicNumberBase(h.ArabicNumber)
			res, err := hStmt.ExecContext(ctx, u, col, h.HadithNumber, h.ArabicNumber, arBase, h.BookNumber, h.BookName, arText, enText, norm, h.Grade)
			if err != nil {
				_ = hStmt.Close()
				_ = ftsStmt.Close()
				return err
			}
			rowID, err := res.LastInsertId()
			if err != nil {
				_ = hStmt.Close()
				_ = ftsStmt.Close()
				return err
			}
			if _, err := ftsStmt.ExecContext(ctx, rowID, u, col, norm, strings.ToLower(enText)); err != nil {
				_ = hStmt.Close()
				_ = ftsStmt.Close()
				return err
			}
		}
		_ = hStmt.Close()
		_ = ftsStmt.Close()
	}

	return tx.Commit()
}

// ArabicNumberBase extracts the integer prefix before any '.' sub-number (e.g. "8.01" -> "8").
func ArabicNumberBase(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if idx := strings.IndexByte(s, '.'); idx >= 0 {
		return s[:idx]
	}
	return s
}
