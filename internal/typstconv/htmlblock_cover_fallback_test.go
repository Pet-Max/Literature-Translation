package typstconv

import (
	"strings"
	"testing"

	"literature-translation/internal/render"
)

func TestTypstHTMLBlockClosureLineAndPureScriptCoverFallback(t *testing.T) {
	mdClosure := "<!--\nmultiline comment $a+b$\n--> $c+d$\n\nBody paragraph.\n"
	res, err := Convert(mdClosure, DocOptions{
		Render:     render.Options{Title: "ClosureTest", NoCoverTitle: true},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed on HTMLBlock with math in ClosureLine: %v", err)
	}
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		t.Fatalf("SpanCheck mismatch: %d/%d", res.Stats.SpanCheckAccounted, res.Stats.SpanCheckTotal)
	}

	mdScriptCover := "# <script>alert(1)</script>\n\nBody paragraph.\n"
	resCover, err := Convert(mdScriptCover, DocOptions{
		Render:     render.Options{Title: "Safe Fallback Title"},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed on pure-script cover H1: %v", err)
	}
	if !strings.Contains(resCover.Typst, `title: "Safe Fallback Title"`) {
		t.Fatalf("pure-script cover H1 should fall back to safe document title, got:\n%s", resCover.Typst)
	}
	if strings.Contains(resCover.Typst, "alert(1)") {
		t.Fatalf("pure-script cover H1 leaked script payload:\n%s", resCover.Typst)
	}
}
