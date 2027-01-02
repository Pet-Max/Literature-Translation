package export

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"literature-translation/internal/typstconv"
)

// 容器内宽表的告警不依赖真实 Typst：这里用替身子进程核对导出层的判定与诊断，
// 真实排版的结论见 landscape_container_typst_test.go。

// fakeTypstForLandscape 用替身替换 Typst 子进程：字体列举返回宋体预设；给了 needLandscape 时，
// compile 的首轮对其中各表报一条受控断言 LIT-TBL-NEED-LANDSCAPE，之后写出最小 PDF 并成功；
// eval 返回 evalOut。返回 compile 的实际调用次数。
func fakeTypstForLandscape(t *testing.T, needLandscape []int, evalOut typstCmdResult) func() int {
	t.Helper()
	origRun, origPages, origVerify := typstRunCmdFn, typstPageCount, typstVerifyFn
	t.Cleanup(func() { typstRunCmdFn, typstPageCount, typstVerifyFn = origRun, origPages, origVerify })
	origBounds := typstCheckTextBounds
	t.Cleanup(func() { typstCheckTextBounds = origBounds })
	typstCheckTextBounds = func(context.Context, string) error { return nil }
	fakeBin := filepath.Join(t.TempDir(), "typst.exe")
	_ = os.WriteFile(fakeBin, []byte("stub"), 0o600)
	t.Setenv("LIT_TYPST_BIN", fakeBin)
	typstVerifyFn = func(context.Context, string) error { return nil }
	typstPageCount = func(context.Context, string) (int, error) { return 1, nil }
	compiles := 0
	typstRunCmdFn = func(_ context.Context, _ string, args []string, _ []string, _ string) typstCmdResult {
		if len(args) == 0 {
			return typstCmdResult{}
		}
		switch args[0] {
		case "fonts":
			return typstCmdResult{stdout: "Times New Roman\nSimSun\n"}
		case "compile":
			compiles++
			if compiles == 1 && len(needLandscape) > 0 {
				return typstCmdResult{stderr: controlledLandscapeAssertions(t, args[len(args)-2], needLandscape), err: errors.New("exit 1")}
			}
			// 写合法最小 PDF 头尾供 validateFinishedPDF 通过
			_ = os.WriteFile(args[len(args)-1], []byte("%PDF-1.4\n1 0 obj<<>>endobj\n%%EOF\n"), 0o600)
			return typstCmdResult{}
		case "eval":
			return evalOut
		}
		return typstCmdResult{}
	}
	return func() int { return compiles }
}

// controlledLandscapeAssertions 仿照 Typst 对 fitcellmath 受控断言的短格式诊断：
// 文件是 main.typ，行号必须落在该断言所在的那一行，导出层才会当成可信的重试信号。
func controlledLandscapeAssertions(t *testing.T, mainTyp string, tables []int) string {
	t.Helper()
	src, err := os.ReadFile(mainTyp)
	if err != nil {
		t.Fatal(err)
	}
	line := 0
	for i, ln := range strings.Split(string(src), "\n") {
		if strings.Contains(ln, `panic("LIT-TBL-NEED-LANDSCAPE:`) {
			line = i + 1
			break
		}
	}
	if line == 0 {
		t.Fatalf("%s 里没有 LIT-TBL-NEED-LANDSCAPE 断言", mainTyp)
	}
	var b strings.Builder
	for _, tbl := range tables {
		fmt.Fprintf(&b, "%s:%d:13: error: panicked with: LIT-TBL-NEED-LANDSCAPE:%d\n", mainTyp, line, tbl)
	}
	return b.String()
}

// diagCounts 汇总报告里各代码的诊断数量与严重级别。
func diagCounts(rep ExportReport) (counts map[string]int, severity map[string]string, blocking int) {
	counts, severity = map[string]int{}, map[string]string{}
	for _, d := range rep.Diagnostics {
		counts[d.Code] += d.Count
		severity[d.Code] = d.Severity
		if d.Severity == "blocking" {
			blocking++
		}
	}
	return counts, severity, blocking
}

const (
	lcTopLevelTable  = "| Group | Measured | Trace |\n| --- | --- | --- |\n| A | $x+x$ | RIGHT71 |\n"
	lcContainerTable = "> | Group | Measured | Trace |\n> | --- | --- | --- |\n> | A | $x+x$ | RIGHT71 |\n"
)

func TestTypstLandscapeContainerDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name           string
		md             string
		needLandscape  []int // compile 首轮报 LIT-TBL-NEED-LANDSCAPE 的表
		eval           typstCmdResult
		wantCompiles   int
		wantCount      int  // typst_landscape_container_unsupported 的数量
		wantLandscape  int  // table_landscape info 的数量
		wantSmall      int  // table_math_small 的数量
		wantUnknown    int  // table_math_size_unknown 的数量
		wantSwitchText bool // 日志里应有“已局部切换为横向宽页”
	}{
		{name: "container-small-math", md: lcContainerTable, eval: typstCmdResult{stdout: "[0,1,[0],0]"}, wantCompiles: 1,
			wantCount: 1, wantSmall: 1},
		{name: "container-requested-landscape", md: lcContainerTable, needLandscape: []int{0}, eval: typstCmdResult{stdout: "[0,1,[0],0]"}, wantCompiles: 2,
			wantCount: 1, wantSmall: 1},
		{name: "container-requested-landscape-without-small", md: lcContainerTable, needLandscape: []int{0}, eval: typstCmdResult{stdout: "[0,0,[],0]"}, wantCompiles: 2,
			wantCount: 1},
		{name: "top-level-wide", md: lcTopLevelTable, needLandscape: []int{0}, eval: typstCmdResult{stdout: "[0,0,[],0]"}, wantCompiles: 2,
			wantLandscape: 1, wantSwitchText: true},
		{name: "top-level-small-math", md: lcTopLevelTable, eval: typstCmdResult{stdout: "[0,1,[0],0]"}, wantCompiles: 1, wantSmall: 1},
		{name: "plain-narrow-in-container", md: lcContainerTable, eval: typstCmdResult{stdout: "[0,0,[],0]"}, wantCompiles: 1},
		{name: "mixed-top-level-and-container", md: lcTopLevelTable + "\n" + lcContainerTable, eval: typstCmdResult{stdout: "[0,2,[0,1],0]"}, wantCompiles: 1,
			wantCount: 1, wantSmall: 2},
		{name: "mixed-both-requested", md: lcTopLevelTable + "\n" + lcContainerTable, needLandscape: []int{0, 1}, eval: typstCmdResult{stdout: "[0,0,[],0]"}, wantCompiles: 2,
			wantCount: 1, wantLandscape: 1, wantSwitchText: true},
		{name: "eval-unknown", md: lcContainerTable, eval: typstCmdResult{stderr: "warning: eval failed", err: errors.New("exit 1")}, wantCompiles: 1,
			wantUnknown: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compiles := fakeTypstForLandscape(t, tc.needLandscape, tc.eval)
			dir := t.TempDir()
			in := filepath.Join(dir, "wide.md")
			if err := os.WriteFile(in, []byte(tc.md), 0o600); err != nil {
				t.Fatal(err)
			}
			var warns []string
			rep, err := runTypstMarkdownWorker(context.Background(), workerRequest{
				Input: in, OutPDF: filepath.Join(dir, "wide.pdf"), WorkDir: dir, Root: filepath.Join(dir, "root"),
				Options: MarkdownOptions{Engine: EngineTypst, Typst: &TypstOptions{FontPreset: "songti"}},
			}, nil, func(w string) { warns = append(warns, w) }, func(string) {})
			if err != nil {
				t.Fatalf("export failed: %v (diag=%+v)", err, rep.Diagnostics)
			}
			if compiles() != tc.wantCompiles {
				t.Fatalf("compile 调用 %d 次，应为 %d 次", compiles(), tc.wantCompiles)
			}
			counts, severity, blocking := diagCounts(rep)
			if blocking != 0 {
				t.Fatalf("不应有 blocking 诊断: %+v", rep.Diagnostics)
			}
			if counts["typst_landscape_container_unsupported"] != tc.wantCount || (tc.wantCount > 0 && severity["typst_landscape_container_unsupported"] != "warning") {
				t.Fatalf("typst_landscape_container_unsupported 数量/级别不符: %+v", rep.Diagnostics)
			}
			if tc.wantCount > 0 {
				for _, d := range rep.Diagnostics {
					if d.Code == "typst_landscape_container_unsupported" && d.Summary != typstLandscapeContainerSummary {
						t.Fatalf("告警说明不符: %q", d.Summary)
					}
				}
			}
			if counts["table_landscape"] != tc.wantLandscape || counts["table_math_small"] != tc.wantSmall || counts["table_math_size_unknown"] != tc.wantUnknown {
				t.Fatalf("其余诊断不符（landscape=%d small=%d unknown=%d）: %+v", counts["table_landscape"], counts["table_math_small"], counts["table_math_size_unknown"], rep.Diagnostics)
			}
			logged := strings.Join(warns, "\n")
			if got := strings.Contains(logged, "已局部切换为横向宽页"); got != tc.wantSwitchText {
				t.Fatalf("日志里“已局部切换为横向宽页”出现=%v，应为 %v: %v", got, tc.wantSwitchText, warns)
			}
			if got := strings.Contains(logged, typstLandscapeContainerSummary); got != (tc.wantCount > 0) {
				t.Fatalf("日志里是否说明容器限制=%v，应为 %v: %v", got, tc.wantCount > 0, warns)
			}
		})
	}
}

