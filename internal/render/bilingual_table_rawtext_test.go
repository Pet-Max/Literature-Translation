package render

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/engine"
	"literature-translation/internal/repair"
)

func TestRenderCap1LongBilingualTablePreservesMarkersAndCaption(t *testing.T) {
	// Case 1: HTML <caption> produces cap=1 metadata, and caption sits before a long split table across bilingual blocks.
	var htmlTbl strings.Builder
	htmlTbl.WriteString("<table><caption>Quantitative Comparison</caption><thead><tr><th colspan=\"2\">Metrics</th></tr></thead><tbody>")
	for i := 1; i <= 24; i++ {
		fmt.Fprintf(&htmlTbl, "<tr><td>Metric-%02d</td><td>%.2f</td></tr>", i, float64(i)*1.5)
	}
	htmlTbl.WriteString("</tbody></table>\n")
	norm, _ := repair.NormalizeStructure(htmlTbl.String())

	chunks := engine.Split(norm, 380)
	if len(chunks) < 3 {
		t.Fatalf("expected >= 3 chunks, got %d", len(chunks))
	}
	trans := make([]string, len(chunks))
	for i, ch := range chunks {
		c := strings.ReplaceAll(ch, "Quantitative Comparison", "表 1. 定量对比")
		c = strings.ReplaceAll(c, "Metrics", "指标")
		c = strings.ReplaceAll(c, "Metric-", "条目-")
		trans[i] = c
	}
	assembled := engine.AssembleTranslatedChunks(chunks, trans, make([]bool, len(chunks)), true)
	htmlOut, stats := BuildWithStats(assembled, Options{Title: "Cap1Test", NoCoverTitle: true})
	if strings.Contains(htmlOut, "⟦M") {
		t.Fatalf("leaked placeholder token in HTML output (cap=1 corrupted bilingual marker):\n%s", htmlOut)
	}
	if n := strings.Count(htmlOut, "<table"); n != 2 {
		t.Fatalf("expected 2 HTML tables (translated + quoted original), got %d:\n%s", n, htmlOut)
	}
	if stats.TableAudit.Incomplete || len(stats.TableAudit.AllWarnings()) > 0 {
		t.Fatalf("unexpected table audit warnings on valid cap=1 bilingual table: %+v", stats.TableAudit)
	}

	// Case 2: Same-block bilingual pair with caption paragraph right above a cap=1 table keeps lit-keep-next on caption only.
	sameBlock := "<!--lit-bilingual:start-->\n\nSummary Caption\n\n| 指标 | 值 |\n| --- | --- |\n| A | 1 |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=- cap=1 -->\n\n> Summary Caption EN\n>\n> | Metric | Val |\n> | --- | --- |\n> | A | 1 |\n>\n> <!-- lit-table: v1 h=1 r=2 c=2 m=- cap=1 -->\n\n<!--lit-bilingual:end-->\n"
	htmlSame, _ := BuildWithStats(sameBlock, Options{Title: "Cap1Same", NoCoverTitle: true})
	if strings.Contains(htmlSame, "⟦M") {
		t.Fatalf("leaked placeholder token in same-block cap=1 bilingual table:\n%s", htmlSame)
	}
	if !strings.Contains(htmlSame, `<p class="lit-keep-next">Summary Caption</p>`) {
		t.Fatalf("expected caption paragraph inside bilingual pair to receive lit-keep-next:\n%s", htmlSame)
	}
}

func TestRawTextCrossInlineNodeAndNestedOmittedSpans(t *testing.T) {
	crossMD := "*<script>secret*leak</script> visible\n\nIntro <textarea>open *nested*more</textarea> ok\n"
	htmlOut, _ := BuildWithStats(crossMD, Options{Title: "RawCross", NoCoverTitle: true})
	for _, leaked := range []string{"secret", "leak", "open", "nested", "more"} {
		if strings.Contains(htmlOut, leaked) {
			t.Fatalf("raw text across inline boundary leaked %q into HTML:\n%s", leaked, htmlOut)
		}
	}
	if !strings.Contains(htmlOut, "visible") || !strings.Contains(htmlOut, "ok") {
		t.Fatalf("surrounding visible prose dropped:\n%s", htmlOut)
	}

	nestedMD := "Intro <script>hidden <sup>$x+y$</sup></script> tail."
	doc := Parse(nestedMD, Options{Title: "NestedOmit", NoCoverTitle: true})
	omitted := doc.OmittedSpans()
	if len(omitted) < 2 {
		t.Fatalf("expected both outer/inner frozen math/supsub spans in OmittedSpans, got %d (%v)", len(omitted), omitted)
	}
}

