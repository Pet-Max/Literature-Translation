package render

import "testing"

// texfix.go 的规则锁定测试：覆盖恒等性（合法公式逐字节不变）、
// 等价性（每条规则的精确输出）与幂等性（清洗两次 = 清洗一次）。

// mustSame 断言清洗后逐字节相同（不命中任何规则的输入）。
func mustSame(t *testing.T, tex string) {
	t.Helper()
	out, stats := sanitizeTex(tex)
	if out != tex {
		t.Fatalf("恒等性破坏:\n  入: %q\n  出: %q\n  命中: %v", tex, out, stats)
	}
	if len(stats) != 0 {
		t.Fatalf("合法公式不应命中规则: %q → %v", tex, stats)
	}
}

func mustEq(t *testing.T, in, want string) {
	t.Helper()
	out, _ := sanitizeTex(in)
	if out != want {
		t.Fatalf("规则输出不符:\n  入:  %q\n  出:  %q\n  期:  %q", in, out, want)
	}
	// 幂等：清洗两次输出一致。首个 \tag 参数内嵌 \tag 的形态按设计
	// 保留内层（交由降级），二次清洗会再命中多 \tag 规则但输出不变，
	// 故只断言输出收敛，不断言统计归零。
	out2, _ := sanitizeTex(out)
	if out2 != out {
		t.Fatalf("幂等性破坏:\n  一次: %q\n  两次: %q", out, out2)
	}
}

func TestIdentityValidFormulas(t *testing.T) {
	cases := []string{
		`x ^ { 2 } + y ^ { 2 } = z ^ { 2 }`,
		`\left( x + y \right) ^ { 2 }`,
		`\left\{ x \right\}`,
		`\left. x \right| _ { 0 }`,
		`\left\langle \psi | \phi \right\rangle`,
		`\rightarrow \leftarrow \leftrightarrow`,
		`\begin{array}{c} a & b \\ c & d \end{array}`,
		`\begin{array}{r} { a } \\ { b } \end{array}`,
		`\begin{aligned} x &= 1 \\ y &= 2 \end{aligned}`,
		`a \tag {12.2.36}`,                 // 单 \tag 合法，原样保留
		`\tag{\( \sigma _ { 1 } \)}`,       // \tag 参数含嵌套括号（整词与括号感知）
		`\int \limits _ { 0 } ^ { \pi } f`, // \limits 在运算符后合法
		`\int \nolimits _ { a } ^ { \infty }`,
		`\mathbb { R } \boldsymbol { x } \pmb { y }`,
		`c _ { 1 } , \dots , c _ { N }`,
		`\begin{array}{c} a \cr b \end{array}`, // \cr 是数组行终止符，不剥
		`100\% \& \text{fine}`,                 // \& 控制符号不受孤立 & 规则影响
	}
	for _, c := range cases {
		mustSame(t, c)
	}
}

func TestSynonymCommands(t *testing.T) {
	mustEq(t, `c _ { 1 } , \hdots , c _ { N }`, `c _ { 1 } , \dots , c _ { N }`)
	mustEq(t, `\int \displaylimits _ { a } ^ { \infty }`, `\int \limits _ { a } ^ { \infty }`)
	// 整词边界：\hdotsx 不是 \hdots
	mustSame(t, `\hdotsx`)
	mustSame(t, `\displaylimitsx`)
}

func TestNullCommands(t *testing.T) {
	mustEq(t, `\mathrm { x \normalfont ~ ) }`, `\mathrm { x  ~ ) }`)
	mustEq(t, `\noindent x ^ { 2 }`, ` x ^ { 2 }`)
	mustEq(t, `a \medskip b`, `a  b`)
}

func TestMultiTag(t *testing.T) {
	mustEq(t, `x\tag{5}\tag{5}`, `x\tag{5}`)
	mustSame(t, `a \tag{12.2.1} \\ b \tag{12.2.2}`)
	// 编号不一致时，保留原文，由渲染器报告冲突。
	mustSame(t, `x \tag {\( \sigma \)} + y \tag{2}`)
	// 首个 \tag 的参数内嵌另一个 \tag：参数整体保留（内层 tag 随之保留），
	// 不能删除后续编号或重复处理内层参数。
	mustSame(t, `\tag{a \tag{b}} + c \tag{d}`)
}

