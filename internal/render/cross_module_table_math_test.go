package render

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/engine"
	"literature-translation/internal/repair"
)

func TestCrossModuleTableAndMathRegressions(t *testing.T) {
	t.Run("indented_fence_and_code_block_budget_isolation", func(t *testing.T) {
		var hdr, sep, row strings.Builder
		hdr.WriteString("|")
		sep.WriteString("|")
		row.WriteString("|")
		for c := 1; c <= 66; c++ {
			fmt.Fprintf(&hdr, " C%d |", c)
			sep.WriteString(" --- |")
			fmt.Fprintf(&row, " V%d |", c)
		}
		// 4-space indented ``` must not toggle fence state and bypass budget enforcement.
		md1 := "Intro.\n\n    ```\n\n" + hdr.String() + "\n" + sep.String() + "\n" + row.String() + "\n"
		html1, st1 := BuildWithStats(md1, Options{Title: "T", NoCoverTitle: true})
		if !strings.Contains(html1, "R1:") || len(st1.TableAudit.AllWarnings()) == 0 {
			t.Fatalf("indented ``` bypassed table budget precheck: warnings=%v", st1.TableAudit.AllWarnings())
		}
		// 4-space indented 66-col code block must remain <pre><code>, never sparsified.
		md2 := "Intro.\n\n    " + hdr.String() + "\n    " + sep.String() + "\n    " + row.String() + "\n"
		html2, st2 := BuildWithStats(md2, Options{Title: "T", NoCoverTitle: true})
		if !strings.Contains(html2, "<pre><code>") || strings.Contains(html2, "R1:") || len(st2.TableAudit.AllWarnings()) != 0 {
			t.Fatalf("indented code block was corrupted by table budget precheck: warnings=%v", st2.TableAudit.AllWarnings())
		}
		// Unclosed blockquote fence must not suppress top-level table budget precheck.
		md3 := "> ```\n> unclosed\n\n" + hdr.String() + "\n" + sep.String() + "\n" + row.String() + "\n"
		html3, _ := BuildWithStats(md3, Options{Title: "T", NoCoverTitle: true})
		if !strings.Contains(html3, "R1:") {
			t.Fatal("unclosed blockquote fence suppressed subsequent top-level table budget precheck")
		}
		// Unclosed blockquote fence must not prevent lit-table separation in a later blockquote.
		md4 := "> ```\n> code\n\nProse.\n\n> | A |\n> | --- |\n> | 1 |\n> <!-- lit-table: v1 h=1 r=1 c=1 m=- -->Conclusion\n"
		html4, st4 := BuildWithStats(md4, Options{Title: "T", NoCoverTitle: true})
		if !strings.Contains(html4, "Conclusion") || st4.RawHTMLOmitted != 0 {
			t.Fatalf("later blockquote lit-table swallowed trailing prose: rawOmitted=%d", st4.RawHTMLOmitted)
		}
	})

	t.Run("backtick_escaped_pipe_does_not_trigger_false_widening", func(t *testing.T) {
		for _, in := range []string{
			"<table><tr><th>H</th></tr><tr><td>`a\\|b`</td></tr></table>\n",
			"<table><tr><th>H</th></tr><tr><td><code>a\\|b</code></td></tr></table>\n",
		} {
			norm, _ := repair.NormalizeStructure(in)
			htmlOut, st := BuildWithStats(norm, Options{Title: "T", NoCoverTitle: true})
			if st.TableAudit.Widened != 0 || strings.Count(htmlOut, "<td>") != 1 || !strings.Contains(htmlOut, `<code>a\|b</code>`) {
				t.Fatalf("escaped pipe inside code span caused false widening or corruption: widened=%d td=%d html=%s",
					st.TableAudit.Widened, strings.Count(htmlOut, "<td>"), htmlOut)
			}
		}
	})

	t.Run("single_line_list_table_keeps_subsequent_list_table_inside_list", func(t *testing.T) {
		in := "- <table><tr><td>T1</td></tr></table>\n\n    <table><tr><td>T2</td></tr></table>\n"
		norm, st := repair.NormalizeStructure(in)
		if st.Tables != 2 {
			t.Fatalf("expected 2 tables, got %d:\n%s", st.Tables, norm)
		}
		htmlOut, _ := BuildWithStats(norm, Options{Title: "T", NoCoverTitle: true})
		liStart := strings.Index(htmlOut, "<li>")
		liEnd := strings.Index(htmlOut, "</li>")
		if liStart < 0 || liEnd <= liStart || !strings.Contains(htmlOut[liStart:liEnd], "<td>T2</td>") {
			t.Fatalf("T2 was ejected outside <li>:\n%s\nnorm:\n%s", htmlOut, norm)
		}
	})

	t.Run("hasOuterKeepNext_skips_preceding_raw_html_comment", func(t *testing.T) {
		md := "<div>raw</div>\n\nTable 1. Caption\n\n| A | B |\n| --- | --- |\n| 1 | 2 |\n"
		doc := Parse(md, Options{Title: "T", NoCoverTitle: true})
		blocks, err := printBlocks(context.Background(), doc.html())
		if err != nil {
			t.Fatal(err)
		}
		if len(blocks) < 2 || !hasOuterKeepNext(blocks[0].raw) {
			t.Fatalf("expected block[0] to match hasOuterKeepNext after leading comment, got %+v", blocks)
		}
	})

	t.Run("cover_h1_skips_indented_code_and_omits_blank_pure_script_h1", func(t *testing.T) {
		docInd := Parse("    # indented code comment\n\nReal body.", Options{Title: "Fallback"})
		if docInd.HasCoverH1() || docInd.Title != "Fallback" {
			t.Fatalf("4-space indented # was stolen as cover H1: has=%v title=%q", docInd.HasCoverH1(), docInd.Title)
		}
		htmlPure, stPure := BuildWithStats("# <script>alert(1)</script>\n\nBody.", Options{Title: "SafeDoc"})
		if stPure.RawHTMLOmitted != 2 {
			t.Fatalf("expected RawHTMLOmitted=2, got %d", stPure.RawHTMLOmitted)
		}
		if strings.Contains(htmlPure, `<h1 class="doc-title">`) {
			t.Fatalf("pure-script cover H1 must not emit an empty <h1 class=\"doc-title\">:\n%s", htmlPure)
		}
		if !strings.Contains(htmlPure, "<title>SafeDoc</title>") {
			t.Fatalf("expected fallback <title>SafeDoc</title>:\n%s", htmlPure)
		}
	})

	t.Run("cleanCell_currency_math_begin_equation_and_empty_eq", func(t *testing.T) {
		n1, _ := repair.NormalizeStructure("<table><tr><td>$50 (see $1+x$)</td></tr></table>\n")
		if !strings.Contains(n1, "$1+x$") || strings.Contains(n1, `\$1+x$`) {
			t.Fatalf("currency heuristic corrupted $1+x$: %q", n1)
		}
		n2, _ := repair.NormalizeStructure("<table><tr><td>\n\\begin{equation}\na < b\n\\end{equation}\n</td></tr></table>\n")
		if !strings.Contains(n2, "a < b") || strings.Contains(n2, `a \< b`) {
			t.Fatalf("cleanCell escaped < inside \\begin{equation}: %q", n2)
		}
		n3, st3 := repair.NormalizeStructure("Hello <eq>   </eq> world\n")
		if st3.Syms != 0 || strings.Contains(n3, "$") {
			t.Fatalf("empty <eq> should not increment Syms: syms=%d out=%q", st3.Syms, n3)
		}
	})

	t.Run("nil_fx_safety_and_begin_space_equation", func(t *testing.T) {
		d := &Document{}
		_ = d.ScientificAudit()
		if v, ok := d.ReferenceText(`\ref{e1}`, true); !ok || v != `\ref{e1}` {
			t.Fatalf("nil-fx ReferenceText unexpected result: %q %v", v, ok)
		}
		md := "$$\\begin {equation} x \\tag{1} \\label{e1} \\end {equation}$$\n\nSee \\eqref{e1}.\n"
		htmlOut, st := BuildWithStats(md, Options{Title: "T", NoCoverTitle: true})
		if st.Scientific.Unresolved != 0 || !strings.Contains(htmlOut, "(1)") {
			t.Fatalf("\\begin {equation} failed to resolve reference: audit=%+v", st.Scientific)
		}
	})

	t.Run("long_list_item_table_split_and_reassemble_preserves_indent", func(t *testing.T) {
		var lb strings.Builder
		lb.WriteString("- | H1 | H2 |\n  | --- | --- |\n")
		for i := 1; i <= 30; i++ {
			fmt.Fprintf(&lb, "  | row%02d alpha beta | val%02d gamma delta |\n", i, i)
		}
		orig := strings.TrimSpace(lb.String())
		chunks := engine.Split(orig, 400)
		if len(chunks) < 2 {
			t.Fatalf("expected split chunks, got %d", len(chunks))
		}
		reassembled := engine.AssembleTranslatedChunks(chunks, chunks, make([]bool, len(chunks)), false)
		if reassembled != orig {
			t.Fatalf("list-item table roundtrip mismatch:\ngot:\n%s\nwant:\n%s", reassembled, orig)
		}
	})
}
