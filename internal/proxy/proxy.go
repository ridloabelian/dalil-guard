// Package proxy implements an OpenAI-compatible HTTP guardrail proxy that
// verifies Islamic citations in LLM responses and either injects deterministic
// audit headers/metadata or blocks unverified/hallucinated claims in --strict mode.
package proxy

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ridloabelian/dalil-guard/internal/verify"
)

const (
	maxInspectBodyBytes = 16 << 20 // 16 MiB
	maxStrictSSEBytes   = 4 << 20  // 4 MiB
	maxScanTokenBytes   = 1 << 20
	headerStatus        = "X-Dalil-Guard-Status"
	headerTrustScore    = "X-Dalil-Guard-Trust-Score"
	headerClaims        = "X-Dalil-Guard-Claims"
	headerFailures      = "X-Dalil-Guard-Failures"
	headerLatencyMS     = "X-Dalil-Guard-Latency-Ms"
)

// Config configures the OpenAI-compatible citation guardrail HTTP proxy.
type Config struct {
	UpstreamURL        string
	Strict             bool
	AllowPartial       bool
	StrictHarakat      bool
	StrictUnverifiable bool
	Version            string
	Verifier           *verify.Verifier
	Logger             *slog.Logger
	HTTPClient         *http.Client
}

// Handler implements http.Handler for the guardrail proxy.
type Handler struct {
	cfg      Config
	upstream *url.URL
	client   *http.Client
	revProxy *httputil.ReverseProxy
}

// NewHandler constructs an HTTP guardrail proxy handler targeting cfg.UpstreamURL.
func NewHandler(cfg Config) (*Handler, error) {
	if cfg.Verifier == nil {
		return nil, fmt.Errorf("verifier is required")
	}
	rawUp := strings.TrimSpace(cfg.UpstreamURL)
	if rawUp == "" {
		return nil, fmt.Errorf("upstream URL is required")
	}
	u, err := url.Parse(rawUp)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid upstream URL %q", cfg.UpstreamURL)
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 120 * time.Second}
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.NewJSONHandler(io.Discard, nil))
	}
	rp := httputil.NewSingleHostReverseProxy(u)
	origDirector := rp.Director
	rp.Director = func(req *http.Request) {
		origDirector(req)
		req.Host = u.Host
	}
	rp.ErrorHandler = func(w http.ResponseWriter, r *http.Request, err error) {
		cfg.Logger.Error("upstream proxy error", "path", r.URL.Path, "err", err)
		writeJSONError(w, http.StatusBadGateway, "upstream_error", err.Error())
	}

	return &Handler{
		cfg:      cfg,
		upstream: u,
		client:   client,
		revProxy: rp,
	}, nil
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet && r.URL.Path == "/healthz" {
		h.handleHealthz(w, r)
		return
	}
	if r.Method == http.MethodPost && isInspectableChatPath(r.URL.Path) {
		h.handleChatProxy(w, r)
		return
	}
	h.revProxy.ServeHTTP(w, r)
}

func (h *Handler) handleHealthz(w http.ResponseWriter, r *http.Request) {
	stats, err := h.cfg.Verifier.Store().Stats(r.Context())
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "corpus_error", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  "ok",
		"version": h.cfg.Version,
		"strict":  h.cfg.Strict,
		"corpus":  stats,
	})
}

