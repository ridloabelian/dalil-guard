package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ridloabelian/dalil-guard/internal/corpus"
	"github.com/ridloabelian/dalil-guard/internal/verify"
)

func setupTestProxy(t *testing.T, strict bool, upstreamHandler http.HandlerFunc) (*httptest.Server, string) {
	t.Helper()
	ctx := context.Background()
	store, err := corpus.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fx, err := corpus.LoadFixtureIntoStore(ctx, store, filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ayah112 string
	for _, a := range fx.QuranAyahs {
		if a.Surah == 112 && a.Ayah == 1 {
			ayah112 = a.TextImlaei
			break
		}
	}

	up := httptest.NewServer(upstreamHandler)
	t.Cleanup(up.Close)

	h, err := NewHandler(Config{
		UpstreamURL: up.URL,
		Strict:      strict,
		Version:     "test",
		Verifier:    verify.New(store, nil),
		HTTPClient:  up.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	px := httptest.NewServer(h)
	t.Cleanup(px.Close)
	return px, ayah112
}

func TestProxyJSONPassWarnAndStrictBlock(t *testing.T) {
	var mode string
	var ayah112 string
	var seenModelHost string
	pxPermissive, a112 := setupTestProxy(t, false, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			seenModelHost = r.Host
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-test"}]}`))
			return
		}
		var content string
		if mode == "valid" {
			content = "QS. Al-Ikhlas: 1: «" + ayah112 + "»"
		} else {
			content = "Lihat QS. Al-Ikhlas: 99."
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-1",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]any{"role": "assistant", "content": content}},
			},
		})
	})
	ayah112 = a112

	// 1. /healthz
	resHealth, err := http.Get(pxPermissive.URL + "/healthz")
	if err != nil || resHealth.StatusCode != 200 {
		t.Fatalf("/healthz failed: %v %+v", err, resHealth)
	}
	_ = resHealth.Body.Close()

	// 2. Non-chat path (/v1/models) reverse proxied with Host header rewritten to upstream
	resModels, err := http.Get(pxPermissive.URL + "/v1/models")
	if err != nil || resModels.StatusCode != 200 {
		t.Fatalf("/v1/models failed: %v %+v", err, resModels)
	}
	_ = resModels.Body.Close()
	if seenModelHost == "" || strings.Contains(pxPermissive.URL, seenModelHost) {
		t.Fatalf("expected reverse proxy Host rewritten to upstream, got %q (proxy=%s)", seenModelHost, pxPermissive.URL)
	}

	// 3. Valid citation injects dalil_guard metadata & PASS header
	mode = "valid"
	respOK, err := http.Post(pxPermissive.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{"model":"x","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer respOK.Body.Close()
	if respOK.StatusCode != 200 || respOK.Header.Get(headerStatus) != "PASS" {
		t.Fatalf("expected 200 PASS, got %d %s", respOK.StatusCode, respOK.Header.Get(headerStatus))
	}
	var payload map[string]any
	if err := json.NewDecoder(respOK.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if _, ok := payload["dalil_guard"]; !ok {
		t.Fatalf("expected dalil_guard metadata in response JSON")
	}

	// 4. Hallucination in permissive mode returns 200 with WARN header
	mode = "bad"
	respWarn, err := http.Post(pxPermissive.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{"model":"x","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer respWarn.Body.Close()
	if respWarn.StatusCode != 200 || respWarn.Header.Get(headerStatus) != "WARN" {
		t.Fatalf("expected 200 WARN, got %d %s", respWarn.StatusCode, respWarn.Header.Get(headerStatus))
	}

	// 5. Strict mode blocks hallucination with HTTP 422
	pxStrict, _ := setupTestProxy(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "chatcmpl-2",
			"choices": []map[string]any{
				{"index": 0, "message": map[string]any{"role": "assistant", "content": "QS. Al-Fatihah: 99."}},
			},
		})
	})
	respBlock, err := http.Post(pxStrict.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{"model":"x","messages":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	defer respBlock.Body.Close()
	if respBlock.StatusCode != http.StatusUnprocessableEntity || respBlock.Header.Get(headerStatus) != "BLOCKED" {
		t.Fatalf("expected 422 BLOCKED, got %d %s", respBlock.StatusCode, respBlock.Header.Get(headerStatus))
	}
}

func TestProxySSEAuditAndStrictBlock(t *testing.T) {
	// Non-strict SSE emits event: dalil_guard before [DONE]
	pxStream, ayah112 := setupTestProxy(t, false, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"QS. Al-Ikhlas: 1\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	_ = ayah112
	resp, err := http.Post(pxStream.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(body), "event: dalil_guard") {
		t.Fatalf("expected event: dalil_guard in SSE, got status=%d body=%s", resp.StatusCode, string(body))
	}

	// Strict SSE blocks fake citation with 422 before streaming to client
	pxStrict, _ := setupTestProxy(t, true, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"HR. Bukhari no. 99999\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	})
	respBlock, err := http.Post(pxStrict.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{"stream":true}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = respBlock.Body.Close()
	if respBlock.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected strict SSE block 422, got %d", respBlock.StatusCode)
	}
}

func TestProxyPolicyAwareFailureHeaders(t *testing.T) {
	ctx := context.Background()
	store, err := corpus.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	fx, err := corpus.LoadFixtureIntoStore(ctx, store, filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ayah112, ayah255 string
	for _, a := range fx.QuranAyahs {
		if a.Surah == 112 && a.Ayah == 1 {
			ayah112 = a.TextImlaei
		}
		if a.Surah == 2 && a.Ayah == 255 {
			ayah255 = a.TextImlaei
		}
	}
	if ayah112 == "" || ayah255 == "" {
		t.Fatal("missing expected ayahs in fixture")
	}

	// Programmatically mutate last dammatan (U+064C) -> kasratan (U+064D) in fetched 112:1.
	rs := []rune(ayah112)
	for i := len(rs) - 1; i >= 0; i-- {
		if rs[i] == '\u064C' {
			rs[i] = '\u064D'
			break
		}
	}
	mutated112 := string(rs)

	var content string
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{
				{"index": 0, "message": map[string]any{"role": "assistant", "content": content}},
			},
		})
	}))
	defer up.Close()

	// 1. --strict --strict-harakat blocks harakat mismatch and reports Failures = 1.
	hStrict, err := NewHandler(Config{
		UpstreamURL:   up.URL,
		Strict:        true,
		StrictHarakat: true,
		Verifier:      verify.New(store, nil),
		HTTPClient:    up.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	pxStrict := httptest.NewServer(hStrict)
	defer pxStrict.Close()

	content = "QS. Al-Ikhlas: 1: «" + mutated112 + "»"
	resp1, err := http.Post(pxStrict.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp1.Body.Close()
	if resp1.StatusCode != http.StatusUnprocessableEntity || resp1.Header.Get(headerStatus) != "BLOCKED" || resp1.Header.Get(headerFailures) != "1" {
		t.Fatalf("expected 422 BLOCKED Failures=1, got code=%d status=%s failures=%s",
			resp1.StatusCode, resp1.Header.Get(headerStatus), resp1.Header.Get(headerFailures))
	}

	// 2. --allow-partial passes truncated slice with Failures = 0.
	hPartial, err := NewHandler(Config{
		UpstreamURL:  up.URL,
		AllowPartial: true,
		Verifier:     verify.New(store, nil),
		HTTPClient:   up.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	pxPartial := httptest.NewServer(hPartial)
	defer pxPartial.Close()

	words255 := strings.Fields(ayah255)
	content = "QS. Al-Baqarah: 255: \"" + strings.Join(words255[:6], " ") + "\""
	resp2, err := http.Post(pxPartial.URL+"/v1/chat/completions", "application/json", bytes.NewBufferString(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || resp2.Header.Get(headerStatus) != "PASS" || resp2.Header.Get(headerFailures) != "0" {
		t.Fatalf("expected 200 PASS Failures=0 under --allow-partial, got code=%d status=%s failures=%s",
			resp2.StatusCode, resp2.Header.Get(headerStatus), resp2.Header.Get(headerFailures))
	}
}

func TestAPIOnlyDirectVerifyAndLookup(t *testing.T) {
	ctx := context.Background()
	store, err := corpus.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	fx, err := corpus.LoadFixtureIntoStore(ctx, store, filepath.Join("..", "..", "testdata", "corpus_fixture.json"))
	if err != nil {
		t.Fatal(err)
	}
	var ayah112 string
	for _, a := range fx.QuranAyahs {
		if a.Surah == 112 && a.Ayah == 1 {
			ayah112 = a.TextUthmani
			break
		}
	}
	if ayah112 == "" {
		t.Fatal("missing 112:1 in fixture")
	}

	h, err := NewHandler(Config{
		APIOnly:  true,
		Version:  "v0.2.0-test",
		Verifier: verify.New(store, nil),
	})
	if err != nil {
		t.Fatalf("NewHandler APIOnly failed: %v", err)
	}
	srv := httptest.NewServer(h)
	defer srv.Close()

	// 1. /healthz reports api_only
	respH, err := http.Get(srv.URL + "/healthz")
	if err != nil || respH.StatusCode != http.StatusOK {
		t.Fatalf("/healthz failed: err=%v resp=%+v", err, respH)
	}
	var health map[string]any
	_ = json.NewDecoder(respH.Body).Decode(&health)
	_ = respH.Body.Close()
	if health["api_only"] != true {
		t.Fatalf("expected api_only=true in /healthz, got %+v", health)
	}

	// 2. Non-API route returns 404 in api-only mode
	resp404, err := http.Get(srv.URL + "/v1/models")
	if err != nil || resp404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for non-API route in api-only mode, got err=%v resp=%+v", err, resp404)
	}
	_ = resp404.Body.Close()

	// 3. POST /v1/verify valid quote -> 200 PASS
	reqBody, _ := json.Marshal(map[string]any{
		"text": "QS. Al-Ikhlas: 1: «" + ayah112 + "»",
	})
	respV1, err := http.Post(srv.URL+"/v1/verify", "application/json", bytes.NewReader(reqBody))
	if err != nil || respV1.StatusCode != http.StatusOK || respV1.Header.Get(headerStatus) != "PASS" {
		t.Fatalf("POST /v1/verify valid failed: err=%v resp=%+v", err, respV1)
	}
	var rep1 verify.Report
	_ = json.NewDecoder(respV1.Body).Decode(&rep1)
	_ = respV1.Body.Close()
	if !rep1.Passed || rep1.Summary.VerifiedExact != 1 {
		t.Fatalf("unexpected verify report: %+v", rep1)
	}

	// 4. POST /v1/verify hallucination & policy override -> 200 WARN
	badReq, _ := json.Marshal(map[string]any{
		"text":                "HR. Tirmidhi no. 1987",
		"strict_unverifiable": true,
	})
	respV2, err := http.Post(srv.URL+"/v1/verify", "application/json", bytes.NewReader(badReq))
	if err != nil || respV2.StatusCode != http.StatusOK || respV2.Header.Get(headerStatus) != "WARN" || respV2.Header.Get(headerFailures) != "1" {
		t.Fatalf("POST /v1/verify strict_unverifiable override unexpected: err=%v resp=%+v", err, respV2)
	}
	_ = respV2.Body.Close()

	// 5. GET /v1/lookup found / not found / invalid
	respL1, err := http.Get(srv.URL + "/v1/lookup?uri=quran:112:1")
	if err != nil || respL1.StatusCode != http.StatusOK {
		t.Fatalf("GET /v1/lookup found failed: err=%v resp=%+v", err, respL1)
	}
	var lr verify.LookupResult
	_ = json.NewDecoder(respL1.Body).Decode(&lr)
	_ = respL1.Body.Close()
	if !lr.Found || lr.TextArabic != ayah112 {
		t.Fatalf("unexpected lookup result: %+v", lr)
	}

	respL404, err := http.Get(srv.URL + "/v1/lookup?uri=quran:112:99")
	if err != nil || respL404.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for missing ayah lookup, got err=%v resp=%+v", err, respL404)
	}
	_ = respL404.Body.Close()

	respL400, err := http.Get(srv.URL + "/v1/lookup?uri=bad-uri")
	if err != nil || respL400.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid uri lookup, got err=%v resp=%+v", err, respL400)
	}
	_ = respL400.Body.Close()
}
