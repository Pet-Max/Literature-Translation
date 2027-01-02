package typstconv

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
)

// 局部横页靠 #page(flipped: true) 实现，而 Typst 不允许把页面配置嵌在引用块、列表等容器里
// （page configuration is not allowed inside of containers）。容器内的宽表即使请求了横页，
// 也只能留在竖页、按容器内的窄页宽度排版，并由 DocResult.LandscapeUnsupported 报出编号，
// 供导出层明示限制。顶层宽表的排法不受这条规则影响。

// landscapeContainerFormula 是一条在竖页单元格里的显示公式，一定会经 #fitcellmath 排版。
var landscapeContainerFormula = "$$\\begin{align} z&=" + strings.Repeat("x+", 37) + "x\\tag{71} \\\\ u&=" + strings.Repeat("x+", 37) + "x\\tag{72} \\end{align}$$"

// landscapeContainerShapes 覆盖容器内的几种形态；FORMULA 在用例里替换成真实公式，
// tokens 是应当在 Typst 源码里按先后顺序出现的正文记号。
var landscapeContainerShapes = []struct {
	name   string
	md     string
	tokens []string
}{
	{"blockquote",
		"BEFOREQUOTE\n\n> ## Quoted table section\n>\n> Table 5. Quoted formula caption\n>\n> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | FORMULA | RIGHT71 |\n>\n> After quote END42\n\nAfter matrix FINAL42\n",
		[]string{"BEFOREQUOTE", "Quoted table section", "Quoted formula caption", "RIGHT71", "END42", "FINAL42"}},
	{"list",
		"BEFORELIST\n\n1. ## Listed table section\n\n   Table 6. Listed formula caption\n\n   | Group | Measured | Trace |\n   | --- | --- | --- |\n   | A | FORMULA | RIGHT71 |\n\n   After list END42\n\nAfter matrix FINAL42\n",
		[]string{"BEFORELIST", "Listed table section", "Listed formula caption", "RIGHT71", "END42", "FINAL42"}},
	{"nested-list",
		"BEFORENESTED\n\n- Outer item OUTERNOTE\n\n  1. ## Nested table section\n\n     Table 7. Nested formula caption\n\n     | Group | Measured | Trace |\n     | --- | --- | --- |\n     | A | FORMULA | RIGHT71 |\n\n     After nested END42\n\n- Second outer item SECONDITEM\n\nAfter matrix FINAL42\n",
		[]string{"BEFORENESTED", "OUTERNOTE", "Nested table section", "Nested formula caption", "RIGHT71", "END42", "SECONDITEM", "FINAL42"}},
	{"list-item-text-after",
		"BEFOREITEM\n\n1. Table 8. Item formula caption\n\n   | Group | Measured | Trace |\n   | --- | --- | --- |\n   | A | FORMULA | RIGHT71 |\n\n   After table END42\n\n   Second paragraph AFTERPARA\n\n2. Second item SECONDITEM\n\nAfter matrix FINAL42\n",
		[]string{"BEFOREITEM", "Item formula caption", "RIGHT71", "END42", "AFTERPARA", "SECONDITEM", "FINAL42"}},
	{"blockquote-text-after",
		"BEFOREQUOTETAIL\n\n> Table 9. Quote formula caption\n>\n> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | FORMULA | RIGHT71 |\n>\n> After table END42\n>\n> Second paragraph AFTERPARA\n\nAfter matrix FINAL42\n",
		[]string{"BEFOREQUOTETAIL", "Quote formula caption", "RIGHT71", "END42", "AFTERPARA", "FINAL42"}},
}

// tokensInOrder 判断各记号在 src 里的首次出现位置是否严格递增。
func tokensInOrder(src string, tokens []string) bool {
	last := -1
	for _, tk := range tokens {
		i := strings.Index(src, tk)
		if i <= last {
			return false
		}
		last = i
	}
	return true
}

