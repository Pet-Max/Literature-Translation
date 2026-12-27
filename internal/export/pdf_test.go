package export

import (
	"context"
	"fmt"
	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
)

func TestPrintUsesOneAdaptedPage(t *testing.T) {
	if _, err := WebView2Version(); err != nil {
		t.Skip(err)
	}
	d := t.TempDir()
	// 外链脚本遵守生产CSP；最终PDF中的标记同时证明脚本执行且适配DOM未被重载。
	probe := `window.name=String(Number(window.name||0)+1);
const originalFit=fitPrintFormulas;
fitPrintFormulas=function(){originalFit();if(!document.getElementById('adapted-probe')){
const p=document.createElement('p');p.id='adapted-probe';p.textContent='ADAPTED_PAGE_'+window.name;document.querySelector('.content').appendChild(p);}};`
	if err := os.WriteFile(filepath.Join(d, "probe.js"), []byte(probe), 0600); err != nil {
		t.Fatal(err)
	}
	html := render.Build(`A valid equation $E=mc^2$.`, render.Options{Title: "single page"})
	html = strings.Replace(html, "</body>", `<script src="./probe.js"></script></body>`, 1)
	out := filepath.Join(d, "single.pdf")
	if _, err := PrintPDF(context.Background(), d, html, out, "", nil); err != nil {
		t.Fatal(err)
	}
	text, err := pdftext.ExtractText(out)
	if err != nil || !strings.Contains(text, "ADAPTED_PAGE_1") || strings.Contains(text, "ADAPTED_PAGE_2") {
		t.Fatalf("adapted DOM not retained: %q %v", text, err)
	}
}

// 旧版行为是「任一公式失败即整任务失败且无产物」；texfix 窄清洗 +
// 降级放行后，解析失败的公式以红字源码保留在 PDF 中，任务照常完成，
// 降级报告经 logf 送日志。
func TestInvalidTeXDegradesButExports(t *testing.T) {
	if _, e := FindBrowser(); e != nil {
		t.Skip("本机未检测到 Edge 或 Chrome，跳过兼容导出验证")
	}
	d := t.TempDir()
	out := filepath.Join(d, "invalid.pdf")
	// \notARealCommand 既不在清洗字典也不存在对应物，必然走降级路径
	html := render.Build(`Invalid $\notARealCommand{x}$ formula.`, render.Options{Title: "invalid"})
	var logs []string
	report, e := PrintHTML(context.Background(), d, html, out, "", EngineLegacy, true, func(msg string) { logs = append(logs, msg) })
	if e == nil && (!report.FormulaErrorsKnown || report.FormulaErrors != 1) {
		t.Fatal("legacy formula count missing", report)
	}
	if e != nil {
		t.Fatal("降级放行后不应失败:", e)
	}
	if _, e = os.Stat(out); e != nil {
		t.Fatal("PDF 未产出:", e)
	}
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "公式渲染降级") || !strings.Contains(joined, "notARealCommand") {
		t.Fatal("降级报告缺失或不含错误样例:", joined)
	}
}

// 宽表与长代码行的打印裁剪回归：修复前超宽表格右端列被页边物理裁掉
// （A4 竖版可打印宽 ~542px，30 列表格溢出后被切），打印前实测适配必须
// 让最右列文字与代码行尾出现在 PDF 提取文本里。30 列用例在层1（缩字号）
// 即收敛；层2（fixed 定宽保底）路径由真机验收目检覆盖（如 19 列周期表
// 的英文原表）。
func TestWideTableAndCodeNotClipped(t *testing.T) {
	if _, e := WebView2Version(); e != nil {
		t.Skip(e)
	}
	d := t.TempDir()
	out := filepath.Join(d, "wide.pdf")
	var b strings.Builder
	b.WriteString("## 宽表\n\n")
	b.WriteString("|")
	for c := 1; c <= 30; c++ {
		b.WriteString(fmt.Sprintf(" 列%d |", c))
	}
	b.WriteString("\n|")
	for c := 1; c <= 30; c++ {
		b.WriteString(" --- |")
	}
	b.WriteString("\n|")
	for c := 1; c <= 29; c++ {
		b.WriteString(fmt.Sprintf(" 值%d |", c))
	}
	b.WriteString(" ZZENDMARKZZ |\n\n")
	b.WriteString("## 长代码\n\n```text\n")
	b.WriteString(strings.Repeat("x", 110) + "ZZCODEENDZZ\n")
	b.WriteString("```\n\n普通窄表 | A | B |\n| --- | --- |\n| 左 | 右 |\n")
	html := render.Build(b.String(), render.Options{Title: "wide"})
	if _, e := PrintPDF(context.Background(), d, html, out, "", nil); e != nil {
		t.Fatal(e)
	}
	txt, e := pdftext.ExtractText(out)
	if e != nil {
		t.Fatalf("提取失败: %v", e)
	}
	// 窄列适配后单元格内文字会折行，提取文本在断行处带空白——剥离全部
	// 空白后再比对标记，避免把「已渲染」误判成「被裁」
	compact := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return r
	}, txt)
	for _, marker := range []string{"ZZENDMARKZZ", "ZZCODEENDZZ", "列30", "右"} {
		if !strings.Contains(compact, marker) {
			t.Fatalf("PDF 文本缺 %q —— 宽内容仍被页边裁剪", marker)
		}
	}
}

func TestLegacyMissingImagesBlockingAndNoPathLeak(t *testing.T) {
	if err := legacyMissingImagesError(nil); err != nil {
		t.Fatalf("empty missingImages must return nil, got %v", err)
	}
	secretRel := "secret_subdir/secret_diagram_99.png"
	err := legacyMissingImagesError([]string{secretRel, "fig2.png"})
	if err == nil {
		t.Fatal("expected blocking error on missing images")
	}
	if strings.Contains(err.Error(), "secret_subdir") || strings.Contains(err.Error(), "secret_diagram_99") || strings.Contains(err.Error(), "fig2.png") {
		t.Fatalf("legacy missing images error must not expose raw paths: %q", err.Error())
	}
	var rep ExportReport
	rec := BuildFailureRecordWithCancel(EngineLegacy, "task-leg-miss", err, rep, CancelReasonNone, false, 1, 0, false, false)
	if rec.ErrorCode != "missing_asset" || rec.ErrorSource != "ContentGate" || rec.Stage != "content_gate" {
		t.Fatalf("expected structured missing_asset ContentGate record, got %+v", rec)
	}
	line := rec.LogLine()
	if strings.Contains(line, "secret_subdir") || !strings.Contains(line, "error_code=missing_asset") {
		t.Fatalf("unexpected summary log: %s", line)
	}
	// 同场景经 executeWorker / 既有 PDF 路径检验阻断语义且不碰既有成品
	existing := filepath.Join(t.TempDir(), "keep.pdf")
	sentinel := []byte("%PDF-1.4\n%OLD\n%%EOF\n")
	if wErr := os.WriteFile(existing, sentinel, 0o600); wErr != nil {
		t.Fatal(wErr)
	}
	_, existErr := PrintHTML(context.Background(), t.TempDir(), "<html><head></head><body>x</body></html>", existing, "", EngineLegacy, true, nil)
	if existErr == nil {
		t.Fatal("existing output PDF must reject export")
	}
	if got, _ := os.ReadFile(existing); string(got) != string(sentinel) {
		t.Fatalf("existing PDF modified: %q", got)
	}
}
