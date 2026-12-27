package render

import (
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
	"literature-translation/internal/repair"
)

func TestBatchCP13BilingualLabelsAndBlockquoteTables(t *testing.T) {
	// 1. 合法配对的双语块内，译文和引用原文共享 \tag{5}\label{k} 且正确渲染引用块内合并表（RawHTMLOmitted=0）
	normTbl, _ := repair.NormalizeStructure(`<table><tr><td colspan="2">S1</td></tr><tr><td>T0</td><td>T1</td></tr></table>`)
	quotedTbl := "> " + strings.ReplaceAll(strings.TrimSpace(normTbl), "\n", "\n> ")
	validMD := markdownmeta.BilingualPair(
		"见 $\\eqref{k}$。\n\n$$x=2\\tag{5}\\label{k}$$\n\n"+normTbl,
		"> See $\\eqref{k}$.\n>\n> $$x=2\\tag{5}\\label{k}$$\n>\n"+quotedTbl,
	)
	htmlOut, stats := BuildWithStats(validMD, Options{NoCoverTitle: true})
	if stats.RawHTMLOmitted != 0 {
		t.Fatalf("bilingual quoted lit-table triggered RawHTMLOmitted=%d:\n%s", stats.RawHTMLOmitted, htmlOut)
	}
	if stats.Scientific.Unresolved != 0 || stats.Scientific.UnboundLabels != 0 || stats.Scientific.Resolved != 2 {
		t.Fatalf("valid bilingual pair ref failed: %+v", stats.Scientific)
	}
	if strings.Count(htmlOut, `colspan="2"`) != 2 {
		t.Fatalf("expected colspan=2 in both bilingual and quoted table, got html:\n%s", htmlOut)
	}

	// 2. 反例 A：双语对内前后编号不一致（\tag{5} vs \tag{6}）-> 拒绝并告警，不猜号
	mismatchMD := markdownmeta.BilingualPair(
		"见 $\\eqref{k}$。\n\n$$x=2\\tag{5}\\label{k}$$",
		"> See $\\eqref{k}$.\n>\n> $$x=2\\tag{6}\\label{k}$$",
	)
	_, stMis := BuildWithStats(mismatchMD, Options{NoCoverTitle: true})
	if stMis.Scientific.Resolved != 0 || stMis.Scientific.Unresolved != 2 || stMis.Scientific.UnboundLabels != 2 {
		t.Fatalf("mismatched tag in bilingual pair should fail cleanly, got %+v", stMis.Scientific)
	}

	// 3. 反例 B：双语范围外（或未闭合 start）重复声明 -> 拒绝并告警，不猜号
	outsideMD := "见 $\\eqref{k}$。\n\n$$x=2\\tag{5}\\label{k}$$\n\n> $$x=2\\tag{5}\\label{k}$$"
	_, stOut := BuildWithStats(outsideMD, Options{NoCoverTitle: true})
	if stOut.Scientific.Resolved != 0 || stOut.Scientific.Unresolved == 0 || stOut.Scientific.UnboundLabels != 2 {
		t.Fatalf("duplicate outside explicit bilingual pair must fail cleanly, got %+v", stOut.Scientific)
	}
}

func TestBatchCP14IndexingScopeAndNoDoubleCount(t *testing.T) {
	// 1. 正文标签 a 与上标内冲突声明并存：不能擅自生成 (5)
	supConflict := "$$x\\tag{5}\\label{a}$$\n\n<sup>$y\\label{a}$</sup>\n\nSee \\eqref{a}."
	htmlSup, stSup := BuildWithStats(supConflict, Options{NoCoverTitle: true})
	if stSup.Scientific.Resolved != 0 || stSup.Scientific.Unresolved == 0 || strings.Contains(htmlSup, "(5)") {
		t.Fatalf("body+sup conflicting declaration must NOT resolve (5): stats=%+v html=\n%s", stSup.Scientific, htmlSup)
	}

	// 2. 合法封面引用 \eqref{c1} 与正文前后向引用，且封面纯文本元数据提取不得二次计数
	coverMD := "# Results for \\eqref{c1}\n\nForward \\eqref{c2}.\n\n$$x=1\\tag{7}\\label{c1}$$\n\n$$y=2\\tag{8}\\label{c2}$$\n\nBackward \\eqref{c1}."
	htmlCover, stCover := BuildWithStats(coverMD, Options{})
	if stCover.Scientific.Formulas != 2 || stCover.Scientific.Resolved != 3 || stCover.Scientific.Unresolved != 0 {
		t.Fatalf("cover+body refs unexpected stats (double-count?): %+v\nhtml=%s", stCover.Scientific, htmlCover)
	}
	if !strings.Contains(htmlCover, "<title>Results for (7)</title>") || !strings.Contains(htmlCover, `<h1 class="doc-title">Results for (7)</h1>`) {
		t.Fatalf("cover title did not resolve (7):\n%s", htmlCover)
	}

	// 3. 代码、图片 alt、链接 URL、注释、\text{\label{a}}、\TextOrMath 非生效分支不得污染正文标签
	isolatedMD := strings.Join([]string{
		"$$x=1\\tag{9}\\label{clean}$$",
		"",
		"`$\\tag{99}\\label{clean}$`",
		"",
		"```tex\n$$y\\tag{88}\\label{clean}$$\n```",
		"",
		"<!-- $$z\\tag{77}\\label{clean}$$ -->",
		"",
		"![alt $\\label{clean}$](a.png)",
		"",
		"[link](https://example.org/?q=\\label{clean})",
		"",
		"$$w + \\text{\\label{clean}} + \\TextOrMath{\\label{clean}}{v}$$",
		"",
		"See \\eqref{clean}.",
	}, "\n")
	htmlIso, stIso := BuildWithStats(isolatedMD, Options{NoCoverTitle: true})
	if stIso.Scientific.Resolved != 1 || stIso.Scientific.Unresolved != 0 || stIso.Scientific.UnboundLabels != 0 {
		t.Fatalf("non-rendered branch polluted body label clean: stats=%+v\nhtml=%s", stIso.Scientific, htmlIso)
	}
}