// sameLayout 判断两份 Typst 源码的排法是否相同：忽略只取决于“是否请求过横页”的参数
// （fitcellmath 的 flipped 和可读性 goal，以及 autotbl 的横页重试许可），以及不产生版面的空行。
func sameLayout(a, b string) bool {
	flatten := func(src string) string {
		for _, flag := range []string{", flipped: true", ", flipped: false", ", goal: 0.72", ", goal: 0.95", ", can-widen: true", ", can-widen: false"} {
			src = strings.ReplaceAll(src, flag, "")
		}
		var kept []string
		for _, ln := range strings.Split(src, "\n") {
			if strings.TrimSpace(ln) != "" {
				kept = append(kept, ln)
			}
		}
		return strings.Join(kept, "\n")
	}
	return flatten(a) == flatten(b)
}

// landscapeFree 去掉顶层横页块的起止行，并把块内内容退回两格缩进，
// 得到“同一张表不切横页时”的排法，用来核对横页只多出一个页块、别无改动。
func landscapeFree(src string) string {
	lines := strings.Split(src, "\n")
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		if !strings.HasPrefix(lines[i], "#page(flipped: true)[") {
			out = append(out, lines[i])
			continue
		}
		// 顶层横页块的收尾行独占一行且没有缩进；块内各行都至少缩进两格。
		for i++; i < len(lines) && lines[i] != "]"; i++ {
			out = append(out, strings.TrimPrefix(lines[i], "  "))
		}
	}
	return strings.Join(out, "\n")
}

// firstDivergence 给出两段文本第一处不同的位置和前后文，让“排法应一致”的失败信息可读。
func firstDivergence(a, b string) string {
	i := 0
	for i < len(a) && i < len(b) && a[i] == b[i] {
		i++
	}
	cut := func(s string) string {
		lo, hi := max(0, i-200), min(len(s), i+200)
		return fmt.Sprintf("…%s▶%s…", s[lo:i], s[i:hi])
	}
	return fmt.Sprintf("第 %d 个字符起不同（长度 %d 与 %d）\nA: %s\nB: %s", i, len(a), len(b), cut(a), cut(b))
}

