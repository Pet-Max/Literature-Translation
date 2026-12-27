package typstconv

import (
	"errors"
	"strings"
	"testing"
)

// Typst 公式分类契约：
//   - KaTeX 也不认识的命令和环境 → FormulaRed：三个引擎行为一致，红字源码 + 告警，导出继续；
//   - Typst 自身不支持的（宏定义、展开控制等）→ FormulaUnsupported：默认拒导，兼容开关保留完整源码；
//   - “默认严格模式”不等于“出现任何公式红字就整篇拒导”。
//
// 各引擎的能力边界不同，测试按引擎分别固定预期。

func TestFormulaClassificationContract(t *testing.T) {
	cases := []struct {
		name      string
		tex       string
		wantKind  FormulaKind
		wantInWhy string // Reason 里必须出现的关键词（子串，不写死整句）
	}{
		// KaTeX 不认识的环境：按定义判红，不是“绕过了某条规则”。
		{"tikz", `\begin{tikzpicture}\draw (0,0) -- (1,1);\end{tikzpicture}`, FormulaRed, "现有引擎没有"},
		{"axis", `\begin{axis}\addplot {x^2};\end{axis}`, FormulaRed, "现有引擎没有"},
		{"pgfpicture", `\begin{pgfpicture}\pgfuseimage{a}\end{pgfpicture}`, FormulaRed, "现有引擎没有"},
		{"unknown-env", `\begin{myenv}x + y\end{myenv}`, FormulaRed, "现有引擎没有"},
		{"case-variant-env", `\begin{TikZPicture}\draw (0,0);\end{TikZPicture}`, FormulaRed, "现有引擎没有"},
		{"env-name-with-space", `\begin{ tikzpicture }\draw (0,0);\end{tikzpicture}`, FormulaRed, "现有引擎不接受环境名里的"},
		// KaTeX 不认识的命令。
		{"draw", `\draw (0,0) -- (1,1);`, FormulaRed, "现有引擎没有"},
		{"addplot", `\addplot {x^2};`, FormulaRed, "现有引擎没有"},
		{"abs", `\abs{x}`, FormulaRed, "现有引擎没有"},
		// Typst 自身不支持：宏定义与展开控制。
		{"def", `\def\X{1}\X`, FormulaUnsupported, `自研暂不支持 \def`},
		{"newcommand", `\newcommand{\R}{\mathbb{R}}\R`, FormulaUnsupported, "自研暂不支持"},
		// 已支持的环境照常转换。
		{"aligned", `\begin{aligned}a &= b\\ c &= d\end{aligned}`, FormulaConverted, ""},
		{"align", `\begin{align}a &= b\end{align}`, FormulaConverted, ""},
		{"array", `\begin{array}{cc} a & b\end{array}`, FormulaConverted, ""},
		{"smallmatrix", `\begin{smallmatrix} a & b\\ c & d\end{smallmatrix}`, FormulaConverted, ""},
		{"split", `\begin{split}a &= b\\ &= c\end{split}`, FormulaConverted, ""},
		{"cases", `\begin{cases} a & b\\ c & d\end{cases}`, FormulaConverted, ""},
		{"gather", `\begin{gather}a\\ b\end{gather}`, FormulaConverted, ""},
		{"CD", `\begin{CD}A @>a>> B\end{CD}`, FormulaConverted, ""},
		{"plain", `x^{2} + \frac{a}{b}`, FormulaConverted, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := Formula(tc.tex, true)
			if res.Kind != tc.wantKind {
				t.Fatalf("分类 = %d，应为 %d（原因：%s）", res.Kind, tc.wantKind, res.Reason)
			}
			if tc.wantInWhy != "" && !strings.Contains(res.Reason, tc.wantInWhy) {
				t.Fatalf("原因应包含 %q：%s", tc.wantInWhy, res.Reason)
			}
			// 正常转换一定有产物：普通公式是 Code，自带编号的环境（align、gather）是 Rows。
			if tc.wantKind == FormulaConverted && res.Code == "" && len(res.Rows) == 0 {
				t.Fatal("正常转换应有 Typst 代码")
			}
		})
	}
}

// 行内与行间的分类类别一致（记法可以不同，类别不能变）。
func TestFormulaClassificationSameForInlineAndDisplay(t *testing.T) {
	for _, tex := range []string{
		`\begin{tikzpicture}\draw (0,0);\end{tikzpicture}`,
		`\abs{x}`,
		`\def\X{1}\X`,
		`\begin{aligned}a &= b\end{aligned}`,
	} {
		display, inline := Formula(tex, true), Formula(tex, false)
		if display.Kind != inline.Kind {
			t.Fatalf("%s：行间 %d 与行内 %d 类别不一致（按现状记录，不改产品）", tex, display.Kind, inline.Kind)
		}
	}
}

// 文档层的契约：TikZ 这类公式不拦导出；\def 默认拒导、兼容开关保留源码；兼容开关不掩盖缺图等阻断。
func TestFormulaClassContractAtDocumentLevel(t *testing.T) {
	tikzMD := "# 标题\n\n$$\\begin{tikzpicture}\\draw (0,0) -- (1,1);\\end{tikzpicture}$$\n\n正文 END42。\n"
	res, err := Convert(tikzMD, DocOptions{})
	if err != nil {
		t.Fatalf("KaTeX 也不认识的公式不应让 Typst 默认模式拒导: %v", err)
	}
	if res.Stats.FormulaErrors != 1 || res.Stats.FormulaFallbacks != 0 {
		t.Fatalf("应记 1 条红字公式、0 条兼容回退: %+v", res.Stats)
	}
	if !strings.Contains(res.Typst, "#formulaerror(") || strings.Contains(res.Typst, "公式未排版") || !strings.Contains(res.Typst, "END42") {
		t.Fatalf("应以红字源码输出并继续导出:\n%s", res.Typst)
	}

	defMD := "# 标题\n\n$$\\def\\X{1}\\X + x$$\n\n正文 END42。\n"
	var ce *ConvertError
	if _, err := Convert(defMD, DocOptions{}); !errors.As(err, &ce) || ce.Kind != FormulaUnsupported {
		t.Fatalf("Typst 自身不支持的公式在默认模式下应拒导: %v", err)
	}
	res, err = Convert(defMD, DocOptions{FormulaFallback: true})
	if err != nil {
		t.Fatalf("兼容模式应继续导出: %v", err)
	}
	if res.Stats.FormulaFallbacks != 1 || !strings.Contains(res.Typst, "公式未排版") || !strings.Contains(res.Typst, `\def`) || !strings.Contains(res.Typst, "END42") {
		t.Fatalf("兼容模式应保留完整源码并醒目标记:\n%s", res.Typst)
	}

	sentinel := errors.New("missing image")
	opt := DocOptions{FormulaFallback: true, ResolveImage: func(string) (ImageResolved, error) { return ImageResolved{}, sentinel }}
	if _, err := Convert(defMD+"![](gone.jpg)\n", opt); !errors.Is(err, sentinel) {
		t.Fatalf("兼容开关不得掩盖缺图等阻断: %v", err)
	}
}
