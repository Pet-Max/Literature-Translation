package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"literature-translation/internal/markdownmeta"
)

// TestCrossStageFidelityBilingualAndTrailingQuote 锁定双语配对空行分隔与译文尾部引用块保留：
// 当译文本身以引用块结尾时，双语模式下译文与英文引用块之间须有空行分隔，
// 纯中文模式下尾部译文引用块须完整保留。
func TestCrossStageFidelityBilingualAndTrailingQuote(t *testing.T) {
	orig := []string{
		"As noted in prior work:\n\n> Energy is conserved in closed systems.",
	}
	trans := []string{
		"正如先前研究所指出的：\n\n> 封闭系统中的能量守恒。",
	}
	isRef := []bool{false}

	bi := AssembleTranslatedChunks(orig, trans, isRef, true)
	if !strings.Contains(bi, markdownmeta.BilingualStart+"\n\n"+trans[0]+"\n\n>") {
		t.Fatalf("双语配对缺少空行分隔或尾部译文引用受损:\n%s", bi)
	}
	if !strings.Contains(bi, markdownmeta.BilingualEnd) {
		t.Fatalf("双语配对缺少结束标记:\n%s", bi)
	}

	zh := AssembleTranslatedChunks(orig, trans, isRef, false)
	if !strings.Contains(zh, "> 封闭系统中的能量守恒。") {
		t.Fatalf("纯中文模式丢失尾部译文引用块:\n%s", zh)
	}
	if strings.Contains(zh, markdownmeta.BilingualStart) || strings.Contains(zh, "Energy is conserved") {
		t.Fatalf("纯中文模式不应包含双语标记或英文原文:\n%s", zh)
	}
}

// TestCrossStageFidelityMultiPartTableReassembly 锁定长管道表切分、翻译与重组后
// 行数、列数、单元格顺序与数值符号保持完整。
func TestCrossStageFidelityMultiPartTableReassembly(t *testing.T) {
	var tb strings.Builder
	tb.WriteString("| Sample | Delta | Date | Flux |\n")
	tb.WriteString("| --- | --- | --- | --- |\n")
	const rows = 28
	for i := 1; i <= rows; i++ {
		tb.WriteString("| Sample ")
		tb.WriteString(strings.Repeat("a", 40))
		tb.WriteString(" | -12.5 | 2025-03-14 | $3.2 \\times 10^{-4}$ |\n")
	}
	src := tb.String()
	chunks := Split(src, 900)
	if len(chunks) < 2 {
		t.Fatalf("预期长表切分为多段，实际仅 %d 段", len(chunks))
	}
	trans := make([]string, len(chunks))
	for i, ch := range chunks {
		trans[i] = strings.ReplaceAll(ch, "Sample", "样本")
		if errs := Validate(ch, trans[i]); len(errs) > 0 {
			t.Fatalf("分段 %d 校验失败: %v", i, errs)
		}
	}
	zh := AssembleTranslatedChunks(chunks, trans, make([]bool, len(chunks)), false)
	if got := strings.Count(zh, "| -12.5 | 2025-03-14 |"); got != rows {
		t.Fatalf("重组后数据行数 = %d，期望 %d", got, rows)
	}
	if errs := ValidateFinal(zh); len(errs) > 0 {
		t.Fatalf("重组后终稿校验失败: %v", errs)
	}
	if got := strings.Count(zh, "| --- | --- | --- | --- |"); got != 1 {
		t.Fatalf("纯中文重组后应合并为单张表，实际表头分隔行 = %d", got)
	}
}

