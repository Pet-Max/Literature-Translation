package repair

import "testing"

func TestBatchCP16BOMConsistencyAcrossSharedEntries(t *testing.T) {
	const bom = "\xEF\xBB\xBF"
	samples := []struct {
		name string
		body string
	}{
		{
			name: "bare_equation",
			body: "\\begin{equation}\na=\\SI{3}{\\meter}\n\\end{equation}\n",
		},
		{
			name: "fenced_table_crlf",
			body: "```html\r\n<table><tr><td>WRONG</td></tr></table>\r\n```\r\n",
		},
		{
			name: "h1_cover_crlf",
			body: "# Paper Title\r\n\r\nBody text $x=1$.\r\n",
		},
	}

	for _, sc := range samples {
		t.Run(sc.name, func(t *testing.T) {
			nNoBOM, stNoBOM := NormalizeStructure(sc.body)
			nBOM, stBOM := NormalizeStructure(bom + sc.body)
			if nBOM != nNoBOM || stBOM.Tables != stNoBOM.Tables || stBOM.Syms != stNoBOM.Syms {
				t.Fatalf("NormalizeStructure BOM mismatch:\nnoBOM=%q\nbom  =%q", nNoBOM, nBOM)
			}
			cNoBOM, err1 := Calibrate(sc.body, sc.body, Options{Symbols: true, Spelling: true})
			cBOM, err2 := Calibrate(bom+sc.body, sc.body, Options{Symbols: true, Spelling: true})
			if err1 != nil || err2 != nil || cBOM.Text != cNoBOM.Text {
				t.Fatalf("Calibrate BOM mismatch (%v/%v):\nnoBOM=%q\nbom  =%q", err1, err2, cNoBOM.Text, cBOM.Text)
			}
			// Byte offsets in MarkdownSpans must match original string slices cleanly.
			spans := MarkdownSpans(bom + sc.body)
			for _, sp := range spans {
				if sp.Start < 3 || sp.End > len(bom+sc.body) {
					t.Fatalf("MarkdownSpans bad offset %+v for len=%d", sp, len(bom+sc.body))
				}
			}
		})
	}

	// Legitimate zero-width no-break space U+FEFF inside prose (NOT leading) must NOT be deleted blindly.
	mid := "Word\xEF\xBB\xBFMiddle"
	if got, _ := NormalizeStructure(mid); got != mid {
		t.Fatalf("NormalizeStructure stripped non-leading BOM/FEFF bytes: %q", got)
	}
}
