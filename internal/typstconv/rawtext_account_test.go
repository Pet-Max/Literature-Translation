package typstconv

import (
	"strings"
	"testing"
)

// 共用前端删除了行内 <script> 的正文（连同其中的公式）：Typst 路线不得因此判“冻结片段静默遗漏”，
// 成品源码里也不得出现脚本文本；脚本外的内容照常输出。
func TestInlineScriptBodyOmittedWithoutSpanLeak(t *testing.T) {
	md := "# 标题\n\n正文 $a+b$ 。\n\nBEFORE<svg><script>alert($x_1$)</script></svg>AFTER\n\n结尾 $c^2$。\n"
	res, err := Convert(md, DocOptions{})
	if err != nil {
		t.Fatalf("脚本正文被删除不应导致转换失败: %v", err)
	}
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		t.Fatalf("冻结片段核对失衡: 共 %d，已处理 %d", res.Stats.SpanCheckTotal, res.Stats.SpanCheckAccounted)
	}
	for _, banned := range []string{"alert(", "⟦M"} {
		if strings.Contains(res.Typst, banned) {
			t.Fatalf("Typst 源码不应包含 %q:\n%s", banned, res.Typst)
		}
	}
	for _, want := range []string{"BEFORE", "AFTER", "标题"} {
		if !strings.Contains(res.Typst, want) {
			t.Fatalf("Typst 源码应保留 %q:\n%s", want, res.Typst)
		}
	}
	// 脚本里只剩两个省略标记之间的空，脚本外的两个公式照常转换（记法以实际输出为准，只数出现）。
	if !strings.Contains(res.Typst, "c") || strings.Contains(res.Typst, "alert") {
		t.Fatalf("脚本外的公式应转换、脚本文本不得输出:\n%s", res.Typst)
	}
}

// 代码示例里字面写着同样的标签：是合法内容，Typst 路线原样保留，冻结片段核对同样平衡。
func TestLiteralScriptExampleKeptInTypst(t *testing.T) {
	md := "```\n<svg><script>alert(7)</script></svg>\n```\n\n`<script>alert(8)</script>`\n"
	res, err := Convert(md, DocOptions{})
	if err != nil {
		t.Fatalf("代码示例不应导致转换失败: %v", err)
	}
	if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
		t.Fatalf("冻结片段核对失衡: 共 %d，已处理 %d", res.Stats.SpanCheckTotal, res.Stats.SpanCheckAccounted)
	}
	if !strings.Contains(res.Typst, "alert(7)") || !strings.Contains(res.Typst, "alert(8)") {
		t.Fatalf("代码示例里的字面内容应保留:\n%s", res.Typst)
	}
}

// 封面一级标题里含行内脚本及其中的冻结公式（含带引号尖括号属性与纯脚本标题）：
// Typst 封面转换须核销 subDoc.OmittedSpans()，不得因未处理冻结片段而拒导，且脚本文本不得进入文档标题或正文。
func TestCoverH1ScriptWithFrozenMathOmittedWithoutError(t *testing.T) {
	cases := []struct {
		name       string
		md         string
		wantAbsent []string
		wantKeep   []string
	}{
		{
			name:       "cover-script-with-math",
			md:         "# 封面标题 <script>$x^2$</script>\n\n正文 $a+b$ OK。\n",
			wantAbsent: []string{"x^(2)", "x^2", "⟦M"},
			wantKeep:   []string{"封面标题", "正文", "OK"},
		},
		{
			name:       "cover-quoted-attr-with-math",
			md:         "# 封面甲 <script data-note=\"a>b\">LEAKCOV $y_1$</script> 尾\n\n正文 OK。\n",
			wantAbsent: []string{"LEAKCOV", "y_(1)", "⟦M"},
			wantKeep:   []string{"封面甲", "尾", "正文", "OK"},
		},
		{
			name:       "cover-pure-script",
			md:         "# <script>alert(1)</script>\n\n正文 OK。\n",
			wantAbsent: []string{"alert(1)", "⟦M"},
			wantKeep:   []string{"正文", "OK"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, err := Convert(tc.md, DocOptions{})
			if err != nil {
				t.Fatalf("封面含行内脚本不应导致转换失败: %v", err)
			}
			if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
				t.Fatalf("冻结片段核对失衡: 共 %d，已处理 %d", res.Stats.SpanCheckTotal, res.Stats.SpanCheckAccounted)
			}
			for _, bad := range tc.wantAbsent {
				if strings.Contains(res.Typst, bad) {
					t.Fatalf("Typst 源码不应包含 %q:\n%s", bad, res.Typst)
				}
			}
			for _, keep := range tc.wantKeep {
				if !strings.Contains(res.Typst, keep) {
					t.Fatalf("Typst 源码应保留 %q:\n%s", keep, res.Typst)
				}
			}
		})
	}
}
