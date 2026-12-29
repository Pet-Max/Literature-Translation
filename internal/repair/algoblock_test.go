package repair

import (
	"strings"
	"testing"
)

func TestUnwrapAlgoBlocks(t *testing.T) {
	t.Run("algorithm_block_preserves_lines_and_unescapes_math_vs_prose_entities", func(t *testing.T) {
		in := "Before paragraph.\n\n" +
			"<div class=\"mineru-algorithm\" style=\"white-space: pre-wrap; font-family:monospace;\">\n" +
			"Algorithm 1 Demo Method\n" +
			"Require: $t_0, t_e, x_0$.\n" +
			"1: while $t + h &lt; t_e$ do\n" +
			"2: while k &lt; K and a &lt; b &gt; 0 do\n" +
			"3: return $x(t)$ where $0 < t &lt; t_e$\n" +
			"</div>\n\n" +
			"After paragraph."

		got, st := NormalizeStructure(in)
		if st.AlgoBlocks != 1 {
			t.Fatalf("AlgoBlocks = %d, want 1", st.AlgoBlocks)
		}
		if strings.Contains(got, "mineru-algorithm") || strings.Contains(got, "<div") || strings.Contains(got, "</div>") {
			t.Fatalf("wrapper div remained:\n%s", got)
		}
		if strings.Contains(got, "\n>") {
			t.Fatalf("must not emit blockquote markers:\n%s", got)
		}
		// 数学区内 &lt; 必须还原为 <（不能保留 &lt; 防止下游误剥 &）
		if !strings.Contains(got, "$t + h < t_e$") {
			t.Fatalf("math entity &lt; was not decoded:\n%s", got)
		}
		if !strings.Contains(got, "$0 < t < t_e$") {
			t.Fatalf("frozen math entity &lt; was not decoded:\n%s", got)
		}
		// 数学区外 &lt;/&gt; 必须安全转义为 \</\>，不形成伪 HTML 标签
		if !strings.Contains(got, `while k \< K and a \< b \> 0 do`) {
			t.Fatalf("prose entity was not safely escaped:\n%s", got)
		}
		// 相邻非空行以 <br> 保持逐行结构
		if strings.Count(got, "<br>\n") != 4 {
			t.Fatalf("expected 4 <br> line breaks, got %d:\n%s", strings.Count(got, "<br>\n"), got)
		}
		// 数学区内 < 与 &lt; 在 4 空格缩进行（空行之后）同样不得被当成缩进代码块吞掉或泄漏实体
		indentedIn := "Outside\n\n    kept indented code $x < y$\n\n<div class=\"mineru-algorithm\">\nHeader\n\n    1: if $a < b$ and $c &lt; d$ then\n</div>"
		indentedGot, indentedSt := NormalizeStructure(indentedIn)
		if indentedSt.AlgoBlocks != 1 {
			t.Fatalf("AlgoBlocks = %d, want 1", indentedSt.AlgoBlocks)
		}
		if !strings.Contains(indentedGot, "    kept indented code $x < y$") {
			t.Fatalf("outer indented code block should remain untouched:\n%s", indentedGot)
		}
		if !strings.Contains(indentedGot, `1\: if $a < b$ and $c < d$ then`) && !strings.Contains(indentedGot, "1: if $a < b$ and $c < d$ then") {
			t.Fatalf("indented math inside algorithm block damaged:\n%s", indentedGot)
		}
		if strings.Contains(indentedGot, "&lt;") || strings.Contains(indentedGot, "\n    1:") {
			t.Fatalf("entity or 4-space indent remained in unwrapped algo block:\n%s", indentedGot)
		}

		// 严格幂等
		got2, st2 := NormalizeStructure(got)
		if got2 != got || st2.AlgoBlocks != 0 {
			t.Fatalf("not idempotent:\npass1=%q\npass2=%q\nst2=%+v", got, got2, st2)
		}
	})

	t.Run("linguistic_examples_preserve_blank_groups_and_protect_leading_stars", func(t *testing.T) {
		in := "<div style='font-family:monospace;' class='extra mineru-algorithm'>\n" +
			"(12) a. *Alpha beta$_{i}$?\n" +
			"word gloss\n" +
			"b. ??*Gamma delta$_{j}$?\n" +
			"other gloss\n" +
			"</div>"

		got, st := NormalizeStructure(in)
		if st.AlgoBlocks != 1 {
			t.Fatalf("AlgoBlocks = %d, want 1", st.AlgoBlocks)
		}
		if !strings.Contains(got, `\*Alpha`) || !strings.Contains(got, `??\*Gamma`) {
			t.Fatalf("ungrammaticality stars across <br> should be escaped:\n%s", got)
		}
		if !strings.Contains(got, "beta$_{i}$?") {
			t.Fatalf("math inside linguistic example damaged:\n%s", got)
		}
	})

	t.Run("negative_guards_code_fence_other_div_nested_div_unclosed", func(t *testing.T) {
		cases := []struct {
			name string
			in   string
		}{
			{
				name: "inside_fenced_code",
				in:   "```html\n<div class=\"mineru-algorithm\">\n1: x\n</div>\n```",
			},
			{
				name: "inside_indented_code",
				in:   "Code example:\n\n    <div class=\"mineru-algorithm\">\n    1: x\n    </div>\n",
			},
			{
				name: "inside_inline_code",
				in:   "Literal `<div class=\"mineru-algorithm\">x</div>` here.",
			},
			{
				name: "non_matching_class_token",
				in:   "<div class=\"mineru-algorithm-other\">\n1: x\n</div>",
			},
			{
				name: "nested_div_bails_out",
				in:   "<div class=\"mineru-algorithm\">outer<div>inner</div></div>",
			},
			{
				name: "unclosed_div_bails_out",
				in:   "<div class=\"mineru-algorithm\">\n1: x\n",
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				got, st := NormalizeStructure(tc.in)
				if got != tc.in || st.AlgoBlocks != 0 {
					t.Fatalf("expected unchanged, got st=%+v text=%q", st, got)
				}
			})
		}
	})

	t.Run("block_interrupting_prefixes_escaped", func(t *testing.T) {
		in := "<div class=\"mineru-algorithm\">\n" +
			"Algorithm 2\n" +
			"# comment\n" +
			"> prompt\n" +
			"1. step one\n" +
			"- item\n" +
			"</div>"
		got, st := NormalizeStructure(in)
		if st.AlgoBlocks != 1 {
			t.Fatalf("AlgoBlocks = %d", st.AlgoBlocks)
		}
		for _, want := range []string{`\# comment`, `\> prompt`, `1\. step one`, `\- item`} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing escaped prefix %q in:\n%s", want, got)
			}
		}
	})
}

