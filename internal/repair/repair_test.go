package repair

import (
	"strings"
	"testing"
)

// both 全开：绝大多数用例验证的是完整校准链路的行为。
var both = Options{Spelling: true, Symbols: true}

func testVocab() map[string]struct{} {
	words := []string{
		"different", "diffusion", "timescales", "configuration", "short", "and",
		"long", "time", "domain", "one", "to", "the", "bounded", "behavior",
		"steady", "state", "fluctuations", "observable", "power", "spectral",
		"density", "entropy", "production", "equilibrium", "maxwell", "however",
		"research", "arch", "there", "here",
	}
	vocab := make(map[string]struct{}, len(words))
	for _, w := range words {
		vocab[w] = struct{}{}
	}
	return vocab
}

func TestMarkdown(t *testing.T) {
	vocab := testVocab()
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"ff丢字母", "the diferent timescales", "the different timescales"},
		{"ff丢字母2", "difusion matrix", "diffusion matrix"},
		{"大小写保留", "Diferent results", "Different results"},
		{"粘连拆分", "the timedomain behavior", "the time domain behavior"},
		{"连字丢段", "one-toone relation", "one-to one relation"},
		{"相邻合并", "the configura tion file", "the configuration file"},
		{"正确词不动", "the diffusion process", "the diffusion process"},
		{"大写正确词不动", "Short and long", "Short and long"},
		{"公式保护", "given by $S^{z}(\\omega)$ difusion", "given by $S^{z}(\\omega)$ diffusion"},
		{"代码块保护", "```py\n\tdiferent\n```\ndifusion", "```py\n\tdiferent\n```\ndiffusion"},
		{"伪闭围栏尾随文字仍是代码", "```py\n\tdiferent\n``` difusion", "```py\n\tdiferent\n``` difusion"},
		{"标签保护", "<sup>1</sup> difusion", "<sup>1</sup> diffusion"},
		{"the re 不误合并", "the re mark", "the re mark"}, // re 在词表?不在;the+re: the∈词表→不合并;re→无候选→不动
		{"误合并防护", "the arch ive", "the arch ive"},     // arch∈词表→不合并进 there
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Markdown(c.in, vocab)
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != c.want {
				t.Errorf("got %q want %q (stats: %+v)", got.Text, c.want, got.Stats)
			}
		})
	}
}

func TestEditDistanceLE1(t *testing.T) {
	if !editDistanceLE1("diferent", "different") {
		t.Error("插入 f 应为距离1")
	}
	if !editDistanceLE1("diferent", "diferents") {
		t.Error("尾部插入应为距离1")
	}
	if editDistanceLE1("abc", "abc") {
		t.Error("相同词距离为0")
	}
	if editDistanceLE1("abc", "abcdx") {
		t.Error("距离2应拒绝")
	}
}

func TestHyphenJoinVocab(t *testing.T) {
	// 原文带连字符断行时，碎片不得进词表；拼接词必须进词表；
	// 悬挂连字符（两段各自成词）必须保持分离，不得制造假词
	orig := ("The thermodynamic uncer-\ntainty relation yields a proper result-\ning flow " +
		"configu-\nration. The short-\nand long-time behavior. " +
		"The short is short, and the domain is a domain.")
	vocab := BuildVocab(orig)
	for _, frag := range []string{"uncer", "tainty", "configu", "ration", "shortand", "timedomain"} {
		if _, ok := vocab[frag]; ok {
			t.Errorf("碎片/假词 %q 不应进词表", frag)
		}
	}
	for _, w := range []string{"uncertainty", "resulting", "configuration", "proper", "short", "and", "domain"} {
		if _, ok := vocab[w]; !ok {
			t.Errorf("词 %q 应在词表中", w)
		}
	}
	// 用该词表校准一段含同样损伤的 MD
	md := "the uncer tainty of the result ing flow configura tion space"
	got, err := Markdown(md, vocab)
	if err != nil {
		t.Fatal(err)
	}
	want := "the uncertainty of the resulting flow configuration space"
	if got.Text != want {
		t.Errorf("got %q want %q", got.Text, want)
	}
}

