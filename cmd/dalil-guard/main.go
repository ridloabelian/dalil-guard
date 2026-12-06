package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/mcpserver"
	"github.com/ridloabelian/dalil-guard/internal/proxy"
	"github.com/ridloabelian/dalil-guard/internal/syncer"
	"github.com/ridloabelian/dalil-guard/internal/verify"
)

var version = "v0.2.0"

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	code := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
	os.Exit(code)
}

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 1
	}

	sub := args[0]
	rest := args[1:]
	switch sub {
	case "verify":
		return runVerify(ctx, rest, stdin, stdout, stderr)
	case "mcp":
		return runMCP(ctx, rest, stderr)
	case "proxy":
		return runProxy(ctx, rest, stderr)
	case "sync":
		return runSync(ctx, rest, stdout, stderr)
	case "status", "info":
		return runStatus(ctx, rest, stdout, stderr)
	case "version", "-v", "--version":
		_, _ = fmt.Fprintf(stdout, "dalil-guard %s\n", version)
		return 0
	case "help", "-h", "--help":
		printUsage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "unknown subcommand %q\n\n", sub)
		printUsage(stderr)
		return 1
	}
}

func runVerify(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("verify", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := fs.String("db", defaultDBPath(), "Path to local SQLite FTS5 corpus database")
	turathDB := fs.String("turath-db", os.Getenv("DALIL_GUARD_TURATH_DB"), "Optional local Kitab Turats SQLite FTS5 DB path")
	turathURL := fs.String("turath-url", os.Getenv("DALIL_GUARD_TURATH_URL"), "Optional external Kitab Turats HTTP endpoint")
	fatwaDir := fs.String("fatwa-dir", os.Getenv("DALIL_GUARD_FATWA_DIR"), "Optional contemporary fatwa JSONL file or directory (fiqh-muashir)")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON report")
	allowPartial := fs.Bool("allow-partial", false, "Allow partial/truncated Quranic excerpts")
	strictUnverifiable := fs.Bool("strict-unverifiable", false, "Fail if any citation cannot be verified due to missing corpus")
	strictHarakat := fs.Bool("strict-harakat", false, "Fail if explicit diacritic/harakat mismatches are detected")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	var inputBytes []byte
	var err error
	pos := fs.Args()
	if len(pos) == 0 || pos[0] == "-" {
		inputBytes, err = io.ReadAll(io.LimitReader(stdin, 16<<20))
	} else {
		inputBytes, err = os.ReadFile(pos[0])
	}
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error reading input: %v\n", err)
		return 1
	}

	v, cleanup, err := openVerifier(ctx, *dbPath, *turathDB, *turathURL, *fatwaDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error opening corpus: %v\n", err)
		return 1
	}
	defer cleanup()

	rep := v.VerifyText(ctx, string(inputBytes), verify.Options{
		AllowPartial:       *allowPartial,
		StrictHarakat:      *strictHarakat,
		StrictUnverifiable: *strictUnverifiable,
	})

	if *jsonOut {
		b, err := verify.FormatJSON(rep)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error formatting json: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, string(b))
	} else {
		_, _ = fmt.Fprint(stdout, verify.FormatHuman(rep))
	}

	if !rep.Passed {
		return 2
	}
	return 0
}

