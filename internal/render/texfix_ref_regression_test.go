package render

import (
	"strings"
	"testing"
)

func TestTexFixNarrowRulesAndGuards(t *testing.T) {
	// 1. 相邻相同 \tag 含空格差异去重
	mustEq(t, `a = b \tag {5.9}\tag{5.9}`, `a = b \tag {5.9}`)
	mustEq(t, `a = b \tag{ 16 } \tag{16}`, `a = b \tag{ 16 } `)
	// 编号不同、星号不同绝不去重
	mustSame(t, `a = b \tag{5.9}\tag{5.10}`)
	mustSame(t, `a = b \tag*{5.9}\tag{5.9}`)

	// 2. 活动数学模式下 \textless / \textgreater 清洗为 < / >，文本模式 \text{\textless} 严格恒等
	mustEq(t, `0 \textless \alpha \textless 1`, `0 < \alpha < 1`)
	mustEq(t, `x \textgreater 0`, `x > 0`)
	mustSame(t, `\text{\textless a \textgreater}`)
	mustSame(t, `\verb|\textless|`)

	// 3. \mathbbm / \mathds 映射到 \mathbb（仅数学模式）
	mustEq(t, `\mathbbm{1} + \mathds{R}`, `\mathbb{1} + \mathbb{R}`)
	mustSame(t, `\text{\mathbbm{1}}`)

	// 4. \prescript 仅在 3 花括号参数齐全时展开
	mustEq(t, `\prescript{a}{b}{X}`, `{}^{a}_{b}{X}`)
	mustEq(t, `\prescript{}{2}{F}_1`, `{}_{2}{F}_1`)
	mustSame(t, `\prescript{a}{b}`)

	// 5. multline / flalign 安全环境映射 + 保守拒绝
	mustEq(t, `\begin{multline}a + b \\ c + d\end{multline}`, `\begin{gather}a + b \nonumber \\ c + d\end{gather}`)
	mustEq(t, `\begin{multline}a + b \\ c + d \tag{7}\end{multline}`, `\begin{gather*}a + b \\ c + d \tag{7}\end{gather*}`)
	mustEq(t, "\\begin{multline}a + b % note\n\\\\ c + d\\end{multline}", "\\begin{gather}a + b % note\n\\nonumber \\\\ c + d\\end{gather}")
	mustEq(t, `\begin{multline*}a \\ b\end{multline*}`, `\begin{gather*}a \\ b\end{gather*}`)
	mustEq(t, `\begin{flalign}a &= b \\ c &= d\end{flalign}`, `\begin{align}a &= b \\ c &= d\end{align}`)
	mustEq(t, `\begin{flalign*}a &= b\end{flalign*}`, `\begin{align*}a &= b\end{align*}`)
	// 含 & 的异常 multline 与不猜测的 eqnarray/subequations/\intertext 保持原样（不乱改）
	mustSame(t, `\begin{multline}a &= b\end{multline}`)
	mustSame(t, `\begin{eqnarray}a &=& b\end{eqnarray}`)
	mustSame(t, `\begin{subequations}a = b\end{subequations}`)

	// 6. 活动数学模式下 \boldsymbol / \bm 紧跟无外层花括号的字体命令补齐花括号
	mustEq(t, `{\boldsymbol \mathcal { W } } _ { n }`, `{\boldsymbol{\mathcal { W }} } _ { n }`)
	mustEq(t, `{\boldsymbol \mathcal X } _ { n }`, `{\boldsymbol{\mathcal{X}} } _ { n }`)
	mustEq(t, `\bm \mathbb{E}[X]`, `\bm{\mathbb{E}}[X]`)
	// 已有花括号、文本模式、或多字母参数粘连时保持恒等
	mustSame(t, `\boldsymbol{\mathcal{W}}_n`)
	mustSame(t, `\text{\boldsymbol \mathcal{W}}`)
	mustSame(t, `\boldsymbol \mathcal WX`)
}

func TestMultiRowAlignGatherReferences(t *testing.T) {
	md := `See \eqref{eq:a}, \ref{eq:b}, and unresolved \ref{eq:c}.

\begin{align}
x &= 1 \label{eq:a} \tag{3.1} \\
y &= 2 \label{eq:b} \tag{3.2} \\
z &= 3 \label{eq:c}
\end{align}`

	h, stats := BuildWithStats(md, Options{})
	if stats.Scientific.Resolved != 2 || stats.Scientific.Unresolved != 1 || stats.Scientific.UnboundLabels != 1 {
		t.Fatalf("unexpected ref stats: %+v", stats.Scientific)
	}
	if !strings.Contains(h, "See (3.1), 3.2, and unresolved \\ref{eq:c}.") {
		t.Fatalf("resolved text mismatch in html:\n%s", h)
	}
	if strings.Contains(h, `\label{eq:a}`) || strings.Contains(h, `\label{eq:b}`) {
		t.Fatalf("bound labels should be stripped from display math")
	}
}

