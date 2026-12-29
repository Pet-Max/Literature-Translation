//go:build corpus

package tests

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
	"time"

	"literature-translation/internal/markdownmeta"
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
		t.Skipf("外部样本目录不可访问 (%v)，跳过", err)
	}
	return root
}

// discoverCorpusDocDirs 递归发现单级目录（<论文>）与
// 按分类/阶段组织的多级目录结构。
func discoverCorpusDocDirs(root string) ([]string, error) {
	var dirs []string
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || !d.IsDir() || p == root {
			return werr
		}
		if hasSubDir(p, "01_en_pdf") || hasSubDir(p, "02_en_md") || hasSubDir(p, "03_zh_md") ||
			(hasSubDir(p, "en-pdf") && hasSubDir(p, "en-md")) {
			dirs = append(dirs, p)
			return filepath.SkipDir
		}
		return nil
	})
	sort.Strings(dirs)
	return dirs, err
}

func hasSubDir(parent, child string) bool {
	fi, err := os.Stat(filepath.Join(parent, child))
	return err == nil && fi.IsDir()
}

// hasForbiddenC0 检查非代码区是否存在未清理的 C0 控制字符（\x00-\x08, \x0B, \x0C, \x0E-\x1F）。
func hasForbiddenC0(s string) (rune, int, bool) {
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
				if (r >= 0x00 && r <= 0x08) || r == 0x0B || r == 0x0C || (r >= 0x0E && r <= 0x1F) {
					return r, offset + i, true
				}
			}
		}
		offset += len(line) + 1
	}
	return 0, 0, false
}

// stripBilingualToPureZH 从双语 Markdown（<!--lit-bilingual:start-->...<!--lit-bilingual:end-->）
// 中剥离每组末尾的英文引用块（> ...），还原纯中文路径用于回归验收。
func stripBilingualToPureZH(md string) string {
	var out strings.Builder
	rest := md
	for {
		sIdx := strings.Index(rest, markdownmeta.BilingualStart)
		if sIdx < 0 {
			out.WriteString(rest)
			break
		}
		out.WriteString(rest[:sIdx])
		afterStart := rest[sIdx+len(markdownmeta.BilingualStart):]
		eIdx := strings.Index(afterStart, markdownmeta.BilingualEnd)
		if eIdx < 0 {
			out.WriteString(afterStart)
			break
		}
		block := strings.TrimSpace(afterStart[:eIdx])
		// 剥离块尾连续的 > 英文引用行
		lines := strings.Split(block, "\n")
		end := len(lines)
		for end > 0 {
			t := strings.TrimSpace(lines[end-1])
			if t == "" || strings.HasPrefix(t, ">") {
				end--
				continue
			}
			break
		}
		zhPart := strings.TrimSpace(strings.Join(lines[:end], "\n"))
		if zhPart != "" {
			out.WriteString(zhPart)
			out.WriteString("\n\n")
		}
		rest = afterStart[eIdx+len(markdownmeta.BilingualEnd):]
	}
	return out.String()
}