func TestRealWorldSamples(t *testing.T) {
	// 模拟 MinerU 真实输出的句子
	vocab := testVocab()
	vocab["reveal"] = struct{}{}
	vocab["influence"] = struct{}{}
	in := "can reveal the influence of diferent timescales"
	got, _ := Markdown(in, vocab)
	if !strings.Contains(got.Text, "different") {
		t.Errorf("真实句样例未修复: %q", got.Text)
	}
}

// ---------------------------------------------------------------- Calibrate

// symOrig 模拟物理文献的原文文本层（⟨⟩/→/“” 为原始 PDF 文本层 Unicode 符号），
// 供符号修复与上下文锚定做锚点。
const symOrig = "with eigenstates |00⟩, |01⟩, |10⟩, |11⟩ and the basis {|0⟩, |1⟩}. " +
	"Denote projectors as operators in the joint basis. " +
	"the role of the generating function pq(i → f) and a transition i → f follows. " +
	"where “+c.c.” is shorthand. the standard fluctuation theorem. " +
	"quasiprobability approaches offer a natural framework. " +
	"engineered via controlled driving fields. This yields the matrix-element identity. " +
	"A nonzero correction quantities the deviation from the classical symmetry relation. " +
	"The off-diagonal elements are parametrized. " +
	"the proposed scheme offers a realistic route."

func TestBuildVocabLigatures(t *testing.T) {
	// CM 字体连字码点必须还原后再建词表，否则词表被词碎片毒化
	orig := "the eﬀects and diﬀerence of ﬁelds are suﬃcient"
	vocab := BuildVocab(orig)
	for _, w := range []string{"effects", "difference", "fields", "sufficient"} {
		if _, ok := vocab[w]; !ok {
			t.Errorf("词 %q 应在词表", w)
		}
	}
	for _, frag := range []string{"ects", "erence", "elds", "ficient"} {
		if _, ok := vocab[frag]; ok {
			t.Errorf("碎片 %q 不应在词表", frag)
		}
	}
}

func TestCalibrateSymbols(t *testing.T) {
	md := "with eigenstates |00i, |01i and the basis {|0i, |1i}. " +
		"Denote projectors as $\\Pi _ { i } = \\left| i \\right. \\left. i \\right|$ in the joint basis. " +
		"the generating function $p _ { q } ( i  f )$ and a transition $i  f$ follows. " +
		"where $^ { 6 6 } + \\mathrm { c . c . } ^ { , 9 }$ is shorthand. the standard fluctuation the orem."
	got, err := Calibrate(md, symOrig, both)
	if err != nil {
		t.Fatal(err)
	}
	want := "with eigenstates |00⟩, |01⟩ and the basis {|0⟩, |1⟩}. " +
		"Denote projectors as $\\Pi _ { i } = \\left| i \\rangle\\langle i \\right|$ in the joint basis. " +
		"the generating function $p _ { q } ( i \\to f )$ and a transition $i \\to f$ follows. " +
		"where “+c.c.” is shorthand. the standard fluctuation theorem."
	if got.Text != want {
		t.Errorf("got:\n%s\nwant:\n%s", got.Text, want)
	}
	if got.Stats.Syms != 8 { // 4 ket + 1 rightleft + 2 箭头 + 1 引号
		t.Errorf("Syms = %d, want 8 (details: %v)", got.Stats.Syms, got.Stats.Details)
	}
	if got.Stats.Ctx != 0 {
		t.Errorf("Ctx = %d, want 0", got.Stats.Ctx)
	}
}