func TestEnvironmentAlignment(t *testing.T) {
	// \end 与栈顶 \begin 名字错配 → 对齐
	mustEq(t, `\begin{array} { c } { x } \end{bmatrix}`,
		`\begin{array} { c } { x } \end{array}`)
	// 正确嵌套不受影响
	mustSame(t, `\begin{array}{c} \begin{bmatrix} 1 \\ 2 \end{bmatrix} \end{array}`)
	// 孤立 \end 剥除
	mustEq(t, `x + y \end{array}`, `x + y `)
	// \end{ } 参数含乱码（MinerU 产物 \end{\right.array}）→ 对齐栈顶
	mustEq(t, `\begin{array}{c} x \end{ \right.array }`,
		`\begin{array}{c} x \end{array}`)
}

func TestLeftRightPairing(t *testing.T) {
	// 未闭合 \left：剥命令保裸定界符
	mustEq(t, `a \left( b + c`, `a ( b + c`)
	mustEq(t, `\left\{ x`, `\{ x`)
	mustEq(t, `\left\langle x`, `\langle x`)
	// 孤立 \right：对称剥命令保裸定界符
	mustEq(t, `x \right| ^ { 2 }`, `x | ^ { 2 }`)
	// 交叉重叠形态：未闭合 \left 后紧随其他结构 token 时不得发生编辑区间重叠 panic
	mustEq(t, `\left \left ( x`, ` ( x`)
	mustEq(t, `\begin{array}{c} \left \end{foo}`, `\begin{array}{c}  \end{array}`)
	mustEq(t, `\left & x`, `  x`)
	mustEq(t, `\right \end{foo}`, ` `)
	// 剥除不可拼接成新命令：前面紧邻命令字母、后面紧邻字母时保留分隔空格
	mustEq(t, `\lef\left t`, `\lef t`)
	mustEq(t, `\lef\normalfont t`, `\lef t`)
	// \\ 为转义换行符，\\tag 与 \\normalfont 不是 \tag/\normalfont 命令
	mustSame(t, `\\tag\\tag\\\\\&tag000`)
	mustSame(t, `\\normalfont x`)
	// 先开先合的栈式配对：正常配对不受影响
	mustSame(t, `\left[ \left( x \right) \right]`)
	// 级联剥离场景（孤立 & 或嵌套 \end 被清掉后暴露出的新 \end{}）应一次收敛且幂等
	mustEq(t, `\end&{}`, ``)
	mustEq(t, `\end\end{}{}`, ``)
}

func TestStrayAmpersand(t *testing.T) {
	// 环境外的孤立 & 非法（KaTeX 实证抛错），剥除
	mustEq(t, `a & b`, `a  b`)
	mustEq(t, `\text { a & b }`, `\text { a  b }`)
	// \& 是控制符号（分词阶段整体消费），不受影响
	mustSame(t, `Q \& A`)
	// 环境内的 & 是合法列分隔符
	mustSame(t, `\begin{array}{cc} a & b \end{array}`)
}

func TestRealDamagedSamples(t *testing.T) {
	// 真实损伤样本（扫描教材 MinerU 提取产物，逐条真机 KaTeX 验证过）：
	// 未闭合 \left 在数组内——数组结构保留，\left 转裸括号
	mustEq(t, `\begin{array} { r } { \left( x + y } \end{array}`,
		`\begin{array} { r } { ( x + y } \end{array}`)
	// 生造词 \equivq 不修（目标不唯一：可能是 \equiv 或 "\equiv q"），
	// 原样保留走渲染降级——等价性门禁的边界样本
	mustSame(t, `\hat { I } _ { j } \equivq`)
}

func TestFixerAggregation(t *testing.T) {
	fx := &texFixer{stats: TexFixStats{}}
	fx.fix(`a \hdots b`)
	fx.fix(`c \hdots d`)
	// 无命中公式不进 affected 口径
	fx.fix(`x ^ { 2 }`)
	if got := fx.stats["映射 \\hdots→\\dots"]; got != 2 {
		t.Fatalf("命中次数口径不符: %v", fx.stats)
	}
	if fx.affected != 2 {
		t.Fatalf("受影响公式数口径不符: %d", fx.affected)
	}
	// nil fixer：清洗照常执行，不panic
	var nilFixer *texFixer
	if out := nilFixer.fix(`a \hdots b`); out != `a \dots b` {
		t.Fatalf("nil fixer 清洗失败: %q", out)
	}
	// 零值 fixer：stats 惰性初始化，清洗照常执行
	zf := &texFixer{}
	zf.fix(`a \hdots b`)
	if zf.stats["映射 \\hdots→\\dots"] != 1 || zf.affected != 1 {
		t.Fatalf("零值 fixer 统计异常: %v / %d", zf.stats, zf.affected)
	}
}