// TestCrossStageFidelityFormulaMultisetAndNumbers 锁定公式多重集、负号/日期/科学记法
// 以及表格列数/单元格保真校验。
func TestCrossStageFidelityFormulaMultisetAndNumbers(t *testing.T) {
	src := "We measure $\\alpha + \\beta$ twice: first $\\alpha + \\beta$ at $-4.75$ K on 2025-03-14 " +
		"(rate $1.5 \\times 10^{-6}$ s$^{-1}$), then:\n\n$$E = mc^2$$\n\n" +
		"| Metric | Value | Note |\n| --- | --- | --- |\n| Bias | -0.25 | $x_1 < x_2$ |\n| Rate | 1.5e-6 | ok |\n"
	frozen := freezeForTranslation(src)
	dst := strings.ReplaceAll(frozen.Text, "We measure", "我们测量")
	dst = strings.ReplaceAll(dst, "twice: first", "两次：首次")
	dst = strings.ReplaceAll(dst, "Metric", "指标")
	dst = strings.ReplaceAll(dst, "Value", "数值")
	dst = strings.ReplaceAll(dst, "Note", "备注")
	dst = strings.ReplaceAll(dst, "Bias", "偏置")
	dst = strings.ReplaceAll(dst, "Rate", "速率")
	if errs := Validate(frozen.Text, dst); len(errs) > 0 {
		t.Fatalf("保真译文不应触发校验失败: %v", errs)
	}
	restored := Unfreeze(dst, frozen.Mapping)
	for _, want := range []string{"-4.75", "2025-03-14", `-0.25`, `1.5e-6`, `$$E = mc^2$$`} {
		if !strings.Contains(restored, want) {
			t.Fatalf("还原后丢失关键数值/公式 %q:\n%s", want, restored)
		}
	}
	if got := strings.Count(restored, `\alpha + \beta`); got != 2 {
		t.Fatalf("重复公式多重集计数 = %d，期望 2", got)
	}
	// 反例：丢失一条重复公式占位符须被 Validate 拒绝
	phs := Placeholders(frozen.Text)
	if len(phs) == 0 {
		t.Fatalf("预期冻结公式产生占位符: %q", frozen.Text)
	}
	dropped := strings.Replace(dst, fmt.Sprintf("⟦F%d⟧", phs[0]), "", 1)
	if dropped == dst {
		t.Fatalf("未能从译文移除占位符 %d: %q", phs[0], dst)
	}
	if errs := Validate(frozen.Text, dropped); len(errs) == 0 {
		t.Fatalf("丢失重复公式占位符未被 Validate 拦截")
	}
	// 反例：破坏表格列数须被 Validate 拒绝
	badTable := strings.Replace(dst, "| 偏置 |", "| 偏置", 1)
	if errs := Validate(frozen.Text, badTable); len(errs) == 0 {
		t.Fatalf("表格列数损坏未被 Validate 拦截")
	}
}

// TestCrossStageFidelityTranslateContextRoundTrip 端到端通过本地 mock LLM 验证
// 双语与纯中文产物均通过终稿结构校验且不丢失公式与引用块。
func TestCrossStageFidelityTranslateContextRoundTrip(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		userMsg := ""
		for _, m := range req.Messages {
			if m.Role == "user" {
				userMsg = m.Content
			}
		}
		reply := strings.ReplaceAll(userMsg, "The signal decays with", "信号按如下规律衰减：")
		reply = strings.ReplaceAll(reply, "Measured on", "测量日期为")
		resp, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": reply}},
			},
		})
		_, _ = w.Write(resp)
	}))
	defer srv.Close()

	md := "# Results\n\nThe signal decays with $\\tau = 2.5 \\times 10^{-3}$ s. Measured on 2025-03-14.\n"
	for _, bilingual := range []bool{false, true} {
		out := filepath.Join(t.TempDir(), "out.md")
		res, err := TranslateContext(context.Background(), TranslateOptions{
			MDText:    md,
			OutPath:   out,
			Bilingual: bilingual,
			LLM:       LLMOptions{BaseURL: srv.URL, APIKey: "dummy", Model: "local-test", Concurrency: 1},
		})
		if err != nil || len(res.Failed) != 0 {
			t.Fatalf("bilingual=%v TranslateContext failed: res=%+v err=%v", bilingual, res, err)
		}
		data, err := os.ReadFile(out)
		if err != nil {
			t.Fatal(err)
		}
		text := string(data)
		if errs := ValidateFinal(text); len(errs) > 0 {
			t.Fatalf("bilingual=%v ValidateFinal failed: %v\n%s", bilingual, errs, text)
		}
		if !strings.Contains(text, `\tau = 2.5 \times 10^{-3}`) || !strings.Contains(text, "2025-03-14") {
			t.Fatalf("bilingual=%v output lost formula or date:\n%s", bilingual, text)
		}
	}
}
