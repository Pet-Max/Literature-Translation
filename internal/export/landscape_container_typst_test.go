package export

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

// Typst 的局部横页靠 #page(flipped: true) 实现，不能嵌在引用块、列表等容器里。容器内的宽表
// 因此只能留在竖页、按容器内的宽度排版：成品必须完整（不越出页边距、不丢内容），
// 报告里必须有明确的 typst_landscape_container_unsupported 告警，也不冒充“已切换横向宽页”。

// 纸面常量（pt）：Typst 成品为 A4 595.28×841.89，左右页边距 0.70 in = 50.4 pt。
const (
	typstA4Width, typstA4Height = 595.28, 841.89
	typstA4Tolerance            = 1.0
	typstSideMargin             = 0.70 * 72
)

// landscapeContainerFormula 生成一条在竖页单元格里的显示公式，编号为 firstTag 与 firstTag+1。
func landscapeContainerFormula(firstTag int) string {
	terms := strings.Repeat("x+", 37) + "x"
	return "$$\\begin{align} z&=" + terms + "\\tag{" + strconv.Itoa(firstTag) + "} \\\\ u&=" + terms + "\\tag{" + strconv.Itoa(firstTag+1) + "} \\end{align}$$"
}

// landscapeContainerScenarios 前两项分别覆盖引用块内宽表与有序列表内宽表；
// 后两项是嵌套列表和“表后还有后续列表项”的变体。
// order 是成品文字层里应按先后各出现一次的记号；once 是只要求各出现一次的记号。
var landscapeContainerScenarios = []struct {
	name   string
	md     string
	order  []string
	once   []string
	marker string
}{
	{"quote-wide-table",
		"> ## Quoted table section\n>\n> Table 5. Quoted formula caption\n>\n> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | " + landscapeContainerFormula(101) + " | RIGHT101 |\n>\n> After quote END42\n\nAfter matrix FINAL42\n",
		[]string{"Quotedtablesection", "Table5.Quotedformulacaption", "RIGHT101", "AfterquoteEND42", "AftermatrixFINAL42"},
		[]string{"(101)", "(102)"}, "RIGHT101"},
	{"list-wide-table",
		"Before list BEFORELIST\n\n1. ## Listed table section\n\n   Table 6. Listed formula caption\n\n   | Group | Measured | Trace |\n   | --- | --- | --- |\n   | A | " + landscapeContainerFormula(111) + " | RIGHT111 |\n\n   After list END42\n\nAfter matrix FINAL42\n",
		[]string{"BeforelistBEFORELIST", "Listedtablesection", "Table6.Listedformulacaption", "RIGHT111", "AfterlistEND42", "AftermatrixFINAL42"},
		[]string{"(111)", "(112)"}, "RIGHT111"},
	{"nested-list",
		"Before nested BEFORENESTED\n\n- Outer item OUTERNOTE\n\n  1. ## Nested table section\n\n     Table 7. Nested formula caption\n\n     | Group | Measured | Trace |\n     | --- | --- | --- |\n     | A | " + landscapeContainerFormula(121) + " | RIGHT121 |\n\n     After nested END42\n\n- Second outer item SECONDITEM\n\nAfter matrix FINAL42\n",
		[]string{"BeforenestedBEFORENESTED", "OUTERNOTE", "Nestedtablesection", "Nestedformulacaption", "RIGHT121", "AfternestedEND42", "SECONDITEM", "AftermatrixFINAL42"},
		[]string{"(121)", "(122)"}, "RIGHT121"},
	{"list-following-items",
		"Before items BEFOREITEMS\n\n1. ## Listed table section\n\n   Table 8. Listed formula caption\n\n   | Group | Measured | Trace |\n   | --- | --- | --- |\n   | A | " + landscapeContainerFormula(131) + " | RIGHT131 |\n\n   After item END42\n\n2. Second item SECONDITEM\n\n3. Third item THIRDLIST\n\nAfter matrix FINAL42\n",
		[]string{"BeforeitemsBEFOREITEMS", "Listedtablesection", "Listedformulacaption", "RIGHT131", "AfteritemEND42", "SECONDITEM", "THIRDLIST", "AftermatrixFINAL42"},
		[]string{"(131)", "(132)"}, "RIGHT131"},
}

