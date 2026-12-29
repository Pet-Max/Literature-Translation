package engine

import (
	"strings"
	"testing"
)

func TestAuditRegressionEngineFixes(t *testing.T) {
	t.Run("table_integrity_segment_level_math_spacing_and_tamper", func(t *testing.T) {
		src := "| Metric | Value |\n| --- | --- |\n| Acc | 48.7 $\\pm$ 8.9 |"
		f := freezeForTranslation(src)
		// 冻结态允许调整占位符周围空格，但拒绝篡改数值
		rowsSrc := extractValidatedTableRows(f.Text)
		if len(rowsSrc) < 3 {
			t.Fatalf("expected 3 table rows, got %d", len(rowsSrc))
		}
		srcCell := "48.7 ⟦F1⟧ 8.9"
		if tableCellChanged(srcCell, "48.7⟦F1⟧8.9") {
			t.Fatal("spacing adjustment around placeholder should not be rejected")
		}
		if !tableCellChanged(srcCell, "48.7 ⟦F1⟧ 9.8") {
			t.Fatal("numeric tampering in frozen cell must be rejected")
		}
		// 恢复态与冻结态口径一致
		if tableCellChanged(`48.7 $\pm$ 8.9`, `48.7$\pm$8.9`) {
			t.Fatal("spacing adjustment around restored math should not be rejected")
		}
		if !tableCellChanged(`48.7 $\pm$ 8.9`, `48.7 $\pm$ 9.8`) {
			t.Fatal("numeric tampering in restored cell must be rejected")
		}
	})

	t.Run("segmenter_inline_cut_trims_space_while_newline_preserves_indent", func(t *testing.T) {
		para := strings.TrimSpace(strings.Repeat("Sentence one two three. ", 12))
		parts := hardSplit(para, 100)
		if len(parts) < 2 {
			t.Fatalf("expected multiple parts, got %d", len(parts))
		}
		for i, p := range parts {
			if strings.HasPrefix(p, " ") || strings.HasSuffix(p, " ") {
				t.Fatalf("inline split part[%d] has stray boundary space: %q", i, p)
			}
		}
		// 换行切分保留下一行缩进
		indented := strings.Repeat("a", 80) + "\n    indented line here"
		nlParts := hardSplit(indented, 90)
		if len(nlParts) != 2 || !strings.HasPrefix(nlParts[1], "    indented") {
			t.Fatalf("newline split should preserve next-line indentation: %#v", nlParts)
		}
	})

	t.Run("validator_standalone_ref_prose_guards", func(t *testing.T) {
		for _, prose := range []string{
			"Appendix A. Proof of convergence (2020).",
			"However, Smith and the coauthors proved this in (2020).",
			"Specifically, Smith (2020) shows that convergence holds.",
		} {
			if isStandaloneRefEntry(prose) {
				t.Fatalf("prose falsely treated as standalone ref: %q", prose)
			}
		}
		for _, ref := range []string{
			"Smith, J., and Doe, K. (2020). A study of methods.",
			"Wang, L., Zhang, M., 2021. Deep models, J. Test 12, 34-45.",
		} {
			if !isStandaloneRefEntry(ref) {
				t.Fatalf("valid standalone ref missed: %q", ref)
			}
		}
	})
}