func TestMultiTagPerRowAndStarred(t *testing.T) {
	// KaTeX 0.16.22 实测支持逐行 \tag / \tag* 的全部 6 个顶层环境
	for _, env := range []string{"align", "align*", "gather", "gather*"} {
		in := `\begin{` + env + `}a=1\tag{1}\\b=2\tag*{2}\end{` + env + `}`
		mustSame(t, in)
	}
	for _, env := range []string{"alignat", "alignat*"} {
		in := `\begin{` + env + `}{2}a&=1&c&=3\tag{1}\\b&=2&d&=4\tag*{2}\end{` + env + `}`
		mustSame(t, in)
	}
	// 同行不同编号也不得擅自取舍。
	mustSame(t, `\begin{align}a&=1\tag{1}\tag*{2}\\b&=2\tag{3}\end{align}`)

	// \left(...\\...\right) 与花括号内的 \\ 不开启新的 align 行
	mustSame(t, `\begin{align}\left(a\tag{1}\\b\tag{2}\right)\\c&=3\tag{3}\end{align}`)

	// 不支持的多编号交给渲染器报告。
	for _, env := range []string{"aligned", "gathered", "split", "equation", "equation*"} {
		in := `\begin{` + env + `}a=1\tag{1}\\b=2\tag{2}\end{` + env + `}`

		mustSame(t, in)
	}
	mustSame(t, `\begin{array}{l}a=1\tag{1}\\b=2\tag{2}\end{array}`)

	// \tag* 去重不得残留 *{2}；转义花括号不干扰参数匹配；注释与 \verb 跳过
	mustSame(t, `a \tag*{1} + b \tag*{2}`)
	mustSame(t, `a \tag{\{1\}} + b \tag{2}`)
	mustSame(t, "% \\tag{1}\na \\tag{2}")
	mustSame(t, `\verb|\tag{1}| + a \tag{2}`)
}