func TestLitTableMetadataInsideCodeAndIndentedFenceBudget(t *testing.T) {
	// Indented closing fence + hdrCols != sepCols outside fence + escaped trailing pipe header widen.
	budgetInput := strings.Join([]string{
		"```md",
		"| a | b |",
		"| --- |",
		"| c |",
		"  ```",
		"",
		"ColA | ColB | ColC",
		"| --- | --- |",
		"| 1 | 2 |",
	}, "\n") + "\n"
	_, budgetAudit := precheckMarkdownTableBudget([]byte(budgetInput))
	if budgetAudit.Incomplete || len(budgetAudit.AllWarnings()) > 0 {
		t.Fatalf("indented closing fence or hdrCols!=sepCols falsely triggered budget audit: %+v", budgetAudit)
	}

	md := strings.Join([]string{
		"```md",
		"| a | b |",
		"| --- |",
		"| c |",
		"  ```",
		"",
		"> ```",
		"> example <!-- lit-table: v1 h=1 r=1 c=1 m=- --> tail",
		"> ```",
		"",
		"    indented <!-- lit-table: v1 h=1 r=1 c=1 m=- --> tail",
		"",
		`| A | B\|`,
		"| --- | --- |",
		"| 1 | 2 | 3 |",
	}, "\n")
	htmlOut, stats := BuildWithStats(md, Options{Title: "CodeFenceMeta", NoCoverTitle: true})
	if strings.Contains(htmlOut, "indented</p>") || strings.Contains(htmlOut, "<blockquote>\n<pre><code>example\n</code></pre>\n<!--") {
		t.Fatalf("lit-table comment inside code block was split outside code block:\n%s", htmlOut)
	}
	if stats.TableAudit.Incomplete {
		t.Fatalf("invalid hdrCols!=sepCols or fenced table triggered incomplete audit: %+v", stats.TableAudit)
	}
	if !strings.Contains(htmlOut, "<td>3</td>") {
		t.Fatalf("widened table lost widened 3rd column on trailing escaped pipe header:\n%s", htmlOut)
	}

	// Blockquote containing lit-keep-next inside must not chain unrelated following blocks.
	bqAndNext := "> Table 2. Quoted\n>\n> | A | B |\n> | --- | --- |\n> | 1 | 2 |\n\n" + strings.Repeat("Unrelated prose ", 20)
	small := PrintLimits{TargetBytes: 360, MaxBlockBytes: 420, MaxParts: 32}
	smallPlan, err := BuildPrintPlan(context.Background(), bqAndNext, Options{Title: "Keep"}, small)
	if err != nil {
		t.Fatalf("small BuildPrintPlan failed: %v", err)
	}
	for _, w := range smallPlan.Warnings {
		if strings.Contains(w, "图文或表注组合体超过单段上限") {
			t.Fatalf("blockquote keep-next falsely chained with unrelated block: warnings=%v", smallPlan.Warnings)
		}
	}

	// Cover H1 with leading blank lines.
	docLead := Parse("\n\n# Lead Cover Heading\n\nBody text.", Options{Title: "Fallback"})
	if !docLead.HasCoverH1() {
		t.Fatal("HasCoverH1 missed cover H1 preceded by blank lines")
	}
	htmlLead, _ := BuildWithStats("\n\n# Lead Cover Heading\n\nBody text.", Options{Title: "Fallback"})
	if !strings.Contains(htmlLead, `<h1 class="doc-title">Lead Cover Heading</h1>`) || strings.Contains(htmlLead, `<h1 id=`) {
		t.Fatalf("leading blank lines left duplicate body H1 or missing cover H1:\n%s", htmlLead)
	}
}

func TestRenderMixedIndentedHTMLTableNotRenderedAsCode(t *testing.T) {
	cases := []struct {
		name string
		md   string
		want string
	}{
		{
			name: "top_level_indented_open_unindented_close",
			md:   "    <table>\n    <tr><td>IND_CELL</td></tr>\n\n</table>\n",
			want: "<td>IND_CELL</td>",
		},
		{
			name: "blockquote_tab_open_unindented_close",
			md:   "> \t<table>\n> \t<tr><td>BQ_TAB_CELL</td></tr>\n>\n> </table>\n",
			want: "<td>BQ_TAB_CELL</td>",
		},
		{
			name: "stray_backtick_indented_code_before_table",
			md:   "    code `\n<table>\n<tr><td>TICK_CELL</td></tr>\n</table>\n\nprose `tail`\n",
			want: "<td>TICK_CELL</td>",
		},
		{
			name: "multiline_td_blank_plus_indented",
			md:   "<table>\n<tr><th>H</th></tr>\n<tr><td>ML_P1\n\n    ML_P2</td></tr>\n</table>\n",
			want: "ML_P2",
		},
		{
			name: "backtick_table_in_td",
			md:   "<table>\n<tr><th>H</th></tr>\n<tr><td>`<table>`</td></tr>\n</table>\n",
			want: "<code>&lt;table&gt;</code>",
		},
		{
			name: "List_marker_excess_indent_table",
			md:   "-     <table>\n      <tr><td>EX_CELL</td></tr>\n</table>\n",
			want: "<td>EX_CELL</td>",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			norm, st := repair.NormalizeStructure(tc.md)
			if st.Tables != 1 {
				t.Fatalf("%s: expected 1 normalized table, got %d:\n%s", tc.name, st.Tables, norm)
			}
			htmlOut, stats := BuildWithStats(norm, Options{Title: tc.name, NoCoverTitle: true})
			if !strings.Contains(htmlOut, "<table") || !strings.Contains(htmlOut, tc.want) {
				t.Fatalf("%s: rendered HTML missing table or %q:\n%s\nnorm:\n%s", tc.name, tc.want, htmlOut, norm)
			}
			if strings.Contains(htmlOut, "lit-table:") {
				t.Fatalf("%s: leaked lit-table comment into HTML:\n%s", tc.name, htmlOut)
			}
			if stats.TableAudit.Incomplete {
				t.Fatalf("%s: unexpected incomplete table audit: %+v", tc.name, stats.TableAudit)
			}
		})
	}

	// Unclosed indented HTML code example + prose mentioning </table> must remain <pre><code>.
	negMD := "Intro.\n\n    <table>\n    <tr><td>CODE_ONLY</td></tr>\n\nProse mentions </table> here.\n"
	negNorm, negSt := repair.NormalizeStructure(negMD)
	if negSt.Tables != 0 {
		t.Fatalf("unclosed indented code example: expected 0 normalized tables, got %d:\n%s", negSt.Tables, negNorm)
	}
	negHTML, _ := BuildWithStats(negNorm, Options{Title: "Neg", NoCoverTitle: true})
	if !strings.Contains(negHTML, "<pre><code>&lt;table&gt;") {
		t.Fatalf("unclosed indented code example: expected <pre><code>, got:\n%s", negHTML)
	}
}
