package typstconv

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/render"
	"literature-translation/internal/repair"
)

// TestGenericMultiDisciplineMatrixExtended extends TestGenericMultiDisciplineMatrix
// with additional multi-discipline cases covering HTML and Typst source output.
// Every expectation is taken from the rule that defines the behaviour (the SI symbol table,
// the caption patterns, the Unicode text itself), never copied from converter output,
// so a later change of convention fails here instead of silently passing.
func TestGenericMultiDisciplineMatrixExtended(t *testing.T) {
	totals := map[string][2]int{}
	addStat := func(cat string, nCases, nAssert int) {
		s := totals[cat]
		totals[cat] = [2]int{s[0] + nCases, s[1] + nAssert}
	}
	type bothCase struct {
		name, md  string
		wantH     []string
		wantTypst []string
	}
	// upright lists every letter of a unit symbol as an upright Typst atom ("mol" -> "upright(m) upright(o) upright(l)").
	upright := func(sym string) string {
		parts := make([]string, 0, len(sym))
		for _, r := range sym {
			parts = append(parts, "upright("+string(r)+")")
		}
		return strings.Join(parts, " ")
	}
	// checkBoth asserts both engines succeed with 0 formula errors and matching audits.
	checkBoth := func(t *testing.T, cat string, c bothCase) {
		t.Helper()
		t.Run(c.name, func(t *testing.T) {
			norm, _ := repair.NormalizeStructure(c.md)
			hOut, hStats := render.BuildWithStats(norm, render.Options{NoCoverTitle: true})
			res, err := Convert(norm, DocOptions{Render: render.Options{NoCoverTitle: true}})
			a := 0
			if err != nil {
				t.Fatalf("[%s/%s] Convert failed: %v", cat, c.name, err)
			}
			a++
			if res.Stats.FormulaErrors != 0 {
				t.Fatalf("[%s/%s] FormulaErrors=%d", cat, c.name, res.Stats.FormulaErrors)
			}
			a++
			if res.Stats.SpanCheckAccounted != res.Stats.SpanCheckTotal {
				t.Fatalf("[%s/%s] SpanCheck %d != %d", cat, c.name, res.Stats.SpanCheckAccounted, res.Stats.SpanCheckTotal)
			}
			a++
			if hStats.Scientific != res.Stats.Scientific {
				t.Fatalf("[%s/%s] audit mismatch html=%+v typst=%+v", cat, c.name, hStats.Scientific, res.Stats.Scientific)
			}
			a++
			for _, w := range c.wantH {
				if !strings.Contains(hOut, w) {
					t.Fatalf("[%s/%s] HTML missing %q", cat, c.name, w)
				}
				a++
			}
			for _, w := range c.wantTypst {
				if !strings.Contains(res.Typst, w) {
					t.Fatalf("[%s/%s] Typst missing %q", cat, c.name, w)
				}
				a++
			}
			addStat(cat, 1, a)
		})
	}

	// 1. Units: the SI symbols and prefixes the first matrix did not reach.
	t.Run("units", func(t *testing.T) {
		for _, c := range []bothCase{
			{"metre_british", `$\SI{1.609}{\metre}$`, []string{`\mathrm{m}`}, []string{upright("m")}},
			{"mole", `$\SI{2.5}{\mole}$`, []string{`\mathrm{mol}`}, []string{upright("mol")}},
			{"candela", `$\SI{800}{\candela}$`, []string{`\mathrm{cd}`}, []string{upright("cd")}},
			{"newton", `$\SI{9.8}{\newton}$`, []string{`\mathrm{N}`}, []string{upright("N")}},
			{"coulomb", `$\SI{1.602e-19}{\coulomb}$`, []string{`\mathrm{C}`, `10^{-19}`}, []string{upright("C")}},
			{"volt", `$\SI{230}{\volt}$`, []string{`\mathrm{V}`}, []string{upright("V")}},
			{"farad", `$\qty{4.7e-6}{\farad}$`, []string{`\mathrm{F}`}, []string{upright("F")}},
			{"siemens", `$\SI{5}{\siemens}$`, []string{`\mathrm{S}`}, []string{upright("S")}},
			{"weber", `$\SI{3}{\weber}$`, []string{`\mathrm{Wb}`}, []string{upright("Wb")}},
			{"henry", `$\SI{10}{\henry}$`, []string{`\mathrm{H}`}, []string{upright("H")}},
			{"lumen", `$\SI{800}{\lumen}$`, []string{`\mathrm{lm}`}, []string{upright("lm")}},
			{"lux", `$\SI{500}{\lux}$`, []string{`\mathrm{lx}`}, []string{upright("lx")}},
			{"becquerel", `$\SI{370}{\becquerel}$`, []string{`\mathrm{Bq}`}, []string{upright("Bq")}},
			{"gray", `$\SI{2}{\gray}$`, []string{`\mathrm{Gy}`}, []string{upright("Gy")}},
			{"sievert", `$\SI{1}{\sievert}$`, []string{`\mathrm{Sv}`}, []string{upright("Sv")}},
			{"katal", `$\SI{1e-6}{\katal}$`, []string{`\mathrm{kat}`}, []string{upright("kat")}},
			{"radian", `$\SI{3.14}{\radian}$`, []string{`\mathrm{rad}`}, []string{upright("rad")}},
			{"steradian", `$\SI{6.28}{\steradian}$`, []string{`\mathrm{sr}`}, []string{upright("sr")}},
			{"litre_british", `$\SI{2}{\litre}$`, []string{`\mathrm{L}`}, []string{upright("L")}},
			{"time_units", `$\SI{30}{\minute}$, $\SI{12}{\hour}$ and $\SI{7}{\day}$.`, []string{`\mathrm{min}`, `\mathrm{h}`}, []string{upright("min"), upright("h")}},
			{"pico", `$\SI{50}{\pico\farad}$`, []string{`\mathrm{p}`, `\mathrm{F}`}, []string{upright("p") + " " + upright("F")}},
			{"centi", `$\SI{25}{\centi\meter}$`, []string{`\mathrm{c}`, `\mathrm{m}`}, []string{upright("c") + " " + upright("m")}},
			{"deci", `$\SI{3}{\deci\meter}$`, []string{`\mathrm{d}`}, []string{upright("d")}},
			{"deca", `$\SI{6}{\deca\meter}$`, []string{`\mathrm{da}`}, []string{upright("da")}},
			{"hecto", `$\SI{2}{\hecto\pascal}$`, []string{`\mathrm{h}`, `\mathrm{Pa}`}, []string{upright("h")}},
			{"tera", `$\SI{3.2}{\tera\electronvolt}$`, []string{`\mathrm{T}`, `\mathrm{eV}`}, []string{upright("T") + " " + upright("eV")}},
			{"peta", `$\SI{5}{\peta\watt}$`, []string{`\mathrm{P}`, `\mathrm{W}`}, []string{upright("P") + " " + upright("W")}},
			{"femto", `$\SI{100}{\femto\second}$`, []string{`\mathrm{f}`, `\mathrm{s}`}, []string{upright("f") + " " + upright("s")}},
			{"cubed", `$\SI{1000}{\kilo\gram\per\meter\cubed}$`, []string{`^{-3}`}, []string{upright("m")}},
			// A negative value keeps a real minus sign (U+2212), not a hyphen.
			{"negative_value", `$\SI{-40}{\degreeCelsius}$`, []string{`-40`}, []string{"−"}},
			{"num_negative_exp", `$\num{-2.5e-3}$`, []string{`-2.5\times 10^{-3}`}, []string{"−", "×"}},
		} {
			checkBoth(t, "units", c)
		}
	})

	// 2. Unicode: scripts and blocks the first matrix did not reach; text must survive unchanged.
	//    A period right after a digit is escaped in Typst source ("\."), so expectations avoid digit.period.
	t.Run("unicode_fonts", func(t *testing.T) {
		for _, c := range []bothCase{
			{"vietnamese", "Tác giả Nguyễn Văn Đức đã đo được 300 K.", []string{"Nguyễn Văn Đức đã đo"}, []string{"Nguyễn Văn Đức đã đo"}},
			{"thai", "ผลการทดลองแสดงว่าอุณหภูมิคือ 300 K.", []string{"ผลการทดลองแสดงว่า"}, []string{"ผลการทดลองแสดงว่า"}},
			{"arabic", "أظهرت النتائج أن درجة الحرارة 300 K.", []string{"أظهرت النتائج أن"}, []string{"أظهرت النتائج أن"}},
			{"hebrew", "התוצאות מראות טמפרטורה של 300 K.", []string{"התוצאות מראות"}, []string{"התוצאות מראות"}},
			{"devanagari", "परिणामों से पता चलता है कि तापमान 300 K है।", []string{"परिणामों से पता चलता है"}, []string{"परिणामों से पता चलता है"}},
			{"japanese_kana_kanji", "触媒の活性は 300 K で最大となった。", []string{"触媒の活性は"}, []string{"触媒の活性は"}},
			{"korean_hangul", "촉매의 활성은 300 K에서 최대였다.", []string{"촉매의 활성은"}, []string{"촉매의 활성은"}},
			{"pinyin_tones", "拼音声调：mā má mǎ mà。", []string{"mā má mǎ mà"}, []string{"mā má mǎ mà"}},
			{"bopomofo", "注音符號：ㄅㄆㄇㄈ。", []string{"ㄅㄆㄇㄈ"}, []string{"ㄅㄆㄇㄈ"}},
			{"turkish", "Ölçüm sıcaklığı ışık altında yapıldı.", []string{"ışık altında yapıldı"}, []string{"ışık altında yapıldı"}},
			{"polish_czech", "Změřeno v Praze; żółć i źrebię.", []string{"żółć i źrebię", "Změřeno v Praze"}, []string{"żółć i źrebię", "Změřeno v Praze"}},
			{"icelandic", "Mæling gerð í Reykjavík; ð og þ eru bréf.", []string{"ð og þ"}, []string{"ð og þ"}},
			{"hungarian", "A hőmérséklet 300 K volt.", []string{"hőmérséklet"}, []string{"hőmérséklet"}},
			{"romanian", "Măsurătorile indică șapte probe și ținte.", []string{"șapte probe și ținte"}, []string{"șapte probe și ținte"}},
			{"cjk_punctuation", "列表如下：甲、乙、丙。《手册》记载：“……——”", []string{"甲、乙、丙。《手册》记载：“……——”"}, []string{"甲、乙、丙。《手册》记载：“……——”"}},
			{"currency_symbols", "价格分别为 €12、£9、¥1500 和 ₹100。", []string{"€12、£9、¥1500 和 ₹100"}, []string{"€12、£9、¥1500 和 ₹100"}},
			{"number_sign", "编号 № 7；见 §3.2 与 ¶4。", []string{"№ 7", "§3.2"}, []string{"№ 7", "见 §3", "与 ¶4"}},
			{"ticks_stars", "判定：✓ 通过，✗ 未通过，★ 重点项目。", []string{"✓ 通过，✗ 未通过"}, []string{"✓ 通过，✗ 未通过"}},
			{"underscore_email", "变量 variable_name 与 snake_case_word 保持原样；联系 some.one@example.org。", []string{"variable_name", "some.one@example.org"}, []string{`variable\_name`, `one\@example`}},
		} {
			checkBoth(t, "unicode_fonts", c)
		}
	})

	// 3. ZH-EN mixed blocks the first matrix did not reach (list, quote, link, heading, table).
	t.Run("zh_en_mixed", func(t *testing.T) {
		for _, c := range []bothCase{
			{"zh_numbered_list", "1. 第一步：加热至 $T=300$ K。\n2. 第二步：保温 10 min。", []string{"<ol>", "第一步", "第二步"}, []string{"第一步", "第二步"}},
			{"zh_blockquote_en", "> 引用：The quick brown fox。\n> 摘自第 3 页。", []string{"<blockquote>", "引用：The quick brown fox。"}, []string{"摘自第 3 页"}},
			{"zh_link", "[说明书](https://example.org/manual)", []string{`<a href="https://example.org/manual">说明书</a>`}, []string{"说明书", "example.org/manual"}},
			{"zh_heading_numbered", "## 2.3 结果与讨论\n\n正文内容。", []string{"2.3 结果与讨论"}, []string{"结果与讨论"}},
			{"en_in_zh_no_space", "在300K下测得1.5mL溶液的pH为7.4。", []string{"在300K下测得1.5mL溶液的pH为7.4"}, []string{"在300K下测得", "mL溶液的pH为"}},
			// CJK text has no bold face in the bundled fonts, so Typst bold is drawn as a stroke (#bstroke).
			{"zh_strong_math", "**当 $x>0$ 时单调递增**。", []string{"<strong>当", `data-tex="x&gt;0"`, "时单调递增</strong>"}, []string{`#bstroke[当 `, `#bstroke[ 时单调递增]`}},
			{"zh_table_en_header", "| 参数 Parameter | 值 Value |\n|---|---|\n| 温度 Temperature | 300 K |", []string{"<table>", "温度 Temperature"}, []string{"#autotbl(", "温度 Temperature"}},
			{"mixed_abbr", "CPU 占用率为 85%，GPU 温度为 70 °C。", []string{"CPU 占用率为 85%"}, []string{"CPU 占用率为 85%"}},
		} {
			checkBoth(t, "zh_en_mixed", c)
		}
	})

	// 4. Tables: structures the first matrix did not reach.
	t.Run("tables", func(t *testing.T) {
		for _, c := range []bothCase{
			{"th_without_thead", `<table><tr><th>K</th><th>V</th></tr><tr><td>a</td><td>1</td></tr></table>`, []string{"<thead>", "<th>K</th>"}, []string{"#autotbl("}},
			{"inline_code_in_cell", "| Name | Code |\n|---|---|\n| alpha | `f(x)` |", []string{"<code>f(x)</code>"}, []string{"f(x)"}},
			{"empty_cells_kept", "| A | B | C |\n|---|---|---|\n| 1 |  | 3 |", []string{"<td></td>", "<td>3</td>"}, []string{"#autotbl("}},
			{"escaped_pipe_in_cell", "| Expr | Value |\n|---|---|\n| \\|x\\| | 5 |", []string{"|x|"}, []string{"|x|"}},
			{"gfm_header_only", "| A | B |\n|---|---|\n", []string{"<thead>"}, []string{"#autotbl("}},
		} {
			checkBoth(t, "tables", c)
		}
	})

	// 5. Chemistry, 6. Math, 7. Matrices: forms the first matrix did not reach.
	t.Run("chemistry", func(t *testing.T) {
		for _, c := range []bothCase{
			{"acetate_formula", `$\ce{CH3COOH}$`, []string{`H}_{3}`, `\mathrm{C}\mathrm{H}_{3}`}, []string{upright("H")}},
			{"peroxide", `$\ce{H2O2}$`, []string{`\mathrm{H}_{2}\mathrm{O}_{2}`}, []string{upright("H"), upright("O")}},
		} {
			checkBoth(t, "chemistry", c)
		}
	})
	t.Run("math", func(t *testing.T) {
		for _, c := range []bothCase{
			{"named_operators", `$$\liminf_{n\to\infty} a_n \le \limsup_{n\to\infty} a_n,\quad \sup A \ge \inf A$$`, []string{`\liminf`, `\limsup`, `\sup`, `\inf`}, []string{"op("}},
			{"log_variants", `$\log_2 8 = 3,\ \ln e = 1,\ \lg 10 = 1$`, []string{`\log_2`, `\lg`}, []string{"op("}},
			{"dfrac_tfrac", `$$\dfrac{a}{b} + \tfrac{c}{d}\tag{M5}$$`, []string{`\dfrac{a}{b}`, `\tfrac{c}{d}`}, []string{"#fitdisp("}},
			{"unicode_greek_in_math", `$α + β = γ$`, []string{`α + β = γ`}, []string{"α", "γ"}},
			{"nested_radical", `$\sqrt{1+\sqrt{2+\sqrt{3}}}$`, []string{`\sqrt{1+\sqrt{2`}, []string{"sqrt("}},
		} {
			checkBoth(t, "math", c)
		}
	})
	t.Run("matrices", func(t *testing.T) {
		for _, c := range []bothCase{
			{"matrix_transpose_pow", `$$\begin{pmatrix} a & b \\ c & d \end{pmatrix}^{\!\top}$$`, []string{`\top`}, []string{"mat("}},
			{"matrix_row_spacing", `$$\begin{pmatrix} -\frac{1}{2} & \sqrt{3} \\[2pt] \pm 1 & 0 \end{pmatrix}$$`, []string{`-\frac{1}{2}`}, []string{"mat("}},
		} {
			checkBoth(t, "matrices", c)
		}
	})

	// 8. Not supported on purpose (no safe expansion exists): the formula must fail visibly with its
	//    source intact on both engines instead of being rewritten into something plausible.
	t.Run("unsupported_safe_fallback", func(t *testing.T) {
		for _, c := range []struct {
			cat, name, md, raw string
		}{
			{"chemistry", "malformed_isotope_not_supported", `$\ce{^{abc}C}$`, `\ce{^{abc}C}`},
			{"physics", "abs_norm_order_not_supported", `$\abs{x} + \norm{v} + \order{x^2}$`, `\abs{x} + \norm{v} + \order{x^2}`},
			{"physics", "grad_not_supported", `$\grad{\phi}$`, `\grad{\phi}`},
			{"physics", "pdv_empty_numerator_not_supported", `$$\hat{p} = -i\hbar \pdv{}{x}$$`, `\pdv{}{x}`},
		} {
			t.Run(c.name, func(t *testing.T) {
				res, err := Convert(c.md, DocOptions{Render: render.Options{NoCoverTitle: true}})
				if err != nil || res.Stats.FormulaErrors != 1 {
					t.Fatalf("[%s/%s] want 1 visible formula error, got err=%v stats=%+v", c.cat, c.name, err, res.Stats)
				}
				if !strings.Contains(res.Typst, "#formulaerror("+typstStringPreserveLF(c.md)+")") {
					t.Fatalf("[%s/%s] Typst fallback does not show the untouched source:\n%s", c.cat, c.name, res.Typst)
				}
				hOut, _ := render.BuildWithStats(c.md, render.Options{NoCoverTitle: true})
				if !strings.Contains(hOut, c.raw) {
					t.Fatalf("[%s/%s] HTML formula was rewritten instead of left as written", c.cat, c.name)
				}
				addStat(c.cat, 1, 3)
			})
		}
	})

	// 9. Captions: the patterns figCaptionRe/tblCaptionRe define and the first matrix did not use.
	t.Run("captions", func(t *testing.T) {
		for _, c := range []struct {
			name, md string
			wantKeep int
		}{
			{"fig_period", "![](a.png)\n\nFigure 2. Absorption spectrum.", 1},
			{"fig_letter_number", "![](a.png)\n\nFig. A1: Layout of the beamline.", 1},
			{"tbl_roman", "Table IV. Comparison of methods.\n\n| A | B |\n|---|---|\n| 1 | 2 |", 1},
			{"tbl_zh_supplement", "表 S1：补充数据。\n\n| A | B |\n|---|---|\n| 1 | 2 |", 1},
			{"fig_zh_period", "![](a.png)\n\n图 2. 实验装置示意图。", 1},
			{"neg_watch", "手表 1 号电池更换后恢复正常。", 0},
			{"neg_unnumbered", "![](a.png)\n\nFigure shows the setup.", 0},
		} {
			t.Run(c.name, func(t *testing.T) {
				hOut, _ := render.BuildWithStats(c.md, render.Options{NoCoverTitle: true})
				if got := strings.Count(hOut, `class="lit-keep-next"`); got != c.wantKeep {
					t.Fatalf("[captions/%s] keep-next count=%d want=%d", c.name, got, c.wantKeep)
				}
				addStat("captions", 1, 1)
			})
		}
		// Print-plan boundary: a table caption (and its heading) must start in the same part as the table.
		t.Run("printplan_table", func(t *testing.T) {
			var mdB strings.Builder
			for i := 0; i < 20; i++ {
				fmt.Fprintf(&mdB, "Paragraph %d %s.\n\n", i, strings.Repeat("word ", 40))
			}
			mdB.WriteString("## Data\n\nTable 5. Measured values.\n\n| A | B |\n|---|---|\n| 1 | 2 |\n| 3 | 4 |\n")
			plan, err := render.BuildPrintPlan(context.Background(), mdB.String(), render.Options{NoCoverTitle: true}, render.PrintLimits{TargetBytes: 4500, MaxBlockBytes: 8000, MaxParts: 20})
			if err != nil {
				t.Fatalf("[captions/printplan_table] err=%v", err)
			}
			found := false
			for _, pt := range plan.Parts {
				hasCap := strings.Contains(pt.HTML, "Table 5. Measured values.")
				if hasCap != strings.Contains(pt.HTML, ">Data<") {
					t.Fatalf("[captions/printplan_table] heading and table caption split across parts!")
				}
				if hasCap && !strings.Contains(pt.HTML, "<table") {
					t.Fatalf("[captions/printplan_table] table caption left without its table:\n%s", pt.HTML)
				}
				found = found || hasCap
			}
			if !found {
				t.Fatalf("[captions/printplan_table] caption not found in any part")
			}
			addStat("captions", 1, 3)
		})
	})

	// 10. OCR / repair: the <eq> conversion must not fire inside code.
	t.Run("ocr_repair", func(t *testing.T) {
		t.Run("inline_code_eq", func(t *testing.T) {
			r1, _ := repair.NormalizeStructure("Type `<eq>` literally, do not convert.")
			if !strings.Contains(r1, "`<eq>`") || strings.Contains(r1, "$") {
				t.Fatalf("[ocr_repair/inline_code_eq] got=%q", r1)
			}
			addStat("ocr_repair", 1, 2)
		})
		t.Run("fenced_code_eq", func(t *testing.T) {
			fenced := "```python\ns = '<eq>a+b</eq>'\n```\n"
			if r2, _ := repair.NormalizeStructure(fenced); r2 != fenced {
				t.Fatalf("[ocr_repair/fenced_code_eq] mutated:\n%s", r2)
			}
			addStat("ocr_repair", 1, 1)
		})
	})

	totalCases, totalAssertions := 0, 0
	for _, cat := range []string{"math", "matrices", "chemistry", "physics", "units", "unicode_fonts", "tables", "captions", "zh_en_mixed", "ocr_repair"} {
		st := totals[cat]
		if st[0] == 0 {
			t.Fatalf("category %s has 0 cases", cat)
		}
		totalCases += st[0]
		totalAssertions += st[1]
		t.Logf("GENERIC_MATRIX_EXT category=%s cases=%d assertions=%d", cat, st[0], st[1])
	}
	t.Logf("GENERIC_MATRIX_EXT TOTAL cases=%d assertions=%d", totalCases, totalAssertions)
}
