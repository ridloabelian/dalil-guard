package corpus

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// TurathPassage represents a classical Islamic text (Kitab Turats) entry.
type TurathPassage struct {
	URI      string `json:"uri"`
	BookID   string `json:"book_id"`
	Title    string `json:"title"`
	Author   string `json:"author,omitempty"`
	Category string `json:"category,omitempty"`
	Vol      int    `json:"vol"`
	Page     int    `json:"page"`
	Text     string `json:"text"`
	TextNorm string `json:"text_norm"`
	Source   string `json:"source"`
}

// TurathBackend is the pluggable adapter interface for Kitab Turats verification.
// Implementations can wrap local SQLite FTS5 databases (e.g. Maktabati/shamela-bm25
// or shamela-engine schemas) or remote HTTP/MCP endpoints.
type TurathBackend interface {
	Name() string
	Lookup(ctx context.Context, bookID string, vol, page int) (*TurathPassage, error)
	Search(ctx context.Context, queryNorm string, limit int) ([]TurathPassage, error)
	Close() error
}

type turathSchemaKind int

const (
	turathSchemaUnknown turathSchemaKind = iota
	turathSchemaShamelaBM25
	turathSchemaShamelaEngine
)

// SQLiteTurathBackend reads local Kitab Turats SQLite FTS5 databases supporting both:
//   - Maktabati/shamela-bm25 (`chunks` FTS5 table with `text_norm, point_id, book_id, title, author, page, category_ar`)
//   - shamela-engine (`shamela_pages` table + optional `shamela_pages_fts` FTS5 table)
type SQLiteTurathBackend struct {
	db     *sql.DB
	path   string
	schema turathSchemaKind
	hasFTS bool
}

// OpenSQLiteTurath opens an existing local Turats SQLite database in read-only mode
// and auto-detects its schema.
func OpenSQLiteTurath(ctx context.Context, path string) (*SQLiteTurathBackend, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, fmt.Errorf("turath sqlite db %s: %w", path, err)
	}
	dsn := fmt.Sprintf("file:%s?mode=ro&_pragma=busy_timeout(5000)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("open turath sqlite %s: %w", path, err)
	}
	db.SetMaxOpenConns(4)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("ping turath sqlite %s: %w", path, err)
	}

	b := &SQLiteTurathBackend{db: db, path: path}
	if err := b.detectSchema(ctx); err != nil {
		_ = db.Close()
		return nil, err
	}
	return b, nil
}