func (h *Handler) handleChatProxy(w http.ResponseWriter, r *http.Request) {
	reqBody, err := io.ReadAll(io.LimitReader(r.Body, maxInspectBodyBytes))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	targetURL := h.resolveUpstreamURL(r.URL)
	upReq, err := http.NewRequestWithContext(r.Context(), r.Method, targetURL, bytes.NewReader(reqBody))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_request_error", err.Error())
		return
	}
	upReq.Host = h.upstream.Host
	copyRequestHeaders(upReq.Header, r.Header)
	// Let Go Transport negotiate & transparently decode gzip when needed.
	upReq.Header.Del("Accept-Encoding")
	if upReq.Header.Get("Content-Type") == "" {
		upReq.Header.Set("Content-Type", "application/json")
	}

	upResp, err := h.client.Do(upReq)
	if err != nil {
		h.cfg.Logger.Error("upstream request failed", "url", targetURL, "err", err)
		writeJSONError(w, http.StatusBadGateway, "upstream_unreachable", err.Error())
		return
	}
	defer upResp.Body.Close()

	ct := strings.ToLower(upResp.Header.Get("Content-Type"))
	if upResp.StatusCode < 200 || upResp.StatusCode >= 300 {
		copyResponseHeaders(w.Header(), upResp.Header)
		w.WriteHeader(upResp.StatusCode)
		_, _ = io.Copy(w, io.LimitReader(upResp.Body, maxInspectBodyBytes))
		return
	}

	if strings.Contains(ct, "text/event-stream") {
		h.handleSSE(w, r.Context(), upResp)
		return
	}
	h.handleJSONCompletion(w, r.Context(), upResp)
}

func (h *Handler) handleJSONCompletion(w http.ResponseWriter, ctx context.Context, upResp *http.Response) {
	raw, err := io.ReadAll(io.LimitReader(upResp.Body, maxInspectBodyBytes+1))
	if err != nil {
		writeJSONError(w, http.StatusBadGateway, "upstream_read_error", err.Error())
		return
	}
	if len(raw) > maxInspectBodyBytes {
		writeJSONError(w, http.StatusBadGateway, "body_too_large", "upstream response exceeded inspection cap")
		return
	}

	opts := h.verifyOptions()
	assistantText := extractAssistantTextFromJSON(raw)
	rep := h.cfg.Verifier.VerifyText(ctx, assistantText, opts)

	copyResponseHeaders(w.Header(), upResp.Header)
	w.Header().Del("Content-Length")
	setReportHeaders(w.Header(), rep, h.shouldBlock(rep), opts)

	if h.shouldBlock(rep) {
		h.writeBlockedResponse(w, rep)
		return
	}

	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err == nil && doc != nil {
		doc["dalil_guard"] = rep
		outBytes, mErr := json.Marshal(doc)
		if mErr == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(upResp.StatusCode)
			_, _ = w.Write(outBytes)
			return
		}
	}

	w.WriteHeader(upResp.StatusCode)
	_, _ = w.Write(raw)
}