// TestExternalCorpusLangDetect 遍历 LIT_CORPUS_DIR 下的归档目录结构，验证
// 02_en_md/*.md 与 03_zh_md/*_zh.md 的语言自动判定结果。全程只读。
func TestExternalCorpusLangDetect(t *testing.T) {
	root := externalCorpusRoot(t)
	checked := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, werr error) error {
		if werr != nil || d.IsDir() || !strings.HasSuffix(strings.ToLower(d.Name()), ".md") {
			return werr
		}
		parent := filepath.Base(filepath.Dir(p))
		lower := strings.ToLower(d.Name())
		switch {
		case (parent == "02_en_md" || parent == "en-md") && !strings.HasSuffix(lower, "_zh.md"):
			checked++
			if got := pipeline.FileIsChinese(p); got {
				t.Errorf("%s: FileIsChinese=true want false", p)
			}
		case parent == "03_zh_md" && strings.HasSuffix(lower, "_zh.md"):
			checked++
			if got := pipeline.FileIsChinese(p); !got {
				t.Errorf("%s: FileIsChinese=false want true", p)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("遍历样本目录失败: %v", err)
	}
	if checked == 0 {
		t.Skip("未发现按 02_en_md / en-md / 03_zh_md 组织的 Markdown 样本")
	}
}

// TestExternalCorpusInvariants 对外部归档目录中的所有文档（兼容 1 级平铺与 2 级学科树）
// 执行全流程只读不变量检查：
//   - Calibrate 严格幂等、零 NUL 泄漏、零非代码区 C0 控制字符；
//   - NormalizeStructure + render.BuildWithStats 零 RawHTMLOmitted、零 ⟦M 占位符泄漏、无性能退化；
//   - typstconv.Convert 100% SpanCheck 对账覆盖且无转换中止错误；
//   - 03_zh_md 同时验证双语与纯中文（剥离英文引用块）两条渲染/Typst 路径。
func TestExternalCorpusInvariants(t *testing.T) {
	root := externalCorpusRoot(t)
	docDirs, err := discoverCorpusDocDirs(root)
	if err != nil {
		t.Fatalf("遍历样本目录失败: %v", err)
	}
	both := repair.Options{Spelling: true, Symbols: true}

	assertIdempotentClean := func(label, md, orig string) string {
		t.Helper()
		res1, err := repair.Calibrate(md, orig, both)
		if err != nil {
			t.Fatalf("%s Calibrate Pass1 err: %v", label, err)
		}
		if strings.ContainsRune(res1.Text, 0) {
			t.Fatalf("%s Calibrate Pass1 泄漏 NUL (U+0000)", label)
		}
		if r, pos, bad := hasForbiddenC0(res1.Text); bad {
			t.Errorf("%s Calibrate Pass1 残留非代码区 C0 控制字符 U+%04X @ %d", label, r, pos)
		}
		res2, err := repair.Calibrate(res1.Text, orig, both)
		if err != nil {
			t.Fatalf("%s Calibrate Pass2 err: %v", label, err)
		}
		if res2.Text != res1.Text {
			t.Fatalf("%s Calibrate 非幂等（Pass2 != Pass1）: Pass2 stats=%+v", label, res2.Stats)
		}
		return res1.Text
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

	assertRenderAndTypst := func(label, title, md string) {
		t.Helper()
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
		if strings.Contains(htmlDoc, "⟦M") {
			t.Errorf("%s HTML 输出泄漏内部占位符", label)
		}
		typRes, err := typstconv.Convert(norm, typstconv.DocOptions{
			FormulaFallback: true,
			Render:          render.Options{Title: title, TOC: true},
		})
		if err != nil {
			t.Errorf("%s typstconv.Convert 失败: %v", label, err)
			return
		}
		if typRes.Stats.SpanCheckAccounted != typRes.Stats.SpanCheckTotal {
			t.Errorf("%s Typst SpanCheck 不完整: %d/%d", label, typRes.Stats.SpanCheckAccounted, typRes.Stats.SpanCheckTotal)
		}
		if typRes.Stats.RawHTMLOmitted > allowedComments {
			t.Errorf("%s Typst RawHTMLOmitted = %d (allowed benign comments=%d)", label, typRes.Stats.RawHTMLOmitted, allowedComments)
		}
		if strings.Contains(typRes.Typst, "⟦M") {
			t.Errorf("%s Typst 输出泄漏内部占位符", label)
		}
		t.Logf("%s OK: render=%v texfix=%d typstFormulaErr=%d tables=%d",
			label, elapsed.Round(time.Millisecond), st.Affected, typRes.Stats.FormulaErrors, typRes.Stats.Tables)
	}

	tested := 0
	for _, docDir := range docDirs {
		rel, _ := filepath.Rel(root, docDir)
		labelBase := filepath.ToSlash(rel)

		// 支持两种目录形态：归档目录（01_en_pdf/02_en_md）与原始目录（en-pdf/en-md）
		pdfs, _ := filepath.Glob(filepath.Join(docDir, "01_en_pdf", "*.pdf"))
		if len(pdfs) == 0 {
			pdfs, _ = filepath.Glob(filepath.Join(docDir, "en-pdf", "*.pdf"))
		}
		if len(pdfs) > 0 {
			orig, _ := pdftext.ExtractText(pdfs[0])
			var mdFiles []string
			for _, pat := range []string{
				filepath.Join(docDir, "02_en_md", "*.md"),
				filepath.Join(docDir, "en-md", "*.md"),
				filepath.Join(docDir, "_process", "mineru", "result-*", "full.raw.md"),
			} {
				found, _ := filepath.Glob(pat)
				mdFiles = append(mdFiles, found...)
			}
			sort.Strings(mdFiles)
			for _, m := range mdFiles {
				if strings.HasSuffix(strings.ToLower(m), ".bak") {
					continue
				}
				mdB, rerr := os.ReadFile(m)
				if rerr != nil {
					continue
				}
				tested++
				cal := assertIdempotentClean(labelBase+"/"+filepath.Base(m), string(mdB), orig)
				// 对原始英文解析产物（en-md）同步验收 render + typstconv，防止公式/表格底包回归
				if filepath.Base(filepath.Dir(m)) == "en-md" {
					assertRenderAndTypst(labelBase+"[raw-en]", filepath.Base(docDir), cal)
				}
			}

			// 若存在分片原始产物，按序拼接测一次
			partDirs, _ := filepath.Glob(filepath.Join(docDir, "_process", "mineru", "parts", "part-*", "result-*"))
			sort.Strings(partDirs)
			if len(partDirs) > 0 {
				var sb strings.Builder
				for _, pd := range partDirs {
					p := filepath.Join(pd, "full.raw.md")
					if _, serr := os.Stat(p); serr != nil {
						p = filepath.Join(pd, "full.md")
					}
					b, rerr := os.ReadFile(p)
					if rerr != nil {
						continue
					}
					if sb.Len() > 0 {
						sb.WriteString("\n\n")
					}
					sb.WriteString(strings.TrimSpace(string(b)))
				}
				if sb.Len() > 0 {
					tested++
					assertIdempotentClean(labelBase+"/parts", sb.String(), orig)
				}
			}
		}

		zhMDs, _ := filepath.Glob(filepath.Join(docDir, "03_zh_md", "*_zh.md"))
		for _, zm := range zhMDs {
			zhB, rerr := os.ReadFile(zm)
			if rerr != nil {
				continue
			}
			tested++
			zhStr := string(zhB)
			// 1) 双语模式全量验收
			assertRenderAndTypst(labelBase+"[bilingual]", filepath.Base(docDir), zhStr)
			// 2) 纯中文模式（剥离英文引用块）全量验收
			pureZH := stripBilingualToPureZH(zhStr)
			if strings.TrimSpace(pureZH) == "" {
				t.Errorf("%s 剥离双语引用后纯中文内容为空", zm)
				continue
			}
			assertRenderAndTypst(labelBase+"[pure-zh]", filepath.Base(docDir), pureZH)
		}
	}
	if tested == 0 {
		t.Skip("样本目录中未发现可测文档")
	}
}
