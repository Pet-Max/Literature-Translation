//go:build corpus

package tests

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/pipeline"
	"literature-translation/internal/render"
	"literature-translation/internal/repair"
	"literature-translation/internal/typstconv"
)

func externalCorpusRoot(t *testing.T) string {
	t.Helper()
	root := strings.TrimSpace(os.Getenv("LIT_CORPUS_DIR"))
	if root == "" {
		t.Skip("未设置 LIT_CORPUS_DIR，跳过外部只读样本回归")
	}
	if _, err := os.Stat(root); err != nil {
		t.Fatalf("已指定的外部样本目录不可访问: %v", err)
	}
	return root
}

// hasForbiddenControl 检查非代码区是否存在未清理的 C0（\x00-\x08, \x0B, \x0C, \x0E-\x1F）、DEL（\x7F）或 C1（\x80-\x9F）控制字符。
func hasForbiddenControl(s string) (rune, int, bool) {
	inFence := false
	lines := strings.Split(s, "\n")
	offset := 0
	for _, line := range lines {
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "```") || strings.HasPrefix(trim, "~~~") {
			inFence = !inFence
			offset += len(line) + 1
			continue
		}
		if !inFence {
			for i, r := range line {
				if (r >= 0x00 && r <= 0x08) || r == 0x0B || r == 0x0C || (r >= 0x0E && r <= 0x1F) || r == 0x7F || (r >= 0x80 && r <= 0x9F) {
					return r, offset + i, true
				}
			}
		}
		offset += len(line) + 1
	}
	return 0, 0, false
}

// TestExternalCorpusLangDetect 对清单内每个物理文件验证语言自动判定。
// 派生纯中文路径复用同一物理双语文件的语言判定。
func TestExternalCorpusLangDetect(t *testing.T) {
	root := externalCorpusRoot(t)
	inputs, err := discoverCorpusInputs(root)
	if err != nil {
		t.Fatalf("遍历样本目录失败: %v", err)
	}
	if err := checkCorpusManifest(strings.TrimSpace(os.Getenv("LIT_CORPUS_MANIFEST")), inputs); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, in := range inputs {
		if seen[in.Path] {
			continue
		}
		seen[in.Path] = true
		path, err := corpusRelativeFile(root, in.Path)
		if err != nil {
			t.Fatal(err)
		}
		// FileIsChinese 在读取失败时会刻意返回 false；此处先单独校验可读性，
		// 避免无法访问的英文文件借此跳过语言门禁。
		if _, err := os.ReadFile(path); err != nil {
			t.Fatal(err)
		}
		want := in.Kind == "bilingual" || in.Kind == "pure-zh" || in.Kind == "derived-pure-zh"
		if got := pipeline.FileIsChinese(path); got != want {
			t.Errorf("%s: FileIsChinese=%v want %v", in.Document, got, want)
		}
	}
	t.Logf("语言判定覆盖 %d 个物理文件、%d 条逻辑输入", len(seen), len(inputs))
}