func (h *Handler) handleSSE(w http.ResponseWriter, ctx context.Context, upResp *http.Response) {
	if h.cfg.Strict {
		// Strict mode must buffer SSE stream before emitting tokens to client so
		// unverified/hallucinated claims can be held back with HTTP 422.
		raw, err := io.ReadAll(io.LimitReader(upResp.Body, maxStrictSSEBytes+1))
		if err != nil {
			writeJSONError(w, http.StatusBadGateway, "upstream_stream_error", err.Error())
			return
		}
		if len(raw) > maxStrictSSEBytes {
			writeJSONError(w, http.StatusBadGateway, "stream_too_large", "SSE stream exceeded strict buffer cap")
			return
		}

		var textBuf strings.Builder
		scanner := bufio.NewScanner(bytes.NewReader(raw))
		scanner.Buffer(make([]byte, 0, 64*1024), maxScanTokenBytes)
		for scanner.Scan() {
			line := scanner.Text()
			if strings.HasPrefix(line, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
				if payload != "" && payload != "[DONE]" {
					textBuf.WriteString(extractDeltaTextFromSSEPayload([]byte(payload)))
				}
			}
		}

		opts := h.verifyOptions()
		rep := h.cfg.Verifier.VerifyText(ctx, textBuf.String(), opts)
		if h.shouldBlock(rep) {
			copyResponseHeaders(w.Header(), upResp.Header)
			w.Header().Del("Content-Length")
			setReportHeaders(w.Header(), rep, true, opts)
			h.writeBlockedResponse(w, rep)
			return
		}

		copyResponseHeaders(w.Header(), upResp.Header)
		w.Header().Del("Content-Length")
		setReportHeaders(w.Header(), rep, false, opts)
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(upResp.StatusCode)

		// Inject dalil_guard SSE event right before data: [DONE] if present, else append.
		repJSON, _ := json.Marshal(rep)
		guardEvent := fmt.Sprintf("event: dalil_guard\ndata: %s\n\n", repJSON)
		idx := bytes.Index(raw, []byte("data: [DONE]"))
		if idx >= 0 {
			_, _ = w.Write(raw[:idx])
			_, _ = io.WriteString(w, guardEvent)
			_, _ = w.Write(raw[idx:])
		} else {
			_, _ = w.Write(raw)
			if len(raw) > 0 && !bytes.HasSuffix(raw, []byte("\n\n")) {
				_, _ = io.WriteString(w, "\n")
			}
			_, _ = io.WriteString(w, guardEvent)
		}
		return
	}

	// Non-strict mode: stream chunks in real time and emit event: dalil_guard before [DONE].
	copyResponseHeaders(w.Header(), upResp.Header)
	w.Header().Del("Content-Length")
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(upResp.StatusCode)

	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	var textBuf strings.Builder
	emittedGuard := false
	scanner := bufio.NewScanner(upResp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), maxScanTokenBytes)

	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "[DONE]" {
				if !emittedGuard {
					rep := h.cfg.Verifier.VerifyText(ctx, textBuf.String(), h.verifyOptions())
					repJSON, _ := json.Marshal(rep)
					_, _ = fmt.Fprintf(w, "event: dalil_guard\ndata: %s\n\n", repJSON)
					emittedGuard = true
				}
			} else if payload != "" {
				textBuf.WriteString(extractDeltaTextFromSSEPayload([]byte(payload)))
			}
		}
		_, _ = io.WriteString(w, line+"\n")
		if line == "" && flusher != nil {
			flusher.Flush()
		}
	}
	if !emittedGuard {
		rep := h.cfg.Verifier.VerifyText(ctx, textBuf.String(), h.verifyOptions())
		repJSON, _ := json.Marshal(rep)
		_, _ = fmt.Fprintf(w, "\nevent: dalil_guard\ndata: %s\n\n", repJSON)
	}
	if flusher != nil {
		flusher.Flush()
	}
}

func (h *Handler) verifyOptions() verify.Options {
	return verify.Options{
		AllowPartial:       h.cfg.AllowPartial,
		StrictHarakat:      h.cfg.StrictHarakat,
		StrictUnverifiable: h.cfg.Strict || h.cfg.StrictUnverifiable,
	}
}

func (h *Handler) shouldBlock(rep verify.Report) bool {
	if !h.cfg.Strict {
		return false
	}
	return !rep.Passed || rep.Summary.UnverifiableNoCorpus > 0
}

func (h *Handler) writeBlockedResponse(w http.ResponseWriter, rep verify.Report) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnprocessableEntity)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": "dalil-guard blocked response: unverified or mismatched Islamic citation detected",
			"type":    "dalil_guard_blocked",
			"code":    "citation_verification_failed",
		},
		"dalil_guard": rep,
	})
}

func (h *Handler) resolveUpstreamURL(reqURL *url.URL) string {
	base := *h.upstream
	basePath := strings.TrimRight(base.Path, "/")
	reqPath := reqURL.Path
	if basePath != "" && strings.HasPrefix(reqPath, basePath) {
		base.Path = reqPath
	} else {
		base.Path = basePath + reqPath
	}
	base.RawQuery = reqURL.RawQuery
	return base.String()
}

func isInspectableChatPath(p string) bool {
	switch strings.TrimRight(p, "/") {
	case "/v1/chat/completions", "/chat/completions", "/v1/responses", "/responses":
		return true
	default:
		return false
	}
}

