package corpus

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"

	"github.com/ridloabelian/dalil-guard/internal/arabic"
	"github.com/ridloabelian/dalil-guard/internal/uri"
)

// FatwaRecord represents a contemporary fatwa or shariah standard record
// compatible with the fiqh-muashir JSONL schema.
type FatwaRecord struct {
	URI                string `json:"canonical_uri"`
	Authority          string `json:"authority"`
	OfficialNumber     string `json:"official_number,omitempty"`
	Year               int    `json:"year,omitempty"`
	TitleID            string `json:"title_id,omitempty"`
	TitleEN            string `json:"title_en,omitempty"`
	TitleAR            string `json:"title_ar,omitempty"`
	Domain             string `json:"domain,omitempty"`
	RulingPosition     string `json:"ruling_position,omitempty"`
	RulingSummary      string `json:"ruling_summary,omitempty"`
	OfficialSourceURL  string `json:"official_source_url,omitempty"`
	VerificationStatus string `json:"verification_status,omitempty"`
	Source             string `json:"source,omitempty"`
}

// FatwaBackend is the pluggable adapter interface for contemporary fatwa verification.
type FatwaBackend interface {
	Name() string
	Lookup(ctx context.Context, authority, id string) (*FatwaRecord, error)
	Search(ctx context.Context, query string, limit int) ([]FatwaRecord, error)
	Count() int
	Close() error
}

type indexedFatwa struct {
	record      FatwaRecord
	searchAr    string
	searchLatin string
	latinTokens map[string]struct{}
	arTokens    map[string]struct{}
}

// JSONLFatwaBackend loads one .jsonl file or a directory of *.jsonl files
// (such as fiqh-muashir/data/fatwas) into memory for deterministic sub-millisecond lookups.
type JSONLFatwaBackend struct {
	path    string
	records []indexedFatwa
	byURI   map[string]int
}

// OpenJSONLFatwa loads a single JSONL file or all *.jsonl files in a directory.
func OpenJSONLFatwa(path string) (*JSONLFatwaBackend, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return nil, fmt.Errorf("fatwa path is empty")
	}
	info, err := os.Stat(trimmed)
	if err != nil {
		return nil, fmt.Errorf("fatwa path %s: %w", trimmed, err)
	}

	var files []string
	if info.IsDir() {
		entries, err := os.ReadDir(trimmed)
		if err != nil {
			return nil, fmt.Errorf("read fatwa dir %s: %w", trimmed, err)
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			if strings.EqualFold(filepath.Ext(ent.Name()), ".jsonl") {
				files = append(files, filepath.Join(trimmed, ent.Name()))
			}
		}
		sort.Strings(files)
		if len(files) == 0 {
			return nil, fmt.Errorf("no .jsonl files found in fatwa dir %s", trimmed)
		}
	} else {
		files = []string{trimmed}
	}

	b := &JSONLFatwaBackend{
		path:  trimmed,
		byURI: make(map[string]int),
	}
	for _, f := range files {
		if err := b.loadFile(f); err != nil {
			return nil, err
		}
	}
	if len(b.records) == 0 {
		return nil, fmt.Errorf("no valid fatwa records loaded from %s", trimmed)
	}
	return b, nil
}

