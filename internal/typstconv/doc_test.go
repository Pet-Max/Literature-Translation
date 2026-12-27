package typstconv

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

func testFontStackForBold() *FontStack {
	return &FontStack{
		Faces: []FontFace{
			{
				Family:       "Times New Roman",
				HasBold:      true,
				BoldVerified: true,
				Reason:       "test latin bold",
				Covers: func(r rune) bool {
					return r >= 0x20 && r <= 0x7E
				},
			},
			{
				Family:       "SimSun",
				HasBold:      false,
				BoldVerified: true,
				Reason:       "test cjk regular-only",
				Covers: func(r rune) bool {
					return (r >= 0x4E00 && r <= 0x9FFF) || (r >= 0x3000 && r <= 0x303F) || (r >= 0xFF00 && r <= 0xFFEF)
				},
			},
		},
	}
}

func TestBoldContinuousRunsAndInlinePreservation(t *testing.T) {
	md := "**Hello 中文加粗 World** 以及 **嵌套** 和 **含 `code`、$x^2$ 与 [链接](https://example.com) 的** 以及 **含生僻字𠀀端**。"
	res, err := Convert(md, DocOptions{
		Render:     render.Options{Title: "BoldTest", NoCoverTitle: true},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}

	// 连续中文字素应合并为一个 #bstroke[…]，不得逐字发射。
	if !strings.Contains(res.Typst, "#strong[Hello ]#bstroke[中文加粗 ]#strong[World]") {
		t.Fatalf("expected merged bold runs, got:\n%s", res.Typst)
	}
	if strings.Contains(res.Typst, "#bstroke[中]#bstroke[文]") {
		t.Fatalf("must not emit per-rune bstroke:\n%s", res.Typst)
	}
	// 行内节点必须保持结构完整，不能拆碎。
	if !strings.Contains(res.Typst, `#bstroke[含 ]#raw("code")#bstroke[、]$x^(2)$#bstroke[ 与 ]#link("https://example.com")[#bstroke[链接]]#bstroke[ 的]`) {
		t.Fatalf("expected inline nodes preserved inside bold, got:\n%s", res.Typst)
	}
	// 未覆盖字符不描边且计入 BoldUncoveredChars。
	if !strings.Contains(res.Typst, "#bstroke[含生僻字]#strong[𠀀]#bstroke[端]") {
		t.Fatalf("expected uncovered glyph unstroked inside strong, got:\n%s", res.Typst)
	}
	if res.Stats.BoldUncoveredChars != 1 {
		t.Fatalf("BoldUncoveredChars = %d, want 1", res.Stats.BoldUncoveredChars)
	}
	if res.Stats.MissingGlyphCount != 1 || len(res.Stats.MissingGlyphSamples) != 1 || res.Stats.MissingGlyphSamples[0] != "𠀀" {
		t.Fatalf("unexpected MissingGlyph stats: count=%d samples=%v", res.Stats.MissingGlyphCount, res.Stats.MissingGlyphSamples)
	}
	for _, code := range []string{"LIT-DISP-OVERFLOW", "LIT-CODE-OVERFLOW", "LIT-IMG-OVERFLOW", "LIT-TBL-OVERFLOW"} {
		span := res.HelperLines[code]
		if span[0] <= 0 || span[1] < span[0] {
			t.Fatalf("missing HelperLines entry for %s: %+v", code, res.HelperLines)
		}
	}

	// 嵌套加粗不重复叠描边。
	nestedRes, err := Convert("**外层** **a**", DocOptions{
		Render:    render.Options{Title: "Nested", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil || strings.Contains(nestedRes.Typst, "#bstroke[#bstroke[") {
		t.Fatalf("nested bold should not double-stroke: err=%v typst=\n%s", err, nestedRes.Typst)
	}
}

func TestBoldGraphemeClusterAndSFNTAnalysis(t *testing.T) {
	// 组合重音字母 e + U+0301 作为单个字素处理，不拆散。
	stack := &FontStack{
		Faces: []FontFace{
			{
				Family:       "SimSun",
				HasBold:      false,
				BoldVerified: true,
				Covers:       func(r rune) bool { return r == 'e' || r == '中' },
			},
		},
	}
	runs := splitBoldRuns("e\u0301中", stack)
	if len(runs) != 1 || runs[0].kind != boldRunStroke || runs[0].text != "e\u0301中" {
		t.Fatalf("expected single merged grapheme run, got %+v", runs)
	}

	// 构造最小 SFNT fvar 表验证可变轴 wght 范围判定、族身份匹配与引擎核验证据：
	varNarrow := buildMinimalVariableSFNT(400, 100, 500)
	faceNarrow, err := InspectFontBytes("Var", varNarrow)
	if err != nil {
		t.Fatalf("InspectFontBytes narrow: %v", err)
	}
	if !faceNarrow.IdentityMatched || !faceNarrow.BoldVerified || faceNarrow.HasBold {
		t.Fatalf("narrow variable font should match identity and NOT claim bold: %+v", faceNarrow)
	}

	// 目标字体族不匹配时不得标记为已核验，必须返回 IdentityMatched=false, BoldVerified=false。
	faceMismatch, err := InspectFontBytes("WrongFamily", varNarrow)
	if err != nil {
		t.Fatalf("InspectFontBytes mismatch err: %v", err)
	}
	if faceMismatch.IdentityMatched || faceMismatch.BoldVerified || faceMismatch.HasBold {
		t.Fatalf("mismatched family must NOT be verified: %+v", faceMismatch)
	}

	varWide := buildMinimalVariableSFNT(400, 100, 900)
	faceWide, err := InspectFontBytes("Var", varWide)
	if err != nil {
		t.Fatalf("InspectFontBytes wide: %v", err)
	}
	if !faceWide.IdentityMatched || !faceWide.BoldVerified || !faceWide.HasBold || faceWide.EngineVerified {
		t.Fatalf("wide variable font SFNT inspection unexpected: %+v", faceWide)
	}
	// 未获引擎实际使用证据前，可变字体真粗体不得直接判为 boldRunTrue。
	runsUnverified := splitBoldRuns("a", &FontStack{Faces: []FontFace{faceWide}})
	if len(runsUnverified) != 1 || runsUnverified[0].kind != boldRunUncovered {
		t.Fatalf("unverified variable font bold should yield uncovered, got %+v", runsUnverified)
	}
	faceWideEngineYes := faceWide
	faceWideEngineYes.ApplyEngineEvidence(true, "typst fonts --variants: Normal Variable Weight 100-900")
	runsVerifiedYes := splitBoldRuns("a", &FontStack{Faces: []FontFace{faceWideEngineYes}})
	if len(runsVerifiedYes) != 1 || runsVerifiedYes[0].kind != boldRunTrue {
		t.Fatalf("engine-verified variable font should yield true bold, got %+v", runsVerifiedYes)
	}
	faceWideEngineNo := faceWide
	faceWideEngineNo.ApplyEngineEvidence(false, "typst fonts --variants: 仅 Normal Weight 400")
	runsVerifiedNo := splitBoldRuns("a", &FontStack{Faces: []FontFace{faceWideEngineNo}})
	if len(runsVerifiedNo) != 1 || runsVerifiedNo[0].kind != boldRunStroke {
		t.Fatalf("engine-rejected variable bold should fall back to stroke, got %+v", runsVerifiedNo)
	}

	// 常规体与粗体覆盖分开判定——常规体覆盖但粗体缺字时，正文缺字检查仍覆盖、加粗回退描边。
	splitFace := FontFace{
		Family:          "SplitFace",
		IdentityMatched: true,
		HasBold:         true,
		BoldVerified:    true,
		CoversRegular:   func(r rune) bool { return r == 'A' || r == '甲' },
		CoversBold:      func(r rune) bool { return r == 'A' },
	}
	splitStack := &FontStack{Faces: []FontFace{splitFace}}
	if !splitStack.CoversRune('甲') {
		t.Fatal("regular body coverage check must consult CoversRegular, not CoversBold")
	}
	splitRuns := splitBoldRuns("A甲", splitStack)
	if len(splitRuns) != 2 || splitRuns[0].kind != boldRunTrue || splitRuns[1].kind != boldRunStroke {
		t.Fatalf("expected A=true bold and 甲=stroke fallback, got %+v", splitRuns)
	}
}

func TestMarkdownTextUnescapeEntitiesAndOrderedListStart(t *testing.T) {
	md := "# A &amp; B \\*Title\\* &#x2605;\n\n" +
		"正文：A &amp; B，\\*literal\\*，价格 \\$100，保留实体 \\&amp;，版权 &#169;，[链接 &amp; 标点 \\*x\\*](https://example.com)，行内代码 `A &amp; B \\*raw\\*`。\n\n" +
		"3. 第三项起点\n4. 第四项续接\n"

	res, err := Convert(md, DocOptions{
		Render:     render.Options{Title: "Entities"},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if !strings.Contains(res.Typst, `title: "A & B *Title* ★"`) {
		t.Fatalf("cover plain metadata did not decode entities/escapes:\n%s", res.Typst[:minInt(len(res.Typst), 600)])
	}
	if !strings.Contains(res.Typst, `#enum(`) || !strings.Contains(res.Typst, `start: 3,`) {
		t.Fatalf("ordered list start=3 not preserved:\n%s", res.Typst)
	}
	if !strings.Contains(res.Typst, `#raw("A &amp; B \\*raw\\*")`) {
		t.Fatalf("code span should preserve raw source without decoding:\n%s", res.Typst)
	}
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		outPDF := filepath.Join(t.TempDir(), "entities_enum.pdf")
		compileTypstMustPass(t, typstBin, res.Typst, outPDF)
		txt, err := pdftext.ExtractText(outPDF)
		if err != nil {
			t.Fatalf("ExtractText: %v", err)
		}
		flat := strings.ReplaceAll(txt, "\n", "")
		for _, want := range []string{"A & B", "*literal*", "$100", "&amp;", "©", "★", "A &amp; B \\*raw\\*", "3.", "第三项起点", "4.", "第四项续接"} {
			if !strings.Contains(flat, want) {
				t.Fatalf("PDF text missing %q:\n%s", want, txt)
			}
		}
	}
}

func TestConvertErrorIncludesFormulaOffset(t *testing.T) {
	_, err := Convert("公式 $\\def\\foo{x}\\foo$。", DocOptions{FontPreset: "songti", FontStack: testFontStackForBold()})
	if err == nil {
		t.Fatal("expected unsupported error")
	}
	if !strings.Contains(err.Error(), "位置偏移 0") {
		t.Fatalf("expected ConvertError to include Pos offset 0, got %q", err.Error())
	}
}

func TestCoverTitleSafetyBilingualMarkersAndBookmarks(t *testing.T) {
	md := "# **重点** $x^2$ [官网](https://example.com) [坏](javascript:alert(1)) <script>bad</script>\n\n" +
		markdownmeta.BilingualPair("中文译文段落。", "> ## Original English Heading\n>\n> English source paragraph.")

	res, err := Convert(md, DocOptions{
		Render: render.Options{
			Title: "fallback.md",
			TOC:   true,
			EnBg:  "cool",
			ZhBg:  "cream",
		},
		FontPreset: "songti",
		FontStack:  testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if strings.Contains(res.Typst, "⟦M") {
		t.Fatalf("sentinel leaked into typst output:\n%s", res.Typst)
	}
	if res.Stats.MarkersSkipped != 2 {
		t.Fatalf("MarkersSkipped = %d, want 2", res.Stats.MarkersSkipped)
	}
	if res.Stats.RawHTMLOmitted < 1 {
		t.Fatalf("expected RawHTMLOmitted >= 1, got %d", res.Stats.RawHTMLOmitted)
	}
	if strings.Contains(res.Typst, "<script>") || strings.Contains(res.Typst, "javascript:") {
		t.Fatalf("unsafe HTML or link leaked:\n%s", res.Typst)
	}
	// metadata title 应为纯文本：<script> 与 </script> 两个裸 HTML 标签被安全丢弃，标签之间的脚本文本
	// 也随脚本正文一起省略（共用前端在解析后删除行内脚本/样式的正文），所以标题里不再有 "bad"。
	// 页面封面应保留加粗描边、公式与安全链接。
	if !strings.Contains(res.Typst, `#set document(title: "重点 x^2 官网 坏")`) || strings.Contains(res.Typst, `title: "重点 x^2 官网 坏 bad"`) {
		t.Fatalf("unexpected document metadata title in:\n%s", res.Typst[:minInt(len(res.Typst), 600)])
	}
	if !strings.Contains(res.Typst, `#bstroke[重点]`) || !strings.Contains(res.Typst, `$x^(2)$`) {
		t.Fatalf("cover title inline nodes missing:\n%s", res.Typst)
	}
	// enquote 必须抑制标题进入目录和 PDF 书签。
	if !strings.Contains(res.Typst, "#show heading: set heading(outlined: false, bookmarked: false)") {
		t.Fatalf("enquote missing bookmark/outline suppression")
	}

	// 无一级标题时：文件名兜底标题不应被当成 Markdown 解析。
	noH1, err := Convert("正文内容。", DocOptions{
		Render:    render.Options{Title: "example_file*name"},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert fallback title: %v", err)
	}
	if !strings.Contains(noH1.Typst, `example\_file\*name`) {
		t.Fatalf("fallback filename should be escaped as plain text:\n%s", noH1.Typst)
	}

	// 如环境有 typst.exe，编译核对无告警且书签不含英文引文标题。
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		outPDF := filepath.Join(t.TempDir(), "cover_bilingual.pdf")
		compileTypstMustPass(t, typstBin, res.Typst, outPDF)
		txt, err := pdftext.ExtractText(outPDF)
		if err != nil {
			t.Fatalf("ExtractText: %v", err)
		}
		if !strings.Contains(txt, "重点") || !strings.Contains(txt, "中文译文段落") {
			t.Fatalf("missing expected text in compiled PDF: %q", txt)
		}
	}
}

func TestTypstMarkupEscapingAndInjection(t *testing.T) {
	payload := "#import \"evil.typ\": *\n" +
		"#include \"secret.typ\"\n" +
		"@preview/malicious:0.1.0\n" +
		"#panic(\"should not execute\")\n" +
		"= Fake Heading\n" +
		"- Fake List\n" +
		"+ Fake Ordered\n" +
		"1. Numbered Line\n" +
		"/ Term: Description\n" +
		"/* block comment */ // line comment\n" +
		"Literal $x$ and *star* and _under_ and ~tilde~ and <label>\n\n" +
		"```go\n" +
		"// fenced with backticks inside:\n" +
		"const s = \"```#panic()```\"\n" +
		"```\n"

	res, err := Convert(payload, DocOptions{
		Render:    render.Options{Title: "Inj#1", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert injection payload: %v", err)
	}
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		outPDF := filepath.Join(t.TempDir(), "inj.pdf")
		compileTypstMustPass(t, typstBin, res.Typst, outPDF)
		txt, err := pdftext.ExtractText(outPDF)
		if err != nil {
			t.Fatalf("ExtractText: %v", err)
		}
		norm := strings.Join(strings.Fields(txt), " ")
		for _, mustSee := range []string{"#import", "#include", "@preview", "#panic", "Fake Heading", "Numbered Line", "Term:"} {
			if !strings.Contains(norm, mustSee) {
				t.Fatalf("literal text %q missing in PDF output: %q", mustSee, txt)
			}
		}
	}
}

func TestDocAdaptiveAndControlledAssertions(t *testing.T) {
	// 1. 确认内嵌 KaTeX 会拒绝的公式（FormulaRed）走红字源码且整份可编译；FormulaUnsupported 整份失败。
	redDoc, err := Convert("测试红字公式 $\\equivq$ 正常继续。", DocOptions{
		Render:    render.Options{Title: "RedTest", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("FormulaRed should not fail doc: %v", err)
	}
	if !redDoc.Stats.FormulaErrorsKnown || redDoc.Stats.FormulaErrors != 1 {
		t.Fatalf("FormulaErrors = %d (known=%v), want 1", redDoc.Stats.FormulaErrors, redDoc.Stats.FormulaErrorsKnown)
	}

	if _, err := Convert("宏命令 $\\def\\foo{x}\\foo$。", DocOptions{
		Render:    render.Options{Title: "Unsup", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	}); err == nil {
		t.Fatalf("FormulaUnsupported should fail doc")
	}

	// 2. 自带编号环境 + 网络图片跳过 + 行内 HTML 里的公式占位符计数一致性。
	multiDoc, err := Convert("![net](https://example.com/a.png)\n\n<div>$a+b$</div>\n\n$$\n\\begin{align}\na &= b \\\\\nc &= d \\tag{*} \n\\end{align}\n$$\n\n$$\n\\begin{gather}\np + q \\\\\nr + s\n\\end{gather}\n$$\n", DocOptions{
		Render:    render.Options{Title: "EnvTest", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("multiDoc Convert failed: %v", err)
	}
	if multiDoc.Stats.NetworkImagesSkipped != 1 || multiDoc.Stats.AutoNumberedFormulas != 3 || multiDoc.Stats.TaggedFormulas != 1 {
		t.Fatalf("unexpected stats: %+v", multiDoc.Stats)
	}

	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" {
		return
	}
	if requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		compileTypstMustPass(t, typstBin, redDoc.Typst, filepath.Join(t.TempDir(), "red.pdf"))
		multiPDF := filepath.Join(t.TempDir(), "multi.pdf")
		compileTypstMustPass(t, typstBin, multiDoc.Typst, multiPDF)
		multiTxt, err := pdftext.ExtractText(multiPDF)
		if err != nil {
			t.Fatalf("ExtractText multiPDF: %v", err)
		}
		if !strings.Contains(multiTxt, "(*)") || !strings.Contains(multiTxt, "(1)") || !strings.Contains(multiTxt, "(2)") || !strings.Contains(multiTxt, "(3)") {
			t.Fatalf("expected aligned/gathered numbering tags (*), (1), (2), (3) in PDF, got: %q", multiTxt)
		}

		// 2b. 缩放到 55% 以下但 >= 4.5pt 的超宽公式可正常编译并通过 metadata 检出。
		smallFormula := "$$\n" + strings.Repeat("x + ", 55) + "y\n$$\n"
		smallRes, err := Convert(smallFormula, DocOptions{
			Render:    render.Options{Title: "SmallFormula", NoCoverTitle: true},
			FontStack: testFontStackForBold(),
		})
		if err != nil {
			t.Fatalf("small formula Convert: %v", err)
		}
		compileTypstMustPass(t, typstBin, smallRes.Typst, filepath.Join(t.TempDir(), "small.pdf"))
		evalCmd := exec.Command(typstBin, "eval", "query(<lit-small-formula>).len()", "--in", "-")
		evalCmd.Stdin = strings.NewReader(smallRes.Typst)
		evalOut, evalErr := evalCmd.Output()
		if evalErr != nil || strings.TrimSpace(string(evalOut)) != "1" {
			t.Fatalf("expected small formula metadata count=1, err=%v out=%q", evalErr, string(evalOut))
		}
	}

	// 3. 受控断言：极宽行间公式触发 LIT-DISP-OVERFLOW；极长代码行触发 LIT-CODE-OVERFLOW。
	wideFormula := "$$\n" + strings.Repeat("x + ", 140) + "y\n$$\n"
	wideRes, err := Convert(wideFormula, DocOptions{
		Render:    render.Options{Title: "WideFormula", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("wide formula Convert: %v", err)
	}
	assertTypstPanicAtHelper(t, typstBin, wideRes.Typst, "LIT-DISP-OVERFLOW", "#let fitdisp(")

	wideCode := "```text\n" + strings.Repeat("A", 300) + "\n```\n"
	codeRes, err := Convert(wideCode, DocOptions{
		Render:    render.Options{Title: "WideCode", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("wide code Convert: %v", err)
	}
	assertTypstPanicAtHelper(t, typstBin, codeRes.Typst, "LIT-CODE-OVERFLOW", "#let fitcode(")
}

func TestConvertCorpusFromEnv(t *testing.T) {
	strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
	corpusList := os.Getenv("TYPSTCONV_CORPUS_FILES")
	if corpusList == "" {
		if strict {
			t.Fatal("TYPSTCONV_CORPUS_FILES required in strict acceptance mode")
		}
		t.Skip("TYPSTCONV_CORPUS_FILES not set")
	}
	rawPaths, err := os.ReadFile(corpusList)
	if err != nil {
		t.Fatalf("read corpus list: %v", err)
	}
	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" && strict {
		t.Fatal("TYPST_BIN required in strict acceptance mode")
	}
	stack := DefaultFontStack("songti", "", "")

	lines := strings.Split(strings.TrimSpace(string(rawPaths)), "\n")
	converted, compiled := 0, 0
	for _, p := range lines {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		md, _ := repair.NormalizeStructure(string(data))
		baseDir := filepath.Dir(p)
		tmpRoot := t.TempDir()
		res, err := Convert(md, DocOptions{
			Render:     render.Options{Title: strings.TrimSuffix(filepath.Base(p), filepath.Ext(p)), TOC: true},
			FontPreset: "songti",
			FontStack:  stack,
			ResolveImage: func(src string) (ImageResolved, error) {
				lower := strings.ToLower(strings.TrimSpace(src))
				if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "//") {
					return ImageResolved{SkipNetwork: true}, nil
				}
				if strings.HasPrefix(lower, "data:") {
					if strict {
						return ImageResolved{}, fmt.Errorf("unexpected data URI in strict corpus check: %s", filepath.Base(p))
					}
					return ImageResolved{SkipNetwork: true, Warning: "data URI skipped in non-strict corpus check"}, nil
				}
				relURL := strings.TrimPrefix(render.RelativeImageURL(src), "./")
				if unesc, uerr := url.PathUnescape(relURL); uerr == nil {
					relURL = unesc
				}
				rel := filepath.FromSlash(relURL)
				abs := filepath.Join(baseDir, rel)
				if _, err := os.Stat(abs); err != nil {
					if strict {
						return ImageResolved{}, fmt.Errorf("missing local image %q (%s) in strict corpus check: %w", src, abs, err)
					}
					return ImageResolved{SkipNetwork: true, Warning: "missing image: " + src}, nil
				}
				dst := filepath.Join(tmpRoot, filepath.Base(abs))
				imgData, err := os.ReadFile(abs)
				if err != nil {
					return ImageResolved{}, err
				}
				if err := os.WriteFile(dst, imgData, 0o600); err != nil {
					return ImageResolved{}, err
				}
				return ImageResolved{TypstPath: filepath.Base(abs)}, nil
			},
		})
		if err != nil {
			t.Fatalf("Convert %s failed: %v", p, err)
		}
		converted++
		if typstBin != "" {
			typPath := filepath.Join(tmpRoot, "doc.typ")
			pdfPath := filepath.Join(tmpRoot, "doc.pdf")
			if err := os.WriteFile(typPath, []byte(res.Typst), 0o600); err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(typstBin, "compile", "--root", tmpRoot, "--diagnostic-format", "short", typPath, pdfPath)
			var stderr bytes.Buffer
			cmd.Stderr = &stderr
			if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
				// 仅当全部诊断行严格符合生产短格式、路径与行号精确命中受控辅助函数内的 panic("LIT-*") 时放行。
				s := stderr.String()
				if err != nil && isStrictControlledAssertion(s, typPath, res.Typst) {
					t.Logf("corpus %s hit verified controlled assertion: %s", filepath.Base(p), strings.TrimSpace(s))
				} else {
					t.Fatalf("typst compile %s failed (%v): %s", p, err, s)
				}
			} else {
				compiled++
			}
		}
	}
	t.Logf("Corpus docs converted=%d compiled_clean=%d", converted, compiled)
}

var testShortDiagRe = regexp.MustCompile(`^(.*):(\d+):(\d+):\s+(error|warning):\s+(.*)$`)

var knownControlledHelpers = map[string]string{
	"LIT-DISP-OVERFLOW": "#let fitdisp(",
	"LIT-TBL-OVERFLOW":  "#let fittbl(",
	"LIT-CODE-OVERFLOW": "#let fitcode(",
	"LIT-IMG-OVERFLOW":  "#let fitimg(",
}

// isStrictControlledAssertion 按与生产 export 分类器一致的六项约束核对受控溢出断言：
// 非空行全部匹配 short 格式、全部为 error、文件路径规范化后精确一致、且唯一 panic 行号落在对应辅助函数定义内。
func isStrictControlledAssertion(stderrText, typPath, src string) bool {
	wantPath := normalizeTestDiagPath(typPath)
	srcLines := strings.Split(src, "\n")
	matchedPanic := 0
	for _, raw := range strings.Split(stderrText, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		m := testShortDiagRe.FindStringSubmatch(line)
		if m == nil || m[4] != "error" {
			return false
		}
		if normalizeTestDiagPath(m[1]) != wantPath {
			return false
		}
		lineNo, err := strconv.Atoi(m[2])
		if err != nil || lineNo < 1 || lineNo > len(srcLines) {
			return false
		}
		msg := strings.TrimSpace(m[5])
		code, ok := strings.CutPrefix(msg, "panicked with: ")
		if !ok {
			return false
		}
		code = strings.Trim(strings.TrimSpace(code), `"`)
		helperSig, known := knownControlledHelpers[code]
		if !known {
			return false
		}
		if !isPanicLineInHelper(srcLines, lineNo, code, helperSig) {
			return false
		}
		matchedPanic++
	}
	return matchedPanic == 1
}

func normalizeTestDiagPath(p string) string {
	p = strings.TrimPrefix(strings.TrimSpace(p), `\\?\`)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if realP, err := filepath.EvalSymlinks(p); err == nil {
		p = realP
	}
	return strings.ToLower(filepath.Clean(p))
}

func isPanicLineInHelper(lines []string, lineNo int, code, helperSig string) bool {
	if !strings.Contains(lines[lineNo-1], `panic("`+code+`")`) {
		return false
	}
	for i := lineNo - 1; i >= 0 && lineNo-1-i <= 40; i-- {
		if strings.HasPrefix(lines[i], helperSig) {
			return true
		}
	}
	return false
}

var (
	typstFontCacheMu sync.Mutex
	typstFontCache   = map[string]map[string]bool{}
)

func typstHasFontFamily(t *testing.T, typstBin, family string) bool {
	t.Helper()
	typstFontCacheMu.Lock()
	fams, ok := typstFontCache[typstBin]
	typstFontCacheMu.Unlock()
	if !ok {
		out, err := exec.Command(typstBin, "fonts").Output()
		if err != nil {
			t.Fatalf("typst fonts failed: %v", err)
		}
		fams = make(map[string]bool)
		for _, line := range strings.Split(string(out), "\n") {
			if name := strings.ToLower(strings.TrimSpace(line)); name != "" {
				fams[name] = true
			}
		}
		typstFontCacheMu.Lock()
		typstFontCache[typstBin] = fams
		typstFontCacheMu.Unlock()
	}
	return fams[strings.ToLower(strings.TrimSpace(family))]
}

func requireTypstFontsOrSkip(t *testing.T, typstBin string, families ...string) bool {
	t.Helper()
	strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
	for _, fam := range families {
		if !typstHasFontFamily(t, typstBin, fam) {
			if strict {
				t.Fatalf("missing required Typst system font %q in strict acceptance mode", fam)
			}
			t.Logf("skipping font-dependent Typst compile assertion: system lacks %q", fam)
			return false
		}
	}
	return true
}

func compileTypstMustPass(t *testing.T, typstBin, src, outPDF string) {
	t.Helper()
	cmd := exec.Command(typstBin, "compile", "--diagnostic-format", "short", "-", outPDF)
	cmd.Stdin = strings.NewReader(src)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
		t.Fatalf("typst compile failed (%v): %s", err, stderr.String())
	}
}

func assertTypstPanicAtHelper(t *testing.T, typstBin, src, code, helperSig string) {
	t.Helper()
	outPDF := filepath.Join(t.TempDir(), "panic.pdf")
	cmd := exec.Command(typstBin, "compile", "--diagnostic-format", "short", "-", outPDF)
	cmd.Stdin = strings.NewReader(src)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		t.Fatalf("expected typst compile failure with %s", code)
	}
	msg := stderr.String()
	if !strings.Contains(msg, "panicked with: "+code) {
		t.Fatalf("expected panic code %s, got: %s", code, msg)
	}
	// 验证诊断行号落在受控辅助函数定义块内。
	lines := strings.Split(src, "\n")
	startLine := -1
	for i, ln := range lines {
		if strings.HasPrefix(ln, helperSig) {
			startLine = i + 1
			break
		}
	}
	if startLine <= 0 {
		t.Fatalf("helper signature %q not found", helperSig)
	}
	baseCode := code
	if cut := strings.IndexByte(code, ':'); cut > 0 {
		baseCode = code[:cut]
	}
	foundPanicLine := false
	for i := startLine - 1; i < len(lines) && i < startLine+30; i++ {
		if strings.Contains(lines[i], `panic("`+code+`")`) || strings.Contains(lines[i], `panic("`+baseCode+`:`) {
			lineTag := ":" + strconv.Itoa(i+1) + ":"
			if strings.Contains(msg, lineTag) {
				foundPanicLine = true
			}
			break
		}
	}
	if !foundPanicLine {
		t.Fatalf("panic diagnostic line mismatch, msg=%q", msg)
	}
}

// buildMinimalVariableSFNT 构造包含 head、OS/2、fvar(wght)、cmap 与 name 的最小有效 TTF 字节流，
// 供单测在不依赖本地特定可变字体的情况下验证可变轴字重判定。
func buildMinimalVariableSFNT(weight int, wghtMin, wghtMax int32) []byte {
	// 最小可用表：cmap(format 4 覆盖 'a'), head, hhea, maxp, name, OS/2, fvar
	head := make([]byte, 54)
	binary.BigEndian.PutUint32(head[0:4], 0x00010000)
	binary.BigEndian.PutUint32(head[12:16], 0x5F0F3CF5)
	binary.BigEndian.PutUint16(head[18:20], 1000)
	binary.BigEndian.PutUint16(head[50:52], 0)

	os2 := make([]byte, 68)
	binary.BigEndian.PutUint16(os2[0:2], 1)
	binary.BigEndian.PutUint16(os2[4:6], uint16(weight))

	// fvar: 1 axis ("wght")
	fvar := make([]byte, 16+20)
	binary.BigEndian.PutUint16(fvar[0:2], 1)
	binary.BigEndian.PutUint16(fvar[4:6], 16)
	binary.BigEndian.PutUint16(fvar[6:8], 2)
	binary.BigEndian.PutUint16(fvar[8:10], 1)
	binary.BigEndian.PutUint16(fvar[10:12], 20)
	copy(fvar[16:20], "wght")
	binary.BigEndian.PutUint32(fvar[20:24], uint32(wghtMin<<16))
	binary.BigEndian.PutUint32(fvar[24:28], uint32(int32(weight)<<16))
	binary.BigEndian.PutUint32(fvar[28:32], uint32(wghtMax<<16))

	maxp := make([]byte, 32)
	binary.BigEndian.PutUint32(maxp[0:4], 0x00010000)
	binary.BigEndian.PutUint16(maxp[4:6], 2)

	hhea := make([]byte, 36)
	binary.BigEndian.PutUint32(hhea[0:4], 0x00010000)
	binary.BigEndian.PutUint16(hhea[34:36], 1)

	hmtx := make([]byte, 6)
	loca := make([]byte, 6)
	glyf := make([]byte, 4)
	post := make([]byte, 32)
	binary.BigEndian.PutUint32(post[0:4], 0x00010000)
	// cmap: minimal format 0 or format 4 for 'a'
	cmap := []byte{
		0, 0, 0, 1, // version=0, numTables=1
		0, 3, 0, 1, 0, 0, 0, 12, // platform=3, enc=1, offset=12
		0, 4, 0, 32, 0, 0, // format=4, len=32, lang=0
		0, 4, 0, 4, 0, 1, 0, 0, // segCountX2=4, searchRange=4, entrySelector=1, rangeShift=0
		0, 'a', 0xFF, 0xFF, // endCode: 'a', 0xFFFF
		0, 0, // reservedPad
		0, 'a', 0xFF, 0xFF, // startCode: 'a', 0xFFFF
		0xFF, 0xA0, 0, 1, // idDelta: glyph 1 for 'a' (int16(-96)), 0 for 0xFFFF
		0, 0, 0, 0, // idRangeOffset
	}
	binary.BigEndian.PutUint16(cmap[14:16], uint16(len(cmap)-12))

	nameStr := []byte{0, 'V', 0, 'a', 0, 'r'}
	nameTbl := make([]byte, 6+12+len(nameStr))
	binary.BigEndian.PutUint16(nameTbl[2:4], 1)
	binary.BigEndian.PutUint16(nameTbl[4:6], 18)
	binary.BigEndian.PutUint16(nameTbl[6:8], 3)
	binary.BigEndian.PutUint16(nameTbl[8:10], 1)
	binary.BigEndian.PutUint16(nameTbl[10:12], 0x0409)
	binary.BigEndian.PutUint16(nameTbl[12:14], 1)
	binary.BigEndian.PutUint16(nameTbl[14:16], uint16(len(nameStr)))
	copy(nameTbl[18:], nameStr)

	type tbl struct {
		tag  string
		data []byte
	}
	tables := []tbl{
		{"OS/2", os2},
		{"cmap", cmap},
		{"fvar", fvar},
		{"glyf", glyf},
		{"head", head},
		{"hhea", hhea},
		{"hmtx", hmtx},
		{"loca", loca},
		{"maxp", maxp},
		{"name", nameTbl},
		{"post", post},
	}
	headerLen := 12 + len(tables)*16
	totalLen := headerLen
	for _, tb := range tables {
		totalLen += (len(tb.data) + 3) &^ 3
	}
	out := make([]byte, totalLen)
	binary.BigEndian.PutUint32(out[0:4], 0x00010000)
	binary.BigEndian.PutUint16(out[4:6], uint16(len(tables)))
	off := headerLen
	for i, tb := range tables {
		rec := 12 + i*16
		copy(out[rec:rec+4], tb.tag)
		binary.BigEndian.PutUint32(out[rec+8:rec+12], uint32(off))
		binary.BigEndian.PutUint32(out[rec+12:rec+16], uint32(len(tb.data)))
		copy(out[off:], tb.data)
		off += (len(tb.data) + 3) &^ 3
	}
	return out
}

func TestPlaceholderAccountingAndDollarEscapes(t *testing.T) {
	md := "# Study of `$x$` and `<sup>2</sup>` plus $\\hdots$\n\n" +
		"```bash\necho \\$price\n```\n\n" +
		"正文含 x<sup>\\$1</sup> 与 H<sub>\\$2</sub>O 与 `\\$3`。\n\n" +
		"- 列表内围栏代码：\n\n" +
		"  ```python $info$\n  s = \"$a$\"\n  t = \"<sup>3</sup>\"\n  ```\n\n" +
		"> 引用内围栏代码：\n>\n> ```\n> $b$ and <sub>4</sub>\n> ```\n\n" +
		"![alt $imgx$ **bold $imgy$** <sup>5</sup>](fig_$imgw$.png \"title $imgz$\")\n\n" +
		"[ok](https://example.com/q=$la$ \"linktitle $lb$\") " +
		"[bad](javascript:$bad$ \"badtitle $bt$\") " +
		"<https://example.com/auto/$ac$>\n"

	var resolvedDests []string
	res, err := Convert(md, DocOptions{
		Render:    render.Options{Title: "Fallback"},
		FontStack: testFontStackForBold(),
		ResolveImage: func(src string) (ImageResolved, error) {
			resolvedDests = append(resolvedDests, src)
			return ImageResolved{TypstPath: "_local_images/img-001.png"}, nil
		},
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		t.Fatalf("span mismatch: accounted=%d total=%d", res.Stats.SpanCheckAccounted, res.Stats.SpanCheckTotal)
	}
	if strings.Contains(res.Typst, "⟦M") || strings.Contains(res.Typst, " ESC ") || strings.ContainsRune(res.Typst, '\x00') {
		t.Fatalf("Typst output leaked placeholder or NUL sentinel:\n%s", res.Typst)
	}
	if !strings.Contains(res.Typst, `#set document(title: "Study of $x$ and <sup>2</sup> plus \\dots")`) {
		t.Fatalf("unexpected document title metadata:\n%s", res.Typst)
	}
	if res.Stats.TexAffected != 1 {
		t.Fatalf("cover formula texfix should be counted exactly once, got TexAffected=%d (%+v)", res.Stats.TexAffected, res.Stats.TexFixes)
	}
	if !strings.Contains(res.Typst, `echo \\$price`) {
		t.Fatalf("fenced code lost escaped dollar:\n%s", res.Typst)
	}
	if !strings.Contains(res.Typst, `s = \"$a$\"`) || !strings.Contains(res.Typst, `<sup>3</sup>`) || !strings.Contains(res.Typst, `$b$ and <sub>4</sub>`) {
		t.Fatalf("nested fenced code did not restore literal placeholders:\n%s", res.Typst)
	}
	if len(resolvedDests) != 1 || resolvedDests[0] != "fig_$imgw$.png" {
		t.Fatalf("unexpected image destination: %v", resolvedDests)
	}
	if strings.Contains(res.Typst, "imgx") || strings.Contains(res.Typst, "imgy") || strings.Contains(res.Typst, "imgz") || strings.Contains(res.Typst, "linktitle") {
		t.Fatalf("omitted image alt/title or link title leaked into Typst output:\n%s", res.Typst)
	}
	if !strings.Contains(res.Typst, `#link("https://example.com/q=$la$")[ok]`) {
		t.Fatalf("link destination placeholder not restored:\n%s", res.Typst)
	}
	if strings.Contains(res.Typst, `javascript:`) {
		t.Fatalf("unsafe javascript link must be stripped:\n%s", res.Typst)
	}
	if !strings.Contains(res.Typst, `#link("https://example.com/auto/$ac$")[https:\/\/example.com\/auto\/\$ac\$]`) {
		t.Fatalf("autolink placeholder not restored:\n%s", res.Typst)
	}
}

func TestInspectFontBytesEmptyTTCReturnsError(t *testing.T) {
	// 最小合法 ttcf 头部，numFonts = 0。
	emptyTTC := make([]byte, 12)
	copy(emptyTTC[0:4], "ttcf")
	binary.BigEndian.PutUint32(emptyTTC[4:8], 0x00010000)
	binary.BigEndian.PutUint32(emptyTTC[8:12], 0)
	if _, err := InspectFontBytes("Empty", emptyTTC); err == nil {
		t.Fatal("InspectFontBytes must return error for empty TTC")
	}
}

func TestEnquoteHasNoLeftStrokeAndRespectsColorPresets(t *testing.T) {
	md := "中文译文。\n\n> English paragraph.\n>\n> > Nested quote.\n"
	cases := []struct {
		key      string
		wantFill string
	}{
		{"paper", `fill: rgb("#fafaf7")`},
		{"cool", `fill: rgb("#f0f4f7")`},
		{"teal", `fill: rgb("#eef3f1")`},
		{"warm", `fill: rgb("#f5f3ee")`},
		{"none", `fill: none`},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			res, err := Convert(md, DocOptions{
				Render:    render.Options{Title: "QuoteTest", NoCoverTitle: true, EnBg: tc.key},
				FontStack: testFontStackForBold(),
			})
			if err != nil {
				t.Fatalf("Convert(%s): %v", tc.key, err)
			}
			start := strings.Index(res.Typst, "#let enquote(body) = block(")
			if start < 0 {
				t.Fatalf("missing #let enquote definition in:\n%s", res.Typst)
			}
			tail := res.Typst[start:]
			end := strings.Index(tail, "\n#let ")
			if end < 0 {
				t.Fatalf("missing end of #let enquote block")
			}
			enquoteDef := tail[:end]
			if strings.Contains(enquoteDef, "stroke:") {
				t.Fatalf("enquote definition must not emit left stroke:\n%s", enquoteDef)
			}
			if !strings.Contains(enquoteDef, tc.wantFill) {
				t.Fatalf("enquote(%s) missing %q:\n%s", tc.key, tc.wantFill, enquoteDef)
			}
			if strings.Count(res.Typst, "#enquote[") != 2 {
				t.Fatalf("expected outer+nested #enquote blocks, got %d", strings.Count(res.Typst, "#enquote["))
			}
			if tc.key == "none" {
				if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
					outPDF := filepath.Join(t.TempDir(), "enquote_none.pdf")
					compileTypstMustPass(t, typstBin, res.Typst, outPDF)
				}
			}
		})
	}
}

func TestTypstSpanCheckLinksTablesFencesAndEmptyTOC(t *testing.T) {
	// 未使用/重复链接引用定义、GFM 多余列、打断段落的四反引号围栏、多行 Setext 标题与 CRLF 行内代码
	md := strings.Join([]string{
		"Setext Line 1",
		"Line 2",
		"====",
		"",
		"intro",
		"````python foo=bar",
		"~~~",
		"````   ",
		"outro",
		"",
		"| A | B |",
		"| --- | --- |",
		"| 1 | 2 | $extraCol$ |",
		"",
		"[unused]: https://example.com/$u$ \"title $t$\"",
		"[dup]: https://example.com/$d1$",
		"[dup]: https://example.com/$d2$",
		"",
		"`crlf\r\nspan` and <https://example.com/$auto$>",
	}, "\n")

	res, err := Convert(md, DocOptions{
		Render:    render.Options{Title: "EdgeDoc", NoCoverTitle: true, TOC: false},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		t.Fatalf("SpanCheck mismatch: accounted=%d total=%d", res.Stats.SpanCheckAccounted, res.Stats.SpanCheckTotal)
	}
	if !strings.Contains(res.Typst, "$e x t r a C o l$") || res.Stats.InlineFormulas != 1 || !strings.Contains(strings.Join(res.Stats.Warnings, ""), "补空表头") {
		t.Fatalf("extra GFM table column should render with a warning:\n%s", res.Typst)
	}
	for _, want := range []string{
		`#heading(level: 1)[`,
		`#fitcode(raw(block: true, lang: "python", "~~~"))`,
		`#raw("crlf span")`,
		`#link("https://example.com/$auto$")[https:\/\/example.com\/\$auto\$]`,
	} {
		if !strings.Contains(res.Typst, want) {
			t.Fatalf("missing %q in:\n%s", want, res.Typst)
		}
	}
	if strings.Contains(res.Typst, "crlf  span") {
		t.Fatalf("CRLF codespan must normalize to single space:\n%s", res.Typst)
	}

	// TOC=true 但无任何 h1-h3 目录标题（仅有引用块内标题）时不得输出空目录框
	noTocMD := "> ## Quoted H2\n\n正文段落。\n"
	noTocRes, err := Convert(noTocMD, DocOptions{
		Render:    render.Options{Title: "NoTOC", NoCoverTitle: true, TOC: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert noToc failed: %v", err)
	}
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" && requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		outPDF1 := filepath.Join(t.TempDir(), "edge_doc.pdf")
		compileTypstMustPass(t, typstBin, res.Typst, outPDF1)
		outPDF2 := filepath.Join(t.TempDir(), "empty_toc.pdf")
		compileTypstMustPass(t, typstBin, noTocRes.Typst, outPDF2)
		txt2, err := pdftext.ExtractText(outPDF2)
		if err != nil {
			t.Fatalf("ExtractText: %v", err)
		}
		if strings.Contains(txt2, "目录") {
			t.Fatalf("empty TOC box should not appear in PDF: %q", txt2)
		}
	}
}