func TestSoftHyphenCalibrationProtection(t *testing.T) {
	orig := "This ap\u00AD\nplication in\u00AD\ntroduced inexpressibil\u00AD\nity as a domi\u00AD\nnant recov\u00AD\nery path with hy\u2010\nphenated forms and soft\u00ADware."
	md := "This application introduced inexpressibility as a dominant recovery path with hyphenated forms and software."

	vocab := BuildVocab(orig)
	for _, want := range []string{"application", "introduced", "inexpressibility", "dominant", "recovery", "hyphenated", "software"} {
		if _, ok := vocab[want]; !ok {
			t.Fatalf("vocab missing rejoined word %q", want)
		}
	}
	for _, poison := range []string{"plication", "troduced", "domi", "nant", "recov", "ery"} {
		if _, ok := vocab[poison]; ok {
			t.Fatalf("vocab poisoned by soft-hyphen fragment %q", poison)
		}
	}

	res, err := Calibrate(md, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	if res.Text != md {
		t.Fatalf("clean words mangled by soft-hyphen PDF text:\n  want: %q\n  got:  %q\n  details: %v", md, res.Text, res.Stats.Details)
	}
	// Verify true OCR spelling error is STILL fixed against soft-hyphenated PDF source
	damagedMD := "This aplication was domi nant in software."
	fixed, err := Calibrate(damagedMD, orig, both)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fixed.Text, "application") || !strings.Contains(fixed.Text, "dominant") {
		t.Fatalf("true OCR damage not repaired after soft-hyphen normalization: %q", fixed.Text)
	}
	// Idempotency
	if norm1 := normalizeOrig(orig); normalizeOrig(norm1) != norm1 {
		t.Fatalf("normalizeOrig not idempotent")
	}
}
