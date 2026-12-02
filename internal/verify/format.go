package verify

import (
	"encoding/json"
	"fmt"
	"strings"
)

// FormatJSON serializes a verification Report as pretty-printed JSON.
func FormatJSON(r Report) ([]byte, error) {
	return json.MarshalIndent(r, "", "  ")
}

// FormatHuman renders a concise deterministic human-readable audit report.
func FormatHuman(r Report) string {
	var b strings.Builder
	verdict := "PASS"
	if !r.Passed {
		verdict = "FAIL"
	}
	fmt.Fprintf(&b, "dalil-guard: %s | trust=%.2f | claims=%d | latency=%.2fms\n",
		verdict, r.TrustScore, r.ClaimCount, r.DurationMS)
	fmt.Fprintf(&b, "summary: exact=%d normalized=%d partial=%d mismatch=%d hallucination=%d unverifiable=%d\n",
		r.Summary.VerifiedExact,
		r.Summary.VerifiedNormalized,
		r.Summary.PartialTruncated,
		r.Summary.ReferenceMismatch,
		r.Summary.NotFoundHallucination,
		r.Summary.UnverifiableNoCorpus,
	)

	for i, c := range r.Claims {
		fmt.Fprintf(&b, "\n[%d] %-23s score=%.2f", i+1, c.Status, c.TrustScore)
		if c.ClaimedURI != "" {
			fmt.Fprintf(&b, " claimed=%s", c.ClaimedURI)
		}
		if c.CanonicalURI != "" {
			fmt.Fprintf(&b, " canonical=%s", c.CanonicalURI)
		}
		b.WriteByte('\n')
		if c.Diff != "" {
			fmt.Fprintf(&b, "    diff: %s\n", c.Diff)
		}
		if len(c.HarakatMismatches) > 0 {
			for _, hm := range c.HarakatMismatches {
				fmt.Fprintf(&b, "    harakat[word %d]: got %s (%s), expected %s (%s)\n",
					hm.WordIndex, hm.ActualWord, hm.ActualMark, hm.ExpectedWord, hm.ExpectedMark)
			}
		}
		if c.Note != "" {
			fmt.Fprintf(&b, "    note: %s\n", c.Note)
		}
	}
	return b.String()
}
