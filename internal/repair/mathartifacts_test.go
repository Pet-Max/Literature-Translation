// mathartifacts_test.go — 数学区伪影归一规则回归与误伤边界锁定
// （同位素 ^{40}Ca⁺、尾注 ^{,9}/^{9}、math 外伪影、行间公式伪上标豁免）。
package repair

import (
	"strings"
	"testing"
)

// TestMathArtifacts_Cases 验证各条数学区规则的典型退化形态与恢复结果。
func TestMathArtifacts_Cases(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		// 间距宏裂开（含 \ : / \ , / \ ; / \ ! 以及奇数反斜杠 \\\ :）
		{"间距宏", "$T _ { C } = 3 . 4 \\ : \\mathrm { mK }$", "$T _ { C } = 3 . 4 \\: \\mathrm { mK }$"},
		{"逗号分号负间距", "$a \\ , b \\ ; c \\ ! d$", "$a \\, b \\; c \\! d$"},
		{"奇数反斜杠保留换行", "$$a \\\\\\ : b$$", "$$a \\\\\\: b$$"},
		// 引用撕裂（点在 math 内/外两种变体）
		{"带内点引用", "from $\\operatorname { E q . }$ . (3) accounting", "from Eq. (3) accounting"},
		{"点在外引用", "of $\\operatorname { E q } .$ . (2) does", "of Eq. (2) does"},
		{"无编号引用", "per $\\operatorname { E q . }$ below", "per Eq. below"},
		// 伪上标（整段文本被误包装为上标）
		{"伪上标", "amplitude of $^ { 4 \\mathrm { V } , }$ we", "amplitude of 4 V, we"},
		{"分号收尾伪上标", "noise of $^ { 2 \\mathrm { mW } ; }$ then", "noise of 2 mW; then"},
		// 双句读去重：逗号既被包进伪上标又落在 math 外
		{"双逗号去重", "amplitude of $^ { 4 \\mathrm { V } , }$ , we calculate", "amplitude of 4 V, we calculate"},
		// 公式后冗余下标残片
		{"冗余残片", "$\\bar { n } _ { \\mathrm { r } } = k _ { B } T / \\hbar \\omega _ { i }$ <sub>r</sub> 随",
			"$\\bar { n } _ { \\mathrm { r } } = k _ { B } T / \\hbar \\omega _ { i }$ 随"},
		{"裸下标残片", "where $E _ { kin }$ <sub>kin</sub> is", "where $E _ { kin }$ is"},
		// 无外层花括号的重音+字体宏（如埃斯特朗单位 \mathring \mathrm { A }）
		{"重音字体宏", `$0 . 7 \pm 0 . 2 \mathring \mathrm { A }$`, `$0 . 7 \pm 0 . 2 \mathring{\mathrm { A }}$`},
		{"紧凑无空格重音字体宏", `$$\hat\mathbf{x} + \bar\mathcal{F}$$`, `$$\hat{\mathbf{x}} + \bar{\mathcal{F}}$$`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			st := Stats{}
			if got := fixMathArtifacts(c.in, &st); got != c.want {
				t.Fatalf("\n got: %s\nwant: %s", got, c.want)
			}
			if st.MathFix == 0 {
				t.Fatal("命中应计入 MathFix")
			}
		})
	}
}

