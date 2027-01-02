package render

import (
	"strings"
	"testing"
)

func TestScientificAndChemistryNormalization(t *testing.T) {
	// 1. \ce{} 多位无花括号同位素与物种中间同位素（正例）
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`\ce{^13C}`, `{{}^{13}\mathrm{C}}`},
		{`\ce{^13CCH}`, `{{}^{13}\mathrm{C}\mathrm{C}\mathrm{H}}`},
		{`\ce{H^13CN}`, `{\mathrm{H}{}^{13}\mathrm{C}\mathrm{N}}`},
		{`\ce{CH3^13CHO}`, `{\mathrm{C}\mathrm{H}_{3}{}^{13}\mathrm{C}\mathrm{H}\mathrm{O}}`},
		{`\ce{H^{13}_6CN}`, `{\mathrm{H}{}^{13}_{6}\mathrm{C}\mathrm{N}}`},
	} {
		got, expanded, unsup := expandScientific(tc.in)
		if !expanded || unsup || got != tc.want {
			t.Errorf("expandScientific(%q) = (%q, %v, %v), want (%q, true, false)", tc.in, got, expanded, unsup, tc.want)
		}
	}

	// 反例：非法元素、悬空同位素、以及内部裸下标写法（H_2O、CH_3OH、N_2O）必须保守拒绝，不得静默改写成下一元素的前下标
	for _, bad := range []string{
		`\ce{^13}`, `\ce{H^13}`, `\ce{^1234C}`, `\ce{^13Zz}`,
		`\ce{H_2O}`, `\ce{CH_3OH}`, `\ce{N_2O}`,
	} {
		if got, expanded, unsup := expandScientific(bad); expanded || !unsup {
			t.Errorf("expandScientific(%q) should reject conservatively, got (%q, expanded=%v, unsup=%v)", bad, got, expanded, unsup)
		}
	}

	// 2. \SI 混合命令前缀 + 无前缀基础字面单位（正例）
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`\SI{60}{\micro m}`, `{60\,\mu\mathrm{m}}`},
		{`\SI{10}{\milli s}`, `{10\,\mathrm{m}\mathrm{s}}`},
		{`\SI{0.4}{\micro m}`, `{0.4\,\mu\mathrm{m}}`},
	} {
		got, expanded, unsup := expandScientific(tc.in)
		if !expanded || unsup || got != tc.want {
			t.Errorf("expandScientific(%q) = (%q, %v, %v), want (%q, true, false)", tc.in, got, expanded, unsup, tc.want)
		}
	}

	// 反例：未知单字母、已带前缀字面单位、不可加前缀单位、以及分母后未带 \per 的混写均须保守拒绝
	for _, bad := range []string{
		`\SI{60}{\micro x}`,
		`\SI{10}{\milli mm}`,
		`\SI{10}{\micro %}`,
		`\SI{10}{\milli kg}`,
		`\SI{10}{\per \second \micro m}`,
	} {
		if got, expanded, unsup := expandScientific(bad); expanded || !unsup {
			t.Errorf("expandScientific(%q) should reject conservatively, got (%q, expanded=%v, unsup=%v)", bad, got, expanded, unsup)
		}
	}
}