// isBackdrop 判断一个图形是不是“底色”：它把页面上其余图形整体包住，并至少向左或向右扩出 3 pt 以上。
// 引用块底色铺满整个版心，右缘恒等于页边距；拿它当表格右缘会掩盖表格越界，必须先排除。
func isBackdrop(r pdftext.Rect, all []pdftext.Rect) bool {
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, o := range all {
		if o == r {
			continue
		}
		lo, hi = math.Min(lo, float64(o.Left)), math.Max(hi, float64(o.Right))
	}
	return float64(r.Left) < lo-3 || float64(r.Right) > hi+3
}

// isBorderLine 判断图形是不是边框线：实心色块（表头底色）横竖两个方向都远大于 1 pt，
// 而 pdfium 报给描边路径的外接矩形总有一侧只有 1 pt 左右。
func isBorderLine(r pdftext.Rect) bool {
	return float64(r.Right-r.Left) < 2 || float64(r.Bottom-r.Top) < 2
}

// tableRightEdge 返回页面上表格盒子的右缘，取自表头底色这类实心图形。
// 边框线不计入：Typst 把横线两端各画出盒子半个线宽（顶层表和横页上的表同样如此），
// 那是描边画法而不是版面越界；连边框一起算的外缘另行返回，供排查。
func tableRightEdge(fills []pdftext.Rect) (edge, outer float64, found bool) {
	for _, r := range fills {
		if isBackdrop(r, fills) {
			continue
		}
		outer = math.Max(outer, float64(r.Right))
		if isBorderLine(r) {
			continue
		}
		found = true
		edge = math.Max(edge, float64(r.Right))
	}
	return edge, outer, found
}

// requireRealTypstSongti 是真实 Typst 引擎用例的前置：有引擎、内存够、宋体预设的字体齐全。
// 非严格验收模式下缺字体按跳过处理。
func requireRealTypstSongti(t *testing.T) {
	t.Helper()
	requireTypstTestBin(t)
	if err := checkExportMemoryFn(); err != nil {
		t.Skipf("low commit memory on test host: %v", err)
	}
	if err := CheckTypstAvailable(context.Background(), "songti", "", ""); err != nil {
		if os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1" || !isMissingPrimaryTypstFont(err) {
			t.Fatalf("real typst songti preflight failed unexpectedly: %v", err)
		}
		t.Skipf("系统缺少宋体预设主字体，跳过: %v", err)
	}
}

// findDiagnostic 返回报告里指定代码的诊断；没有时返回 nil。
func findDiagnostic(rep ExportReport, code string) *ContentDiagnostic {
	for i := range rep.Diagnostics {
		if rep.Diagnostics[i].Code == code {
			return &rep.Diagnostics[i]
		}
	}
	return nil
}

// hasBlocking 报告 report 里是否有 blocking 级诊断。
func hasBlocking(rep ExportReport) bool {
	for _, d := range rep.Diagnostics {
		if d.Severity == "blocking" {
			return true
		}
	}
	return false
}