func runMCP(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("mcp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := fs.String("db", defaultDBPath(), "Path to local SQLite FTS5 corpus database")
	turathDB := fs.String("turath-db", os.Getenv("DALIL_GUARD_TURATH_DB"), "Optional local Kitab Turats SQLite FTS5 DB path")
	turathURL := fs.String("turath-url", os.Getenv("DALIL_GUARD_TURATH_URL"), "Optional external Kitab Turats HTTP endpoint")
	fatwaDir := fs.String("fatwa-dir", os.Getenv("DALIL_GUARD_FATWA_DIR"), "Optional contemporary fatwa JSONL file or directory (fiqh-muashir)")
	transport := fs.String("transport", "stdio", "MCP transport mode: stdio or http")
	listen := fs.String("listen", envOr("DALIL_GUARD_MCP_LISTEN", "127.0.0.1:8089"), "HTTP listen address when --transport=http")
	endpoint := fs.String("endpoint", "/mcp", "Streamable HTTP MCP endpoint path when --transport=http")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	mode := strings.ToLower(strings.TrimSpace(*transport))
	if mode != "stdio" && mode != "http" {
		_, _ = fmt.Fprintf(stderr, "error: unsupported --transport %q (expected stdio or http)\n", *transport)
		return 1
	}

	// Never write operational logs to stdout; stdio MCP owns stdout exclusively.
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	v, cleanup, err := openVerifier(ctx, *dbPath, *turathDB, *turathURL, *fatwaDir)
	if err != nil {
		logger.Error("failed to open corpus", "db", *dbPath, "err", err)
		return 1
	}
	defer cleanup()

	stats, _ := v.Store().Stats(ctx)
	logger.Info("starting dalil-guard mcp", "version", version, "transport", mode, "quran_ayahs", stats.QuranAyahs, "hadiths", stats.HadithCount)

	srv := mcpserver.NewServer(v, version)
	if mode == "http" {
		httpSrv := &http.Server{
			Addr:              *listen,
			Handler:           mcpserver.NewHTTPHandler(srv, *endpoint),
			ReadHeaderTimeout: 10 * time.Second,
		}
		logger.Info("serving dalil-guard mcp over Streamable HTTP", "listen", *listen, "endpoint", *endpoint)
		return serveHTTP(ctx, httpSrv, logger, "mcp http server")
	}

	if err := srv.Run(ctx, &mcp.StdioTransport{}); err != nil && !errors.Is(err, context.Canceled) {
		logger.Error("mcp stdio server exited with error", "err", err)
		return 1
	}
	return 0
}

func runProxy(ctx context.Context, args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("proxy", flag.ContinueOnError)
	fs.SetOutput(stderr)
	upstream := fs.String("upstream", os.Getenv("DALIL_GUARD_UPSTREAM"), "Upstream OpenAI-compatible base URL (required unless --api-only)")
	apiOnly := fs.Bool("api-only", false, "Run direct verification HTTP API (/v1/verify, /v1/lookup, /healthz) without an upstream LLM URL")
	listen := fs.String("listen", envOr("DALIL_GUARD_LISTEN", ":8088"), "HTTP listen address")
	dbPath := fs.String("db", defaultDBPath(), "Path to local SQLite FTS5 corpus database")
	turathDB := fs.String("turath-db", os.Getenv("DALIL_GUARD_TURATH_DB"), "Optional local Kitab Turats SQLite FTS5 DB path")
	turathURL := fs.String("turath-url", os.Getenv("DALIL_GUARD_TURATH_URL"), "Optional external Kitab Turats HTTP endpoint")
	fatwaDir := fs.String("fatwa-dir", os.Getenv("DALIL_GUARD_FATWA_DIR"), "Optional contemporary fatwa JSONL file or directory (fiqh-muashir)")
	strict := fs.Bool("strict", false, "Block responses containing unverified, mismatched, or hallucinated citations (HTTP 422)")
	allowPartial := fs.Bool("allow-partial", false, "Allow partial/truncated Quranic excerpts")
	strictHarakat := fs.Bool("strict-harakat", false, "Fail verification on explicit harakat mismatches")
	strictUnverifiable := fs.Bool("strict-unverifiable", false, "Fail verification on unloaded corpus citations")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}
	if !*apiOnly && strings.TrimSpace(*upstream) == "" {
		_, _ = fmt.Fprintln(stderr, "error: --upstream URL is required (or pass --api-only)")
		return 1
	}

	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	v, cleanup, err := openVerifier(ctx, *dbPath, *turathDB, *turathURL, *fatwaDir)
	if err != nil {
		logger.Error("failed to open corpus", "db", *dbPath, "err", err)
		return 1
	}
	defer cleanup()

	handler, err := proxy.NewHandler(proxy.Config{
		UpstreamURL:        *upstream,
		APIOnly:            *apiOnly,
		Strict:             *strict,
		AllowPartial:       *allowPartial,
		StrictHarakat:      *strictHarakat,
		StrictUnverifiable: *strictUnverifiable,
		Version:            version,
		Verifier:           v,
		Logger:             logger,
	})
	if err != nil {
		logger.Error("failed to configure proxy", "err", err)
		return 1
	}

	httpSrv := &http.Server{
		Addr:              *listen,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}
	logger.Info("starting dalil-guard proxy", "listen", *listen, "upstream", *upstream, "api_only", *apiOnly, "strict", *strict, "version", version)
	return serveHTTP(ctx, httpSrv, logger, "proxy server")
}

func serveHTTP(ctx context.Context, httpSrv *http.Server, logger *slog.Logger, label string) int {
	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
		close(errCh)
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error(label+" failed", "err", err)
			return 1
		}
	case <-ctx.Done():
		shutCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpSrv.Shutdown(shutCtx); err != nil {
			logger.Error(label+" shutdown error", "err", err)
			return 1
		}
	}
	return 0
}

