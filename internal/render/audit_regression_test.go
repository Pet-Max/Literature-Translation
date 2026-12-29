package render

import (
	"strings"
	"testing"
)

func TestAuditRegressionRenderAndRefs(t *testing.T) {
	// 1. CSS 不再通过 pre, pre code 锁死 overflow-wrap，数学回退字体位于通用族之前
	if strings.Contains(css, "pre, pre code { overflow-wrap:normal; }") {
		t.Fatal("pre code should inherit overflow-wrap from pre")
	}
	if got := injectMathFallbackFont(`"SimSun", serif`); got != `"SimSun", "Cambria Math", "Segoe UI Symbol", serif` {
		t.Fatalf("unexpected fallback font order: %s", got)
	}
	if got := injectMathFallbackFont(`"Custom", sans-serif, serif`); got != `"Custom", "Cambria Math", "Segoe UI Symbol", sans-serif, serif` {
		t.Fatalf("unexpected multi-generic fallback font order: %s", got)
	}

	// 2. 化学箭头下方条件含方括号时自动包花括号保护
	if got, ok, bad := expandScientific(`\ce{H2 + O2 ->[cat.][[Fe]] H2O}`); !ok || bad || !strings.Contains(got, `\xrightarrow[{[`) {
		t.Fatalf("chemical arrow bottom bracket not protected: got=%q ok=%v bad=%v", got, ok, bad)
	}
	// 3. 字面单位指数半边花括号必须拒绝
	if got, ok, bad := expandScientific(`\SI{5}{m^{2}`); ok || !bad || got != `\SI{5}{m^{2}` {
		t.Fatalf("unbalanced unit exponent should be rejected: got=%q ok=%v bad=%v", got, ok, bad)
	}

	// 4. 宏定义公式整块跳过 rewriteKnownCmds 与 HasResidualFormulaDamage
	macroTex := `\def\foo{a \textless b \leq c \protect \bgroup x \egroup}`
	mustSame(t, macroTex)
	if HasResidualFormulaDamage(`\def\open{a { b}`) {
		t.Fatal("macro definition with unbalanced brace should not be flagged as damage")
	}
	if HasResidualFormulaDamage(`\bgroup x + y \egroup`) {
		t.Fatal("balanced \\bgroup/\\egroup should not be flagged as damage")
	}

	// 5. \prescript 参数含注释且换行时不吞闭括号
	mustEq(t, "\\prescript{a % cmt\n}{b}{X}", "{}^{a % cmt\n}_{b}{X}")

	// 6. wrapTextSuperscripts 跳过 \tag 与多参数命令（\SI / \qtyrange）
	mustSame(t, `\text{see }\tag{a^{2}}`)
	mustSame(t, `\text{speed \SI{10}{m^{2}} and \qtyrange{1}{2}{s^{-1}}}`)

	// 7. flalign / multline 编号绑定、\newline 换行与嵌套 cases 内 \ref/\label 处理
	md := `Refs: \eqref{eq:f1}, \ref{eq:m1}, \ref{eq:nested}.

\begin{flalign}
x &= 1 \label{eq:f1} \tag{4.1} \newline
y &= \begin{cases} \ref{eq:f1} & a>0 \\ 0 \label{eq:nested} & a\le 0 \end{cases} \tag{4.2}
\end{flalign}

\begin{multline}
a + b \label{eq:m1} \\
+ c + d \tag{4.3}
\end{multline}`
	h, stats := BuildWithStats(md, Options{})
	if stats.Scientific.Resolved != 3 {
		t.Fatalf("expected 3 resolved refs (including nested \\ref inside cases), got %+v", stats.Scientific)
	}
	if stats.Scientific.UnboundLabels != 1 {
		t.Fatalf("nested \\label inside cases should be tracked as unbound, got %+v", stats.Scientific)
	}
	if !strings.Contains(h, "Refs: (4.1), 4.3, \\ref{eq:nested}.") {
		t.Fatalf("unexpected resolved ref HTML:\n%s", h)
	}
}