func (b *SQLiteTurathBackend) detectSchema(ctx context.Context) error {
	rows, err := b.db.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type IN ('table','view')`)
	if err != nil {
		return fmt.Errorf("inspect turath sqlite schema: %w", err)
	}
	defer rows.Close()

	tables := make(map[string]bool)
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err == nil {
			tables[strings.ToLower(name)] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	switch {
	case tables["shamela_pages"]:
		b.schema = turathSchemaShamelaEngine
		b.hasFTS = tables["shamela_pages_fts"]
		return nil
	case tables["chunks"]:
		b.schema = turathSchemaShamelaBM25
		b.hasFTS = true
		return nil
	default:
		return fmt.Errorf("unsupported turath sqlite schema in %s (expected 'chunks' or 'shamela_pages')", b.path)
	}
}

func (b *SQLiteTurathBackend) Name() string {
	switch b.schema {
	case turathSchemaShamelaBM25:
		return "sqlite:shamela-bm25"
	case turathSchemaShamelaEngine:
		return "sqlite:shamela-engine"
	default:
		return "sqlite:turath"
	}
}

func (b *SQLiteTurathBackend) Close() error {
	if b.db != nil {
		return b.db.Close()
	}
	return nil
}

func (b *SQLiteTurathBackend) Lookup(ctx context.Context, bookID string, vol, page int) (*TurathPassage, error) {
	switch b.schema {
	case turathSchemaShamelaEngine:
		var p TurathPassage
		err := b.db.QueryRowContext(ctx, `
			SELECT book_id, vol, page, COALESCE(title, ''), COALESCE(author, ''), COALESCE(text, ''), COALESCE(text_norm, '')
			FROM shamela_pages
			WHERE CAST(book_id AS TEXT) = ? AND vol = ? AND page = ?
			LIMIT 1`, bookID, vol, page,
		).Scan(&p.BookID, &p.Vol, &p.Page, &p.Title, &p.Author, &p.Text, &p.TextNorm)
		if err == sql.ErrNoRows {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		if p.TextNorm == "" {
			p.TextNorm = arabic.Normalize(p.Text)
		}
		p.URI = uri.FormatShamela(p.BookID, p.Vol, p.Page)
		p.Source = b.Name()
		return &p, nil

	case turathSchemaShamelaBM25:
		// Maktabati stores page like "V02P045" or "V2P45" or "2:45" or "P045" (for vol 1)
		candidates := formatShamelaPageCandidates(vol, page)
		placeholders := make([]string, len(candidates))
		args := make([]any, 0, len(candidates)+1)
		args = append(args, bookID)
		for i, c := range candidates {
			placeholders[i] = "?"
			args = append(args, c)
		}
		query := fmt.Sprintf(`
			SELECT CAST(book_id AS TEXT), COALESCE(title, ''), COALESCE(author, ''), COALESCE(category_ar, ''), COALESCE(page, ''), COALESCE(text_norm, '')
			FROM chunks
			WHERE CAST(book_id AS TEXT) = ? AND page IN (%s)
			ORDER BY rowid ASC`, strings.Join(placeholders, ","))
		rows, err := b.db.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()

		var merged strings.Builder
		var out *TurathPassage
		for rows.Next() {
			var bid, title, author, cat, rawPage, textNorm string
			if err := rows.Scan(&bid, &title, &author, &cat, &rawPage, &textNorm); err != nil {
				return nil, err
			}
			if out == nil {
				out = &TurathPassage{
					URI:      uri.FormatShamela(bid, vol, page),
					BookID:   bid,
					Title:    title,
					Author:   author,
					Category: cat,
					Vol:      vol,
					Page:     page,
					Source:   b.Name(),
				}
			}
			if merged.Len() > 0 {
				merged.WriteByte(' ')
			}
			merged.WriteString(strings.TrimSpace(textNorm))
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		if out == nil {
			return nil, nil
		}
		out.Text = merged.String()
		out.TextNorm = arabic.Normalize(merged.String())
		return out, nil

	default:
		return nil, fmt.Errorf("unknown turath schema")
	}
}

func (b *SQLiteTurathBackend) Search(ctx context.Context, queryNorm string, limit int) ([]TurathPassage, error) {
	if limit <= 0 {
		limit = 5
	}
	norm := arabic.Normalize(queryNorm)
	tokens := arabic.Tokens(norm)
	if len(tokens) == 0 {
		return nil, nil
	}

	switch b.schema {
	case turathSchemaShamelaEngine:
		if !b.hasFTS {
			return nil, nil
		}
		res, err := b.searchEngineFTS(ctx, buildFTSMatchQuery(tokens, false), limit)
		if err != nil {
			return nil, err
		}
		if len(res) == 0 && len(tokens) >= 2 {
			res, err = b.searchEngineFTS(ctx, buildFTSMatchQuery(tokens, true), limit)
		}
		return res, err

	case turathSchemaShamelaBM25:
		res, err := b.searchBM25(ctx, buildFTSMatchQuery(tokens, false), limit)
		if err != nil {
			return nil, err
		}
		if len(res) == 0 && len(tokens) >= 2 {
			res, err = b.searchBM25(ctx, buildFTSMatchQuery(tokens, true), limit)
		}
		return res, err

	default:
		return nil, nil
	}
}

func (b *SQLiteTurathBackend) searchEngineFTS(ctx context.Context, matchExpr string, limit int) ([]TurathPassage, error) {
	if matchExpr == "" {
		return nil, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT p.book_id, p.vol, p.page, COALESCE(p.title, ''), COALESCE(p.author, ''), COALESCE(p.text, ''), COALESCE(p.text_norm, '')
		FROM shamela_pages_fts f
		JOIN shamela_pages p ON p.id = f.page_row_id
		WHERE shamela_pages_fts MATCH ?
		ORDER BY bm25(shamela_pages_fts)
		LIMIT ?`, matchExpr, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TurathPassage
	for rows.Next() {
		var p TurathPassage
		if err := rows.Scan(&p.BookID, &p.Vol, &p.Page, &p.Title, &p.Author, &p.Text, &p.TextNorm); err != nil {
			return nil, err
		}
		if p.TextNorm == "" {
			p.TextNorm = arabic.Normalize(p.Text)
		}
		p.URI = uri.FormatShamela(p.BookID, p.Vol, p.Page)
		p.Source = b.Name()
		out = append(out, p)
	}
	return out, rows.Err()
}