func TestQendTextSuperscriptAndGuards(t *testing.T) {
	// 1. \qend{env} -> \end{env}（仅在栈顶同名 \begin{env} 未闭合且无宏定义时触发）
	mustEq(t, `\begin{array}{l} x \qquad \qend{array}\tag{5.16}`, `\begin{array}{l} x \qquad \end{array}\tag{5.16}`)
	mustSame(t, `x + \qend{array}`)
	mustSame(t, `\begin{bmatrix} x \qend{array}`)
	mustSame(t, `\def\qend#1{\end{#1}}\begin{array}{l}x\qend{array}`)
	mustSame(t, `\verb|\begin{array}x\qend{array}|`)

	// 2. \text{... X^{Y} ...} 仅包裹显式花括号上标，严格放过 _、无花括号 ^ 及 \ce/\url
	mustEq(t,
		`f (A ^ {k}, B ^ {i}) = \left\{ \begin{array}{l l} 2 & B ^ {i} \text {is symmetric and A^{k} is positive} \\ 1 & \text {otherwise} \end{array} \right.\tag{A1}`,
		`f (A ^ {k}, B ^ {i}) = \left\{ \begin{array}{l l} 2 & B ^ {i} \text {is symmetric and $A^{k}$ is positive} \\ 1 & \text {otherwise} \end{array} \right.\tag{A1}`,
	)
	mustEq(t, `\text{dose 10^{-3} mg m^{-2} and ^{14}C}`, `\text{dose $10^{-3}$ mg $m^{-2}$ and $^{14}$C}`)
	mustEq(t, `\text{A^k and B_{i}^{j}}`, `\text{A^k and $B_{i}^{j}$}`)
	// 反例禁区：无花括号下划线标识符、未带花括号的 ^、数学模式本身、\ce 化学式及损坏控制词均不改写
	for _, keep := range []string{
		`\text{model_v1}`,
		`\text{model_v1^{2}}`,
		`\text{A^k}`,
		`\text{$A^{k}$ already wrapped}`,
		`\text{\ce{SO4^{2-}}}`,
		`x ^ {2} + A^{k}`,
		`\hat{I}_{j} \equivq`,
		`\kappa _ g _ {3}`,
		`\text{\mathbf{x $y$}}`,
		`\text{\stackrel{a $b$}{c}}`,
	} {
		mustSame(t, keep)
	}

	// 3. 嵌套 array/bmatrix 错配对齐与 IsMathSpan 假阳性防线一致性
	mustEq(t,
		`\left[ \begin{array}{c c} a \end{array} \right], \left[ \begin{array}{c c c} b \end{bmatrix} \right]`,
		`\left[ \begin{array}{c c} a \end{array} \right], \left[ \begin{array}{c c c} b \end{array} \right]`,
	)
	if IsMathSpan("<sup>\x0c1,2</sup>") || IsMathSpan("<sup>1,2</sup>") {
		t.Fatalf("ScriptSpan must not be classified as math span")
	}
	// render.Parse / BuildWithStats 必须对含 \$ 货币句段产出 0 公式，而对真公式 $(mean = \$0.71)$ 保留公式
	curHTML, _ := BuildWithStats(`From $19 billion to \$0.25 and $1.00 total. <sup>1,2</sup>`, Options{})
	if strings.Contains(curHTML, `data-tex="`) || strings.Contains(curHTML, `class="ktx`) {
		t.Fatalf("currency pair or superscript rendered as formula: html=%s", curHTML)
	}
	mathHTML, _ := BuildWithStats(`Item $( \mathsf { m e a n } = \$ 0.71; \mathsf { s . e . } =0.57 )$ and $x^{2}$`, Options{})
	if strings.Count(mathHTML, `data-tex="`) != 2 {
		t.Fatalf("expected 2 valid math spans, got html=%s", mathHTML)
	}
	if !IsMathSpan(`$( \mathsf { m e a n } = \$ 0.71; \mathsf { s . e . } =0.57 )$`) || !IsMathSpan(`$x^{2}$`) {
		t.Fatalf("valid math span misclassified as non-math")
	}
}

func TestHasResidualFormulaDamageGuards(t *testing.T) {
	clean := []string{
		`\def\q{x} \q + 1`,
		`\text{when \(x > 0\) and \(y_1^2\)}`,
		`\text{outer \(a + \text{inner \(b\)}\)}`,
		`\tag{a_b_c} x + 1`,
		`\tag{\(x\)} a = b`,
		`\includegraphics[width=1cm]{img_1_2.png}`,
		`\href{https://example.invalid/a_b_c}{x + 1}`,
		`\label{eq_1_2} x_{1}^{2}`,
	}
	for _, tex := range clean {
		if HasResidualFormulaDamage(tex) {
			t.Errorf("valid formula falsely flagged as damaged: %s", tex)
		}
	}

	damaged := []string{
		`\( x \)`,
		`{ \( x \) }`,
		`\text{ \( \( x \) \) }`,
		`\text{ \( } a \text{ \) }`,
		`\text{ a \( x }`,
		`\text{ a \) b }`,
		`\frac{}{}`,
		`x_1_2`,
		`\hat{I}_{j} \equivq`,
		`\begin{array}{l} a = b`,
		`a + ` + "\ufffd",
		`\begingroup x + y`,
		`x + y \endgroup`,
		`x + \qend`,
	}
	for _, tex := range damaged {
		if !HasResidualFormulaDamage(tex) {
			t.Errorf("damaged formula was not detected: %s", tex)
		}
	}
}