func extractAssistantTextFromJSON(raw []byte) string {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	var out strings.Builder

	// 1. OpenAI Chat Completions: choices[].message.content
	if choices, ok := doc["choices"].([]any); ok {
		for _, ch := range choices {
			m, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			msg, ok := m["message"].(map[string]any)
			if !ok {
				continue
			}
			appendContentValue(&out, msg["content"])
		}
	}

	// 2. OpenAI Responses API: output_text and output[].content[].text
	if ot, ok := doc["output_text"].(string); ok && ot != "" {
		if out.Len() > 0 {
			out.WriteByte('\n')
		}
		out.WriteString(ot)
	}
	if outputs, ok := doc["output"].([]any); ok {
		for _, o := range outputs {
			om, ok := o.(map[string]any)
			if !ok {
				continue
			}
			appendContentValue(&out, om["content"])
		}
	}
	return out.String()
}

func extractDeltaTextFromSSEPayload(raw []byte) string {
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return ""
	}
	var out strings.Builder
	if choices, ok := doc["choices"].([]any); ok {
		for _, ch := range choices {
			m, ok := ch.(map[string]any)
			if !ok {
				continue
			}
			if delta, ok := m["delta"].(map[string]any); ok {
				appendContentValue(&out, delta["content"])
			}
		}
	}
	// OpenAI Responses API SSE delta
	if typ, _ := doc["type"].(string); typ == "response.output_text.delta" {
		if d, ok := doc["delta"].(string); ok {
			out.WriteString(d)
		}
	}
	return out.String()
}

func appendContentValue(out *strings.Builder, val any) {
	switch v := val.(type) {
	case string:
		if v != "" {
			if out.Len() > 0 {
				out.WriteByte('\n')
			}
			out.WriteString(v)
		}
	case []any:
		for _, item := range v {
			im, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if txt, ok := im["text"].(string); ok && txt != "" {
				if out.Len() > 0 {
					out.WriteByte('\n')
				}
				out.WriteString(txt)
			}
		}
	}
}

func setReportHeaders(h http.Header, rep verify.Report, blocked bool, opts verify.Options) {
	status := "PASS"
	if blocked {
		status = "BLOCKED"
	} else if !rep.Passed || rep.Summary.UnverifiableNoCorpus > 0 {
		status = "WARN"
	}
	failures := countPolicyFailures(rep, opts)
	h.Set(headerStatus, status)
	h.Set(headerTrustScore, fmt.Sprintf("%.4f", rep.TrustScore))
	h.Set(headerClaims, strconv.Itoa(rep.ClaimCount))
	h.Set(headerFailures, strconv.Itoa(failures))
	h.Set(headerLatencyMS, fmt.Sprintf("%.2f", rep.DurationMS))
}

func countPolicyFailures(rep verify.Report, opts verify.Options) int {
	n := 0
	for _, c := range rep.Claims {
		failed := false
		switch c.Status {
		case verify.StatusReferenceMismatch, verify.StatusNotFoundHallucination:
			failed = true
		case verify.StatusPartialTruncated:
			if !opts.AllowPartial {
				failed = true
			}
		case verify.StatusUnverifiableNoCorpus:
			if opts.StrictUnverifiable {
				failed = true
			}
		}
		if !failed && opts.StrictHarakat && len(c.HarakatMismatches) > 0 {
			failed = true
		}
		if failed {
			n++
		}
	}
	return n
}

var hopByHopHeaders = map[string]bool{
	"Connection":          true,
	"Keep-Alive":          true,
	"Proxy-Authenticate":  true,
	"Proxy-Authorization": true,
	"Te":                  true,
	"Trailers":            true,
	"Transfer-Encoding":   true,
	"Upgrade":             true,
}

func copyRequestHeaders(dst, src http.Header) {
	for k, vv := range src {
		if hopByHopHeaders[http.CanonicalHeaderKey(k)] || strings.EqualFold(k, "Host") {
			continue
		}
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func copyResponseHeaders(dst, src http.Header) {
	for k, vv := range src {
		if hopByHopHeaders[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vv {
			dst.Add(k, v)
		}
	}
}

func writeJSONError(w http.ResponseWriter, code int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": msg,
			"type":    errType,
		},
	})
}