func TestCalibrateContext(t *testing.T) {
	// 真词损伤（over/yields/of）由上下文锚定修复；合法 "This yields" 与
	// 原文自身的 "quantities"（原稿笔误）不得改动；"of fers" 走合并规则
	md := "quasiprobability approaches over a natural framework. " +
		"engineered via controlled driving yields. " +
		"This yields the matrix-element identity. " +
		"A nonzero correction quantities the deviation from the classical symmetry relation. " +
		"The of-diagonal elements are parametrized. " +
		"the proposed scheme of fers a realistic route."
	got, err := Calibrate(md, symOrig, both)
	if err != nil {
		t.Fatal(err)
	}
	// "of-diagonal" 不再修复：功能词源词一律不替换（of→off 的放行通道
	// 同样会产出 of→ofy、and→andv 类误改词条，证据权衡后整体关停），真词
	// 损伤修复保留非功能词形态（over→offer、yields→fields）
	want := "quasiprobability approaches offer a natural framework. " +
		"engineered via controlled driving fields. " +
		"This yields the matrix-element identity. " +
		"A nonzero correction quantities the deviation from the classical symmetry relation. " +
		"The of-diagonal elements are parametrized. " +
		"the proposed scheme offers a realistic route."
	if got.Text != want {
		t.Errorf("got:\n%s\nwant:\n%s", got.Text, want)
	}
	if got.Stats.Ctx != 2 || got.Stats.Merged != 1 {
		t.Errorf("Ctx = %d, Merged = %d, want 2/1 (details: %v)", got.Stats.Ctx, got.Stats.Merged, got.Stats.Details)
	}
}

func TestCalibrateNoAnchor(t *testing.T) {
	// 原文无锚的符号与无法对齐的词一律不动
	md := "with eigenstates |99i and |xXi. totally unrelated words here"
	got, err := Calibrate(md, "no anchors in this text at all", both)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != md {
		t.Errorf("原文无锚不得改动: %q", got.Text)
	}
}