// TestMathArtifacts_Boundaries 误伤边界：合法结构必须原样通过。
func TestMathArtifacts_Boundaries(t *testing.T) {
	st := Stats{}
	keep := []string{
		"$2^{66}$ and $x^{99}$",
		"$2^ { 6 6 }$ and $x^ { 9 9 }$",
		// 同位素记法：^{40}Ca⁺ 是真实上标（非句读结尾，伪上标还原不触发）
		"a single $^ { 4 0 } \\mathrm { { \\bar { C } a } ^ { + } }$ ion",
		// 尾注号：逗号在头（^{,9}）与单数字（^{9}）都不是伪上标形态
		"$\\eta ^ { , 9 }$ and referenced$^ { 9 }$ here",
		// math 外的伪影字符不处理，真实次幂也不能仅凭数字形态误改。
		"plain \\ : text and 之外的 ^ { 6 6 } 不动",
		// 伪上标仅限行内：行间公式豁免
		"$$^ { 4 \\mathrm { V } , }$$",
		// 非重复下标：前式没有该下标时残片保留
		"$\\omega _ { i }$ <sub>r</sub> 保持",
		// 偶数反斜杠换行后标点、文本宏参数（含 \tag 及内部 % } 注释）、% 注释与 \verb（含多字节分隔符）内的 \ : / \ , 均保持不变
		`$a \\ : b$`,
		"$$a \\\\ , b$$",
		`$\text{case \ , 1} + \operatorname{Eq \ : 2} + \tag{Eq.\ : 1}$`,
		"$$\n\\text{x % }\ncase \\ , 1}\n$$",
		"$$\n% \\ : \\ ,\nx = 1\n$$",
		`$\verb|\ ,| + \verb§ \ : § + x`,
		// 已带外层花括号、公式外文本、% 注释（含 % 隔开重音与字体宏）与 \verb（含多字节分隔符）内的内容均保持不变
		`$0 . 7 \pm 0 . 2 \mathring{\mathrm { A }}$`,
		`plain \mathring \mathrm { A } outside math`,
		`$\dotfill + \widehat{AB}$`,
		"$$\n% \\hat \\mathrm{A}\nx = 1\n$$",
		"$$\n\\hat % comment\n\\mathrm{A}\n$$",
		`$\verb|\hat \mathrm{A}| + \verb§\hat \mathrm{A}§ + x`,
	}
	for _, s := range keep {
		if got := fixMathArtifacts(s, &st); got != s {
			t.Fatalf("误伤:\n in: %s\ngot: %s", s, got)
		}
	}
	if st.MathFix != 0 {
		t.Fatalf("边界用例不应计数，MathFix = %d", st.MathFix)
	}
}

// TestCalibrateMathArtifacts 端到端：伪影归一在符号层后、词级修复前生效，
// 词级修复不得破坏其结果（公式在词级阶段冻结）。
func TestCalibrateMathArtifacts(t *testing.T) {
	orig := "The temperature of the ion is 3.4 mK. See the equation above."
	in := "The temperature is $T _ { C } = 3 . 4 \\ : \\mathrm { mK }$ and from $\\operatorname { E q . }$ . (3) we get it."
	res, err := Calibrate(in, orig, Options{Spelling: true, Symbols: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(res.Text, `3 . 4 \: \mathrm { mK }`) {
		t.Fatalf("间距宏归一未生效: %s", res.Text)
	}
	if !strings.Contains(res.Text, "Eq. (3)") {
		t.Fatalf("公式引用还原未生效: %s", res.Text)
	}
}

func TestSymbolsOffPreservesMathWithSpellingOn(t *testing.T) {
	in := "Different $T = 3 \\ : 4$ and $2^{66}$ and $x^{99}$ here."
	got, err := Calibrate(in, "Different T and here.", Options{Spelling: true, Symbols: false})
	if err != nil {
		t.Fatal(err)
	}
	for _, formula := range []string{"$T = 3 \\ : 4$", "$2^{66}$", "$x^{99}$"} {
		if !strings.Contains(got.Text, formula) {
			t.Fatalf("math changed with symbols off: %s", got.Text)
		}
	}
	if got.Stats.MathFix != 0 || got.Stats.Display != 0 {
		t.Fatal(got.Stats)
	}
}

func TestSymbolsOnPreservesLegitimatePowers(t *testing.T) {
	in := "The powers $2^{66}$ and $x^{99}$ are exact."
	got, err := Calibrate(in, in, Options{Symbols: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, formula := range []string{"$2^{66}$", "$x^{99}$"} {
		if !strings.Contains(got.Text, formula) {
			t.Fatalf("legitimate power changed: %s", got.Text)
		}
	}
}