func TestTexFixAliasesScriptsAndStrictSymbols(t *testing.T) {
	// 1. 标准/衍生宏别名与字体命令（正例）
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`\overbar{U}`, `\overline{U}`},
		{`\Breve{\Sigma}`, `\breve{\Sigma}`},
		{`\mathrm{\textmathcal{D}}`, `\mathrm{\mathcal{D}}`},
		{`{\mit NS}4`, `{\it NS}4`},
		{`P({\mit \mathrm N S} 4)`, `P({\it \mathrm N S} 4)`},
		{`\box p \to p`, `\Box p \to p`},
		{`a = b \hfill c = d`, `a = b \qquad c = d`},
		{`x = 0 \quad \for all x \in X`, `x = 0 \quad \forall x \in X`},
		{`\textbf{\em v} = \textbf{\em w}`, `\textbf{\it v} = \textbf{\it w}`},
		{`{\em x} + y`, `{\it x} + y`},
		{`\text{\em note}`, `\text{\it note}`},
		{`M[\overrightarrow{\mathbfit{x}} := N]^{\intercal}`, `M[\overrightarrow{\boldsymbol{x}} := N]^{\intercal}`},
	} {
		got, _ := sanitizeTex(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeTex(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got2, _ := sanitizeTex(got); got2 != got {
			t.Errorf("sanitizeTex not idempotent on %q: %q -> %q", tc.in, got, got2)
		}
	}

	// 反例：\for 非整词、\verb、宏定义、文本模式内非数学命令保持恒等
	for _, unchanged := range []string{
		`\for alpha`,
		`\for allow`,
		`\text{mit box hfill}`,
		`\def\foo{\em}\foo`,
		`\verb|\em \mathbfit|`,
		`\text{mathbfit inside text}`,
	} {
		if got, _ := sanitizeTex(unchanged); got != unchanged {
			t.Errorf("sanitizeTex(%q) = %q, want unchanged", unchanged, got)
		}
	}

	// 2. 数学模式严格告警字符归一及前置 ^/_/无花括号命令自动补 {...} 分组
	for _, tc := range []struct {
		in, want string
	}{
		{`x–y`, `x\text{–}y`},
		{`10^–5`, `10^{\text{–}}5`},
		{`x_–`, `x_{\text{–}}`},
		{`A†B`, `A\dagger B`},
		{`A† + B`, `A\dagger + B`},
		{`1.5\,\AA`, `1.5\,\text{\AA}`},
		{`10^\AA`, `10^{\text{\AA}}`},
		{`\hat\AA`, `\hat{\text{\AA}}`},
		{`X^{\textregistered}`, `X^{\text{\textregistered}}`},
		{`X^\textregistered`, `X^{\text{\textregistered}}`},
		{`\text{a–b \AA}`, `\text{a–b \AA}`},
	} {
		got, _ := sanitizeTex(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeTex(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got2, _ := sanitizeTex(got); got2 != got {
			t.Errorf("sanitizeTex not idempotent for %q: %q -> %q", tc.in, got, got2)
		}
	}

	// 3. 前置上下标补空基 {}（正例 + 反例）
	for _, tc := range []struct {
		in, want string
	}{
		{`\int_{\hat{\mathbb{S}}^2} _{2} Y_{lm}`, `\int_{\hat{\mathbb{S}}^2} {}_{2} Y_{lm}`},
		{`(A-B)^{1/2} ^{1}\mathbf{M}`, `(A-B)^{1/2} {}^{1}\mathbf{M}`},
	} {
		got, _ := sanitizeTex(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeTex(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got2, _ := sanitizeTex(got); got2 != got {
			t.Errorf("not idempotent: %q", got)
		}
	}
	for _, valid := range []string{
		`\int_{0}^{1} f(x) dx`,
		`Y_{lm}^{*}`,
		`{}_{2}Y_{lm}`,
		`\kappa _ g _ {3} \tag{E7}`,
		`\int_{0} _{2} \tag{1}`,
	} {
		if got, _ := sanitizeTex(valid); got != valid {
			t.Errorf("formula modified unexpectedly: %q -> %q", valid, got)
		}
	}
}

func TestTextModeMathAndScriptWrapping(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{
			name: "文本模式裸数学命令与单字符脚标",
			in:   `\text{w.r.t. \theta and x \in \mathbb{R}^n}`,
			want: `\text{w.r.t. $\theta$ and x $\in$ $\mathbb{R}^n$}`,
		},
		{
			name: "纯下标与多字母下标",
			in:   `\text{where B_{i} and D_{max} hold}`,
			want: `\text{where $B_{i}$ and $D_{max}$ hold}`,
		},
		{
			name: "组合上下标与嵌套撇号",
			in:   `\text{values C_{b}^{2} and D_{mm^{\prime}}^{l} are finite}`,
			want: `\text{values $C_{b}^{2}$ and $D_{mm^{\prime}}^{l}$ are finite}`,
		},
		{
			name: "反例：文本模式合法 \\underline 保持原样",
			in:   `\text{\underline{important note}}`,
			want: `\text{\underline{important note}}`,
		},
		{
			name: "已带花括号的 \\text{\\hat{\\alpha}} 正常包裹内层命令",
			in:   `\text{\hat{\alpha}}`,
			want: `\text{$\hat{\alpha}$}`,
		},
		{
			name: "反例：已包 $...$ 与无花括号嵌套命令保持原样",
			in:   `\text{angle $\theta$ and \boldsymbol \mathcal{W}}`,
			want: `\text{angle $\theta$ and \boldsymbol \mathcal{W}}`,
		},
		{
			name: "反例：无花括号重音前缀 \\text{\\hat \\alpha} 与 \\text{\\vec \\alpha} 不拆坏",
			in:   `\text{\hat \alpha and \vec \alpha}`,
			want: `\text{\hat \alpha and \vec \alpha}`,
		},
		{
			name: "反例：无花括号下划线标识符与转义下划线不动",
			in:   `\text{model_v1 and foo\_bar and snake_case_name}`,
			want: `\text{model_v1 and foo\_bar and snake_case_name}`,
		},
		{
			name: "反例：\\ce / \\SI / \\tag / \\url 内不改写",
			in:   `\ce{H_{2}O} + \SI{10^{3}}{m} + \url{https://example.org/x_{1}} \tag{A_{1}}`,
			want: `\ce{H_{2}O} + \SI{10^{3}}{m} + \url{https://example.org/x_{1}} \tag{A_{1}}`,
		},
		{
			name: "反例：长英文词后误接 _{...} 不改写",
			in:   `\text{algorithm_{1} stays intact}`,
			want: `\text{algorithm_{1} stays intact}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := sanitizeTex(tc.in)
			if got != tc.want {
				t.Fatalf("got  %q\nwant %q", got, tc.want)
			}
			if got2, _ := sanitizeTex(got); got2 != got {
				t.Fatalf("not idempotent: %q -> %q", got, got2)
			}
		})
	}
}

func TestTagParenMergeQquadBloatAndNumbering(t *testing.T) {
	t.Run("tag_paren_brace_merge", func(t *testing.T) {
		for _, tc := range []struct{ in, want string }{
			{`u(x) \ge u(y) \tag{\((IC_{1})\}`, `u(x) \ge u(y) \tag{\((IC_{1})\)}`},
			{`a \to b \tag{\((\supset_{L})\}`, `a \to b \tag{\((\supset_{L})\)}`},
			{`a = b \tag{\{1\}}`, `a = b \tag{\{1\}}`},
			{`\frac{a}{b \}`, `\frac{a}{b \}`},
		} {
			got, _ := sanitizeTex(tc.in)
			if got != tc.want {
				t.Errorf("sanitizeTex(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("qquad_bloat_and_commutative_diagram_guard", func(t *testing.T) {
		in := `\begin{array}{l} a = b \qquad \qquad \qquad \qquad \\ \qquad \qquad \qquad \\ \qquad \qquad \qquad \qquad \qquad \qquad c = d \end{array}`
		got, st := sanitizeTex(in)
		if strings.Count(got, `\\`) != strings.Count(in, `\\`) || !strings.Contains(got, `\\ \qquad \qquad \qquad \\`) {
			t.Errorf("spacing-only row must retain its structure: %q", got)
		}
		if !strings.Contains(got, `a = b`) || !strings.Contains(got, `\qquad \qquad c = d`) {
			t.Errorf("unexpected cleaned output: %q", got)
		}
		if st["清除行尾过量 \\qquad"] == 0 || st["收敛行首过量 \\qquad"] == 0 {
			t.Errorf("expected the 2 nonblank-row qquad rules to trigger, got stats=%v", st)
		}
		if got2, _ := sanitizeTex(got); got2 != got {
			t.Errorf("not idempotent: %q vs %q", got, got2)
		}

		diag := `\begin{array}{c} A \longrightarrow B \\ \Big\downarrow \qquad \qquad \qquad \qquad \Big\downarrow \\ C \longrightarrow D \end{array}`
		if gotDiag, _ := sanitizeTex(diag); gotDiag != diag {
			t.Errorf("mid-row commutative diagram qquad was altered:\n in: %q\nout: %q", diag, gotDiag)
		}
	})

	t.Run("resolve_numbering_sequence_and_boundaries", func(t *testing.T) {
		mdSeq := "$$a=1\\tag{15}$$\n\n$$b=2\\tag{1}\\tag{16}$$\n\n$$c=3\\tag{17}$$\n\n$$d=4\\tag{A23}$$\n\n$$e=5\\tag{A}\\tag{A24}$$\n\n$$f=6\\tag{A25}$$\n"
		htmlOut, _ := BuildWithStats(mdSeq, Options{Title: "seq"})
		if strings.Contains(htmlOut, `\tag{1}\tag{16}`) || strings.Contains(htmlOut, `\tag{A}\tag{A24}`) {
			t.Errorf("resolveNumbering did not collapse truncated prefix tag")
		}
		mdNoNeigh := "$$x=1\\tag{1}\\tag{16}$$\n"
		htmlNoNeigh, _ := BuildWithStats(mdNoNeigh, Options{Title: "noneigh"})
		if !strings.Contains(htmlNoNeigh, `\tag{1}\tag{16}`) {
			t.Errorf("should not drop multi-tag without neighbour evidence")
		}

		for _, tc := range []struct {
			name  string
			spans []string
			idx   int
			want  string
		}{
			{
				name:  "预折叠重复前缀",
				spans: []string{`$$a = 1 \tag{44}$$`, `$$b = 2 \tag{4}\tag{4}\tag{45}$$`, `$$c = 3 \tag{46}$$`},
				idx:   1,
				want:  `$$b = 2 \tag{45}$$`,
			},
			{
				name:  "单字母子方程后缀",
				spans: []string{`$$a = 1 \tag{13}$$`, `$$b = 2 \tag{1}\tag{14a}$$`, `$$c = 3 \tag{14b}$$`},
				idx:   1,
				want:  `$$b = 2 \tag{14a}$$`,
			},
			{
				name:  "章节末尾边界",
				spans: []string{`$$a = 1 \tag{5.11}$$`, `$$b = 2 \tag{5}\tag{5.12}$$`, `$$c = 3 \tag{6.1}$$`},
				idx:   1,
				want:  `$$b = 2 \tag{5.12}$$`,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fixes := resolveNumbering(tc.spans)
				if got := fixes[tc.spans[tc.idx]]; got != tc.want {
					t.Fatalf("got %q, want %q", got, tc.want)
				}
			})
		}

		if fixes := resolveNumbering([]string{`$$a = 1 \tag{15}$$`, `$$b = 2 \tag{1}\tag{16}$$`}); len(fixes) != 0 {
			t.Fatalf("unexpected fix without following neighbour: %+v", fixes)
		}

		if fixes := resolveNumbering([]string{`$$a = 1 \tag{5.11}$$`, `$$b = 2 \tag{5}\tag{5.12}$$`, `$$c = 3 \tag{5.20}$$`}); len(fixes) != 0 {
			t.Fatalf("unexpected fix for non-adjacent non-reset successor: %+v", fixes)
		}
	})

	t.Run("sentinel_allows_semantic_brackets", func(t *testing.T) {
		md := `In semantics we write $\llbracket M \rrbracket$ and $⟦M, g⟧ = 1$.`
		doc := Parse(md, Options{NoCoverTitle: true})
		if doc.SpanCount() < 2 {
			t.Fatalf("expected both math spans to be frozen, got SpanCount=%d", doc.SpanCount())
		}
		html := Build(md, Options{NoCoverTitle: true})
		if strings.Contains(html, "⟦M1⟧") || strings.Contains(html, "⟦M2⟧") {
			t.Fatalf("placeholder leaked into HTML: %s", html)
		}
	})
}

func TestTexFixAndChemAuditRegressions(t *testing.T) {
	// 1. \ce{H_2^13CO} 物种内部 _2 不得被误判为下一元素前下标
	if got, expanded, unsup := expandScientific(`\ce{H_2^13CO}`); expanded || !unsup {
		t.Fatalf(`expandScientific(\ce{H_2^13CO}) = (%q, %v, %v), want conservative rejection`, got, expanded, unsup)
	}

	// 2. \text{...} 中的同义/重音单参命令、长词后上标、以及单记号 */'/\prime/+/- 脚标吸收
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`\text{\Breve{x} and \check{y} and \overbar{z} and \textmathcal{A}}`, `\text{$\breve{x}$ and $\check{y}$ and $\overline{z}$ and $\mathcal{A}$}`},
		{`\text{Theorem^{1} holds}`, `\text{Theorem$^{1}$ holds}`},
		{`\text{\theta^* and \theta^\prime and \mathbb{R}^+}`, `\text{$\theta^*$ and $\theta^\prime$ and $\mathbb{R}^+$}`},
		{`\frac{a}\AA + \textcolor{red}\AA + \sqrt[3]\AA`, `\frac{a}{\text{\AA}} + \textcolor{red}{\text{\AA}} + \sqrt[3]{\text{\AA}}`},
		{`\hat{x}\AA`, `\hat{x}\text{\AA}`},
		{`\mathring \mathrm{A} + \(\mathring \mathrm{A}\)`, `\mathring{\mathrm{A}} + \(\mathring{\mathrm{A}}\)`},
		{"\\begin{array}{c}\na \\\\\n[0, 1] \\qquad\\qquad\\qquad\n\\end{array}", "\\begin{array}{c}\na \\\\\n[0, 1] \n\\end{array}"},
		{`\int_{\Omega} _{2}\left(x\right)`, `\int_{\Omega} {}_{2}\left(x\right)`},
	} {
		got, _ := sanitizeTex(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeTex(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got2, _ := sanitizeTex(got); got2 != got {
			t.Errorf("sanitizeTex not idempotent on %q: %q -> %q", tc.in, got, got2)
		}
	}

	// 3. 尾随关系符的连写双下标（a_{1}_{2}\in S）不得伪造空基 {} 且应命中残余损伤检查
	if got, _ := sanitizeTex(`a_{1}_{2}\in S`); got != `a_{1}_{2}\in S` {
		t.Fatalf("fixDoublePreScripts mutated invalid relation target: %q", got)
	}
	if !HasResidualFormulaDamage(`a_{1}_{2}\in S`) {
		t.Fatalf("expected consecutive subscript before relation to trigger residual damage")
	}

	// 4. 独立 \(...\) 内的 \mathring \mathrm{A} 经过前端渲染清洗链路同样被归一化
	html := Build(`Inline \(\mathring \mathrm{A}\) value.`, Options{NoCoverTitle: true})
	if !strings.Contains(html, `\mathring{\mathrm{A}}`) {
		t.Fatalf("expected accent-font normalization in \\(...\\), got HTML:\n%s", html)
	}

	// 5. \text{\href{...%20...}{...}} 保护、同趟别名单参命令分组、$ 后双上标不掩盖、以及 \right\} 不被 \tag 误合并
	for _, tc := range []struct {
		in   string
		want string
	}{
		{`\text{\href{https://example.org/50%20off}{x^{2} \alpha}}`, `\text{\href{https://example.org/50%20off}{x^{2} \alpha}}`},
		{`\overbar\AA + \Breve\AA + \overrightarrow\AA`, `\overline{\text{\AA}} + \breve{\text{\AA}} + \overrightarrow{\text{\AA}}`},
		{`\text{$\theta^{i}$^{j}}`, `\text{$\theta^{i}$^{j}}`},
		{`x = 1 \tag{\( \left\{ a \right\}`, `x = 1 \tag{\( \left\{ a \right\}`},
	} {
		got, _ := sanitizeTex(tc.in)
		if got != tc.want {
			t.Errorf("sanitizeTex(%q) = %q, want %q", tc.in, got, tc.want)
		}
		if got2, _ := sanitizeTex(got); got2 != got {
			t.Errorf("sanitizeTex not idempotent on %q: %q -> %q", tc.in, got, got2)
		}
	}
}