// 真实 Typst 引擎打印（不启动浏览器）：容器内宽表的成品保持竖向、表格不越出右边距、
// 文字顺序不变，并带有 typst_landscape_container_unsupported 告警。
func TestTypstLandscapeContainerTableStaysPortraitWithWarning(t *testing.T) {
	requireRealTypstSongti(t)
	for _, tc := range landscapeContainerScenarios {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			md := filepath.Join(dir, "container.md")
			if err := os.WriteFile(md, []byte(tc.md), 0o600); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(dir, "container.pdf")
			var warns []string
			report, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{
				Engine: EngineTypst,
				Typst:  &TypstOptions{FontPreset: "songti"},
				Render: render.Options{},
			}, func(w string) { warns = append(warns, w) })
			if err != nil {
				t.Fatalf("typst export failed: %v (diag=%+v)", err, report.Diagnostics)
			}

			container := findDiagnostic(report, "typst_landscape_container_unsupported")
			if hasBlocking(report) || container == nil || container.Count != 1 || container.Severity != "warning" {
				t.Fatalf("应恰有一条 count=1 的 typst_landscape_container_unsupported 告警且无 blocking: diag=%+v", report.Diagnostics)
			}
			if findDiagnostic(report, "table_landscape") != nil {
				t.Fatalf("没有表格真的切到横页，不应报“已局部切换为横向宽页”: diag=%+v", report.Diagnostics)
			}
			if small := findDiagnostic(report, "table_math_small"); small == nil || small.Count != 1 {
				t.Fatalf("现有“表内公式字号偏小”诊断应保持不变（1 条公式）: diag=%+v", report.Diagnostics)
			}
			logged := strings.Join(warns, "\n")
			if !strings.Contains(logged, typstLandscapeContainerSummary) || strings.Contains(logged, "已局部切换为横向宽页") {
				t.Fatalf("日志应说明限制，且不得声称已切换横页: %v", warns)
			}

			pages, err := pdftext.InspectGeometry(out)
			if err != nil {
				t.Fatal(err)
			}
			for i, p := range pages {
				if landscape := p.Width > p.Height; landscape || p.Rotation != 0 {
					t.Errorf("第 %d 页应保持竖向: %.2f×%.2f rot=%d", i+1, p.Width, p.Height, p.Rotation)
				}
				if math.Abs(float64(p.Width)-typstA4Width) > typstA4Tolerance || math.Abs(float64(p.Height)-typstA4Height) > typstA4Tolerance {
					t.Errorf("第 %d 页不是 A4: %.2f×%.2f", i+1, p.Width, p.Height)
				}
				edge, outer, found := tableRightEdge(p.Fills)
				rightMargin := typstA4Width - typstSideMargin
				if !found {
					t.Errorf("第 %d 页没有读到表格图形: %v", i+1, p.Fills)
				} else {
					t.Logf("第 %d 页表格盒子右缘 %.2f pt（右边距 %.2f pt，余量 %.2f pt）；含边框描边的外缘 %.2f pt", i+1, edge, rightMargin, rightMargin-edge, outer)
					if edge > rightMargin+0.5 {
						t.Errorf("第 %d 页表格右缘 %.2f pt 超过右边距 %.2f pt", i+1, edge, rightMargin)
					}
				}
			}

			texts, err := pdftext.ExtractPages(out)
			if err != nil {
				t.Fatal(err)
			}
			flat := strings.Join(strings.Fields(strings.Join(texts, "\f")), "")
			last := -1
			for i, tk := range tc.order {
				at := strings.Index(flat, tk)
				if at < 0 {
					t.Fatalf("记号 %q 缺失: %q", tk, flat)
				}
				if at <= last {
					t.Fatalf("记号 %q 顺序不符（应排在第 %d 位，却出现在前一个记号之前）: %q", tk, i+1, flat)
				}
				last = at
			}
			for _, tk := range append(tc.once, tc.marker) {
				if n := strings.Count(flat, tk); n != 1 {
					t.Errorf("记号 %q 应恰好出现一次，实际 %d 次", tk, n)
				}
			}
			t.Logf("页数 %d，诊断 %+v", len(pages), report.Diagnostics)
		})
	}
}