// TestExternalCorpusInvariants 对外部归档目录中的所有文档（兼容 1 级平铺与 2 级学科树）
// 执行全流程只读不变量检查：
//   - Calibrate 严格幂等、零 NUL 泄漏、零非代码区 C0 控制字符；
//   - NormalizeStructure + render.BuildWithStats 仅允许良性 HTML 注释计数、零 ⟦M 占位符泄漏、无性能退化；
//   - typstconv.Convert 100% SpanCheck 对账覆盖、仅允许良性 HTML 注释计数且无转换中止错误；
//   - 按清单区分原始、替代解析、归档英文、双语、另存纯中文及派生纯中文。
//
// 主路径遵循生产校准策略，强制校准通过 LIT_CORPUS_STRESS 单独记录。
func TestExternalCorpusInvariants(t *testing.T) {
	root := externalCorpusRoot(t)
	var formulaFindings []corpusFormulaFinding
	formulaDocuments := map[string]bool{}
	if report := strings.TrimSpace(os.Getenv("LIT_CORPUS_FORMULA_REPORT")); report != "" {
		t.Cleanup(func() {
			b, err := json.MarshalIndent(formulaFindings, "", "  ")
			if err == nil {
				err = os.WriteFile(report, b, 0600)
			}
			if err != nil {
				t.Errorf("写入公式错误审查报告失败: %v", err)
			}
		})
	}
	formulaAllowlist, err := loadCorpusFormulaAllowlist(strings.TrimSpace(os.Getenv("LIT_CORPUS_FORMULA_ALLOWLIST")), root)
	if err != nil {
		t.Fatalf("加载公式源证据白名单失败: %v", err)
	}
	inputs, err := discoverCorpusInputs(root)
	if err != nil {
		t.Fatalf("遍历样本目录失败: %v", err)
	}
	if err := checkCorpusManifest(strings.TrimSpace(os.Getenv("LIT_CORPUS_MANIFEST")), inputs); err != nil {
		t.Fatal(err)
	}
	both := repair.Options{Spelling: true, Symbols: true}

	assertIdempotentClean := func(label, md, orig string, opts repair.Options) string {
		t.Helper()
		res1, err := repair.Calibrate(md, orig, opts)
		if err != nil {
			t.Fatalf("%s Calibrate Pass1 err: %v", label, err)
		}
		if strings.ContainsRune(res1.Text, 0) {
			t.Fatalf("%s Calibrate Pass1 泄漏 NUL (U+0000)", label)
		}
		if r, pos, bad := hasForbiddenControl(res1.Text); bad {
			t.Errorf("%s Calibrate Pass1 残留非代码区控制字符 U+%04X @ %d", label, r, pos)
		}
		if err := res1.Stats.BlockingError(); err != nil {
			t.Fatalf("%s 校准内容不完整: %v", label, err)
		}
		res2, err := repair.Calibrate(res1.Text, orig, opts)
		if err != nil {
			t.Fatalf("%s Calibrate Pass2 err: %v", label, err)
		}
		if res2.Text != res1.Text {
			t.Fatalf("%s Calibrate 非幂等（Pass2 != Pass1）: Pass2 stats=%+v", label, res2.Stats)
		}
		return res1.Text
	}
	type preparedInput struct {
		corpusInput
		PreparedPath  string `json:"prepared_path"`
		InputSHA256   string `json:"input_sha256"`
		Policy        string `json:"policy"`
		Scanned       bool   `json:"scanned"`
		SourceStatus  string `json:"source_status"`
		StressChanged bool   `json:"stress_changed"`
		StrictOutcome string `json:"strict_outcome"`
		StrictReason  string `json:"strict_reason,omitempty"`
		FormulaErrors int    `json:"formula_errors"`
	}
	var prepared []preparedInput
	preparedDir := strings.TrimSpace(os.Getenv("LIT_CORPUS_PREPARED_DIR"))
	if preparedDir != "" {
		if err := os.MkdirAll(preparedDir, 0700); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			b, err := json.MarshalIndent(prepared, "", "  ")
			if err == nil {
				err = os.WriteFile(filepath.Join(preparedDir, "inputs.json"), b, 0600)
			}
			if err != nil {
				t.Error(err)
			}
		})
	}

	benignCommentRe := regexp.MustCompile(`<!--[^>]*-->`)
	countBenignComments := func(s string) int {
		n := 0
		for _, m := range benignCommentRe.FindAllString(s, -1) {
			if !strings.HasPrefix(m, "<!--lit-") && !strings.HasPrefix(m, "<!-- lit-") {
				n++
			}
		}
		return n
	}

	internalPhRe := regexp.MustCompile(`⟦M\d+⟧`)
	assertRenderAndTypst := func(label, title, md string) (string, string, int) {
		t.Helper()
		formulaDocuments[label] = true
		norm, _ := repair.NormalizeStructure(md)
		allowedComments := countBenignComments(norm)
		start := time.Now()
		htmlDoc, st := render.BuildWithStats(norm, render.Options{Title: title, TOC: true})
		elapsed := time.Since(start)
		if elapsed > 6*time.Second {
			t.Errorf("%s BuildWithStats 耗时 %v 超过 6s 性能门禁", label, elapsed)
		}
		if st.RawHTMLOmitted > allowedComments {
			t.Errorf("%s RawHTMLOmitted = %d (allowed benign comments=%d)", label, st.RawHTMLOmitted, allowedComments)
		}
		if internalPhRe.MatchString(htmlDoc) {
			t.Errorf("%s HTML 输出泄漏内部占位符", label)
		}
		strictOutcome, strictReason := "converted", ""
		if _, strictErr := typstconv.Convert(norm, typstconv.DocOptions{Render: render.Options{Title: title, TOC: true}}); strictErr != nil {
			var conversion *typstconv.ConvertError
			strictOutcome, strictReason = "failed", strictErr.Error()
			if errors.As(strictErr, &conversion) && conversion.Kind == typstconv.FormulaUnsupported {
				strictOutcome = "controlled_refusal"
			} else {
				t.Errorf("%s 严格转换出现非预期错误: %v", label, strictErr)
			}
		}
		typRes, err := typstconv.Convert(norm, typstconv.DocOptions{
			FormulaFallback: true,
			Render:          render.Options{Title: title, TOC: true},
		})
		if err != nil {
			t.Errorf("%s typstconv.Convert 失败: %v", label, err)
			return "failed", err.Error(), typRes.Stats.FormulaErrors
		}
		if typRes.Stats.SpanCheckAccounted != typRes.Stats.SpanCheckTotal {
			t.Errorf("%s Typst SpanCheck 不完整: %d/%d", label, typRes.Stats.SpanCheckAccounted, typRes.Stats.SpanCheckTotal)
		}
		if typRes.Stats.RawHTMLOmitted > allowedComments {
			t.Errorf("%s Typst RawHTMLOmitted = %d (allowed benign comments=%d)", label, typRes.Stats.RawHTMLOmitted, allowedComments)
		}
		if internalPhRe.MatchString(typRes.Typst) {
			t.Errorf("%s Typst 输出泄漏内部占位符", label)
		}
		formulaFindings = append(formulaFindings, corpusFormulaFindingFor(label, norm, typRes.Typst, typRes.Stats.FormulaErrors))
		if err := checkCorpusFormulaErrors(formulaAllowlist, label, norm, typRes.Typst, typRes.Stats.FormulaErrors); err != nil {
			t.Errorf("%s 公式错误门禁失败: %v", label, err)
		}
		t.Logf("%s 已处理: render=%v texfix=%d typstFormulaErr=%d tables=%d",
			label, elapsed.Round(time.Millisecond), st.Affected, typRes.Stats.FormulaErrors, typRes.Stats.Tables)
		return strictOutcome, strictReason, typRes.Stats.FormulaErrors
	}

	type sourceText struct {
		text    string
		scanned bool
		err     error
	}
	sources := map[string]sourceText{}
	for _, in := range inputs {
		path, err := corpusRelativeFile(root, in.Path)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", in.Document, err)
		}
		md := string(b)
		p := preparedInput{corpusInput: in, Policy: "archive-reuse", SourceStatus: "not-required"}
		fresh := in.Kind == "raw-en" || in.Kind == "pipeline-en"
		if fresh || os.Getenv("LIT_CORPUS_STRESS") == "1" {
			source, ok := sources[in.SourceSHA256]
			if !ok {
				pdf, err := corpusRelativeFile(root, in.SourcePDF)
				if err != nil {
					t.Fatal(err)
				}
				source.text, source.scanned, source.err = pdftext.ExtractTextForRepair(pdf)
				sources[in.SourceSHA256] = source
			}
			p.Scanned = source.scanned
			p.SourceStatus = "available"
			if source.err != nil || strings.TrimSpace(source.text) == "" {
				p.SourceStatus = "unavailable"
				if fresh {
					p.Policy = "structure-only"
				}
				t.Logf("%s 源文本不可用，仅执行无损结构路径: %v", in.Document, source.err)
			} else if fresh {
				opts := both
				opts.Spelling = !source.scanned
				p.Policy = "fresh-calibration"
				if source.scanned {
					p.Policy = "scanned-symbols-only"
				}
				md = assertIdempotentClean(in.Document, md, source.text, opts)
			}
			if os.Getenv("LIT_CORPUS_STRESS") == "1" && p.SourceStatus == "available" && in.Mode != "bilingual" && in.Mode != "pure-zh" {
				stress := assertIdempotentClean(in.Document+"[stress-both]", string(b), source.text, both)
				p.StressChanged = stress != md
			}
		}
		if in.Derived {
			md, err = stripBilingualToPureZH(md)
			if err != nil {
				t.Fatalf("%s: %v", in.Document, err)
			}
		}
		if strings.TrimSpace(md) == "" {
			t.Fatalf("%s 有效输入为空", in.Document)
		}
		norm, st := repair.NormalizeStructure(md)
		if err := st.BlockingError(); err != nil {
			t.Fatalf("%s: %v", in.Document, err)
		}
		again, _ := repair.NormalizeStructure(norm)
		if again != norm {
			t.Errorf("%s 结构规整不幂等", in.Document)
		}
		p.InputSHA256 = corpusSHA256([]byte(norm))
		if preparedDir != "" {
			dir := filepath.Join(preparedDir, corpusSHA256([]byte(in.Document))[:20])
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			p.PreparedPath = filepath.Join(dir, "input.md")
			if err := os.WriteFile(p.PreparedPath, []byte(norm), 0600); err != nil {
				t.Fatal(err)
			}
		}
		p.StrictOutcome, p.StrictReason, p.FormulaErrors = assertRenderAndTypst(in.Document, filepath.Base(filepath.Dir(filepath.Dir(path))), norm)
		prepared = append(prepared, p)
	}
	// 解析器中间产物单独作为修复阶段压测输入，既不计为正式归档输入，也不计为最终成功导出的 PDF。
	if os.Getenv("LIT_CORPUS_STRESS") == "1" {
		type intermediateResult struct {
			Path         string `json:"path"`
			InputSHA256  string `json:"input_sha256"`
			SourceSHA256 string `json:"source_sha256"`
			OutputSHA256 string `json:"output_sha256,omitempty"`
			Status       string `json:"status"`
		}
		var results []intermediateResult
		seen := map[string]bool{}
		for _, in := range inputs {
			dir := filepath.Dir(filepath.Dir(filepath.Join(root, filepath.FromSlash(in.Path))))
			if seen[dir] {
				continue
			}
			seen[dir] = true
			full, err := filepath.Glob(filepath.Join(dir, "_process", "mineru", "result-*", "full.raw.md"))
			if err != nil {
				t.Fatal(err)
			}
			partDirs, err := filepath.Glob(filepath.Join(dir, "_process", "mineru", "parts", "part-*", "result-*"))
			if err != nil {
				t.Fatal(err)
			}
			sort.Strings(partDirs)
			check := func(path, md string) {
				rel, err := filepath.Rel(root, path)
				if err != nil {
					t.Fatal(err)
				}
				r := intermediateResult{Path: filepath.ToSlash(rel), InputSHA256: corpusSHA256([]byte(md)), SourceSHA256: in.SourceSHA256, Status: "source-unavailable"}
				source := sources[in.SourceSHA256]
				if source.err == nil && strings.TrimSpace(source.text) != "" {
					cal := assertIdempotentClean(r.Path+"[stress-intermediate]", md, source.text, both)
					r.Status, r.OutputSHA256 = "passed", corpusSHA256([]byte(cal))
				}
				results = append(results, r)
			}
			for _, path := range full {
				b, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				check(path, string(b))
			}
			if len(partDirs) > 0 {
				var parts []string
				for _, pd := range partDirs {
					path := filepath.Join(pd, "full.raw.md")
					b, err := os.ReadFile(path)
					if os.IsNotExist(err) {
						b, err = os.ReadFile(filepath.Join(pd, "full.md"))
					}
					if err != nil {
						t.Fatal(err)
					}
					if strings.TrimSpace(string(b)) == "" {
						t.Fatalf("empty parser part: %s", pd)
					}
					parts = append(parts, strings.TrimSpace(string(b)))
				}
				check(filepath.Join(dir, "_process", "mineru", "parts"), strings.Join(parts, "\n\n"))
			}
		}
		if preparedDir != "" {
			b, err := json.MarshalIndent(results, "", "  ")
			if err == nil {
				err = os.WriteFile(filepath.Join(preparedDir, "intermediate-results.json"), b, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
		}
		t.Logf("解析中间结果压力检查: %d 条", len(results))
	}
	if err := checkCorpusFormulaCoverage(formulaAllowlist, formulaDocuments); err != nil {
		t.Error(err)
	}
}

// 诊断报告仅列出待复核的公式异常条目，不授予任何豁免。
type corpusFormulaFinding struct {
	Document      string                     `json:"document"`
	InputSHA256   string                     `json:"input_sha256"`
	FormulaErrors int                        `json:"formula_errors"`
	Formulas      []corpusFormulaFindingItem `json:"formulas"`
}

type corpusFormulaFindingItem struct {
	Raw    string `json:"raw"`
	SHA256 string `json:"sha256"`
	Count  int    `json:"count"`
}

func corpusFormulaFindingFor(document, input, typst string, count int) corpusFormulaFinding {
	f := corpusFormulaFinding{Document: document, InputSHA256: corpusSHA256([]byte(input)), FormulaErrors: count}
	indexes := map[string]int{}
	for _, m := range corpusFormulaSourceRe.FindAllStringSubmatch(typst, -1) {
		raw, err := strconv.Unquote(m[1])
		if err != nil {
			continue
		}
		h := corpusSHA256([]byte(raw))
		if i, ok := indexes[h]; ok {
			f.Formulas[i].Count++
			continue
		}
		indexes[h] = len(f.Formulas)
		f.Formulas = append(f.Formulas, corpusFormulaFindingItem{Raw: raw, SHA256: h, Count: 1})
	}
	return f
}
