package render

import (
	"bytes"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/net/html"

	"literature-translation/internal/repair"
)

func TestBatchAP05MarkdownPreParseBudget(t *testing.T) {
	sparseMD := "|" + strings.Repeat("k|", 256) + "\n|" + strings.Repeat("---|", 256) + "\n" + strings.Repeat("|a|\n", 256)
	runtime.GC()
	var mBefore, mAfter runtime.MemStats
	runtime.ReadMemStats(&mBefore)
	doc := Parse(sparseMD, Options{NoCoverTitle: true})
	runtime.ReadMemStats(&mAfter)

	allocDelta := mAfter.TotalAlloc - mBefore.TotalAlloc
	if allocDelta > 3<<20 {
		t.Fatalf("sparse MD pre-parse budget failed: allocDelta=%d bytes", allocDelta)
	}
	if len(doc.TableAudit.AllWarnings()) == 0 {
		t.Fatalf("expected explicit TableAudit warning on sparse 256-col Markdown table")
	}
	out, _ := BuildWithStats(sparseMD, Options{NoCoverTitle: true})
	if !strings.Contains(out, "k") || !strings.Contains(out, "a") {
		t.Fatalf("sparse MD table dropped cell content:\n%s", out[:min(len(out), 400)])
	}
}

func TestBatchAP01HTMLHeadlessTbodyAndEmptyTR(t *testing.T) {
	noHeadHTML := `<table><tr><td rowspan="2">S1</td><td>T0</td></tr><tr><td>T1</td></tr></table>`
	norm, _ := repair.NormalizeStructure(noHeadHTML)
	out, stats := BuildWithStats(norm, Options{NoCoverTitle: true})
	if stats.RawHTMLOmitted != 0 {
		t.Fatalf("unexpected RawHTMLOmitted=%d", stats.RawHTMLOmitted)
	}
	if strings.Contains(out, "<thead>") {
		t.Fatalf("headless table falsely emitted <thead>:\n%s", out)
	}
	// Parse with x/net/html to catch implicit duplicate <tbody> wrapping naked leading <tr>.
	doc, err := html.Parse(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_ = html.Render(&buf, doc)
	rendered := buf.String()
	if strings.Count(rendered, "<tbody>") != 1 {
		t.Fatalf("headless table must have exactly one <tbody>, got:\n%s", rendered)
	}
	compact := strings.Join(strings.Fields(rendered), "")
	if !strings.Contains(compact, `<tdrowspan="2">S1</td>`) || !strings.Contains(compact, `<tbody><tr><tdrowspan="2">S1</td><td>T0</td></tr><tr><td>T1</td></tr></tbody>`) {
		t.Fatalf("headless table structure corrupt:\n%s", rendered)
	}

	emptyTRHTML := `<table><tr><td rowspan="2">S1</td><td rowspan="2">S2</td></tr><tr></tr><tr><td>N0</td><td>N1</td></tr></table>`
	normEmpty, _ := repair.NormalizeStructure(emptyTRHTML)
	outEmpty, _ := BuildWithStats(normEmpty, Options{NoCoverTitle: true})
	if strings.Count(outEmpty, `rowspan="2"`) != 2 || !strings.Contains(outEmpty, "<td>N0</td>") || !strings.Contains(outEmpty, "<td>N1</td>") {
		t.Fatalf("empty <tr> between rowspans broken in HTML:\n%s", outEmpty)
	}

	// Non-conflicting merged anchor with both formula and image renders cleanly once.
	validAnchorHTML := `<table><thead><tr><th>M</th><th colspan="2">$E=mc^2$ ![](cell.png)</th></tr></thead><tbody><tr><td>a</td><td>b</td><td>c</td></tr></tbody></table>`
	normAnchor, _ := repair.NormalizeStructure(validAnchorHTML)
	outAnchor, statsAnchor := BuildWithStats(normAnchor, Options{NoCoverTitle: true})
	if statsAnchor.RawHTMLOmitted != 0 || strings.Count(outAnchor, `data-tex="E=mc^2"`) != 1 || strings.Count(outAnchor, `src="cell.png"`) != 1 || !strings.Contains(outAnchor, `colspan="2"`) {
		t.Fatalf("valid merged anchor with formula+image damaged:\n%s", outAnchor)
	}
}

func TestBatchAP02CoveredCellNonEmptyAST(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "image_empty_alt",
			md:   "| H | B |\n| --- | --- |\n| A | ![](cell.png) |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=1,0:1,2 -->",
			want: `src="cell.png"`,
		},
		{
			name: "autolink",
			md:   "| H | B |\n| --- | --- |\n| A | <https://example.org> |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=1,0:1,2 -->",
			want: `https://example.org`,
		},
		{
			name: "codespan_whitespace",
			md:   "| H | B |\n| --- | --- |\n| A | `code` |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=1,0:1,2 -->",
			want: `<code>code</code>`,
		},
		{
			name: "math_span",
			md:   "| H | B |\n| --- | --- |\n| A | $x=1$ |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=1,0:1,2 -->",
			want: `data-tex="x=1"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			doc := Parse(tc.md, Options{NoCoverTitle: true})
			if len(doc.TableAudit.Warnings) == 0 {
				t.Fatalf("expected warning when covered cell contains %s", tc.name)
			}
			out, stats := BuildWithStats(tc.md, Options{NoCoverTitle: true})
			if stats.RawHTMLOmitted != 0 {
				t.Fatalf("unexpected RawHTMLOmitted=%d", stats.RawHTMLOmitted)
			}
			if strings.Contains(out, "colspan") {
				t.Fatalf("must disable fake merge when covered cell is non-empty:\n%s", out)
			}
			if !strings.Contains(out, tc.want) {
				t.Fatalf("swallowed covered cell content %q:\n%s", tc.want, out)
			}
		})
	}
}

func TestBatchAP04MetadataAdjacentProseAndInvalid(t *testing.T) {
	adj := "| S1 |  |\n| --- | --- |\n| T0 | T1 |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=0,0:1,2 -->Conclusion: $p=0.05$."
	out, stats := BuildWithStats(adj, Options{NoCoverTitle: true})
	if stats.RawHTMLOmitted != 0 {
		t.Fatalf("adjacent prose triggered RawHTMLOmitted=%d:\n%s", stats.RawHTMLOmitted, out)
	}
	if !strings.Contains(out, "Conclusion:") || !strings.Contains(out, `data-tex="p=0.05"`) {
		t.Fatalf("adjacent prose/math swallowed:\n%s", out)
	}
	if !strings.Contains(out, `colspan="2"`) {
		t.Fatalf("valid table merge lost on adjacent prose separation:\n%s", out)
	}

	bad := "| S1 | B |\n| --- | --- |\n| T0 | T1 |\n\n<!-- lit-table: invalid-meta -->Conclusion: $p=0.05$."
	docBad := Parse(bad, Options{NoCoverTitle: true})
	if len(docBad.TableAudit.Warnings) == 0 {
		t.Fatalf("damaged metadata must warn explicitly")
	}
	outBad, statsBad := BuildWithStats(bad, Options{NoCoverTitle: true})
	if statsBad.RawHTMLOmitted != 0 || !strings.Contains(outBad, "Conclusion:") {
		t.Fatalf("damaged metadata swallowed trailing prose (omit=%d):\n%s", statsBad.RawHTMLOmitted, outBad)
	}
}

func TestBatchAP11NoFakeThead(t *testing.T) {
	var b strings.Builder
	b.WriteString("<table><tbody>")
	for i := 1; i <= 56; i++ {
		b.WriteString("<tr><td>DATA001</td><td>$x=917$</td></tr>")
	}
	b.WriteString("</tbody></table>")
	norm, _ := repair.NormalizeStructure(b.String())
	out, _ := BuildWithStats(norm, Options{NoCoverTitle: true})
	if strings.Contains(out, "<thead>") || strings.Contains(out, "<th") {
		t.Fatalf("56-row <tbody> headless table must not emit <thead>/<th>:\n%s", out[:min(len(out), 500)])
	}

	// Native Markdown pipe tables must preserve <thead>.
	nativeMD := "| Col1 | Col2 |\n| --- | --- |\n| v1 | v2 |"
	nativeOut, _ := BuildWithStats(nativeMD, Options{NoCoverTitle: true})
	if !strings.Contains(nativeOut, "<thead>") {
		t.Fatalf("native Markdown pipe table lost <thead>:\n%s", nativeOut)
	}
}
