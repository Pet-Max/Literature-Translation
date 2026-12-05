package render

import (
	"context"
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
)

func TestPrintPlanOrdinaryQuoteDoesNotCaptureChapter(t *testing.T) {
	md := strings.Repeat("普通中文段落，内容可以独立分页。\n\n", 4800) +
		"> A normal quotation does not turn the preceding chapter into one bilingual card.\n"
	p, err := BuildPrintPlan(context.Background(), md, Options{}, DefaultPrintLimits())
	if err != nil {
		t.Fatalf("ordinary independent paragraphs were incorrectly grouped: %v", err)
	}
	if len(p.Parts) < 2 {
		t.Fatal("fixture must exercise multiple chunks")
	}
}

func TestPrintPlanExplicitPairProtectsManyBlocksAndFormulaOriginal(t *testing.T) {
	translated := "译文开始标记。\n\n" + strings.Repeat("独立中文段。\n\n", 25) +
		"![图片](image.png)\n\n图1 图片说明\n\n| 项 | 值 |\n|---|---|\n| A | 1 |\n\n$$a=1$$"
	pair := markdownmeta.BilingualPair(translated, "> $$x=2$$\n>\n> ORIGINAL_END")
	for _, newline := range []string{"\n", "\r\n"} {
		md := "# 文档\n\n前置。\n\n" + pair + "\n后置。\n"
		md = strings.ReplaceAll(md, "\n", newline)
		p, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{128, 8192, 64})
		if err != nil {
			t.Fatal(err)
		}
		found := 0
		for _, part := range p.Parts {
			if strings.Contains(part.HTML, "译文开始标记") != strings.Contains(part.HTML, "ORIGINAL_END") {
				t.Fatal("explicit pair split")
			}
			if strings.Contains(part.HTML, "译文开始标记") {
				found++
			}
			if strings.Contains(part.HTML, "⟦M") {
				t.Fatal("metadata placeholder leaked")
			}
		}
		if found != 1 || len(p.Warnings) != 0 {
			t.Fatal(found, p.Warnings)
		}
	}
}

func TestPrintPlanRejectsMalformedOrOversizeExplicitPairs(t *testing.T) {
	for _, md := range []string{
		markdownmeta.BilingualStart + "\n\n中文",
		markdownmeta.BilingualEnd + "\n",
		markdownmeta.BilingualPair(markdownmeta.BilingualPair("中文", "> original"), "> original"),
		markdownmeta.BilingualPair(strings.Repeat("中文段。\n\n", 100), "> original"),
	} {
		if _, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{64, 256, 64}); err == nil {
			t.Fatal("unsafe explicit pair accepted")
		}
	}
}

func TestBilingualMetadataDoesNotGrantRawHTMLOrChangeCode(t *testing.T) {
	md := markdownmeta.BilingualPair("# 中文标题\n\n内容。", "> OK.") +
		"\n\n```text\n" + markdownmeta.BilingualStart + "\n" + markdownmeta.BilingualEnd + "\n```\n\n<script>BAD_SCRIPT</script>"
	html, stats := BuildWithStats(md, Options{})
	if !strings.Contains(html, "doc-title\">中文标题") || stats.RawHTMLOmitted == 0 {
		t.Fatal("title or raw HTML filtering changed")
	}
	if strings.Contains(html, "<script>BAD_SCRIPT") || !strings.Contains(html, "&lt;!--lit-bilingual:start--&gt;") {
		t.Fatal("metadata affected raw HTML policy or code fence")
	}
	if _, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{128, 4096, 64}); err != nil {
		t.Fatal(err)
	}
}

func TestPrintPlanMixedNewlinesAndProtectedBlocks(t *testing.T) {
	for _, blank := range []string{"\r\n\r\n", "\r\n\n", "\n\r\n"} {
		md := strings.Repeat("paragraph of readable prose"+blank, 100) +
			"```text\r\ninside code" + blank + "still inside\r\n```" + blank +
			"$$\\begin{matrix}a&b\\\\c&d\\end{matrix}$$" + blank +
			"| a | b |\r\n|---|---|\r\n| 1 | 2 |" + blank + strings.Repeat("another paragraph"+blank, 100)
		p, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{1500, 4096, 64})
		if err != nil {
			t.Fatal(err)
		}
		var joined strings.Builder
		for _, part := range p.Parts {
			const opening = "<article class=\"content\">\n"
			body := part.HTML[strings.Index(part.HTML, opening)+len(opening) : strings.LastIndex(part.HTML, "\n</article>")]
			if strings.Count(body, "<pre>") != strings.Count(body, "</pre>") || strings.Count(body, "<table>") != strings.Count(body, "</table>") {
				t.Fatal("protected HTML block split")
			}
			joined.WriteString(body)
		}
		full := Build(md, Options{})
		const opening = "<article class=\"content\">\n"
		if joined.String() != full[strings.Index(full, opening)+len(opening):strings.LastIndex(full, "\n</article>")] {
			t.Fatal("body order or bytes changed")
		}
	}
}

func TestPrintPlanExactBlockLimits(t *testing.T) {
	for _, size := range []int{128 << 10, 256 << 10} {
		md := strings.Repeat("x", size-8)
		p, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{size, size + 128, 64})
		if err != nil {
			t.Fatal(err)
		}
		exact := p.Parts[0].BodyBytes
		if _, err = BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{exact, exact, 64}); err != nil {
			t.Fatal(err)
		}
		if _, err = BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{exact - 1, exact - 1, 64}); err == nil {
			t.Fatal("oversize atom accepted")
		}
	}
}

func TestPrintPlanKeepsShortOriginalWithTranslation(t *testing.T) {
	md := strings.Repeat("前置内容。\n\n", 18) + "译文短句标记。\n\n> OK.\n\n" + strings.Repeat("后续内容。\n\n", 8)
	p, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{125, 512, 64})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range p.Parts {
		if strings.Contains(part.HTML, "译文短句标记") != strings.Contains(part.HTML, ">OK.</p>") {
			t.Fatal("short bilingual original split from translation")
		}
	}
}
