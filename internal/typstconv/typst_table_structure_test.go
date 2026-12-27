package typstconv

import (
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

func TestBatchATypstTableFixes(t *testing.T) {
	t.Run("noHead", func(t *testing.T) {
		noHead, _ := repair.NormalizeStructure(`<table><tr><td rowspan="2">S1</td><td>T0</td></tr><tr><td>T1</td></tr></table>`)
		res1, err := Convert(noHead, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("noHead Convert failed: %v", err)
		}
		if strings.Contains(res1.Typst, "table.header(") {
			t.Fatalf("headless table emitted table.header:\n%s", res1.Typst)
		}
		if !strings.Contains(res1.Typst, "table.cell(rowspan: 2)[S1]") {
			t.Fatalf("headless table lost rowspan:\n%s", res1.Typst)
		}
	})

	t.Run("emptyTR", func(t *testing.T) {
		emptyTR, _ := repair.NormalizeStructure(`<table><tr><td rowspan="2">S1</td><td rowspan="2">S2</td></tr><tr></tr><tr><td>N0</td><td>N1</td></tr></table>`)
		res2, err := Convert(emptyTR, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("emptyTR Convert failed: %v", err)
		}
		if !strings.Contains(res2.Typst, "#autotbl(2,") || strings.Contains(res2.Typst, "#autotbl(4,") {
			t.Fatalf("empty TR wrong column count in Typst:\n%s", res2.Typst)
		}
		if strings.Count(res2.Typst, "table.cell(rowspan: 2)") != 2 || !strings.Contains(res2.Typst, "[N0]") || !strings.Contains(res2.Typst, "[N1]") {
			t.Fatalf("empty TR broken in Typst:\n%s", res2.Typst)
		}
	})

	t.Run("imgCover", func(t *testing.T) {
		imgCover := "| H | B |\n| --- | --- |\n| A | ![](cell.png) |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=1,0:1,2 -->"
		res3, err := Convert(imgCover, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("imgCover Convert failed: %v", err)
		}
		if len(res3.Stats.Warnings) == 0 {
			t.Fatalf("imgCover expected warning")
		}
		if strings.Contains(res3.Typst, "table.cell(colspan: 2)[A]") {
			t.Fatalf("imgCover fabricated merge:\n%s", res3.Typst)
		}
		if res3.Stats.Images != 1 || strings.Count(res3.Typst, `image("cell.png")`) != 1 {
			t.Fatalf("imgCover count/emit mismatch: images=%d typst=\n%s", res3.Stats.Images, res3.Typst)
		}
	})

	t.Run("adjacentConclusion", func(t *testing.T) {
		adj, _ := repair.NormalizeStructure(`<table><tr><td colspan="2">S1</td></tr><tr><td>T0</td><td>T1</td></tr></table>Conclusion: $p=0.05$.`)
		res4, err := Convert(adj, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("adj Convert failed: %v", err)
		}
		if res4.Stats.RawHTMLOmitted != 0 || !strings.Contains(res4.Typst, "Conclusion:") {
			t.Fatalf("adj swallowed prose (omit=%d):\n%s", res4.Stats.RawHTMLOmitted, res4.Typst)
		}
	})

	t.Run("headless56Rows", func(t *testing.T) {
		var b56 strings.Builder
		b56.WriteString("<table><tbody>")
		for i := 1; i <= 56; i++ {
			fmt.Fprintf(&b56, "<tr><td>DATA%03d</td><td>$x=917$</td></tr>", i)
		}
		b56.WriteString("</tbody></table>")
		norm56, _ := repair.NormalizeStructure(b56.String())
		res5, err := Convert(norm56, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("56-row Convert failed: %v", err)
		}
		tblMarker := strings.Index(res5.Typst, "columns: cols,")
		if tblMarker < 0 {
			t.Fatalf("missing table body marker")
		}
		if strings.Contains(res5.Typst, "table.header(") || strings.Count(res5.Typst[tblMarker:], "DATA001") != 1 {
			t.Fatalf("56-row headless emitted repeating header:\n%s", res5.Typst[:min(len(res5.Typst), 600)])
		}
	})

	t.Run("nestedEntities", func(t *testing.T) {
		nestIn := `<table><tr><td>R<table><tr><td>1|2</td><td>&amp;lt;</td></tr></table>REPEAT</td><td>Q</td></tr></table>`
		nestNorm, _ := repair.NormalizeStructure(nestIn)
		res6, err := Convert(nestNorm, DocOptions{Render: render.Options{NoCoverTitle: true}})
		if err != nil {
			t.Fatalf("nested Convert failed: %v", err)
		}
		if strings.Contains(res6.Typst, `\\`) || !strings.Contains(res6.Typst, `1|2`) || !strings.Contains(res6.Typst, `&lt;`) {
			t.Fatalf("nested Typst double-escaped output:\n%s", res6.Typst)
		}
	})
}
