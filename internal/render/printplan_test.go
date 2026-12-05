package render

import (
	"context"
	"strings"
	"testing"
)

func TestPrintPlanPreservesWholeDocumentMeaning(t *testing.T) {
	md := "# Title\n\n" + strings.Repeat("段落 $x_i^2$。\n\n", 30) + "## Repeat\n\n![图片][pic]\n\n图 1 图片说明\n\n> English $a+b$.\n\n中文 $a+b$。\n\n```text\n$not_math$\n\n```\n\n| a | b |\n|---|---|\n| 1 | 2 |\n\n## Repeat\n\n$$\\begin{matrix}a&b\\\\c&d\\end{matrix}$$\n\n[pic]: images/test.png\n"
	opt := Options{TOC: true}
	md = strings.Replace(md, "> English $a+b$.\n\n中文 $a+b$。", "中文 $a+b$。\n\n> The English original equation $a+b$.", 1)
	limits := PrintLimits{512, 4096, 64}
	p, err := BuildPrintPlan(context.Background(), md, opt, limits)
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Parts) < 2 {
		t.Fatal("expected multiple parts")
	}
	full := Build(md, opt)
	var joined strings.Builder
	for i, part := range p.Parts {
		start := strings.Index(part.HTML, "<article class=\"content\">\n") + len("<article class=\"content\">\n")
		end := strings.LastIndex(part.HTML, "\n</article>")
		body := part.HTML[start:end]
		joined.WriteString(body)
		if i > 0 && (strings.Contains(part.HTML, "doc-title\">") || strings.Contains(part.HTML, "<nav class=\"toc\">")) {
			t.Fatal("repeated title or TOC")
		}
		if strings.Contains(body, "<blockquote>") && !strings.Contains(body, "中文") {
			t.Fatal("split bilingual pair")
		}
		if strings.Contains(body, "<img ") && !strings.Contains(body, "图片说明") {
			t.Fatal("split picture and caption")
		}
	}
	start := strings.Index(full, "<article class=\"content\">\n") + len("<article class=\"content\">\n")
	end := strings.LastIndex(full, "\n</article>")
	if joined.String() != full[start:end] {
		t.Fatal("body changed")
	}
	if !strings.Contains(joined.String(), `src="images/test.png"`) {
		t.Fatal("lost global image reference")
	}
}
func TestPrintPlanFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		md  string
		lim PrintLimits
	}{{strings.Repeat("大", 1000), PrintLimits{32, 64, 64}}, {strings.Repeat("abc\n\n", 100), PrintLimits{32, 64, 2}}} {
		if _, err := BuildPrintPlan(context.Background(), tc.md, Options{}, tc.lim); err == nil {
			t.Fatal("expected bounded rejection")
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := BuildPrintPlan(ctx, "test", Options{}, DefaultPrintLimits()); err == nil {
		t.Fatal("ignored cancellation")
	}
}

func TestPrintPlanKeepsTranslatedMultiBlockPair(t *testing.T) {
	// The real translator emits several translated blocks, then one English
	// quote. Merely keeping a quote with its next paragraph would be wrong.
	md := "# 文献\n\n"
	for i := 0; i < 6; i++ {
		id := string(rune('A' + i))
		md += "译文开始" + id + "：" + strings.Repeat("中文内容。", 12) + "\n\n"
		md += "$$x_" + id + "=\\frac{1}{2}$$\n\n| 项目 | 值 |\n|---|---|\n| 表格 | 123 |\n\n"
		md += "> The English original for pair " + id + " contains enough English words. ENDPAIR" + id + "\n\n"
	}
	p, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{400, 2048, 64})
	if err != nil {
		t.Fatal(err)
	}
	if len(p.Parts) < 2 {
		t.Fatal("fixture did not exercise a chunk boundary")
	}
	for i := 0; i < 6; i++ {
		id := string(rune('A' + i))
		found := 0
		for _, part := range p.Parts {
			start := strings.Contains(part.HTML, "译文开始"+id)
			end := strings.Contains(part.HTML, "ENDPAIR"+id)
			if start != end {
				t.Fatalf("translated multi-block pair %s was split", id)
			}
			if start {
				found++
			}
		}
		if found != 1 {
			t.Fatalf("pair %s occurs %d times", id, found)
		}
	}
}

func TestPrintPlanKeepsImageAndCaptionAtBoundary(t *testing.T) {
	md := strings.Repeat("前置段落。\n\n", 8) + "![IMAGEBOUNDARY](local.png)\n\n图9 CAPTIONBOUNDARY\n\n" + strings.Repeat("后续内容。\n\n", 8)
	p, err := BuildPrintPlan(context.Background(), md, Options{}, PrintLimits{170, 1024, 64})
	if err != nil {
		t.Fatal(err)
	}
	for _, part := range p.Parts {
		if strings.Contains(part.HTML, "IMAGEBOUNDARY") != strings.Contains(part.HTML, "CAPTIONBOUNDARY") {
			t.Fatal("picture and caption were split at a chunk boundary")
		}
	}
}
