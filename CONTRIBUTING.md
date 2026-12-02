# Contributing to `dalil-guard`

Thank you for helping build deterministic verification tooling for Islamic texts and citations.

## Core Principles

1. **Zero-Hallucination Ground-Truth Rule (Non-Negotiable):**
   - Never manually type, paraphrase, or recall Quran verses, Hadith matan, or Hadith numbers from memory in code, tests, or fixtures.
   - All scriptural fixtures and adversarial test cases in `testdata/` must be generated programmatically from verified upstream open sources with SHA-256 provenance via `go run ./scripts/gen_testdata.go`.
2. **Deterministic Only (No LLM-as-a-Judge):**
   - Every verification decision in `internal/verify` must trace cleanly to canonical lookups, Arabic script normalization, harakat alignment, edit-distance math, or SQLite FTS5 BM25 matching.
3. **Pure-Go, Zero-CGO Portability:**
   - Keep `CGO_ENABLED=0 go build ./cmd/dalil-guard` green across Linux, macOS, and Windows. Use `modernc.org/sqlite` rather than CGO bindings.
4. **Never Commit Large Binary Dumps:**
   - Keep `.db`, `.sqlite`, and compiled binaries out of git (`corpus.db` is built locally via `dalil-guard sync`).

## Development Setup

Requirements: Go `1.27+` (no C compiler required).

```bash
git clone https://github.com/ridloabelian/dalil-guard.git
cd dalil-guard

# Run full test suite with race detector + vet
go test -race -count=1 ./... && go vet ./...

# Check formatting
gofmt -l .

# Build zero-CGO static binary
CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/dalil-guard ./cmd/dalil-guard
```

## Regenerating Golden Fixtures

If you add new adversarial cases to `testdata/golden_cases.json`:

1. Add the case generator in `scripts/gen_testdata.go` referencing only fetched verses/hadiths (or unmistakably non-scriptural synthetic Arabic strings for fabricated/hallucination tests).
2. Run `go run ./scripts/gen_testdata.go`.
3. Re-run `go test -race -count=1 ./... && go vet ./...` and verify all cases pass.

## Adding Hadith Collections or Turath Backends

- **Hadith Collections:** Canonicalize collection aliases in `internal/uri/uri.go` (`collectionAliases`) and verify `fawazahmed0/hadith-api` schema quirks (`hadithnumber` vs `arabicnumber`, empty placeholder records).
- **Kitab Turats Backends:** Implement `corpus.TurathBackend` (`Lookup` and `Search`) in `internal/corpus/turath.go` using canonical `shamela:<book_id>:<vol>:<page>` URIs.

## Pull Request Checklist

- [ ] `gofmt -l .` returns empty output
- [ ] `go test -race -count=1 ./... && go vet ./...` passes with zero skipped assertions
- [ ] `CGO_ENABLED=0 go build ./cmd/dalil-guard` succeeds
- [ ] No hand-typed Quran/Hadith strings in source or tests
- [ ] No `.db` or build artifacts staged
