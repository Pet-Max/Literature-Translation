package engine

import "testing"

func TestRefDetectorAllowsInlineBacktickInBibliography(t *testing.T) {
	rd := newRefDetector(true)
	entry := "[1] A. Smith, Analysis of `pkg` tool in systems, J. Test (2020)."
	if hasBlockProtectedSpan(entry) {
		t.Fatal("inline backtick span must not be treated as block-level protected span")
	}
	if !rd.detect(entry) {
		t.Fatal("bibliography entry with inline backtick should still be detected as a reference")
	}
	fenced := "[2] A. Smith (2020).\n```\ncode\n```"
	if !hasBlockProtectedSpan(fenced) {
		t.Fatal("fenced code block must remain a block-level protected span")
	}
}
