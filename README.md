# `dalil-guard`

**Deterministic Islamic Citation Firewall & Verifier** — a single, zero-CGO Go binary (`< 14 MB`) that extracts Quran, Hadith, and classical Kitab Turats citations from arbitrary prose or LLM output and verifies them **deterministically** (never LLM-as-a-judge) against a local SQLite FTS5 corpus in **sub-50ms** offline execution.

[![CI](https://github.com/ridloabelian/dalil-guard/actions/workflows/ci.yml/badge.svg)](https://github.com/ridloabelian/dalil-guard/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/License-MIT-blue.svg)](LICENSE)
[![Go Version](https://img.shields.io/badge/Go-1.27+-00ADD8.svg)](go.mod)

---

## Ringkasan Bahasa Indonesia

`dalil-guard` adalah *citation firewall* deterministik berkecepatan sub-50ms (single binary Go, zero CGO, *offline-first*) yang menangkap klaim rujukan Al-Qur'an, Hadis, dan Kitab Turats dari teks atau respons LLM, lalu memverifikasinya secara ketat terhadap korpus lokal SQLite FTS5 (`modernc.org/sqlite`) — tanpa memanggil LLM lain sebagai juri (*no LLM-as-a-judge*).

Lima mode bawaan dalam satu binary:
1. **`dalil-guard sync`**: Mengunduh dan memverifikasi SHA-256 korpus terbuka (6.236 ayat Al-Qur'an Uthmani & Imlaei + Sahih Bukhari & Muslim, atau preset `kutub-sittah` / `kutub-all`, atau direktori QUL lokal) menjadi indeks SQLite FTS5 tunggal.
2. **`dalil-guard verify <file|stdin>`**: CLI deterministik (termasuk verifikasi rentang ayat `quran:112:1-4`, Kitab Turats via `--turath-db`/`--turath-url`, dan fatwa JSONL via `--fatwa-dir`) dengan exit code non-zero (`2`) untuk pipeline CI/CD.
3. **`dalil-guard status`**: Menampilkan statistik korpus, ukuran DB, checksum SHA-256 sumber, serta status backend Turats & Fatwa (`--json` didukung).
4. **`dalil-guard mcp`**: Server MCP (*stdio* atau *Streamable HTTP* via `--transport http`) dengan 5 tool: `verify_text`, `verify_quran_quote`, `verify_hadith_citation`, `lookup_canonical_uri`, dan `corpus_stats`.
5. **`dalil-guard proxy`**: Proxy HTTP kompatibel OpenAI (`--upstream`, `--listen :8088`, `--strict` HTTP `422`) dan REST verification API langsung (`--api-only`, `POST /v1/verify`, `GET /v1/lookup`).

---

## Architecture

```
                     +------------------------------------------+
                     |  Input Text / LLM Output / OpenAI Proxy  |
                     +--------------------+---------------------+
                                          |
                                          v
                     +------------------------------------------+
                     |   internal/extract (Multi-lang RE2)      |
                     |   ID/EN/AR refs + quoted Arabic + URIs   |
                     +--------------------+---------------------+
                                          |
                                          v
  +-----------------------+    +-------------------------------------+    +------------------------+
  | internal/arabic       |<-->|   internal/verify                   |<-->| internal/corpus        |
  | - Digit fold (٠-٩)    |    |   Deterministic Rules & Scoring     |    | - SQLite FTS5 (pure Go)|
  | - Tashkeel & Waqf     |    |   - Exact Uthmani / Imlaei          |    | - 6,236 Quran ayahs    |
  | - Harakat Alignment   |    |   - Normalized + Harakat Diff       |    | - Bukhari & Muslim     |
  | - Levenshtein / Diff  |    |   - Partial vs Reference Mismatch   |    | - Pluggable            |
  +-----------------------+    |   - Hallucination vs Unverifiable   |    |   TurathBackend        |
                               +------------------+------------------+    |   (shamela-bm25 / HTTP)|
                                                  |                       +------------------------+
                                                  v
                    +-----------------------------+-----------------------------+
                    |              CLI (`verify`) | MCP (`mcp`) | Proxy (`proxy`) |
                    +-----------------------------------------------------------+
```

---

## Canonical URI Contract

Every verified or extracted claim normalizes to a uniform ecosystem URI (`internal/uri`):

| Source Type | Canonical URI Format | Examples |
| :--- | :--- | :--- |
| **Al-Qur'an** | `quran:<surah>:<ayah>` / `quran:<surah>:<start>-<end>` | `quran:2:275`, `quran:112:1-4` |
| **Hadis** | `hadith:<collection>:<number>` | `hadith:bukhari:1`, `hadith:muslim:93` |
| **Kitab Turats** | `shamela:<book_id>:<vol>:<page>` | `shamela:9595:2:45` |
| **Fatwa Kontemporer** | `fatwa:<authority>:<id>` | `fatwa:mui:14-2023` |

> **Dual Sahih Muslim Numbering:** `hadith:muslim:<number>` automatically resolves both sequential `hadithnumber` (e.g., `93`, `7500`) and traditional Fuad Abdul Baqi `arabicnumber` (e.g., `8` / `8.01`, `2999`).

---

## Strict Verdict Statuses (`internal/verify`)

| Status | Meaning | Default Pass? |
| :--- | :--- | :---: |
| `VERIFIED_EXACT` | Verbatim Uthmani, Imlaei, or diacritic-intact matan match at the cited reference | Pass |
| `VERIFIED_NORMALIZED` | Matches after deterministic Arabic normalization (includes harakat diff warnings if vowelled) | Pass (fails under `--strict-harakat` if harakat conflicts) |
| `PARTIAL_TRUNCATED` | Word-aligned contiguous subset of a canonical text | Fail (`--allow-partial` permits) |
| `REFERENCE_MISMATCH` | Valid scripture/matan attributed to the wrong Surah:Ayah or Hadith collection/number | Fail |
| `NOT_FOUND_HALLUCINATION` | Non-existent Surah/Ayah/Hadith number, word-altered verse, merged ayahs, or fabricated quote | Fail |
| `UNVERIFIABLE_NO_CORPUS` | Valid reference syntax targeting a collection/backend not loaded locally | Pass (`--strict-unverifiable` / proxy `--strict` fails) |

---

## Installation

### Build from Source (Zero CGO Required)

Requires Go `1.27+` (no C compiler needed):

```bash
git clone https://github.com/ridloabelian/dalil-guard.git
cd dalil-guard
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dalil-guard ./cmd/dalil-guard
```

---

## Quickstart: CLI, MCP, HTTP API & Proxy

### 1. `dalil-guard sync` & `status` — Verified Local SQLite FTS5 Corpus

Downloads verified open datasets, verifies/records SHA-256 checksums, and atomically builds `$HOME/.local/share/dalil-guard/corpus.db` (override via `--db` or `DALIL_GUARD_DB`):

```bash
# Full Quran (6,236 ayahs Uthmani+Imlaei) + Sahih al-Bukhari + Sahih Muslim (~79 MB DB)
./dalil-guard sync --sources quran,bukhari,muslim --write-manifest manifest.sha256.json

# Or expand presets (kutub-sittah = Bukhari, Muslim, Abu Dawud, Tirmidhi, Nasa'i, Ibn Majah):
./dalil-guard sync --sources quran,kutub-sittah

# Or ingest Quran offline from an existing Tarteel QUL directory layout:
./dalil-guard sync --sources quran --qul-dir /path/to/public/qul

# Or verify against a pinned SHA-256 manifest:
./dalil-guard sync --manifest manifest.sha256.json

# Inspect corpus stats, SHA-256 provenance, and connected backends:
./dalil-guard status --fatwa-dir /path/to/fiqh-muashir/data/fatwas --json
```

### 2. `dalil-guard verify` — CLI & CI/CD Firewall

```bash
# Audit stdin or a Markdown/text file (returns exit code 0 on pass, 2 on failure)
cat response.md | ./dalil-guard verify --json

# Strict flags + optional Turath & Fatwa backends:
./dalil-guard verify --strict-harakat --strict-unverifiable \
  --turath-db /path/to/shamela.db \
  --fatwa-dir /path/to/fiqh-muashir/data/fatwas \
  article.md
```

#### GitHub Actions Integration

```yaml
- name: Verify Islamic citations in generated docs
  run: ./dalil-guard verify --db corpus.db --strict-harakat docs/generated.md
```

### 3. `dalil-guard mcp` — MCP Server (Stdio & Streamable HTTP)

Registers 5 read-only offline tools for Claude, Antigravity, or Codex:
- `verify_text`
- `verify_quran_quote`
- `verify_hadith_citation`
- `lookup_canonical_uri`
- `corpus_stats`

Run over `stdio` (default) or Streamable HTTP (`--transport http --listen 127.0.0.1:8089 --endpoint /mcp`):

```bash
# Streamable HTTP MCP server
./dalil-guard mcp --db /var/lib/dalil-guard/corpus.db --transport http --listen 127.0.0.1:8089
```

Example stdio MCP client config (`mcp_config.json`):

```json
{
  "mcpServers": {
    "dalil-guard": {
      "command": "/usr/local/bin/dalil-guard",
      "args": ["mcp", "--db", "/var/lib/dalil-guard/corpus.db"]
    }
  }
}
```

### 4. `dalil-guard proxy` — OpenAI Guardrail Proxy & Direct Verification API

Sits in front of any OpenAI-compatible endpoint (`/v1/chat/completions`, `/v1/responses`), evaluates both JSON and SSE streams, and injects `X-Dalil-Guard-*` headers plus `dalil_guard` audit metadata (or blocks unverified/hallucinated outputs with **HTTP 422** under `--strict`). It also exposes direct verification endpoints (`POST /v1/verify`, `GET /v1/lookup?uri=...`, `GET /healthz`) and supports standalone **`--api-only`** mode without an upstream LLM URL:

```bash
# OpenAI-compatible firewall proxy
./dalil-guard proxy \
  --upstream https://api.openai.com \
  --listen :8088 \
  --db ~/.local/share/dalil-guard/corpus.db \
  --strict

# Standalone REST verification microservice (--api-only)
./dalil-guard proxy --api-only --listen :8088 --fatwa-dir /path/to/fiqh-muashir/data/fatwas
```

Response headers added on inspected completions and `POST /v1/verify`:
- `X-Dalil-Guard-Status`: `PASS` | `WARN` | `BLOCKED`
- `X-Dalil-Guard-Trust-Score`: `0.0000`–`1.0000`
- `X-Dalil-Guard-Claims`: extracted claim count
- `X-Dalil-Guard-Failures`: failing claim count
- `X-Dalil-Guard-Latency-Ms`: verification duration in milliseconds

Health endpoint: `GET /healthz`.

### 5. Docker

```bash
docker build -t dalil-guard:v0.2.0 .
docker run --rm -p 8088:8088 -v "$HOME/.local/share/dalil-guard:/data" dalil-guard:v0.2.0
```

---

## Pluggable Ecosystem Backends (`TurathBackend` & `FatwaBackend`)

1. **Kitab Turats (`internal/corpus/turath.go`):**
   - **`SQLiteTurathBackend` (`--turath-db <path.db>`):** Auto-detects native **`shamela-engine`** (`books` + `pages` + `pages_fts`, including `shamela_id` aliases), legacy `shamela_pages`, and **`Maktabati/shamela-bm25`** (`chunks` FTS5 table).
   - **`HTTPTurathBackend` (`--turath-url http://127.0.0.1:8090`):** Supports both generic `/v1/lookup` + `POST /v1/search` and **`shamela-engine`** REST endpoints (`GET /v1/books/{id}/pages/{page}`, `GET /v1/search?q=...`), with optional bearer auth via `DALIL_GUARD_TURATH_TOKEN`.
2. **Contemporary Fatwas (`internal/corpus/fatwa.go`):**
   - **`JSONLFatwaBackend` (`--fatwa-dir <file-or-dir>` / `DALIL_GUARD_FATWA_DIR`):** Loads `fiqh-muashir`-compatible JSONL fatwa datasets (`fatwa:<authority>:<id>`) for deterministic lookup and quote verification.

---

## Measured Benchmarks & Latency

Measured on Linux `amd64` (`AMD EPYC 9754`, Go `1.27.4`, `CGO_ENABLED=0`, `modernc.org/sqlite v1.64.0`):

### Go Microbenchmarks (`go test -bench=. -benchmem ./internal/arabic ./internal/verify`)

| Benchmark | Ops | Latency / op | Memory / op | Allocs / op |
| :--- | ---: | ---: | ---: | ---: |
| `BenchmarkNormalize-2` | 132,912 | `7,532 ns` (`0.0075 ms`) | `480 B` | `2` |
| `BenchmarkVerifyQuranQuote-2` | 8,793 | `134,593 ns` (`0.13 ms`) | `8,120 B` | `54` |
| `BenchmarkVerifyHadithCitation-2` | 9,397 | `156,558 ns` (`0.16 ms`) | `7,696 B` | `91` |
| `BenchmarkVerifyText-2` | 1,538 | `958,462 ns` (`0.96 ms`) | `24,848 B` | `198` |

### Live Full-Corpus End-to-End Smoke Tests (`6,236` Quran ayahs + `14,940` Bukhari & Muslim hadiths = `21,176` records, `79.4 MB` DB)

| Operation | Measured Latency | Result |
| :--- | ---: | :--- |
| Full corpus `sync` (`quran,bukhari,muslim`) | `13.883 s` | `6,236` ayahs + `7,580` Bukhari + `7,360` Muslim, SHA-256 verified |
| CLI `verify` (valid multi-claim Quran + Hadith) | `12.159 ms` | Exit `0`, `VERIFIED_EXACT`, `trust_score=1.0` |
| CLI `verify` (hallucinated Quran + Hadith + FTS5) | `17.743 ms` | Exit `2`, `NOT_FOUND_HALLUCINATION` |
| MCP `verify_text` over stdio JSON-RPC | `10.968 ms` | `passed=true` |
| HTTP `proxy --strict` completion pass | `11.51 ms` | `HTTP 200`, `X-Dalil-Guard-Status: PASS` |
| HTTP `proxy --strict` hallucination firewall | — | `HTTP 422`, `X-Dalil-Guard-Status: BLOCKED` |

---

## Ground-Truth Data Sources & Attribution

- **Al-Qur'an (Uthmani, Imlaei, Chapters Metadata):** [Quran.com API v4](https://api.quran.com/api/v4) / King Fahd Glorious Quran Printing Complex (KFGQPC), plus offline QUL ingestion (`--qul-dir`).
- **Hadith Collections (Sahih al-Bukhari & Sahih Muslim):** [`fawazahmed0/hadith-api`](https://github.com/fawazahmed0/hadith-api) (`ara-bukhari`, `eng-bukhari`, `ara-muslim`, `eng-muslim`).
- **Golden Test Suite (`testdata/corpus_fixture.json`, `testdata/golden_cases.json`):** Generated programmatically via [`scripts/gen_testdata.go`](scripts/gen_testdata.go) directly from verified upstream records — zero hand-typed scripture.

## License

[MIT License](LICENSE) © 2026 Ridlo Abelian.