func TestScopedLeftRightAndLexerGuards(t *testing.T) {
	// 跨环境/分组错配（S4）：按作用域隔离后救回，不留下孤立 `.`
	mustEq(t, `\left\{ \begin{array}{l} x \right\} \end{array}`,
		`\{ \begin{array}{l} x \} \end{array}`)
	mustEq(t, `\begin{array}{r} { \left. x } \end{\right.array}`,
		`\begin{array}{r} {  x } \end{array}`)
	mustEq(t, `x \right. + \left. y`, `x  +  y`)
	mustEq(t, `\bgroup \left( x \egroup \right)`, `\bgroup ( x \egroup )`)
	mustEq(t, `\begingroup \left[ x \endgroup \right]`, `\begingroup [ x \endgroup ]`)
	mustEq(t, `\begin{array}{cc}\left(a & b\right)\end{array}`,
		`\begin{array}{cc}(a & b)\end{array}`)

	// KaTeX 接受的合法跨行/子环境/成对不可见定界符/中分隔符必须逐字节不变
	for _, valid := range []string{
		`\left(a\\b\right)`,
		`\begin{array}{c}\left(a\\b\right)\end{array}`,
		`\begin{array}{c}\left(a\cr b\right)\end{array}`,
		`\left(\begin{array}{c}a\\b\end{array}\right)`,
		`\left. x \right|`,
		`\left\{ x \middle| y \right\}`,
		`\left\{ x \middle| y`, // 含 \middle 的未闭合 \left 保守不动
		`\def\R{\right)}\left( x \R`,
		`\verb|\normalfont \hdots & \left. \bm|`,
		"% \\normalfont \\left(\nx + y",
		`\href{https://example.invalid/?a=1&b=2\normalfont}{link}`,
	} {
		mustSame(t, valid)
	}

	// 词法级 \bm / \pmb 改写，不误改 \\bm、\verb、注释与原样参数
	if got := rewriteBoldCmds(`a \\bm+x + \bm{v} + \pmb{w} + \verb|\bm|`); got != `a \\bm+x + \boldsymbol{v} + \boldsymbol{w} + \verb|\bm|` {
		t.Fatalf("rewriteBoldCmds mismatch: %q", got)
	}
	if got := rewriteBoldCmds("% \\bm{a}\n\\href{https://example.invalid/\\bm}{\\bm{b}}"); got != "% \\bm{a}\n\\href{https://example.invalid/\\bm}{\\boldsymbol{b}}" {
		t.Fatalf("rewriteBoldCmds raw/comment mismatch: %q", got)
	}

	// 独立顶层编号环境互不污染；宏定义保守跳过 tag 去重与 & 删除；URL 内 % 不截断
	for _, keep := range []string{
		`\begin{align}a&=b\tag{1}\end{align}\begin{align}c&=d\tag{2}\end{align}`,
		`\begin{gather}a=1\tag{1}\end{gather}\begin{gather}b=2\tag{2}\end{gather}`,
		`\begin{align}a&=1\tag{1}\end{align}\begin{equation}b=2\tag{2}\end{equation}`,
		`\begin{equation}a=1\tag{1}\end{equation}\begin{equation}b=2\tag{2}\end{equation}`,
		`\begin{align}a&=1\tag{1}\end{align} + x\tag{2}`,
		`\def\foo{\tag{unused}}x\tag{real}`,
		`\def\a{&}\begin{matrix}1\a2\end{matrix}`,
		`\url{a%b} + x \tag{1}`,
		`\href{a%b}{x}`,
	} {
		mustSame(t, keep)
	}
	// 非独立环境中的冲突也保留。
	mustSame(t, `\begin{aligned}a&=1\tag{1}\end{aligned}\begin{aligned}b&=2\tag{2}\end{aligned}`)

	mustSame(t, `x\tag{1} + \begin{align}a&=2\tag{2}\end{align}`)

	// \TextOrMath 未生效分支跳过、\verb@...@ 整体保护及 \tag 与 * 间换行/注释处理
	mustSame(t, `\TextOrMath{\tag{ghost}}{x}\tag{real}`)
	mustSame(t, `\text{\TextOrMath{a}{x\tag{ghost}}}\tag{real}`)
	if got := rewriteBoldCmds(`\TextOrMath{\bm{a}}{\bm{b}} + \text{\TextOrMath{\bm{c}}{d}}`); got != `\TextOrMath{\bm{a}}{\boldsymbol{b}} + \text{\TextOrMath{\boldsymbol{c}}{d}}` {
		t.Fatalf("TextOrMath bold rewrite mismatch: %q", got)
	}
	mustSame(t, `\verb@\tag{1} \normalfont & \bm@ + x\tag{2}`)
	mustSame(t, "a \\tag*{1} + b \\tag % c\n*{2}")
}

func TestNumberingNeedsBothNeighbours(t *testing.T) {
	const eq = `$$x\tag {3}\tag{34.5.8}$$`
	const prev = `$$a\tag{34.5.7}$$`
	const next = `$$b\tag{34.5.9}$$`
	for _, md := range []string{eq, prev + "\n\n" + eq, eq + "\n\n" + next, next + "\n\n" + eq + "\n\n" + prev} {
		d := Parse(md, Options{})
		if _, tex := d.TeX(eq); tex != `x\tag {3}\tag{34.5.8}` {
			t.Errorf("guess without evidence: %s", tex)
		}
	}
	d := Parse(prev+"\n\n"+eq+"\n\n"+next, Options{})
	_, tex := d.TeX(eq)
	_, plain := d.TeXNoStats(eq)
	if tex != `x\tag{34.5.8}` || tex != plain || d.fx.affected != 1 {
		t.Errorf("numbering %s plain %s affected %d", tex, plain, d.fx.affected)
	}
}

func TestRestrictedFormulaNotice(t *testing.T) {
	for _, tex := range []string{`\verb|\href{x}{y}|`, `\TextOrMath{\htmlClass{a}{b}}{x}`, `\hrefx`, `x % \url{https://example.invalid}`} {
		if restrictedTeX(tex) {
			t.Errorf("unexpected notice for %q", tex)
		}
	}
	_, st := BuildWithStats(`# $\href{x}{y}$

$\includegraphics{image.jpg} + \htmlClass{z}{w}$`, Options{})
	if st.RestrictedFormulas != 2 {
		t.Fatalf("notice count: %+v", st)
	}
}