func (b *SQLiteTurathBackend) searchBM25(ctx context.Context, matchExpr string, limit int) ([]TurathPassage, error) {
	if matchExpr == "" {
		return nil, nil
	}
	rows, err := b.db.QueryContext(ctx, `
		SELECT CAST(book_id AS TEXT), COALESCE(title, ''), COALESCE(author, ''), COALESCE(category_ar, ''), COALESCE(page, ''), COALESCE(text_norm, '')
		FROM chunks
		WHERE chunks MATCH ?
		ORDER BY bm25(chunks)
		LIMIT ?`, matchExpr, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TurathPassage
	for rows.Next() {
		var bid, title, author, cat, rawPage, textNorm string
		if err := rows.Scan(&bid, &title, &author, &cat, &rawPage, &textNorm); err != nil {
			return nil, err
		}
		vol, page, ok := uri.ParseShamelaPage(rawPage)
		if !ok {
			vol, page = 1, 1
		}
		out = append(out, TurathPassage{
			URI:      uri.FormatShamela(bid, vol, page),
			BookID:   bid,
			Title:    title,
			Author:   author,
			Category: cat,
			Vol:      vol,
			Page:     page,
			Text:     textNorm,
			TextNorm: arabic.Normalize(textNorm),
			Source:   b.Name(),
		})
	}
	return out, rows.Err()
}

func formatShamelaPageCandidates(vol, page int) []string {
	cands := []string{
		fmt.Sprintf("V%02dP%03d", vol, page),
		fmt.Sprintf("V%dP%d", vol, page),
		fmt.Sprintf("V%02dP%d", vol, page),
		fmt.Sprintf("%d:%d", vol, page),
	}
	if vol == 1 {
		cands = append(cands, fmt.Sprintf("P%03d", page), fmt.Sprintf("P%d", page), strconv.Itoa(page))
	}
	return cands
}

// HTTPTurathBackend delegates Kitab Turats lookups and FTS searches to an external
// HTTP/MCP adapter endpoint.
type HTTPTurathBackend struct {
	baseURL string
	token   string
	client  *http.Client
}

// NewHTTPTurathBackend creates an HTTP TurathBackend targeting baseURL.
func NewHTTPTurathBackend(baseURL string, client *http.Client) (*HTTPTurathBackend, error) {
	trimmed := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if trimmed == "" {
		return nil, fmt.Errorf("empty turath base URL")
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("invalid turath URL %q", baseURL)
	}
	if client == nil {
		client = &http.Client{Timeout: 5 * time.Second}
	}
	return &HTTPTurathBackend{
		baseURL: trimmed,
		token:   strings.TrimSpace(os.Getenv("DALIL_GUARD_TURATH_TOKEN")),
		client:  client,
	}, nil
}

func (h *HTTPTurathBackend) Name() string {
	return "http:" + h.baseURL
}

func (h *HTTPTurathBackend) Close() error {
	return nil
}

func (h *HTTPTurathBackend) Lookup(ctx context.Context, bookID string, vol, page int) (*TurathPassage, error) {
	q := url.Values{}
	q.Set("book_id", bookID)
	q.Set("vol", strconv.Itoa(vol))
	q.Set("page", strconv.Itoa(page))
	endpoint := h.baseURL + "/v1/lookup?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("turath http lookup returned %d", resp.StatusCode)
	}
	var p TurathPassage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&p); err != nil {
		return nil, err
	}
	if p.Text == "" && p.TextNorm == "" {
		return nil, nil
	}
	if p.URI == "" {
		p.URI = uri.FormatShamela(bookID, vol, page)
	}
	if p.TextNorm == "" {
		p.TextNorm = arabic.Normalize(p.Text)
	}
	if p.Source == "" {
		p.Source = h.Name()
	}
	return &p, nil
}

func (h *HTTPTurathBackend) Search(ctx context.Context, queryNorm string, limit int) ([]TurathPassage, error) {
	if limit <= 0 {
		limit = 5
	}
	payload, err := json.Marshal(map[string]any{
		"query": arabic.Normalize(queryNorm),
		"limit": limit,
	})
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.baseURL+"/v1/search", bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if h.token != "" {
		req.Header.Set("Authorization", "Bearer "+h.token)
	}
	resp, err := h.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("turath http search returned %d", resp.StatusCode)
	}
	var wrapper struct {
		Results []TurathPassage `json:"results"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&wrapper); err != nil {
		return nil, err
	}
	for i := range wrapper.Results {
		if wrapper.Results[i].URI == "" {
			wrapper.Results[i].URI = uri.FormatShamela(wrapper.Results[i].BookID, wrapper.Results[i].Vol, wrapper.Results[i].Page)
		}
		if wrapper.Results[i].TextNorm == "" {
			wrapper.Results[i].TextNorm = arabic.Normalize(wrapper.Results[i].Text)
		}
		if wrapper.Results[i].Source == "" {
			wrapper.Results[i].Source = h.Name()
		}
	}
	return wrapper.Results, nil
}