// 容器内请求了横页的表：不生成横页块，排法与没请求横页时逐字相同，并报出表编号。
func TestLandscapeTableInsideContainerStaysNarrow(t *testing.T) {
	for _, tc := range landscapeContainerShapes {
		t.Run(tc.name, func(t *testing.T) {
			md := strings.ReplaceAll(tc.md, "FORMULA", landscapeContainerFormula)
			requested, err := Convert(md, DocOptions{PreferReadableTables: true, LandscapeTables: map[int]bool{0: true}})
			if err != nil {
				t.Fatal(err)
			}
			out := requested.Typst
			if strings.Contains(out, "#page(flipped: true)[") {
				t.Fatalf("容器内的表不应生成横页块:\n%s", out)
			}
			if !reflect.DeepEqual(requested.LandscapeUnsupported, []int{0}) {
				t.Fatalf("应报出容器内请求了横页的表编号 [0]，实际 %v", requested.LandscapeUnsupported)
			}
			// 导出层靠“公式→表→是否在容器”把 Typst 报出的偏小公式归回容器内的表。
			if !reflect.DeepEqual(requested.ContainerTables, []int{0}) || !reflect.DeepEqual(requested.CellMathTable, []int{0}) || len(requested.CellMathTable) != requested.Stats.TableMath {
				t.Fatalf("容器内表与表内公式的归属不符: container=%v cellMath=%v tableMath=%d", requested.ContainerTables, requested.CellMathTable, requested.Stats.TableMath)
			}
			if !tokensInOrder(out, tc.tokens) {
				t.Fatalf("正文、表注与表格的先后顺序不符:\n%s", out)
			}

			narrow, err := Convert(md, DocOptions{PreferReadableTables: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(narrow.LandscapeUnsupported) != 0 || strings.Contains(narrow.Typst, "#page(flipped: true)[") {
				t.Fatalf("没请求横页的容器内表不应计入 LandscapeUnsupported: %v", narrow.LandscapeUnsupported)
			}
			// 请求过横页只改变 fitcellmath 上的 flipped 标记；正文顺序、引用/列表的缩进层级、
			// 表注与表格的相对位置都必须和普通窄表完全一样。
			if !sameLayout(out, narrow.Typst) {
				t.Fatalf("容器内请求横页后的排法应与窄页排法一致。\n%s", firstDivergence(out, narrow.Typst))
			}
		})
	}
	t.Run("plain-container-table-not-counted", func(t *testing.T) {
		md := "> ## Quoted control\n>\n> | Item | Value |\n> | --- | --- |\n> | alpha | 1.25 |\n>\n> After quote CTL42\n"
		for _, land := range []map[int]bool{nil, {}} {
			res, err := Convert(md, DocOptions{PreferReadableTables: true, LandscapeTables: land})
			if err != nil {
				t.Fatal(err)
			}
			if len(res.LandscapeUnsupported) != 0 || strings.Contains(res.Typst, "#page(flipped: true)[") {
				t.Fatalf("普通窄表不应计入 LandscapeUnsupported: %v", res.LandscapeUnsupported)
			}
		}
	})
}

// 顶层宽表的排法不变：请求横页后只多出一个横页块（标题和表注一起进块，表后正文留在外面），
// 不计入 LandscapeUnsupported。
func TestLandscapeTableTopLevelUnaffectedByContainerRule(t *testing.T) {
	const head = "| Group | Measured | Trace |\n| --- | --- | --- |\n"
	row := "| A | " + landscapeContainerFormula + " | RIGHT71 |"
	for _, tc := range []struct{ name, intro string }{
		{"plain", ""},
		{"heading+caption", "## Results Section\n\nTable 4 Dense formula comparison\n\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			md := "Before table\n\n" + tc.intro + head + row + "\n\nAfter table\n"
			requested, err := Convert(md, DocOptions{PreferReadableTables: true, LandscapeTables: map[int]bool{0: true}})
			if err != nil {
				t.Fatal(err)
			}
			out := requested.Typst
			page, table, after := strings.Index(out, "#page(flipped: true)["), strings.Index(out, "#autotbl("), strings.Index(out, "After table")
			if page < 0 || strings.Count(out, "#page(flipped: true)[") != 1 || table < page || after < table {
				t.Fatalf("顶层宽表应恰好生成一个包住表格的横页块:\n%s", out)
			}
			if len(requested.LandscapeUnsupported) != 0 || len(requested.ContainerTables) != 0 || !reflect.DeepEqual(requested.CellMathTable, []int{0}) {
				t.Fatalf("顶层宽表不应计入 LandscapeUnsupported 或 ContainerTables: %v %v %v", requested.LandscapeUnsupported, requested.ContainerTables, requested.CellMathTable)
			}
			// 横页块之前的正文不能被卷进去。
			if before := strings.Index(out, "Before table"); before < 0 || before > page {
				t.Fatalf("横页之前的正文不应被卷进横页:\n%s", out)
			}
			narrow, err := Convert(md, DocOptions{PreferReadableTables: true})
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out, "), tbl: 0, can-widen: false)") || !strings.Contains(narrow.Typst, "), tbl: 0, can-widen: true)") {
				t.Fatal("顶层竖表应允许横页重试，已经横排的表不应再次请求横页")
			}
			if !sameLayout(landscapeFree(out), narrow.Typst) {
				t.Fatalf("顶层宽表去掉横页块后应与窄页排法一致。\n%s\n--- 横页 ---\n%s\n--- 窄页 ---\n%s", firstDivergence(landscapeFree(out), narrow.Typst), out, narrow.Typst)
			}
		})
	}
}

