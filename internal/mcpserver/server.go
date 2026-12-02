// Package mcpserver exposes dalil-guard deterministic citation verification
// tools over the Model Context Protocol (MCP) stdio transport.
package mcpserver

import (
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
			Instructions: "Deterministic offline-first Islamic citation firewall and verifier. Use verify_text to audit prose containing Quran, Hadith, or Turath citations; verify_quran_quote and verify_hadith_citation for targeted checks; and lookup_canonical_uri to retrieve authoritative canonical text.",
		},
	)
	registerTools(server, verifier)
	return server
}