func (b *JSONLFatwaBackend) loadFile(filePath string) error {
	f, err := os.Open(filePath)
	if err != nil {
		return fmt.Errorf("open fatwa file %s: %w", filePath, err)
	}
	defer f.Close()

	srcName := "jsonl:" + filepath.Base(filePath)
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	lineNo := 0
	for scanner.Scan() {
		lineNo++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var rec FatwaRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return fmt.Errorf("parse %s:%d: %w", filePath, lineNo, err)
		}
		if strings.TrimSpace(rec.URI) == "" {
			continue
		}
		parsed, err := uri.Parse(rec.URI)
		if err != nil || parsed.Kind != uri.KindFatwa {
			continue
		}
		rec.URI = parsed.String()
		if rec.Authority == "" {
			rec.Authority = parsed.Authority
		}
		if rec.Source == "" {
			rec.Source = srcName
		}

		searchAr := arabic.Normalize(strings.Join([]string{rec.TitleAR, rec.RulingSummary}, " "))
		searchLatin := normalizeFatwaLatin(strings.Join([]string{
			rec.OfficialNumber,
			rec.TitleID,
			rec.TitleEN,
			rec.RulingSummary,
		}, " "))

		idx := indexedFatwa{
			record:      rec,
			searchAr:    searchAr,
			searchLatin: searchLatin,
			latinTokens: tokenSet(strings.Fields(searchLatin)),
			arTokens:    tokenSet(arabic.Tokens(searchAr)),
		}
		key := strings.ToLower(rec.URI)
		if existing, exists := b.byURI[key]; exists {
			b.records[existing] = idx
		} else {
			b.byURI[key] = len(b.records)
			b.records = append(b.records, idx)
		}
	}
	if err := scanner.Err(); err != nil {
		return fmt.Errorf("read %s: %w", filePath, err)
	}
	return nil
}

func (b *JSONLFatwaBackend) Name() string {
	return "jsonl:fiqh-muashir"
}

func (b *JSONLFatwaBackend) Count() int {
	return len(b.records)
}

func (b *JSONLFatwaBackend) Close() error {
	return nil
}

func (b *JSONLFatwaBackend) Lookup(ctx context.Context, authority, id string) (*FatwaRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	u, err := uri.Parse(fmt.Sprintf("fatwa:%s:%s", strings.TrimSpace(authority), strings.TrimSpace(id)))
	if err != nil {
		return nil, nil
	}
	idx, ok := b.byURI[strings.ToLower(u.String())]
	if !ok {
		return nil, nil
	}
	rec := b.records[idx].record
	return &rec, nil
}

func (b *JSONLFatwaBackend) Search(ctx context.Context, query string, limit int) ([]FatwaRecord, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 5
	}
	qAr := arabic.Normalize(query)
	qArTokens := arabic.Tokens(qAr)
	if arabic.ArabicLetterCount(query) == 0 {
		qAr = ""
		qArTokens = nil
	}
	qLat := normalizeFatwaLatin(query)
	qLatTokens := strings.Fields(qLat)
	if len(qArTokens) == 0 && len(qLatTokens) == 0 {
		return nil, nil
	}

	type scored struct {
		rec   FatwaRecord
		score int
	}
	var matches []scored
	for i := range b.records {
		item := &b.records[i]
		score := 0
		if qAr != "" && item.searchAr != "" {
			if arabic.ContainsWordSequence(item.searchAr, qAr) {
				score += 1000 + len(qArTokens)
			} else {
				for _, t := range qArTokens {
					if _, ok := item.arTokens[t]; ok {
						score += 10
					}
				}
			}
		}
		if qLat != "" && item.searchLatin != "" {
			if strings.Contains(" "+item.searchLatin+" ", " "+qLat+" ") {
				score += 1000 + len(qLatTokens)
			} else {
				for _, t := range qLatTokens {
					if _, ok := item.latinTokens[t]; ok {
						score += 10
					}
				}
			}
		}
		if score > 0 {
			matches = append(matches, scored{rec: item.record, score: score})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].rec.URI < matches[j].rec.URI
	})
	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]FatwaRecord, len(matches))
	for i := range matches {
		out[i] = matches[i].rec
	}
	return out, nil
}

func normalizeFatwaLatin(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	prevSpace := true
	for _, r := range strings.ToLower(s) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevSpace = false
		} else if !unicode.IsSpace(r) && unicode.IsLetter(r) && r < 0x0600 {
			b.WriteRune(r)
			prevSpace = false
		} else if !prevSpace {
			b.WriteByte(' ')
			prevSpace = true
		}
	}
	return strings.TrimSpace(b.String())
}

func tokenSet(tokens []string) map[string]struct{} {
	if len(tokens) == 0 {
		return nil
	}
	out := make(map[string]struct{}, len(tokens))
	for _, t := range tokens {
		out[t] = struct{}{}
	}
	return out
}