func TestArrowContextAnchor(t *testing.T) {
	// 箭头回填需要散文上下文锚：短 token 的 "1→2" 在原文里太常见，
	// 公式两侧的词必须在原文命中位置附近按序出现才回填 \to
	orig := "in table rows 1 → 2 mapping shifts down. nothing else matters here at all"
	// 正例：上下文词在原文命中位置附近按序出现 → 回填
	md1 := "in table rows $x _ { 1  2 }$ mapping shifts down. nothing else matters here at all"
	got1, err := Calibrate(md1, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	want1 := "in table rows $x _ { 1 \\to 2 }$ mapping shifts down. nothing else matters here at all"
	if got1.Text != want1 {
		t.Errorf("正例未回填: got %q want %q (details: %v)", got1.Text, want1, got1.Stats.Details)
	}
	// 负例：原文虽有 1→2，但公式的上下文词不在其附近 → 不动
	md2 := "we inspect $y _ { 1  2 }$ today only"
	got2, err := Calibrate(md2, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	if got2.Text != md2 {
		t.Errorf("负例误回填: %q (details: %v)", got2.Text, got2.Stats.Details)
	}
}

func TestCalibrateGating(t *testing.T) {
	orig := "the temperature difference matters. with eigenstates |00⟩ here."
	md := "the temperature diference matters. with eigenstates |00i here."

	// 仅符号层：ket 修复、词级损伤不动
	got, err := Calibrate(md, orig, Options{Symbols: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Stats.Syms != 1 || got.Stats.Fixed+got.Stats.Ctx+got.Stats.Merged != 0 {
		t.Errorf("仅符号层统计错误: %+v", got.Stats)
	}
	if !strings.Contains(got.Text, "|00⟩") || !strings.Contains(got.Text, "diference") {
		t.Errorf("仅符号层文本错误: %q", got.Text)
	}

	// 仅词级层：拼写修复、符号损伤不动
	got, err = Calibrate(md, orig, Options{Spelling: true})
	if err != nil {
		t.Fatal(err)
	}
	if got.Stats.Syms != 0 || got.Stats.Fixed+got.Stats.Ctx+got.Stats.Merged != 1 {
		t.Errorf("仅词级层统计错误: %+v", got.Stats)
	}
	if !strings.Contains(got.Text, "difference") || !strings.Contains(got.Text, "|00i") {
		t.Errorf("仅词级层文本错误: %q", got.Text)
	}

	// 全关：原样返回
	got, err = Calibrate(md, orig, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != md || got.Stats.Syms+got.Stats.Fixed+got.Stats.Ctx+got.Stats.Merged != 0 {
		t.Errorf("全关应原样返回: %q %+v", got.Text, got.Stats)
	}
}

func TestDehyphenateFunctionWordFragments(t *testing.T) {
	// 断行切在功能词前缀后（the-\norem、of-\nfers、in-\nterference）：
	// 后段是碎片必须接回，否则碎片进词表，轻则校准失效、重则把
	// 正确的 interference 对齐成 terference
	orig := "the fluctuation the-\norem. the scheme of-\nfers a route. " +
		"used to control in-\nterference patterns. the theorem again."
	vocab := BuildVocab(orig)
	for _, w := range []string{"theorem", "offers", "interference"} {
		if _, ok := vocab[w]; !ok {
			t.Errorf("词 %q 应在词表", w)
		}
	}
	for _, frag := range []string{"orem", "fers", "terference"} {
		if _, ok := vocab[frag]; ok {
			t.Errorf("碎片 %q 不应在词表", frag)
		}
	}
}

func TestMergeDoubleF(t *testing.T) {
	// ﬀ 连字被 MinerU 读成 "f " 的形态：ef+ects 拼接差一个 f，
	// 合并规则补上再拼（ef+f+ects=effects）
	orig := "these effects remain unclear. the effects are real. effects matter"
	md := "these ef ects remain unclear. the ef ects are real. effects matter"
	got, err := Calibrate(md, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	want := "these effects remain unclear. the effects are real. effects matter"
	if got.Text != want {
		t.Errorf("got %q want %q (details: %v)", got.Text, want, got.Stats.Details)
	}
}

func TestUnfreezeNestedPlaceholder(t *testing.T) {
	// 代码围栏嵌在 $$…$$ 内：冻结嵌套，恢复必须按外层→内层完成，
	// 不得把 \x00N\x00 以字面量留在正文。
	orig := "some prose text for the vocabulary here different"
	md := "$$\n```\nfenced $$ content\n```\n$$\n\nthe diferent text"
	vocab := BuildVocab(orig)
	got, err := Markdown(md, vocab)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(got.Text, "\x00") {
		t.Errorf("占位符泄漏: %q", got.Text)
	}
	if !strings.Contains(got.Text, "different") || !strings.Contains(got.Text, "fenced $$ content") {
		t.Errorf("内容丢失: %q", got.Text)
	}
}

func TestURLProtected(t *testing.T) {
	// 图片/裸链接里的域名片段不得进词级修复（避免域名片段 org 被误改为 or）
	orig := "download the dataset mirrors and offer a natural framework for it"
	md := "fetch ![img](https://cdn.example.org.cn/a.png) and see example.org.cn mirrors and over a natural framework"
	got, err := Calibrate(md, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "example.org.cn") {
		t.Errorf("URL 被改坏: %q", got.Text)
	}
	if !strings.Contains(got.Text, "offer a natural") {
		t.Errorf("真词损伤未修复: %q", got.Text)
	}
}

func TestControlCharAnchor(t *testing.T) {
	// OT1 控制码 → 希腊字母，须有 PDF 文本层锚。原文里同位置是 bell 的
	// 控制码按"原文该处无字符"删除（sep 不吃字母，但控制码非字母）。
	orig := "a three-level Λ system under damping. plus stray \x07 bytes here"
	md := "a three-level \x03 system under damping. plus stray \x07 bytes here"
	got, err := Calibrate(md, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "three-level Λ system") {
		t.Errorf("控制码未还原: %q", got.Text)
	}
	if strings.ContainsRune(got.Text, 7) {
		t.Errorf("孤立控制码应删除: %q", got.Text)
	}
	if got.Stats.Ctrl != 2 {
		t.Errorf("Ctrl = %d, want 2", got.Stats.Ctrl)
	}
}

func TestAccentCompose(t *testing.T) {
	md := "H¨anggi and Schr¨odinger and W´ojcik and A. Ac´ın"
	got, err := Calibrate(md, "Hänggi and Schrödinger and Wójcik and A. Acín", both)
	if err != nil {
		t.Fatal(err)
	}
	want := "Hänggi and Schrödinger and Wójcik and A. Acín"
	if got.Text != want {
		t.Errorf("got %q want %q", got.Text, want)
	}
	if got.Stats.Accents != 4 {
		t.Errorf("Accents = %d, want 4", got.Stats.Accents)
	}
}

func TestTableConvert(t *testing.T) {
	md := "caption here\n\n<table><tr><td>Model</td><td><eq>\\Delta</eq></td></tr>" +
		"<tr><td rowspan=\"2\">A</td><td>1</td></tr><tr><td>2</td></tr></table>\n\nafter text"
	got, err := Calibrate(md, "caption here after text", both)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, "| Model | $\\Delta$ |") {
		t.Errorf("表格未转换: %q", got.Text)
	}
	if !strings.Contains(got.Text, "| A | 1 |") || !strings.Contains(got.Text, "|  | 2 |") {
		t.Errorf("rowspan 锚点应只写一次且覆盖格留空: %q", got.Text)
	}
	if strings.Contains(got.Text, "| A | 2 |") {
		t.Errorf("不得重复复制 rowspan 单元格内容: %q", got.Text)
	}
	if !strings.Contains(got.Text, "<!-- lit-table: v1 h=0 r=3 c=2 m=1,0:2,1 -->") {
		t.Errorf("缺少可验证原生合并元数据: %q", got.Text)
	}
	if got.Stats.Tables != 1 {
		t.Errorf("Tables = %d, want 1", got.Stats.Tables)
	}
}

func TestHTMLTableFidelityNoDuplicationOverlapNestedAndBudget(t *testing.T) {
	// 1. 含公式与图片的 rowspan/colspan 不得在被覆盖格重复复制
	imgMath := `<table><thead><tr><th rowspan="2">Metric</th><th colspan="2">$E=mc^2$</th></tr><tr><th>Acc</th><th>![](a.png)</th></tr></thead>` +
		`<tbody><tr><td>BERT</td><td colspan="2"><img src="images/pic.png"></td></tr></tbody></table>`
	out, st := NormalizeStructure(imgMath)
	if st.Tables != 1 {
		t.Fatalf("Tables=%d, want 1", st.Tables)
	}
	if strings.Count(out, "$E=mc^2$") != 1 || strings.Count(out, "images/pic.png") != 1 {
		t.Fatalf("merged cell duplicated formula/image:\n%s", out)
	}
	if !strings.Contains(out, "<!-- lit-table: v1 h=2 r=3 c=3 m=0,0:2,1;0,1:1,2;2,1:1,2 -->") {
		t.Fatalf("unexpected span metadata:\n%s", out)
	}
	// 幂等性：再次 NormalizeStructure 不变
	if again, _ := NormalizeStructure(out); again != out {
		t.Fatalf("not idempotent:\n%s\nvs\n%s", out, again)
	}

	// 2. 跨度重叠时不得静默丢格，且必须输出显式告警并停用原生合并
	overlap := `<table><tr><th>A</th><th rowspan="2">B</th></tr><tr><td colspan="2">LOST_CHECK</td></tr></table>`
	ovOut, _ := NormalizeStructure(overlap)
	if !strings.Contains(ovOut, "LOST_CHECK") || !strings.Contains(ovOut, "w=") || !strings.Contains(ovOut, "m=-") {
		t.Fatalf("overlap lost cell or missing warning:\n%s", ovOut)
	}

	// 3. 嵌套 <table> 不得在内层 </table> 处提前截断或丢失外层尾格
	nested := `<table><tr><th>H1</th><th>H2</th></tr><tr><td>outer<table><tr><td>IN1</td><td>IN2</td></tr></table></td><td>TAIL_OK</td></tr></table>`
	nestOut, _ := NormalizeStructure(nested)
	for _, want := range []string{"IN1", "IN2", "TAIL_OK", "w=", "m=-"} {
		if !strings.Contains(nestOut, want) {
			t.Fatalf("nested table missing %q:\n%s", want, nestOut)
		}
	}
	if strings.Contains(nestOut, "<table") || strings.Contains(nestOut, "</table>") {
		t.Fatalf("nested table left raw HTML tags:\n%s", nestOut)
	}

	// 4. 超大/非法跨度属性与网格预算超限时不得静默返回 raw <table> 丢表
	var huge strings.Builder
	huge.WriteString(`<table><tr><td colspan="999">HUGE_KEEP</td></tr>`)
	for i := 0; i < 40; i++ {
		huge.WriteString(`<tr><td>R</td></tr>`)
	}
	huge.WriteString(`</table>`)
	hugeOut, _ := NormalizeStructure(huge.String())
	if strings.Contains(hugeOut, "<table") || !strings.Contains(hugeOut, "HUGE_KEEP") || !strings.Contains(hugeOut, "w=") {
		t.Fatalf("budget/span overflow dropped table or missing warning:\n%s", hugeOut)
	}
}

func TestLocalContextRepair(t *testing.T) {
	// 局部锚定只作用于漂移区（suspect 集合）：suspect 内的 Cornwal→Cornwall
	// 修复，健康区一律不动，防止高发通用搭配误伤。功能词源词即便
	// 在漂移区也不替换，防止 PDF 文本层的短符号碎片污染正文。
	orig := "the behavior of the Cornwall records and the off-diagonal terms matters here"
	text := "the behavior of the Cornwal records and the of-diagonal terms matters here"
	vocab := BuildVocab(orig)
	suspect := map[int]bool{}
	for k, l := range alignWordRe.FindAllStringIndex(text, -1) {
		switch strings.ToLower(text[l[0]:l[1]]) {
		case "cornwal", "of":
			suspect[k] = true
		}
	}
	var st Stats
	got := localContextRepair(text, orig, vocab, nil, &st, suspect)
	if !strings.Contains(got, "Cornwall records") {
		t.Errorf("漂移区未修复: %q", got)
	}
	if strings.Contains(got, "off-diagonal") {
		t.Errorf("功能词源词不得替换: %q", got)
	}
	if st.Ctx != 1 {
		t.Errorf("Ctx = %d, want 1 (details: %v)", st.Ctx, st.Details)
	}
	var st2 Stats
	got2 := localContextRepair(text, orig, vocab, nil, &st2, nil)
	if got2 != text {
		t.Errorf("非漂移区不得替换: %q", got2)
	}
}

func TestPromoteDisplayMath(t *testing.T) {
	var st Stats
	got := promoteDisplayMath(strings.Join([]string{
		"prose here",
		"$a = b$, and $c = d$",      // 一行两个公式：不动
		"$\\frac {N!} {n! (N-n)!}$", // 孤行长公式 → 升级
		"$x$",                       // 紧随其后的短公式并入同一块
		"$$",                        // 既有 $$ 块
		"$y _ { 1 }$",               // 块内不受影响
		"$$",
		"```",
		"$fenced$", // 围栏内不动
		"```",
		"$p =$",
		"$q + r = s _ { 2 }$", // 连续两行 → 合并成一个 $$ 块
		"tail text",
		"$x$", // 落单短公式：原样保留（含 $ 定界符）
	}, "\n"), &st)
	if !strings.Contains(got, "$$\n\\frac {N!} {n! (N-n)!}\nx\n$$") {
		t.Errorf("孤行长公式未升级: %q", got)
	}
	if !strings.Contains(got, "$a = b$, and $c = d$") {
		t.Errorf("一行两公式被破坏: %q", got)
	}
	if !strings.Contains(got, "$$\n$y _ { 1 }$\n$$") {
		t.Errorf("既有块被破坏: %q", got)
	}
	if !strings.Contains(got, "$fenced$") {
		t.Errorf("围栏被破坏: %q", got)
	}
	if !strings.Contains(got, "$$\np =\nq + r = s _ { 2 }\n$$") {
		t.Errorf("连续行未合并: %q", got)
	}
	if !strings.HasSuffix(got, "tail text\n$x$") {
		t.Errorf("落单短公式被破坏: %q", got)
	}
	if st.Display != 2 { // 孤行升级 1 + 连续合并 1
		t.Errorf("Display = %d, want 2", st.Display)
	}
}

func TestPromoteAfterSymbolRepair(t *testing.T) {
	// 独占一行的行内公式带 ⟩⟨ 损伤：升级必须发生在符号修复之后，
	// 否则 $$ 块逃过符号规则（顺序缺口的回归锁）
	orig := `Denote projectors as |i> strictly in the joint basis of this theory.`
	md := "Denote projectors as\n$\\Pi = \\left| i \\right. \\left. i \\right|$\nin the joint basis here."
	got, err := Calibrate(md, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got.Text, `\rangle\langle`) {
		t.Errorf("升级后 $$ 块内符号损伤未修复: %q", got.Text)
	}
	if !strings.Contains(got.Text, "$$\n\\Pi") {
		t.Errorf("未升级为行间块: %q", got.Text)
	}
	if got.Stats.Syms != 1 {
		t.Errorf("Syms = %d, want 1", got.Stats.Syms)
	}
}

func TestTableAndEqFormulaProtection(t *testing.T) {
	// 表格单元格内公式的 | 与 \| 不得被转义，仅普通文本中的 | 转义；
	// HTML 实体仅解码一次（含数字实体 &#124; / &#x3C;），换行压平时剥离 TeX 注释不吞后续表达式；
	// 空 <eq></eq> 丢弃，不得产出字面 $$ 吞掉正文
	md := strings.Join([]string{
		"<table>",
		`<tr><th>Col</th><th>Math</th><th>Note</th></tr>`,
		`<tr><td>a | b</td><td>$\begin{array}{c|c}x &amp; y\end{array}$ and $|u|$ and $\|v\|$</td><td><eq>x&#124;y</eq> / $p&#x3C;q$</td></tr>`,
		"<tr><td><eq></eq></td><td><eq>a % drop me\n+b + 100\\% + \\alpha%c\nbeta</eq></td><td><eq>x &amp;lt; y</eq></td></tr>",
		"</table>",
		"",
		"<eq></eq> before $x$ after <eq>   </eq>",
		"",
		"inline <eq>x&lt;y</eq> and <eq>u % note\n+v</eq> and <eq>\\verb|a%b|</eq>.",
	}, "\n")
	out, _ := NormalizeStructure(md)
	mustHave := []string{
		`| a \| b |`,
		`$\begin{array}{c|c}x & y\end{array}$`,
		`$|u|$`,
		`$\|v\|$`,
		`$x|y$`,
		`$p<q$`,
		`$a +b + 100\% + \alpha beta$`,
		`$x &lt; y$`,
		`before $x$ after`,
		`inline $x<y$`,
		`$u +v$`,
		`$\verb|a%b|$`,
	}
	for _, want := range mustHave {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	mustNotHave := []string{
		`c\|c`,
		`\|u\|`,
		`\\|v\\|`,
		`$$`,
		`drop me`,
		`&lt;y`,
		`x < y`, // &amp;lt; 不得二次解码成 <
	}
	for _, bad := range mustNotHave {
		if strings.Contains(out, bad) {
			t.Errorf("unexpected %q in:\n%s", bad, out)
		}
	}
	// 严格幂等
	out2, _ := NormalizeStructure(out)
	if out2 != out {
		t.Errorf("NormalizeStructure not idempotent:\nonce:\n%s\ntwice:\n%s", out, out2)
	}

	// 嵌套文本参数竖线、URL 字面 %、普通文本防二次实体解码、剥注释不误插空格
	adv := strings.Join([]string{
		"<table>",
		`<tr><th>Case</th><th>Val</th></tr>`,
		`<tr><td>colorbox</td><td>$\colorbox{red}{$a|b$}$ $\fcolorbox{red}{blue}{$c|d$}$ $\raisebox{1pt}{$e|f$}$ $\angl{$g|h$}$</td></tr>`,
		`<tr><td>branch_url</td><td>$\TextOrMath{$u|v$}{w}$ $\url{a%b}$ $\href{a%b}{x|y}$ $\href{a%b}{\text{$p|q$}}$</td></tr>`,
		`<tr><td>entities</td><td>&amp;lt; and &#x3C;b&#x3E;X&#x3C;/b&#x3E;</td></tr>`,
		"</table>",
		"",
		"<eq>\\text{a% comment\nb}</eq> <eq>\\url{https://example.invalid/a%20b}</eq>",
	}, "\n")
	advOut, _ := NormalizeStructure(adv)
	for _, want := range []string{
		`$\colorbox{red}{$a|b$}$`,
		`$\fcolorbox{red}{blue}{$c|d$}$`,
		`$\raisebox{1pt}{$e|f$}$`,
		`$\angl{$g|h$}$`,
		`$\TextOrMath{$u|v$}{w}$`,
		`$\url{a%b}$`,
		`$\href{a%b}{x|y}$`,
		`$\href{a%b}{\text{$p|q$}}$`,
		`\&lt;`,
		`\<b`,
		`$\text{ab}$`,
		`$\url{https://example.invalid/a%20b}$`,
	} {
		if !strings.Contains(advOut, want) {
			t.Errorf("adv missing %q in:\n%s", want, advOut)
		}
	}
	for _, bad := range []string{`a\|b`, `c\|d`, `e\|f`, `g\|h`, `u\|v`, `x\|y`, `p\|q`, `\text{a b}`} {
		if strings.Contains(advOut, bad) {
			t.Errorf("adv unexpected %q in:\n%s", bad, advOut)
		}
	}
	if adv2, _ := NormalizeStructure(advOut); adv2 != advOut {
		t.Errorf("adv NormalizeStructure not idempotent:\n%s\nvs\n%s", advOut, adv2)
	}
}

func TestCellCurrencyAndTeXScannerEdges(t *testing.T) {
	// 比较实体、竖线数学不被误当货币；真货币与竖线/代码跨度/反斜杠混合时正确保护
	md := strings.Join([]string{
		"<table>",
		"<tr><th>A</th><th>B</th></tr>",
		`<tr><td>$0 &lt; p &lt; 0.05$</td><td>$1 | 2$ and $0 &lt; 1 $ and $50 | $100</td></tr>`,
		"<tr><td>`a|b` `a\\|b` `&amp;lt;`</td><td>a\\|b and a\\&lt;b and `$50 | $100`</td></tr>",
		"<tr><td><eq>\\includegraphics[width=1em % note\n]{a%20b.png}</eq></td><td>$\\verb@a|b@$ and $\\verb*]x|y]$</td></tr>",
		"</table>",
	}, "\n")
	out, _ := NormalizeStructure(md)
	for _, want := range []string{
		`$0 < p < 0.05$`,
		`$1 | 2$`,
		`$0 < 1 $`,
		`\$50 \| \$100`,
		"`a\\|b`",
		"`a\\\\|b`",
		"`&lt;`",
		`a\\\|b`,
		`a\\\<b`,
		"`$50 \\| $100`",
		`\includegraphics[width=1em ]{a%20b.png}`,
		`$\verb@a|b@$`,
		`$\verb*]x|y]$`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}

	// 未闭合原样前置参数不得误落入文本分支，嵌套 \url 不截断外层括号匹配
	if end, _, hasTail := SkipTeXPrefixRawArgs(`{unclosed$$`, "colorbox", 0); hasTail || end != 0 {
		t.Errorf("unclosed colorbox must not enter text tail: end=%d hasTail=%v", end, hasTail)
	}
	src := `{\url{a%b} + z}`
	if end := MatchTeXBrace(src, 0, false); end != len(src) {
		t.Errorf("MatchTeXBrace failed with nested url %%: got %d, want %d", end, len(src))
	}
	if _, ok := SkipTeXVerb(`\verb😀foo😀`, 0); ok {
		t.Errorf("SkipTeXVerb must reject astral delimiter")
	}
}

func TestTagReDoesNotSwallowProseInequalities(t *testing.T) {
	vocab := testVocab()
	// 跨行/单行散文比较表达式（含 "<word ... >"）不得被 tagRe 冻结，中间的连字拼写损伤必须正常修复。
	in := strings.Join([]string{
		"Subgroup order <junior high school (SMD=0.31)",
		"",
		"shows diferent timescales and difusion behavior (SMD=0.619)>.",
		"",
		"Dose <LD50 ≤ 2000 mg/kg",
		"with diferent threshold>.",
		"",
		`Valid tags stay frozen: <span class="diferent">ok</span> <a href="https://diferent.org">x</a> <https://diferent.org> <www.diferent.org> <sup>1</sup> difusion.`,
	}, "\n")
	got, err := Markdown(in, vocab)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"shows different timescales and diffusion behavior (SMD=0.619)>.",
		"with different threshold>.",
		`<span class="diferent">ok</span>`,
		`<a href="https://diferent.org">x</a>`,
		`<https://diferent.org>`,
		`<www.diferent.org>`,
		`<sup>1</sup> diffusion.`,
	} {
		if !strings.Contains(got.Text, want) {
			t.Errorf("missing %q in:\n%s", want, got.Text)
		}
	}
}