// 容器内表的公式在竖页上连 4.5pt 都缩不到时，导出层会请求横页再试。改动前这一趟把 #page 嵌进
// 容器，Typst 报 page configuration is not allowed inside of containers，导出以编译错误失败；
// 现在它按“横页已请求过”处理：严格模式是受控越界（不留下成品，可改用其他引擎重导），
// 公式兼容模式退回源码并交付。两种结果都带 typst_landscape_container_unsupported 告警。
func TestTypstLandscapeContainerRequestedNoLongerFailsCompile(t *testing.T) {
	requireRealTypstSongti(t)
	terms := strings.Repeat("A_{term}+", 34) + "A_{term}+\\mathrm{ENDZZ}"
	monster := "$$\\frac{" + terms + "}{" + terms + "}$$"
	source := "> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | " + monster + " | RIGHTOVERFLOW |\n>\n> After quote END42\n"

	t.Run("strict", func(t *testing.T) {
		dir := t.TempDir()
		in, out := filepath.Join(dir, "strict.md"), filepath.Join(dir, "strict.pdf")
		if err := os.WriteFile(in, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		rep, err := PrintMarkdown(context.Background(), in, dir, out, MarkdownOptions{
			Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti", FormulaFallback: false}, Render: render.Options{},
		}, nil)
		var te *TypstError
		if !errors.As(err, &te) || te.Category != "controlled_overflow" || !te.AllowManualRetry {
			t.Fatalf("严格模式应以受控越界失败并允许改用其他引擎，实际 err=%v diag=%+v", err, rep.Diagnostics)
		}
		if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
			t.Fatalf("受控越界不得留下成品: %v", statErr)
		}
		if overflow := findDiagnostic(rep, "layout_overflow"); overflow == nil || overflow.Severity != "blocking" || !hasBlocking(rep) {
			t.Fatalf("应有 blocking 的 layout_overflow: %+v", rep.Diagnostics)
		}
		if container := findDiagnostic(rep, "typst_landscape_container_unsupported"); container == nil || container.Count != 1 || container.Severity != "warning" {
			t.Fatalf("失败报告里也应说明容器限制: %+v", rep.Diagnostics)
		}
		if findDiagnostic(rep, "table_landscape") != nil {
			t.Fatalf("没有表格真的切到横页: %+v", rep.Diagnostics)
		}
	})

	t.Run("formula-fallback", func(t *testing.T) {
		dir := t.TempDir()
		in, out := filepath.Join(dir, "compat.md"), filepath.Join(dir, "compat.pdf")
		if err := os.WriteFile(in, []byte(source), 0o600); err != nil {
			t.Fatal(err)
		}
		var warns []string
		rep, err := PrintMarkdown(context.Background(), in, dir, out, MarkdownOptions{
			Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti", FormulaFallback: true}, Render: render.Options{},
		}, func(w string) { warns = append(warns, w) })
		if err != nil {
			t.Fatalf("公式兼容模式应退回源码并交付，实际 err=%v diag=%+v", err, rep.Diagnostics)
		}
		if hasBlocking(rep) || rep.Typst == nil || rep.Typst.FormulaFallbacks != 1 {
			t.Fatalf("不应有 blocking，且应有 1 条公式退回源码: diag=%+v typst=%+v", rep.Diagnostics, rep.Typst)
		}
		if container := findDiagnostic(rep, "typst_landscape_container_unsupported"); container == nil || container.Count != 1 || findDiagnostic(rep, "table_landscape") != nil {
			t.Fatalf("应有 1 条容器限制告警且不报已切换横页: %+v", rep.Diagnostics)
		}
		if logged := strings.Join(warns, "\n"); !strings.Contains(logged, typstLandscapeContainerSummary) || strings.Contains(logged, "已局部切换为横向宽页") {
			t.Fatalf("日志应说明限制，且不得声称已切换横页: %v", warns)
		}
		pages, err := pdftext.InspectGeometry(out)
		if err != nil || len(pages) != 1 || pages[0].Width >= pages[0].Height {
			t.Fatalf("应交付一页竖向成品: pages=%+v err=%v", pages, err)
		}
		flat := strings.Join(strings.Fields(mustExtractText(t, out)), "")
		if strings.Count(flat, "ENDZZ") < 2 || !strings.Contains(flat, "RIGHTOVERFLOW") || !strings.Contains(flat, "AfterquoteEND42") {
			t.Fatalf("退回的源码或表格内容缺失: %q", flat)
		}
	})
}

func mustExtractText(t *testing.T, pdf string) string {
	t.Helper()
	text, err := pdftext.ExtractText(pdf)
	if err != nil {
		t.Fatal(err)
	}
	return text
}
