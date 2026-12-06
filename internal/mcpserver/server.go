// Package mcpserver exposes dalil-guard deterministic citation verification
// tools over the Model Context Protocol (MCP) stdio and Streamable HTTP transports.
package mcpserver

import (
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/ridloabelian/dalil-guard/internal/verify"
)

// NewServer constructs an MCP Server with all deterministic citation verification tools registered.
func NewServer(verifier *verify.Verifier, version string) *mcp.Server {
	if version == "" {
		version = "dev"
	}
	server := mcp.NewServer(
		&mcp.Implementation{
			Name:    "dalil-guard",
			Version: version,
		},
		&mcp.ServerOptions{
			Instructions: "Deterministic offline-first Islamic citation firewall and verifier. Use verify_text to audit prose containing Quran, Hadith, or Turath citations; verify_quran_quote and verify_hadith_citation for targeted checks; lookup_canonical_uri to retrieve authoritative canonical text; and corpus_stats to inspect loaded corpora.",
		},
	)
	registerTools(server, verifier)
	return server
}

// NewHTTPHandler returns an http.Handler serving Streamable HTTP MCP on endpoint (default /mcp).
func NewHTTPHandler(server *mcp.Server, endpoint string) http.Handler {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		ep = "/mcp"
	}
	if !strings.HasPrefix(ep, "/") {
		ep = "/" + ep
	}
	mcpHandler := mcp.NewStreamableHTTPHandler(
		func(_ *http.Request) *mcp.Server { return server },
		&mcp.StreamableHTTPOptions{
			Stateless:           true,
			MaxRequestBodyBytes: 4 * 1024 * 1024,
		},
	)
	mux := http.NewServeMux()
	mux.Handle(ep, mcpHandler)
	return mux
}
