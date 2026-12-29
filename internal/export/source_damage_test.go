package export

import (
	"strings"
	"testing"

	"literature-translation/internal/typstconv"
)

func TestUpstreamSourceDamageCoordinatesAndGuards(t *testing.T) {
	// 1. U+FFFD / PUA / C0 控制符定位：跳过代码块，仅产出安全坐标（节号/表号/行号与码位），绝不泄漏原文敏感情节或 URL
	md := strings.Join([]string{
		"# Introduction",
		"Secret URL https://private.invalid/secret should never appear.",
		"Vector size \ufffd and private \uf8e7 glyph.",
		"",
		"| A | B |",
		"| --- | --- |",
		"| cell | val \ufffd |",
		"",
		"```",
		"ignore code \ufffd and \uf8e7 and \x0c",
		"```",
	}, "\n")

	for _, eng := range []string{EngineWebView2, EngineLegacy, EngineTypst} {
		var rep ExportReport
		rep.Engine = eng
		var warns []string
		applySourceDamageDiagnostics(md, &rep, func(s string) { warns = append(warns, s) })

		if len(warns) != 1 {
			t.Fatalf("[%s] expected 1 source damage warning, got %v", eng, warns)
		}
		w := warns[0]
		if !strings.Contains(w, "第 1 节 行 3(U+FFFD)") || !strings.Contains(w, "第 1 节 行 3(PUA U+F8E7)") || !strings.Contains(w, "表 1 行 7(U+FFFD)") {
			t.Fatalf("[%s] missing expected section/table/line coordinates: %s", eng, w)
		}
		if strings.Contains(w, "private.invalid") || strings.Contains(w, "Secret") {
			t.Fatalf("[%s] diagnostic leaked raw prose/URL: %s", eng, w)
		}
		if eng != EngineTypst {
			if len(rep.Diagnostics) != 1 || rep.Diagnostics[0].Code != "missing_glyphs" || rep.Diagnostics[0].Count != 3 {
				t.Fatalf("[%s] expected missing_glyphs count=3, got %+v", eng, rep.Diagnostics)
			}
		}
	}

	// 2. 干净文档与纯代码块内脏字节绝不误报
	clean := "# Clean\n\nNormal text $x_{1}^{2} + y$ and `\\ufffd \uf8e7`.\n"
	var cleanRep ExportReport
	cleanRep.Engine = EngineWebView2
	var cleanWarns []string
	applySourceDamageDiagnostics(clean, &cleanRep, func(s string) { cleanWarns = append(cleanWarns, s) })
	if len(cleanWarns) != 0 || len(cleanRep.Diagnostics) != 0 {
		t.Fatalf("clean document produced false diagnostics: warns=%v diags=%+v", cleanWarns, cleanRep.Diagnostics)
	}

	// 3. 公式坐标提示与缺字坐标定位：区分真正损坏（\kappa _ g _ {3} / \equivq / -\frac{}{}）与合法语法（x_{1}^{2} / \text{\(x>0\)} / \label{a_1_b} / \verb|\(|），
	//    确保 U+FFFD 不被跳过，且 findGlyphSampleCoords 跳过代码块与数学区仅指向正文行
	glyphCoords := findGlyphSampleCoords("文本含 \ufffd 与 \uf8e7。", []string{"\ufffd", "\uf8e7"})
	if len(glyphCoords) != 2 || !strings.Contains(strings.Join(glyphCoords, ";"), "U+FFFD") {
		t.Fatalf("findGlyphSampleCoords skipped valid U+FFFD or failed: %v", glyphCoords)
	}
	skipDoc := strings.Join([]string{
		"# Section",
		"```",
		"code ☯",
		"```",
		"Math $a + \\text{☯} + b$.",
		"Prose ☯ here.",
	}, "\n")
	skipCoords := findGlyphSampleCoords(skipDoc, []string{"☯"})
	if len(skipCoords) != 1 || !strings.Contains(skipCoords[0], "行 6(U+262F)") {
		t.Fatalf("findGlyphSampleCoords should skip code and math spans and report prose line 6, got %v", skipCoords)
	}
	formulaDoc := strings.Join([]string{
		"# Section One",
		"Valid mixed sub/sup $x_{1}^{2}$, text math $\\text{when \\(x>0\\)}$, label $\\label{eq_1_a}$, and verb $\\verb|\\(|$ stay quiet.",
		"",
		"$$\\kappa _ g _ {3} \\tag{E7}$$",
		"",
		"$$\\hat{I}_{j} \\equivq$$",
		"",
		"$$\\frac{}{}$$",
		"",
		"$$\\begin{array}{l} a = b \\tag{3.68}$$",
	}, "\n")
	var fWarns []string
	warnFormulaDamageCoords(formulaDoc, func(s string) { fWarns = append(fWarns, s) })
	if len(fWarns) != 1 {
		t.Fatalf("expected 1 formula coordinate hint, got %v", fWarns)
	}
	fw := fWarns[0]
	if !strings.Contains(fw, `第 1 节 行 4(\tag E7)`) || !strings.Contains(fw, `第 1 节 行 6`) || !strings.Contains(fw, `第 1 节 行 8`) || !strings.Contains(fw, `第 1 节 行 10(\tag 3.68)`) {
		t.Fatalf("missing damaged formula coordinates: %s", fw)
	}
	if strings.Contains(fw, "行 2") {
		t.Fatalf("valid formula syntax on line 2 was falsely flagged: %s", fw)
	}

	// 4. Typst 数学区 U+FFFD 与未校验字体的来源损伤互补合并至 missing_glyphs，且不重复输出同一批坐标
	mathDmg := inspectUpstreamSourceDamage("Formula $\\alpha + \ufffd$.\n")
	if mathDmg.MathGlyphCount != 1 || mathDmg.ProseGlyphCount != 0 {
		t.Fatalf("expected math-only glyph damage, got %+v", mathDmg)
	}
	var typRep ExportReport
	typRep.Engine = EngineTypst
	recordTypstPreCompileDiagnostics(&typRep, typstconv.DocResult{}, false, mathDmg, nil, nil)
	if len(typRep.Diagnostics) != 1 || typRep.Diagnostics[0].Code != "missing_glyphs" || typRep.Diagnostics[0].Count != 1 {
		t.Fatalf("expected typst math U+FFFD missing_glyphs diagnostic, got %+v", typRep.Diagnostics)
	}

	// 5. 干净文档快路径直接跳过；引用块内多行异常公式剥离 > 后正确报告坐标
	if hasPotentialSourceDamage("Normal English and 中文段落 with $x^2 + y^2 = 1$.\n") {
		t.Fatal("clean markdown should not trigger hasPotentialSourceDamage")
	}
	quoteFormulaDoc := "# Quote Sec\n\n> $$\n> \\frac{}{}\n> $$\n"
	var qWarns []string
	warnFormulaDamageCoords(quoteFormulaDoc, func(s string) { qWarns = append(qWarns, s) })
	if len(qWarns) != 1 || !strings.Contains(qWarns[0], "第 1 节 行 3") {
		t.Fatalf("expected blockquoted multiline damaged formula coord, got %v", qWarns)
	}
}