// 顶层宽表与容器内宽表同在一篇文档：顶层表照常进横页块，容器内的表留在原位并只报它的编号。
func TestLandscapeTableMixedTopLevelAndContainer(t *testing.T) {
	formula := "$" + strings.Repeat("x+", 37) + "x$"
	md := "Before all\n\n## Wide section\n\nTable 1. Wide formula caption\n\n" +
		"| Group | Measured | Trace |\n| --- | --- | --- |\n| A | " + formula + " | TOPWIDE0 |\n\n" +
		"> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | B | " + formula + " | QUOTEWIDE1 |\n>\n" +
		"> ## Quoted plain section\n>\n> | Item | Value |\n> | --- | --- |\n> | alpha | 1.25 |\n\n" +
		"| Group | Measured | Trace |\n| --- | --- | --- |\n| C | $x$ | TOPPLAIN3 |\n\nAfter all\n"
	res, err := Convert(md, DocOptions{PreferReadableTables: true, LandscapeTables: map[int]bool{0: true, 1: true}})
	if err != nil {
		t.Fatal(err)
	}
	out := res.Typst
	if !reflect.DeepEqual(res.LandscapeUnsupported, []int{1}) {
		t.Fatalf("只应报出容器内请求了横页的第 1 张表，实际 %v", res.LandscapeUnsupported)
	}
	// 三条表内公式依次属于第 0、1、3 张表；第 2 张是容器内的普通窄表，没有公式。
	if !reflect.DeepEqual(res.ContainerTables, []int{1, 2}) || !reflect.DeepEqual(res.CellMathTable, []int{0, 1, 3}) {
		t.Fatalf("公式→表→容器的映射不符: container=%v cellMath=%v", res.ContainerTables, res.CellMathTable)
	}
	if strings.Count(out, "#page(flipped: true)[") != 1 || !tokensInOrder(out, []string{"Before all", "#page(flipped: true)[", "Wide section", "Wide formula caption", "TOPWIDE0", "]\n\n#enquote[", "QUOTEWIDE1", "Quoted plain section", "alpha", "TOPPLAIN3", "After all"}) {
		t.Fatalf("只有顶层宽表应进横页块，其余内容按原顺序留在竖页:\n%s", out)
	}
}

// 真实 Typst 编译：容器内请求了横页的表必须能编译通过（改动前会报
// page configuration is not allowed inside of containers），成品仍是竖页，文字顺序不变。
func TestLandscapeContainerTableCompilesOnPortraitPage(t *testing.T) {
	bin := os.Getenv("LIT_TYPST_BIN")
	if bin == "" {
		bin = os.Getenv("TYPST_BIN")
	}
	if bin == "" {
		t.Skip("LIT_TYPST_BIN/TYPST_BIN not set")
	}
	for _, tc := range landscapeContainerShapes {
		t.Run(tc.name, func(t *testing.T) {
			md := strings.ReplaceAll(tc.md, "FORMULA", landscapeContainerFormula)
			res, err := Convert(md, DocOptions{PreferReadableTables: true, LandscapeTables: map[int]bool{0: true}})
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			typ, pdf := filepath.Join(dir, "container.typ"), filepath.Join(dir, "container.pdf")
			if err := os.WriteFile(typ, []byte(res.Typst), 0o600); err != nil {
				t.Fatal(err)
			}
			if out, err := exec.Command(bin, "compile", typ, pdf).CombinedOutput(); err != nil {
				t.Fatalf("typst compile failed: %v\n%s", err, out)
			}
			geometry, err := pdftext.InspectGeometry(pdf)
			if err != nil {
				t.Fatal(err)
			}
			for i, p := range geometry {
				if p.Width >= p.Height || p.Rotation != 0 {
					t.Fatalf("第 %d 页应保持竖向: %.2f×%.2f rot=%d", i+1, p.Width, p.Height, p.Rotation)
				}
			}
			pages, err := pdftext.ExtractPages(pdf)
			if err != nil {
				t.Fatal(err)
			}
			if !tokensInOrder(strings.Join(pages, "\f"), tc.tokens) {
				t.Fatalf("成品文字顺序不符: %q", pages)
			}
		})
	}
	// 请求横页后仍低于 4.5pt 的表内公式：报 LIT-TBL-MATH-OVERFLOW（导出层据此走源码回退），
	// 不再二次请求横页——容器内本来就没有横页可切，再要一次只会让重试循环无路可走。
	t.Run("overflow-after-request", func(t *testing.T) {
		monster := "$$\\frac{" + strings.Repeat("A_{term}+", 34) + "A_{term}}{" + strings.Repeat("A_{term}+", 34) + "A_{term}}$$"
		md := "> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | " + monster + " | RIGHT71 |\n"
		res, err := Convert(md, DocOptions{PreferReadableTables: true, LandscapeTables: map[int]bool{0: true}})
		if err != nil {
			t.Fatal(err)
		}
		assertTypstPanicAtHelper(t, bin, res.Typst, "LIT-TBL-MATH-OVERFLOW:0:0", "#let fitcellmath(")
	})
}