// eval 四元组的解析从严：前两项沿用 parseFormulaSizes 的校验，第三项的编号必须与第二项自洽，第四项为非负整数。
func TestParseFormulaSizeReport(t *testing.T) {
	if r, ok := parseFormulaSizeReport(typstCmdResult{stdout: "[2,1,[0],3]"}, 1); !ok || r.Display != 2 || r.Small != 1 || !reflect.DeepEqual(r.SmallCells, []int{0}) || r.DispFallbacks != 3 {
		t.Fatalf("good report rejected: %+v ok=%v", r, ok)
	}
	if r, ok := parseFormulaSizeReport(typstCmdResult{stdout: "[0,0,[],0]"}, 0); !ok || r.Small != 0 || len(r.SmallCells) != 0 || r.DispFallbacks != 0 {
		t.Fatalf("empty report rejected: %+v ok=%v", r, ok)
	}
	for _, bad := range []struct {
		stdout string
		cells  int
	}{
		{"[0,1,[0,1],0]", 2},  // 偏小个数与编号个数不一致
		{"[0,1,[],0]", 1},     // 同上
		{"[0,1,[5],0]", 1},    // 编号越界
		{"[0,1,[-1],0]", 1},   // 编号为负
		{"[0,1,[null],0]", 1}, // 编号缺失
		{"[0,1,[0],-1]", 1},   // 降级数为负
		{"[0,1,[0],null]", 1}, // 降级数缺失
		{"[0,1,[0],0,1]", 1},  // 多余元素
		{"[0,1,0,0]", 1},      // 第三项不是数组
		{"[0,1,[0]]", 1},      // 旧的三元组不是这份报告
		{"[0,1]", 1},          // 旧的二元组不是这份报告
		{"[0,2,[0,1],0]", 1},  // 偏小数超过表内公式总数
		{"[-1,0,[],0]", 1},    // 行间数为负
		{"[0,null,[],0]", 1},  // 第二项缺失
		{"[0,0,[],0", 1},      // 不是合法 JSON
	} {
		if _, ok := parseFormulaSizeReport(typstCmdResult{stdout: bad.stdout}, bad.cells); ok {
			t.Errorf("accepted invalid report %q (cells=%d)", bad.stdout, bad.cells)
		}
	}
	for _, res := range []typstCmdResult{
		{stdout: "[0,0,[],0]", stdioTruncated: true},
		{stdout: "[0,0,[],0]", stderr: "warning"},
		{stdout: "[0,0,[],0]", err: errors.New("exit 1")},
	} {
		if _, ok := parseFormulaSizeReport(res, 1); ok {
			t.Errorf("accepted report from failed or truncated eval: %+v", res)
		}
	}
}

// “公式→表→是否在容器”的归因：顶层表不误计，没有偏小公式不误计，同一张表只算一次。
func TestLandscapeContainerUnsupportedUnion(t *testing.T) {
	// 第 0 张表在顶层（公式 0）；第 1、2 张在容器内（公式 1、2 属于第 1 张，公式 3 属于第 2 张）。
	res := typstconv.DocResult{ContainerTables: []int{1, 2}, CellMathTable: []int{0, 1, 1, 2}}
	for _, tc := range []struct {
		name       string
		res        typstconv.DocResult
		smallCells []int
		want       []int
	}{
		{"top-level-small-not-counted", res, []int{0}, nil},
		{"no-small-not-counted", res, nil, nil},
		{"no-small-not-counted-empty", res, []int{}, nil},
		{"one-container-table-counted-once", res, []int{1, 2}, []int{1}},
		{"second-container-table", res, []int{3}, []int{2}},
		{"unknown-cell-ids-ignored", res, []int{9, -1, 1}, []int{1}},
		{"requested-only", typstconv.DocResult{LandscapeUnsupported: []int{1}}, nil, []int{1}},
		// 第 3 张表既请求过横页又有偏小公式（公式 4），只能算一次。
		{"union-requested-and-small", typstconv.DocResult{LandscapeUnsupported: []int{3, 1}, ContainerTables: []int{1, 2, 3}, CellMathTable: []int{0, 1, 1, 2, 3}}, []int{1, 4}, []int{1, 3}},
	} {
		if got := landscapeContainerUnsupported(tc.res, tc.smallCells); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