func runSync(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := fs.String("db", defaultDBPath(), "Target SQLite FTS5 corpus database path")
	sourcesRaw := fs.String("sources", "quran,bukhari,muslim", "Comma-separated sources or presets (quran,bukhari,muslim,kutub-sittah,kutub-all)")
	qulDir := fs.String("qul-dir", "", "Optional local QUL directory for offline Quran ingestion")
	fromFixture := fs.String("from-fixture", "", "Optional verified JSON fixture file for offline seeding")
	manifestPath := fs.String("manifest", "", "Optional SHA-256 manifest JSON file to verify downloads against")
	writeManifest := fs.String("write-manifest", "", "Optional output path to write SHA-256 checksum manifest JSON")
	includeEn := fs.Bool("include-en", true, "Include English Hadith editions alongside Arabic matan")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	var sources []string
	for _, s := range strings.Split(*sourcesRaw, ",") {
		if t := strings.TrimSpace(s); t != "" {
			sources = append(sources, t)
		}
	}

	res, err := syncer.Sync(ctx, syncer.Options{
		DBPath:            *dbPath,
		Sources:           sources,
		QULDir:            *qulDir,
		FromFixture:       *fromFixture,
		ManifestPath:      *manifestPath,
		WriteManifestPath: *writeManifest,
		IncludeEnglish:    *includeEn,
		Progress:          stderr,
	})
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "sync failed: %v\n", err)
		return 1
	}

	_, _ = fmt.Fprintf(stdout, "Synced dalil-guard corpus -> %s\n", res.DBPath)
	_, _ = fmt.Fprintf(stdout, "  Quran ayahs: %d\n", res.Stats.QuranAyahs)
	_, _ = fmt.Fprintf(stdout, "  Hadiths:     %d\n", res.Stats.HadithCount)
	for _, src := range res.Sources {
		shortHash := src.SHA256
		if len(shortHash) > 16 {
			shortHash = shortHash[:16]
		}
		_, _ = fmt.Fprintf(stdout, "  Source %-14s records=%-5d sha256=%s... (%s)\n",
			src.Name, src.RecordCount, shortHash, src.Attribution)
	}
	return 0
}

type statusReport struct {
	Version       string            `json:"version"`
	DBPath        string            `json:"db_path"`
	DBSizeBytes   int64             `json:"db_size_bytes"`
	Stats         corpus.StoreStats `json:"stats"`
	TurathBackend string            `json:"turath_backend,omitempty"`
	FatwaBackend  string            `json:"fatwa_backend,omitempty"`
	FatwaCount    int               `json:"fatwa_count,omitempty"`
}

func runStatus(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	fs.SetOutput(stderr)
	dbPath := fs.String("db", defaultDBPath(), "Path to local SQLite FTS5 corpus database")
	turathDB := fs.String("turath-db", os.Getenv("DALIL_GUARD_TURATH_DB"), "Optional local Kitab Turats SQLite FTS5 DB path")
	turathURL := fs.String("turath-url", os.Getenv("DALIL_GUARD_TURATH_URL"), "Optional external Kitab Turats HTTP endpoint")
	fatwaDir := fs.String("fatwa-dir", os.Getenv("DALIL_GUARD_FATWA_DIR"), "Optional contemporary fatwa JSONL file or directory (fiqh-muashir)")
	jsonOut := fs.Bool("json", false, "Emit machine-readable JSON status")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 1
	}

	v, cleanup, err := openVerifier(ctx, *dbPath, *turathDB, *turathURL, *fatwaDir)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error opening corpus: %v\n", err)
		return 1
	}
	defer cleanup()

	stats, err := v.Store().Stats(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "error reading corpus stats: %v\n", err)
		return 1
	}
	var dbSize int64
	if info, statErr := os.Stat(*dbPath); statErr == nil {
		dbSize = info.Size()
	}

	rep := statusReport{
		Version:     version,
		DBPath:      *dbPath,
		DBSizeBytes: dbSize,
		Stats:       stats,
	}
	if tb := v.TurathBackend(); tb != nil {
		rep.TurathBackend = tb.Name()
	}
	if fb := v.FatwaBackend(); fb != nil {
		rep.FatwaBackend = fb.Name()
		rep.FatwaCount = fb.Count()
	}

	if *jsonOut {
		b, err := json.MarshalIndent(rep, "", "  ")
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "error formatting json: %v\n", err)
			return 1
		}
		_, _ = fmt.Fprintln(stdout, string(b))
		return 0
	}

	_, _ = fmt.Fprintf(stdout, "dalil-guard %s | db=%s (%d bytes)\n", rep.Version, rep.DBPath, rep.DBSizeBytes)
	_, _ = fmt.Fprintf(stdout, "  Quran ayahs: %d\n", rep.Stats.QuranAyahs)
	if len(rep.Stats.HadithCollections) == 0 {
		_, _ = fmt.Fprintf(stdout, "  Hadiths:     %d\n", rep.Stats.HadithCount)
	} else {
		cols := make([]string, 0, len(rep.Stats.HadithCollections))
		for k := range rep.Stats.HadithCollections {
			cols = append(cols, k)
		}
		sort.Strings(cols)
		parts := make([]string, 0, len(cols))
		for _, k := range cols {
			parts = append(parts, fmt.Sprintf("%s=%d", k, rep.Stats.HadithCollections[k]))
		}
		_, _ = fmt.Fprintf(stdout, "  Hadiths:     %d (%s)\n", rep.Stats.HadithCount, strings.Join(parts, ", "))
	}
	if rep.TurathBackend != "" {
		_, _ = fmt.Fprintf(stdout, "  Turath:      %s\n", rep.TurathBackend)
	}
	if rep.FatwaBackend != "" {
		_, _ = fmt.Fprintf(stdout, "  Fatwas:      %d (%s)\n", rep.FatwaCount, rep.FatwaBackend)
	}
	for _, src := range rep.Stats.Sources {
		shortHash := src.SHA256
		if len(shortHash) > 16 {
			shortHash = shortHash[:16]
		}
		_, _ = fmt.Fprintf(stdout, "  Source %-14s records=%-5d sha256=%s... (%s)\n",
			src.Name, src.RecordCount, shortHash, src.Attribution)
	}
	return 0
}

func openVerifier(ctx context.Context, dbPath, turathDB, turathURL, fatwaDir string) (*verify.Verifier, func(), error) {
	store, err := corpus.OpenReadOnly(dbPath)
	if err != nil {
		return nil, nil, fmt.Errorf("%w (run 'dalil-guard sync' first)", err)
	}

	var turath corpus.TurathBackend
	switch {
	case strings.TrimSpace(turathDB) != "":
		tb, err := corpus.OpenSQLiteTurath(ctx, turathDB)
		if err != nil {
			_ = store.Close()
			return nil, nil, err
		}
		turath = tb
	case strings.TrimSpace(turathURL) != "":
		tb, err := corpus.NewHTTPTurathBackend(turathURL, nil)
		if err != nil {
			_ = store.Close()
			return nil, nil, err
		}
		turath = tb
	}

	var fatwa corpus.FatwaBackend
	if strings.TrimSpace(fatwaDir) != "" {
		fb, err := corpus.OpenJSONLFatwa(fatwaDir)
		if err != nil {
			if turath != nil {
				_ = turath.Close()
			}
			_ = store.Close()
			return nil, nil, err
		}
		fatwa = fb
	}

	cleanup := func() {
		if fatwa != nil {
			_ = fatwa.Close()
		}
		if turath != nil {
			_ = turath.Close()
		}
		_ = store.Close()
	}
	v := verify.New(store, turath)
	if fatwa != nil {
		v.WithFatwaBackend(fatwa)
	}
	return v, cleanup, nil
}

func defaultDBPath() string {
	if v := strings.TrimSpace(os.Getenv("DALIL_GUARD_DB")); v != "" {
		return v
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); xdg != "" {
		return filepath.Join(xdg, "dalil-guard", "corpus.db")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "corpus.db"
	}
	return filepath.Join(home, ".local", "share", "dalil-guard", "corpus.db")
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func printUsage(w io.Writer) {
	_, _ = fmt.Fprintf(w, `dalil-guard %s — Deterministic Islamic Citation Firewall & Verifier

Usage:
  dalil-guard <command> [flags]

Commands:
  verify   Verify Islamic citations and Arabic quotes in a file or stdin
  mcp      Start MCP server over stdio or Streamable HTTP (--transport http)
  proxy    Start OpenAI-compatible HTTP guardrail proxy (--upstream or --api-only; exposes /v1/verify, /v1/lookup)
  sync     Download/build local SQLite FTS5 corpus with SHA-256 verification (supports kutub-sittah, kutub-all)
  status   Show loaded corpus statistics, SHA-256 provenance, and connected backends
  version  Print version and exit

Run 'dalil-guard <command> -h' for command-specific flags.
`, version)
}
