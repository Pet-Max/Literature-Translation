package typstconv

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"literature-translation/internal/render"
)

// TestNominalCoverageComplete 验证 KaTeX 0.16.22 全部用户向数学命令、文本命令与环境均已接入，
// 且 17 个 TeX 宏/展开原语与内部 @ 命令仍严格保持 FormulaUnsupported 红线。
func TestNominalCoverageComplete(t *testing.T) {
	primitives := setOf([]string{
		"char", "def", "edef", "errmessage", "expandafter", "futurelet", "gdef", "global",
		"let", "long", "message", "newcommand", "noexpand", "providecommand", "renewcommand",
		"show", "xdef",
	})
	specialMath := setOf([]string{
		"newline", "cr", "hline", "hdashline", "limits", "nolimits",
		"end", "right", "bgroup", "egroup", "begingroup", "endgroup", "verb",
	})
	specialText := setOf([]string{
		"newline", "hline", "hdashline", "end", "bgroup", "egroup", "begingroup", "endgroup", "verb",
	})

	var missMath []string
	userMath := 0
	for _, name := range katexMathNames {
		if strings.ContainsRune(name, '@') || primitives[name] {
			continue
		}
		userMath++
		_, inCmd := texCommands[name]
		_, inSym := katexSymbolMap[name]
		_, inInfix := texInfixNames[name]
		if !inCmd && !inSym && !inInfix && !texInternal[name] && !specialMath[name] {
			missMath = append(missMath, name)
		}
	}
	if len(missMath) > 0 {
		t.Fatalf("missing %d user-facing math commands: %v", len(missMath), missMath)
	}

	var missText []string
	userText := 0
	for _, name := range katexTextNames {
		if strings.ContainsRune(name, '@') || primitives[name] {
			continue
		}
		userText++
		c, inCmd := texCommands[name]
		_, inSym := katexTextSymbolMap[name]
		_, inMore := texTextMore[name]
		if !(inCmd && c.inText) && !inSym && !inMore && !texInternal[name] && !specialText[name] {
			missText = append(missText, name)
		}
	}
	if len(missText) > 0 {
		t.Fatalf("missing %d user-facing text commands: %v", len(missText), missText)
	}

	var missEnv []string
	for _, e := range katexEnvironments {
		if _, ok := texEnvs[e.name]; !ok && e.name != "CD" {
			missEnv = append(missEnv, e.name)
		}
	}
	if len(missEnv) > 0 {
		t.Fatalf("missing environments: %v", missEnv)
	}

	// 红线：17 个原语必须保持 FormulaUnsupported（不误判红或放行）。
	for name := range primitives {
		res := Formula(`\`+name+`\foo{x}`, false)
		if res.Kind != FormulaUnsupported {
			t.Errorf("primitive \\%s: got kind=%v (%q), want FormulaUnsupported", name, res.Kind, res.Reason)
		}
	}
	// 红线：6 个中间含 @ 的内部命令逐个锁定契约（5 个保持 FormulaUnsupported，\operatorname@ 已注册并支持）。
	for _, name := range []string{"bra@ket", "bra@set", "html@mathml", "tag@literal", "tag@paren"} {
		res := Formula(`\`+name+`{x}`, false)
		if res.Kind != FormulaUnsupported {
			t.Errorf("internal @-cmd \\%s: got kind=%v (%q), want FormulaUnsupported", name, res.Kind, res.Reason)
		}
	}
	if res := Formula(`\operatorname@{sin}`, false); res.Kind != FormulaConverted {
		t.Errorf("\\operatorname@{sin}: got kind=%v (%q), want FormulaConverted", res.Kind, res.Reason)
	}
	// \ce（未启用 mhchem）与 KaTeX 一致保持 FormulaRed。
	if res := Formula(`\ce{H2O}`, false); res.Kind != FormulaRed {
		t.Errorf("\\ce{H2O}: got kind=%v, want FormulaRed", res.Kind)
	}
	// 非 CSS 标准色名保持 FormulaUnsupported。
	if res := Formula(`\textcolor{notacssname}{x}`, false); res.Kind != FormulaUnsupported {
		t.Errorf("unknown color: got kind=%v, want FormulaUnsupported", res.Kind)
	}
	t.Logf("Nominal coverage: math=%d/%d text=%d/%d envs=%d/%d (excluding @-internal & 17 primitives)",
		userMath, userMath, userText, userText, len(katexEnvironments), len(katexEnvironments))
}

// TestFormulaSemanticBoundariesAndInvariants 锁定全部语义边界、与内置 KaTeX 一致性反例、
// auditScopeForRed 上下文审计、array 列对齐、\rq 连字与 U+1D400..U+1D7FF 逐码位分流。
func TestFormulaSemanticBoundariesAndInvariants(t *testing.T) {
	cases := []struct {
		name string
		tex  string
		disp bool
		want FormulaKind
	}{
		// 强制 modeText 命令的判红与合法文本/内嵌数学边界
		{"fbox_sub_red", `\fbox{x_2}`, false, FormulaRed},
		{"raisebox_sub_red", `\raisebox{2pt}{x_2}`, false, FormulaRed},
		{"raisebox_alpha_red", `\raisebox{2pt}{\alpha}`, false, FormulaRed},
		{"colorbox_sub_red", `\colorbox{red}{x_2}`, false, FormulaRed},
		{"fcolorbox_sub_red", `\fcolorbox{red}{blue}{x_2}`, false, FormulaRed},
		{"underbar_sub_red", `\underbar{x_2}`, false, FormulaRed},
		{"underbar_alpha_red", `\underbar{\alpha}`, false, FormulaRed},
		{"underline_sub_ok", `\underline{x_2}`, false, FormulaConverted},
		{"text_sub_red", `\text{x_2}`, false, FormulaRed},
		{"text_sup_red", `\text{x^2}`, false, FormulaRed},
		{"text_nested_paren_ok", `\text{\(x^2\)}`, false, FormulaConverted},
		{"tag_nested_paren_ok", `\tag{\(\sigma_{11}(t)\)} x`, true, FormulaConverted},
		{"fbox_nested_paren_ok", `\fbox{\(x^2\)}`, false, FormulaConverted},
		{"underbar_nested_paren_ok", `\underbar{\(x^2\)}`, false, FormulaConverted},
		{"raisebox_nested_paren_ok", `\raisebox{2pt}{\(x^2\)}`, false, FormulaConverted},
		{"colorbox_nested_paren_ok", `\colorbox{red}{\(x^2\)}`, false, FormulaConverted},
		{"fcolorbox_nested_paren_ok", `\fcolorbox{red}{blue}{\(x^2\)}`, false, FormulaConverted},
		{"text_unmatched_close_paren_red", `\text{a\)b}`, false, FormulaRed},
		{"math_paren_red", `\(x^2\)`, false, FormulaRed},

		// auditScopeForRed 强制文本/数学上下文同步
		{"audit_fbox_textormath_def", `\fbox{\TextOrMath{\def\x{1}}{\equivq}}`, false, FormulaUnsupported},
		{"audit_underbar_textormath_def", `\underbar{\TextOrMath{\def\x{1}}{\equivq}}`, false, FormulaUnsupported},
		{"audit_raisebox_textormath_def", `\raisebox{2pt}{\TextOrMath{\def\x{1}}{\equivq}}`, false, FormulaUnsupported},
		{"audit_colorbox_textormath_def", `\colorbox{red}{\TextOrMath{\def\x{1}}{\equivq}}`, false, FormulaUnsupported},
		{"audit_fcolorbox_textormath_def", `\fcolorbox{red}{blue}{\TextOrMath{\def\x{1}}{\equivq}}`, false, FormulaUnsupported},
		{"audit_tag_textormath_def", `\tag{\TextOrMath{\def\x{1}}{\equivq}} x`, true, FormulaUnsupported},
		{"audit_tag_star_textormath_def", `\tag*{\TextOrMath{\def\x{1}}{\equivq}} x`, true, FormulaUnsupported},
		{"audit_text_boxed_textormath_red", `\text{\boxed{\TextOrMath{\def\x{1}}{\equivq}}}`, false, FormulaRed},

		// \\[长度] 边界（禁止特判 \\*，禁止 skipSpaces，拒绝空长度）
		{"lb_pos_ok", `a\\[3pt]b`, true, FormulaConverted},
		{"lb_neg_ok", `a\\[-3pt]b`, true, FormulaConverted},
		{"lb_inline_ok", `a\\[3pt]b`, false, FormulaConverted},
		{"lb_empty_red", `a\\[]b`, true, FormulaRed},
		{"lb_spaces_only_red", `a\\[   ]b`, true, FormulaRed},
		{"lb_bad_size_red", `a\\[oops]b`, true, FormulaRed},
		{"lb_bad_unit_red", `a\\[3zz]b`, true, FormulaRed},
		{"lb_star_oops_ok", `a\\*[oops]b`, true, FormulaConverted},
		{"lb_space_before_bracket_ok", `a\\ [3pt]b`, true, FormulaConverted},
		{"lb_space_before_oops_ok", `a\\ [oops]b`, true, FormulaConverted},
		{"lb_text_pos_ok", `\text{a\\[3pt]b}`, false, FormulaConverted},
		{"lb_text_empty_red", `\text{a\\[]b}`, false, FormulaRed},
		{"lb_eq_pos_ok", `\begin{equation}a\\[3pt]b\end{equation}`, true, FormulaConverted},
		{"lb_eq_star_oops_ok", `\begin{equation}a\\*[oops]b\end{equation}`, true, FormulaConverted},
		{"lb_cr_brack_ok", `\begin{array}{c}a\cr[oops]b\end{array}`, true, FormulaConverted},
		{"lb_newline_brack_ok", `a\newline[oops]b`, true, FormulaConverted},

		// 8 个狄拉克/集合固定宏语义边界
		{"set_nested_inner_bar", `\Set{{a|b}|c}`, false, FormulaConverted},
		{"braket_dbar_ok", `\Braket{a\|b|c}`, false, FormulaConverted},
		{"braket_double_pipe_ok", `\Braket{a||b}`, false, FormulaConverted},
		{"set_dbar_ok", `\Set{a\|b|c}`, false, FormulaConverted},
		{"set_double_pipe_ok", `\Set{a||b|c}`, false, FormulaConverted},
		{"small_set_double_pipe_ok", `\set{a||b}`, false, FormulaConverted},
		{"small_set_dbar_then_bar_ok", `\set{a\|b|c}`, false, FormulaConverted},
		{"braket_nested_set_ok", `\Braket{\Set{a|b}|c}`, false, FormulaConverted},
		{"set_nested_braket_ok", `\Set{\Braket{a|b}|c}`, false, FormulaConverted},
		{"braket_text_bar_red", `\Braket{\text{a|b}}`, false, FormulaRed},
		{"set_text_bar_red", `\Set{\text{a|b}}`, false, FormulaRed},
		{"braket_text_nobar_ok", `\Braket{\text{ab}}`, false, FormulaConverted},
		{"text_set_plain_ok", `\text{\set{a b}}`, false, FormulaConverted},
		{"text_set_bar_red", `\text{\set{a|b}}`, false, FormulaRed},
		{"text_set_dbar_red", `\text{\set{a\|b}}`, false, FormulaRed},
		{"text_set_sub_red", `\text{\set{x_2}}`, false, FormulaRed},
		{"text_set_nested_math_bar_ok", `\text{\set{\(a|b\)}}`, false, FormulaConverted},
		{"text_Set_red", `\text{\Set{x}}`, false, FormulaRed},
		{"text_bra_red", `\text{\bra{x}}`, false, FormulaRed},
		{"bra_missing_arg_red", `\bra`, false, FormulaRed},
		{"sup_bra_bare_red", `x^\bra{a}`, false, FormulaRed},
		{"sup_Braket_bare_red", `x^\Braket{a}`, false, FormulaRed},
		{"sup_set_bare_ok", `x^\set{a}`, false, FormulaConverted},

		// 盒模型参数模式 + \smash + \rq + 文本模式命令
		{"hbox_sub_red", `\hbox{x_2}`, false, FormulaRed},
		{"hbox_nested_math_ok", `\hbox{\(x^2\)}`, false, FormulaConverted},
		{"llap_sub_red", `\llap{x_2}`, false, FormulaRed},
		{"rlap_sub_red", `\rlap{x_2}`, false, FormulaRed},
		{"clap_sub_red", `\clap{x_2}`, false, FormulaRed},
		{"llap_nested_math_ok", `\llap{\(x^2\)}`, false, FormulaConverted},
		{"mathllap_math_ok", `\mathllap{x_2}`, false, FormulaConverted},
		{"mathllap_text_sub_red", `\text{\mathllap{x_2}}`, false, FormulaRed},
		{"mathllap_text_ok", `\text{\mathllap{a b}}`, false, FormulaConverted},
		{"hphantom_text_sub_red", `\text{\hphantom{x_2}}`, false, FormulaRed},
		{"vphantom_text_sub_red", `\text{\vphantom{x_2}}`, false, FormulaRed},
		{"kaBlue_text_sub_red", `\text{\kaBlue{x_2}}`, false, FormulaRed},
		{"kaGreen_text_ok", `\text{\kaGreen{a b}}`, false, FormulaConverted},
		{"textcircled_text_sub_red", `\text{\textcircled{x_2}}`, false, FormulaRed},
		{"vcenter_text_red", `\text{\vcenter{a}}`, false, FormulaRed},
		{"bcancel_text_red", `\text{\bcancel{a}}`, false, FormulaRed},
		{"sout_text_red", `\text{\sout{a}}`, false, FormulaRed},
		{"smash_empty_ok", `\smash[]{x}`, false, FormulaConverted},
		{"smash_foo_ok", `\smash[foo]{x}`, false, FormulaConverted},
		{"smash_t_ok", `\smash[t]{x}`, false, FormulaConverted},
		{"smash_b_ok", `\smash[b]{x}`, false, FormulaConverted},
		{"smash_tb_ok", `\smash[tb]{x}`, false, FormulaConverted},
		{"text_boxed_math_ok", `\text{\boxed{x^2}}`, false, FormulaConverted},
		{"text_cal_ok", `\text{\cal x}`, false, FormulaConverted},
		{"text_mathstrut_ok", `\text{a\mathstrut b}`, false, FormulaConverted},
		{"text_dots_ok", `\text{a\dotsc b\dotso c\dotsx d}`, false, FormulaConverted},
		{"text_htmlClass_ok", `\text{\htmlClass{a}{b}}`, false, FormulaConverted},
		{"text_htmlClass_sub_red", `\text{\htmlClass{a}{x_2}}`, false, FormulaRed},
		{"text_htmlData_bad_red", `\text{\htmlData{bad}{b}}`, false, FormulaRed},
		{"rq_math_ok", `x\rq^2`, false, FormulaConverted},
		{"rq_double_sup_red", `x^2\rq`, false, FormulaRed},
		{"rq_sup_bare_red", `x^\rq`, false, FormulaRed},
		{"rq_sub_bare_red", `x_\rq`, false, FormulaRed},
		{"rq_hat_bare_ok", `\hat\rq`, false, FormulaConverted},
		{"rq_mixed_primes_ok", `x'\rq + y\rq'`, false, FormulaConverted},

		// 矩阵框线边界
		{"eq_single_hline_ok", `\begin{equation}\hline a\end{equation}`, true, FormulaConverted},
		{"eq_second_hline_red", `\begin{equation}\hline a \\ \hline b\end{equation}`, true, FormulaRed},
		{"array_midcell_hline_red", `\begin{array}{c} a \hline b \end{array}`, true, FormulaRed},
		{"array_trail_hline_ok", `\begin{array}{c} a \\ \hline \end{array}`, true, FormulaConverted},
		{"array_only_hline_ok", `\begin{array}{c} \hline \end{array}`, true, FormulaConverted},
		{"array_double_relax_hline_red", `\begin{array}{c}\relax\relax\hline a\end{array}`, true, FormulaRed},
		{"array_mixed_rules_ok", `\begin{array}{|r||c:l|}\hline\hline a & b & c \\ \hdashline d & e & f \\ \hline \end{array}`, true, FormulaConverted},
		{"matrix_hline_ok", `\begin{pmatrix}\hline 1 & 2 \\ \hdashline 3 & 4 \\ \hline\end{pmatrix}`, true, FormulaConverted},

		// \phase / \angl / \angln / CD 语法边界
		{"phase_math_ok", `\phase{30^\circ}`, false, FormulaConverted},
		{"phase_text_red", `\text{\phase{30}}`, false, FormulaRed},
		{"angl_sub_red", `\angl{x_2}`, false, FormulaRed},
		{"angl_nested_math_ok", `\angl{\(x^2\)}`, false, FormulaConverted},
		{"angl_text_red", `\text{\angl{n}}`, false, FormulaRed},
		{"angln_math_ok", `\angln`, false, FormulaConverted},
		{"angln_text_red", `\text{\angln}`, false, FormulaRed},
		{"cd_inline_red", `\begin{CD} A @>>> B \end{CD}`, false, FormulaRed},
		{"cd_hline_red", `\begin{CD} \hline A @>>> B \end{CD}`, true, FormulaRed},
		{"cd_missing_close_red", `\begin{CD} A @>f> B \end{CD}`, true, FormulaRed},
		{"cd_bad_char_red", `\begin{CD} A @X B \end{CD}`, true, FormulaRed},
		{"cd_at_end_red", `\begin{CD} A @ \end{CD}`, true, FormulaRed},
		{"cd_at_brace_red", `\begin{CD} A @{>} B \end{CD}`, true, FormulaRed},
		{"cd_double_at_red", `\begin{CD} A @@>>> B \end{CD}`, true, FormulaRed},
		{"cd_brack_oops_ok", `\begin{CD} A @>f>> B \\[oops] C \end{CD}`, true, FormulaConverted},
		{"cd_amp_ok", `\begin{CD} A & B \end{CD}`, true, FormulaConverted},
		{"cd_braced_gt_ok", `\begin{CD} A @>{a>b}>> B \end{CD}`, true, FormulaConverted},
		{"cd_leftright_gt_ok", `\begin{CD} A @>\left(a>b\right)>> B \end{CD}`, true, FormulaConverted},
		{"cd_text_at_ok", `\begin{CD} \text{a@b} @>>> C \end{CD}`, true, FormulaConverted},
		{"cd_empty_ok", `\begin{CD} \end{CD}`, true, FormulaConverted},
		{"cd_nested_aligned_ok", `\begin{aligned}\begin{CD} A @>f>> B \\ @VgVV @AAhA \\ C @= D \end{CD}\end{aligned}`, true, FormulaConverted},

		// 单记号文本参数与有界记号流
		{"bare_text_char_ok", `\text x`, false, FormulaConverted},
		{"bare_fbox_char_ok", `\fbox x`, false, FormulaConverted},
		{"bare_hbox_char_ok", `\hbox x`, false, FormulaConverted},
		{"bare_underbar_char_ok", `\underbar x`, false, FormulaConverted},
		{"bare_angl_char_ok", `\angl x`, false, FormulaConverted},
		{"bare_colorbox_char_ok", `\colorbox{red} x`, false, FormulaConverted},
		{"bare_fcolorbox_char_ok", `\fcolorbox{red}{blue} x`, false, FormulaConverted},
		{"bare_raisebox_char_ok", `\raisebox{2pt} x`, false, FormulaConverted},
		{"bare_text_hyphen_ok", `\text -`, false, FormulaConverted},
		{"bare_text_dots_ok", `\text\dots`, false, FormulaConverted},
		{"bare_text_paren_red", `\text\(x^2\)`, false, FormulaRed},
		{"bare_fbox_paren_red", `\fbox\(x^2\)`, false, FormulaRed},
		{"bare_underbar_paren_red", `\underbar\(x^2\)`, false, FormulaRed},
		{"bare_hbox_paren_red", `\hbox\(x^2\)`, false, FormulaRed},
		{"bare_angl_paren_red", `\angl\(x^2\)`, false, FormulaRed},
		{"bare_frac_digits_ok", `\frac 12`, false, FormulaConverted},
		{"bare_hat_set_red", `\hat\set{a}`, false, FormulaRed},
		{"bare_hat_bra_red", `\hat\bra{a}`, false, FormulaRed},
		{"bare_hat_Bra_red", `\hat\Bra{a}`, false, FormulaRed},
		{"bare_text_set_red", `\text\set{a}`, false, FormulaRed},
		{"bare_frac_set_red", `\frac\set{a}b`, false, FormulaRed},
		{"bare_underline_set_red", `\underline\set{a}`, false, FormulaRed},

		// \set 记号流回接（不人为包装整体原子）
		{"sup_set_then_sup_ok", `x^\set{a}^2`, false, FormulaConverted},
		{"sup_set_bar_ok", `x^\set{a|b}`, false, FormulaConverted},
		{"set_trailing_sup_ok", `\set{a}^2`, false, FormulaConverted},
		{"sqrt_set_bare_ok", `\sqrt\set{a}`, false, FormulaConverted},
		{"sqrt_bra_bare_red", `\sqrt\bra{a}`, false, FormulaRed},
		{"left_set_right_ok", `\left\set{a}\right)`, false, FormulaConverted},
		{"set_cross_leftright_ok", `\set{\left(a}\right)`, false, FormulaConverted},
		{"infix_over_set_ok", `{\set{a}\over\set{b}}`, false, FormulaConverted},

		// 控制符号间距裸参数拒绝（仅 scriptArg/readItem/readDelim，保留 \hat\,）与 \verb 边界
		{"braket_sup_bar_red", `\Braket{a^|b}`, false, FormulaRed},
		{"Set_sub_bar_red", `\Set{a_|b}`, false, FormulaRed},
		{"set_sup_bar_ok", `\set{a^|b}`, false, FormulaConverted},
		{"sup_thinspace_sym_red", `x^\,`, false, FormulaRed},
		{"sup_medspace_colon_red", `x^\:`, false, FormulaRed},
		{"sup_thickspace_sym_red", `x^\;`, false, FormulaRed},
		{"sup_medspace_gt_red", `x^\>`, false, FormulaRed},
		{"sup_negspace_sym_red", `x^\!`, false, FormulaRed},
		{"sup_ctrl_space_ok", `x^\ `, false, FormulaConverted},
		{"sqrt_thinspace_sym_red", `\sqrt\,`, false, FormulaRed},
		{"sqrt_medspace_colon_red", `\sqrt\:`, false, FormulaRed},
		{"sqrt_thickspace_sym_red", `\sqrt\;`, false, FormulaRed},
		{"sqrt_medspace_gt_red", `\sqrt\>`, false, FormulaRed},
		{"sqrt_negspace_sym_red", `\sqrt\!`, false, FormulaRed},
		{"sqrt_ctrl_space_ok", `\sqrt\ `, false, FormulaConverted},
		{"left_ctrl_gt_red", `\left\>`, false, FormulaRed},
		{"hat_thinspace_sym_ok", `\hat\,`, false, FormulaConverted},
		{"hat_medspace_colon_ok", `\hat\:`, false, FormulaConverted},
		{"hat_thickspace_sym_ok", `\hat\;`, false, FormulaConverted},
		{"hat_medspace_gt_ok", `\hat\>`, false, FormulaConverted},
		{"hat_negspace_sym_ok", `\hat\!`, false, FormulaConverted},
		{"Braket_verb_red", `\Braket{\verb|a|}`, false, FormulaRed},
		{"Set_verb_red", `\Set{\verb|a|}`, false, FormulaRed},
		{"set_verb_red", `\set{\verb|a|}`, false, FormulaRed},
		{"Set_verb_after_bar_red", `\Set{a|b\verb|c|}`, false, FormulaRed},
		{"set_verb_after_bar_red", `\set{a|b\verb|c|}`, false, FormulaRed},
		{"Braket_nested_bra_verb_red", `\Braket{\bra{\verb|a|}|b}`, false, FormulaRed},
		{"bra_verb_ok", `\bra{\verb|a|}`, false, FormulaConverted},
		{"ket_verb_ok", `\ket{\verb|a|}`, false, FormulaConverted},
		{"braket_verb_ok", `\braket{\verb|a|}`, false, FormulaConverted},
		{"Bra_verb_ok", `\Bra{\verb|a|}`, false, FormulaConverted},
		{"Ket_verb_ok", `\Ket{\verb|a|}`, false, FormulaConverted},

		// CD 语法原子扫描与 \bgroup...\egroup / \left...\right 保护
		{"bgroup_egroup_ok", `\bgroup x\egroup`, false, FormulaConverted},
		{"bgroup_rbrace_ok", `\bgroup x}`, false, FormulaConverted},
		{"lbrace_egroup_ok", `{x\egroup`, false, FormulaConverted},
		{"cd_text_bare_gt_ok", `\begin{CD}A @>\text> >> B\end{CD}`, true, FormulaConverted},
		{"cd_sup_bare_gt_ok", `\begin{CD}A @>x^> >> B\end{CD}`, true, FormulaConverted},
		{"cd_sqrt_bare_gt_ok", `\begin{CD}A @>\sqrt> >> B\end{CD}`, true, FormulaConverted},
		{"cd_bgroup_gt_ok", `\begin{CD}A @>\bgroup >\egroup >> B\end{CD}`, true, FormulaConverted},
		{"cd_leftright_break_ok", `\begin{CD}\left(A\\B\right)\end{CD}`, true, FormulaConverted},
		{"cd_label_leftright_break_ok", `\begin{CD}A @>\left(a\\b\right)>> B\end{CD}`, true, FormulaConverted},
		{"cd_label_verb_gt_ok", `\begin{CD}A @>\verb|>|>> B\end{CD}`, true, FormulaConverted},
		{"cd_label_ctrl_gt_ok", `\begin{CD}A @>a\gt b>> B\end{CD}`, true, FormulaConverted},
		{"cd_label_set_gt_ok", `\begin{CD}A @>\set{>}>> B\end{CD}`, true, FormulaConverted},
		{"cd_newline_row_ok", `\begin{CD}A \newline B\end{CD}`, true, FormulaConverted},
		{"cd_text_bare_at_ok", `\begin{CD}\text @ @>>> B\end{CD}`, true, FormulaConverted},
		{"cd_sup_bare_at_ok", `\begin{CD}x^@ @>>> B\end{CD}`, true, FormulaConverted},
		{"cd_scripted_at_ok", `\begin{CD}A @^2>>> B\end{CD}`, true, FormulaConverted},
		{"cd_scripted_close_gt_red", `\begin{CD}A @>f>g>^2 B\end{CD}`, true, FormulaRed},
		{"cd_at_ctrl_gt_red", `\begin{CD}A @\gt>> B\end{CD}`, true, FormulaRed},
		{"cd_label_newline_red", `\begin{CD}A @>f\newline g>> B\end{CD}`, true, FormulaRed},

		// \smash[...] 真正解析与错误/宏审计
		{"smash_undef_red", `\smash[\bad]{x}`, false, FormulaRed},
		{"smash_after_char_undef_red", `\smash[a \bad]{x}`, false, FormulaRed},
		{"smash_double_brace_red", `\smash[{t}{b}]{x}`, false, FormulaRed},
		{"smash_text_alpha_red", `\text{\smash[\alpha]{x}}`, false, FormulaRed},
		{"smash_text_sub_red", `\text{\smash[x_2]{y}}`, false, FormulaRed},
		{"smash_def_unsup", `\smash[\def\x{t}]{x}`, false, FormulaUnsupported},
		{"smash_after_char_def_unsup", `\smash[a \def\x{1}]{x}`, false, FormulaUnsupported},
		{"smash_braced_t_ok", `\smash[{t}]{x_j}`, false, FormulaConverted},
		{"smash_nested_brace_t_ok", `\smash[{{t}}]{x_j}`, false, FormulaConverted},
		{"smash_space_tb_math_ok", `\smash[t b]{x_j}`, false, FormulaConverted},
		{"smash_relax_tb_ok", `\smash[t\relax b]{x_j}`, false, FormulaConverted},
		{"smash_atb_ok", `\smash[a t b]{x_j}`, false, FormulaConverted},
		{"smash_tab_ok", `\smash[t a b]{x_j}`, false, FormulaConverted},
		{"smash_text_t_ok", `\smash[\text{t}]{x_j}`, false, FormulaConverted},
		{"smash_mathrm_t_ok", `\smash[\mathrm{t}]{x_j}`, false, FormulaConverted},
		{"smash_sup_t_ok", `\smash[t^2]{x_j}`, false, FormulaConverted},
		{"smash_text_space_tb_ok", `\text{\smash[t b]{x}}`, false, FormulaConverted},
		{"smash_text_relax_tb_ok", `\text{\smash[t\relax b]{x}}`, false, FormulaConverted},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := Formula(tc.tex, tc.disp)
			if got.Kind != tc.want {
				t.Fatalf("Formula(%q, %v) = %v (%q), want %v", tc.tex, tc.disp, got.Kind, got.Reason, tc.want)
			}
		})
	}

	// 实时对照内嵌 KaTeX 0.16.22 核验全部 Converted / Red 用例，确保零误拒或误收。
	strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
	nodeBin := findOptionalBin("NODE_BIN", "node")
	if nodeBin == "" && strict {
		t.Fatal("TYPSTCONV_STRICT_ACCEPTANCE=1 requires NODE_BIN/node for live KaTeX diff")
	}
	if nodeBin != "" {
		katexPath, err := filepath.Abs(filepath.Join("..", "render", "assets", "katex", "katex.min.js"))
		if err != nil {
			t.Fatal(err)
		}
		type diffItem struct {
			Name string `json:"name"`
			Tex  string `json:"tex"`
			Disp bool   `json:"disp"`
			Want string `json:"want"`
		}
		var payload []diffItem
		for _, tc := range cases {
			if tc.want == FormulaConverted {
				payload = append(payload, diffItem{tc.name, tc.tex, tc.disp, "ok"})
			} else if tc.want == FormulaRed {
				payload = append(payload, diffItem{tc.name, tc.tex, tc.disp, "red"})
			}
		}
		raw, _ := json.Marshal(payload)
		js := `const k=require(process.argv[1]);const xs=JSON.parse(require('fs').readFileSync(0,'utf8'));for(const x of xs){let ok=true,msg='';try{k.renderToString(x.tex,{displayMode:x.disp,throwOnError:true,strict:'ignore'})}catch(e){ok=false;msg=e.message}if((x.want==='ok')!==ok){console.error(x.name,'want='+x.want,'katexOk='+ok,msg);process.exitCode=1}}`
		cmd := exec.Command(nodeBin, "-e", js, katexPath)
		cmd.Stdin = bytes.NewReader(raw)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("live KaTeX diff mismatch (%v):\n%s", err, string(out))
		}
	}

	// 结构/内容断言
	for _, tc := range []struct {
		tex, wantSub string
	}{
		{`\text x`, `"x"`},
		{`\fbox x`, `"x"`},
		{`\hbox x`, `"x"`},
		{`\underbar x`, `"x"`},
		{`\angl x`, `"x"`},
		{`\colorbox{red} x`, `"x"`},
		{`\fcolorbox{red}{blue} x`, `"x"`},
		{`\raisebox{2pt} x`, `"x"`},
		{`\text -`, `"-"`},
		{`\text\dots`, `"…"`},
		{`\frac 12`, `frac(1, 2)`},
		{`x^\set{a}^2`, `x^(\{)`},
		{`x^\set{a}^2`, `\}` + `^(2)`},
		{`x^\set{a|b}`, `x^(\{)`},
		{`\begin{CD}A @>\text> >> B\end{CD}`, `">"`},
		{`\text{\cal ABC}`, `$cal(A)$`},
		{`{\scriptscriptstyle x}`, `sscript(`},
	} {
		r := Formula(tc.tex, strings.Contains(tc.tex, `\begin{CD}`))
		if r.Kind != FormulaConverted || !strings.Contains(r.Code, tc.wantSub) {
			t.Fatalf("Formula(%q) = (%v, %q), want substring %q", tc.tex, r.Kind, r.Code, tc.wantSub)
		}
	}
	if r := Formula(`\text{\cal\rm ABC}`, false); strings.Contains(r.Code, `cal(`) {
		t.Fatalf("\\text{\\cal\\rm ABC} should reset cal switch, got: %s", r.Code)
	}
	for _, unsmashed := range []string{
		`\smash[\text{t}]{x_j}`, `\smash[\mathrm{t}]{x_j}`, `\smash[a t b]{x_j}`,
		`\smash[t a b]{x_j}`, `\smash[{{t}}]{x_j}`, `\smash[t^2]{x_j}`,
	} {
		r := Formula(unsmashed, false)
		if strings.Contains(r.Code, "place(") {
			t.Fatalf("%s should NOT smash either side, got: %s", unsmashed, r.Code)
		}
	}
	if r := Formula(`\smash[{t}]{x_j}`, false); !strings.Contains(r.Code, "height: desc, baseline: desc") {
		t.Fatalf("\\smash[{t}]{x_j} should smash top only, got: %s", r.Code)
	}
	if r := Formula(`\text{\smash[t b]{x}}`, false); strings.Contains(r.Code, "place(") {
		t.Fatalf("\\text{\\smash[t b]{x}} should NOT smash (text space breaks option), got: %s", r.Code)
	}
	if r := Formula(`\text{\smash[t\relax b]{x}}`, false); !strings.Contains(r.Code, "height: 0pt, baseline: 0pt") {
		t.Fatalf("\\text{\\smash[t\\relax b]{x}} should smash both, got: %s", r.Code)
	}
	arr := Formula(`\begin{array}{r|l} a & b \end{array}`, true)
	if !strings.Contains(arr.Code, "align(right,") || !strings.Contains(arr.Code, "align(left,") {
		t.Fatalf("array{r|l} lost column alignment: %s", arr.Code)
	}
	if r := Formula(`\text{a'\rq b}`, false); !strings.Contains(r.Code, "a”b") {
		t.Fatalf("\\text{a'\\rq b} expected right double quote ligature, got: %s", r.Code)
	}
	if r := Formula(`\text\rq`, false); !strings.Contains(r.Code, "’") {
		t.Fatalf("\\text\\rq expected right single quote, got: %s", r.Code)
	}
	if r := Formula(`\text{\htmlClass{a}{b}}`, false); !strings.Contains(r.Code, "#cc0000") || !strings.Contains(r.Code, `\\htmlClass`) {
		t.Fatalf("\\text{\\htmlClass} expected red command name, got: %s", r.Code)
	}
	// \Set{{a|b}|c} 必须把内层首个 | 展开为 mid(|)，外层 | 保持普通 \|
	setNested := Formula(`\Set{{a|b}|c}`, false)
	if strings.Count(setNested.Code, `mid(\|)`) != 1 {
		t.Fatalf("\\Set{{a|b}|c} expected exactly 1 mid(\\|), got: %s", setNested.Code)
	}
	// \Braket{a\|b} -> 单竖线 mid(\|)；\Set{a\|b} -> 双竖线 mid(\‖)
	if r := Formula(`\Braket{a\|b}`, false); !strings.Contains(r.Code, `mid(\|)`) || strings.Contains(r.Code, `mid(\‖)`) {
		t.Fatalf("\\Braket{a\\|b} expected single mid(\\|), got: %s", r.Code)
	}
	if r := Formula(`\Set{a\|b}`, false); !strings.Contains(r.Code, `mid(\‖)`) {
		t.Fatalf("\\Set{a\\|b} expected double mid(\\‖), got: %s", r.Code)
	}
	// 极限定理运算符粘性检查
	if r := Formula(`\varlimsup\nolimits_n x_n`, true); !strings.Contains(r.Code, "limits(") {
		t.Fatalf("\\varlimsup\\nolimits in display mode should remain limits(), got: %s", r.Code)
	}
	if r := Formula(`\plim_n X_n`, false); !strings.Contains(r.Code, "limits(") {
		t.Fatalf("\\plim in inline mode should default to limits(), got: %s", r.Code)
	}
	if r := Formula(`\plim\nolimits_n X_n`, true); !strings.Contains(r.Code, "scripts(") {
		t.Fatalf("\\plim\\nolimits in display mode should use scripts(), got: %s", r.Code)
	}

	// U+1D400..U+1D7FF 全区块 1,024 码位逐一校验（数学模式 + 文本模式双门禁）
	for _, mode := range []string{"math", "text"} {
		var okCnt, redCnt, unsupCnt int
		for cp := rune(0x1D400); cp <= 0x1D7FF; cp++ {
			tex := string(cp)
			if mode == "text" {
				tex = `\text{` + tex + `}`
			}
			r := Formula(tex, false)
			switch {
			case cp == 0x1D6A4:
				if r.Kind != FormulaRed {
					t.Fatalf("[%s] U+1D6A4 got %v, want FormulaRed", mode, r.Kind)
				}
				redCnt++
			case mathAlnumUnassigned[cp]:
				if r.Kind != FormulaUnsupported {
					t.Fatalf("[%s] U+%05X (Cn hole) got %v, want FormulaUnsupported", mode, cp, r.Kind)
				}
				unsupCnt++
			default:
				if r.Kind != FormulaConverted {
					t.Fatalf("[%s] U+%05X got %v (%q), want FormulaConverted", mode, cp, r.Kind, r.Reason)
				}
				okCnt++
			}
		}
		if okCnt != 995 || redCnt != 1 || unsupCnt != 28 {
			t.Fatalf("[%s] U+1D400..U+1D7FF counts = (%d, %d, %d), want (995, 1, 28)", mode, okCnt, redCnt, unsupCnt)
		}
	}
}

// TestExtendedFamiliesCompileAndLayoutIsolation 用真实 typst.exe 0.15.1 与内嵌 katex.min.js 验证
// 新增命令族、深层嵌套（fitdisp/分式/两级上下标）、\mathstrut 零宽与正文 table.cell 规则隔离。
func TestExtendedFamiliesCompileAndLayoutIsolation(t *testing.T) {
	samples := []struct {
		name string
		tex  string
		disp bool
	}{
		{"arrows_new", `\xrightleftharpoons[k_{-1}]{k_1}\xleftrightharpoons[b]{a}\xleftharpoonup{u}\xleftharpoondown{d}\xrightharpoonup{r}\xrightharpoondown{s}\xlongequal[bot]{top}\xrightleftarrows[g]{f}\xtofrom[q]{p}\xleftequilibrium[r]{f}\xrightequilibrium[r]{f}`, true},
		{"arrows_below_wider", `\xrightarrow[\text{very long lower label}]{x} + \xleftarrow[a+b+c+d+e]{1}`, true},
		{"arrows_nested_script", `\frac{A \xrightarrow[k_2]{k_1} B}{C^{x \xrightequilibrium[b]{a} y}}`, true},
		{"decos_all14", `\overrightarrow{AB}+\overleftarrow{CD}+\overleftrightarrow{EF}+\Overrightarrow{GH}+\underrightarrow{IJ}+\underleftarrow{KL}+\underleftrightarrow{MN}+\overleftharpoon{OP}+\overrightharpoon{QR}+\overlinesegment{ST}+\underlinesegment{UV}+\overgroup{WX}^n+\undergroup{YZ}_m+\utilde{abc}`, true},
		{"decos_empty_and_nested", `\overrightarrow{}+\utilde{}+\frac{\overlinesegment{x_1+x_2}}{\underlinesegment{y_1^2}}`, false},
		{"limit_ops", `\varlimsup_{n\to\infty} a_n + \varliminf_{n\to\infty} b_n + \varinjlim_{i} X_i + \varprojlim_{j} Y_j + \plim_{n} Z_n`, true},
		{"braket_all8", `\bra{\psi}+\ket{\phi}+\braket{\psi|\phi}+\Bra{\frac{a}{b}}+\Ket{\frac{c}{d}}+\Braket{\phi|\hat{H}|\psi}+\set{x|x>0}+\Set{\frac{x}{2}\|x\in\mathbb{R}}`, true},
		{"boxes_laps_phantoms", `\hbox{a b}+\hphantom{xyz}+\vphantom{\frac{a}{b}}+\llap{L}X\rlap{R}+\mathclap{M}+\mathllap{x_1}+\mathrlap{y_2}+\vcenter{\frac{a}{b}}+\bcancel{x^2}+\sout{y_1}+\textcircled{1}+\textcircled{}+\kaBlue{x_2}+\kaGreen{y_2}`, false},
		{"smash_variants", `\smash{x}+\smash[]{x}+\smash[t]{\frac{a}{b}}+\smash[b]{g_j}+\smash[tb]{\frac{a}{b}}+\smash[foo]{z}`, false},
		{"text_mode_all23", `\text{\boxed{x_2^2}\cal Abc 123\mathstrut\dotsc\dotso\dotsx\set{a b}\hbox{hi}\llap{l}\rlap{r}\clap{c}\mathllap{d}\mathrlap{e}\mathclap{f}\hphantom{p}\vphantom{q}\textcircled{7}\kaBlue{B}\kaGreen{G}\htmlClass{c}{t}\htmlData{a=1}{t}\htmlId{i}{t}\htmlStyle{color:red}{t}}`, false},
		{"rq_both_modes", `x\rq + y\rq^2 + z'\rq + \text{don\rq t ` + "``" + `say\rq\rq}`, false},
		{"linebreak_gaps", `a\\[4pt]b\\[-2pt]c\\*[oops]d\\ [3pt]e`, true},
		{"matrix_uniform_solid", `\begin{array}{r|l}\hline a & b \\ \hline c & d \\ \hline\end{array}`, true},
		{"matrix_uniform_dashed", `\begin{array}{c:c}\hdashline 1 & 2 \\ \hdashline 3 & 4\end{array}`, true},
		{"matrix_mixed_double", `\begin{array}{|r||c:l|}\hline\hline \text{VAVAVAVA} & x^2 & y_1 \\ \hdashline 1 & 2 & 3 \\ \hline\end{array}`, true},
		{"matrix_cases_hline", `\begin{cases}\hline x & x \ge 0 \\ \hdashline -x & x < 0 \\ \hline\end{cases}`, true},
		{"phase_angl_angln", `\phase{30^\circ} + \angl{n} + \angln + \angl{\(n+1\)}`, false},
		{"cd_full", `\begin{CD} A @>f>g> B @= C \\ @VaVbV @| @AAhA \\ D @<k<< E @. F \end{CD}`, true},
		{"unicode_math_alnum", `𝐀 + 𝑥 + 𝜶 + 𝔸 + 𝒜 + 𝔄 + 𝙰 + 𝟢 + \mathbf{𝑥}`, false},
	}

	var md strings.Builder
	md.WriteString("# 公式扩展全量编译验证\n\n")
	md.WriteString("| 列1 | 列2 |\n|---|---|\n| SuperLongUnbreakableIdentifierTokenABCDEF | $x^2$ |\n\n")
	for _, s := range samples {
		res := Formula(s.tex, s.disp)
		if res.Kind != FormulaConverted {
			t.Fatalf("%s: Formula(%q) = %v (%q)", s.name, s.tex, res.Kind, res.Reason)
		}
		if s.disp {
			md.WriteString("$$\n" + s.tex + "\n$$\n\n")
		} else {
			md.WriteString("行内 " + s.name + "：$" + s.tex + "$\n\n")
		}
	}
	// 带编号多行环境 + \hline / \hdashline + \\[长度]
	md.WriteString("$$\n\\begin{align}\n\\hline\na &= b \\\\[4pt]\n\\hdashline\nc &= d \\tag{\\(\\sigma_1\\)} \\\\\n\\hline\\hline\ne &= f\n\\end{align}\n$$\n")

	docRes, err := Convert(md.String(), DocOptions{
		Render:    render.Options{Title: "ExtFormulaCheck", NoCoverTitle: true},
		FontStack: testFontStackForBold(),
	})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}

	strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
	nodeBin := findOptionalBin("NODE_BIN", "node")
	if nodeBin == "" && strict {
		t.Fatal("TYPSTCONV_STRICT_ACCEPTANCE=1 requires NODE_BIN/node")
	}
	if nodeBin != "" {
		katexPath, err := filepath.Abs(filepath.Join("..", "render", "assets", "katex", "katex.min.js"))
		if err != nil {
			t.Fatal(err)
		}
		type item struct {
			Name string `json:"name"`
			Tex  string `json:"tex"`
			Disp bool   `json:"disp"`
		}
		var payload []item
		for _, s := range samples {
			payload = append(payload, item{s.name, s.tex, s.disp})
		}
		raw, _ := json.Marshal(payload)
		js := `const k=require(process.argv[1]);const xs=JSON.parse(require('fs').readFileSync(0,'utf8'));for(const x of xs){try{k.renderToString(x.tex,{displayMode:x.disp,throwOnError:true,strict:'ignore'})}catch(e){console.error(x.name,e.message);process.exitCode=1}}`
		cmd := exec.Command(nodeBin, "-e", js, katexPath)
		cmd.Stdin = bytes.NewReader(raw)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("KaTeX rejected sample (%v):\n%s", err, string(out))
		}
	}

	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" {
		if strict {
			t.Fatal("TYPSTCONV_STRICT_ACCEPTANCE=1 requires TYPST_BIN/typst")
		}
		return
	}
	if requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
		for _, s := range samples {
			res := Formula(s.tex, s.disp)
			var one string
			if s.disp {
				one = "#set page(width: auto, height: auto)\n$ " + res.Code + " $\n"
			} else {
				one = "#set page(width: auto, height: auto)\n$" + res.Code + "$\n"
			}
			cmd := exec.Command(typstBin, "compile", "--diagnostic-format", "short", "-", filepath.Join(t.TempDir(), s.name+".pdf"))
			cmd.Stdin = strings.NewReader(one)
			if out, err := cmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
				t.Fatalf("sample %s (%q) compile failed (%v): %s\ncode: %s", s.name, s.tex, err, string(out), res.Code)
			}
		}
		compileTypstMustPass(t, typstBin, docRes.Typst, filepath.Join(t.TempDir(), "ext.pdf"))

		// 核对 \mathstrut 宽度严格为 0pt，且正文 #show table.cell 规则已收拢进 #fittbl、不污染数学表/矩阵。
		strutCode := Formula(`\mathstrut`, false).Code
		probeTyp := docRes.Typst + fmt.Sprintf(`
#context {
  let w_strut = measure($ %s $).width.pt()
  let w_plain = measure($ #text(font: "Libertinus Serif", "VAVAVAVA") $).width.pt()
  let w_tbl_out = measure(table(columns: (auto,), inset: 0pt, stroke: none, $ #text(font: "Libertinus Serif", "VAVAVAVA") $)).width.pt()
  let w_mat_cell = measure($ inline(#math.mat(($ inline(#text(font: "Libertinus Serif", "VAVAVAVA")) $,), delim: none)) $).width.pt()
  let w_grid_cell = measure($ #context { let _fs = text.size; show math.equation: set text(size: _fs); grid(columns: (auto,), $ inline(#text(font: "Libertinus Serif", "VAVAVAVA")) $) } $).width.pt()
  [#metadata((
    strut: w_strut,
    plain: calc.round(w_plain, digits: 3),
    tbl_out: calc.round(w_tbl_out, digits: 3),
    mat_cell: calc.round(w_mat_cell, digits: 3),
    grid_cell: calc.round(w_grid_cell, digits: 3),
  ))<iso>]
}
`, strutCode)
		cmd := exec.Command(typstBin, "eval", "query(<iso>).map(it => it.value)", "--in", "-")
		cmd.Stdin = strings.NewReader(probeTyp)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("typst eval failed (%v): %s", err, string(out))
		}
		var vals []struct {
			Strut    float64 `json:"strut"`
			Plain    float64 `json:"plain"`
			TblOut   float64 `json:"tbl_out"`
			MatCell  float64 `json:"mat_cell"`
			GridCell float64 `json:"grid_cell"`
		}
		if err := json.Unmarshal(out, &vals); err != nil || len(vals) != 1 {
			t.Fatalf("parse eval output %q: %v", string(out), err)
		}
		if vals[0].Strut != 0 {
			t.Fatalf("\\mathstrut width = %v pt, want 0", vals[0].Strut)
		}
		if vals[0].Plain != vals[0].TblOut {
			t.Fatalf("global table.cell show rule leaked outside fittbl: plain=%v tbl_out=%v", vals[0].Plain, vals[0].TblOut)
		}
		if vals[0].MatCell != vals[0].GridCell {
			t.Fatalf("math grid cell width drifted from math.mat cell: mat=%v grid=%v", vals[0].MatCell, vals[0].GridCell)
		}
		t.Logf("Verified isolation: mathstrut=%gpt plain=%gpt tbl_out=%gpt mat_cell=%gpt grid_cell=%gpt",
			vals[0].Strut, vals[0].Plain, vals[0].TblOut, vals[0].MatCell, vals[0].GridCell)
	}
}

// TestExtendedLayoutMetricsAndNoSystemFonts 在禁用全部系统字体（--ignore-system-fonts）的独立环境中
// 验证全部尺寸与布局不变量，以及 995 个放行 U+1D400..U+1D7FF 码位（数学+文本）与 \cal A-Z 零 .notdef。
// 该测试不依赖 SimSun / Times New Roman，可在精简 CI 环境独立运行。
func TestExtendedLayoutMetricsAndNoSystemFonts(t *testing.T) {
	strict := os.Getenv("TYPSTCONV_STRICT_ACCEPTANCE") == "1"
	typstBin := findOptionalBin("TYPST_BIN", "typst")
	if typstBin == "" {
		if strict {
			t.Fatal("TYPSTCONV_STRICT_ACCEPTANCE=1 requires TYPST_BIN/typst")
		}
		t.Skip("typst binary not available")
	}

	mustCode := func(tex string, disp bool) string {
		t.Helper()
		r := Formula(tex, disp)
		if r.Kind != FormulaConverted {
			t.Fatalf("Formula(%q, %v) = %v (%q)", tex, disp, r.Kind, r.Reason)
		}
		return r.Code
	}

	probeSrc := fmt.Sprintf(`#set page(width: auto, height: auto, margin: 4pt)
#let mbox(c) = {
  let sz = measure(c)
  let p = sz.height + 100pt
  let asc = calc.max(0pt, measure($ #c #box(height: p, baseline: p)[] $).height - p)
  let desc = calc.max(0pt, measure($ #c #box(height: p, baseline: 0pt)[] $).height - p)
  (w: calc.round(sz.width.pt(), digits: 3), h: calc.round(sz.height.pt(), digits: 3), asc: calc.round(asc.pt(), digits: 3), desc: calc.round(desc.pt(), digits: 3))
}
#let mmath(code) = {
  let sz = measure(code)
  let p = sz.height + 100pt
  (w: calc.round(sz.width.pt(), digits: 3), h: calc.round(sz.height.pt(), digits: 3))
}
#context {
  let out = (
    bare_text_x: mmath($ %s $).w,
    bare_fbox_x: mmath($ %s $).w,
    bare_fbox_empty: mmath($ %s $).w,
    bare_hbox_x: mmath($ %s $).w,
    bare_underbar_x: mmath($ %s $).w,
    bare_angl_x: mmath($ %s $).w,
    xj_raw: mbox($ %s $),
    xj_t: mbox($ %s $),
    xj_b: mbox($ %s $),
    xj_tb: mbox($ %s $),
    xj_nested_tb: mbox($ %s $),
    xj_text_t: mbox($ %s $),
    xj_atb: mbox($ %s $),
    xj_braced_t: mbox($ %s $),
    frac_raw: mbox($ %s $),
    frac_t: mbox($ %s $),
    frac_b: mbox($ %s $),
    txt_g_raw: mbox($ %s $),
    txt_g_t: mbox($ %s $),
    txt_g_b: mbox($ %s $),
    txt_g_space_tb: mbox($ %s $),
    style_text_x: mmath($ %s $).w,
    style_scr_x: mmath($ %s $).w,
    style_sscr_x: mmath($ %s $).w,
    arr_disp: mmath($ %s $).w,
    arr_scr: mmath($ %s $).w,
    arr_sscr: mmath($ %s $).w,
    deco_disp: mmath($ %s $).w,
    deco_scr: mmath($ %s $).w,
    deco_sscr: mmath($ %s $).w,
    sw_rm: mmath($ %s $).w,
    sw_bf: mmath($ %s $).w,
    sw_bf_rm: mmath($ %s $).w,
    sw_it: mmath($ %s $).w,
    sw_bf_it: mmath($ %s $).w,
    sw_cal: mmath($ %s $).w,
    sw_cal_rm: mmath($ %s $).w,
    sz_huge: mmath($ %s $).w,
    sz_huge_huge: mmath($ %s $).w,
    sz_tiny_huge: mmath($ %s $).w,
    sz_tiny: mmath($ %s $).w,
    sz_huge_group_tiny: mmath($ %s $).w,
    tsz_huge: mmath($ %s $).w,
    tsz_huge_huge: mmath($ %s $).w,
    tsz_tiny_huge: mmath($ %s $).w,
    gap_zero: mmath($ %s $).h,
    gap_neg5: mmath($ %s $).h,
    gap_neg30: mmath($ %s $).h,
  )
  [#metadata(out)<m>]
}
#{
  show math.equation: set text(size: 1.06em)
  context {
    [#metadata((
      doc_huge: calc.round(measure($ %s $).width.pt(), digits: 3),
      doc_tiny_huge: calc.round(measure($ %s $).width.pt(), digits: 3),
    ))<mdoc>]
  }
}
$ %s + %s + %s $
`,
		mustCode(`\text x`, false),
		mustCode(`\fbox x`, false),
		mustCode(`\fbox{}`, false),
		mustCode(`\hbox x`, false),
		mustCode(`\underbar x`, false),
		mustCode(`\angl x`, false),
		mustCode(`x_j`, false),
		mustCode(`\smash[t]{x_j}`, false),
		mustCode(`\smash[b]{x_j}`, false),
		mustCode(`\smash[tb]{x_j}`, false),
		mustCode(`\smash[t]{\smash[b]{x_j}}`, false),
		mustCode(`\smash[\text{t}]{x_j}`, false),
		mustCode(`\smash[a t b]{x_j}`, false),
		mustCode(`\smash[{t}]{x_j}`, false),
		mustCode(`\frac{a}{b}`, true),
		mustCode(`\smash[t]{\frac{a}{b}}`, true),
		mustCode(`\smash[b]{\frac{a}{b}}`, true),
		mustCode(`\text{g}`, false),
		mustCode(`\text{\smash[t]{g}}`, false),
		mustCode(`\text{\smash[b]{g}}`, false),
		mustCode(`\text{\smash[t b]{g}}`, false),
		mustCode(`x`, false),
		mustCode(`{\scriptstyle x}`, false),
		mustCode(`{\scriptscriptstyle x}`, false),
		mustCode(`\xrightarrow{}`, true),
		mustCode(`{\scriptstyle\xrightarrow{}}`, true),
		mustCode(`{\scriptscriptstyle\xrightarrow{}}`, true),
		mustCode(`\overlinesegment{}`, true),
		mustCode(`{\scriptstyle\overlinesegment{}}`, true),
		mustCode(`{\scriptscriptstyle\overlinesegment{}}`, true),
		mustCode(`\text{\rm ABC}`, false),
		mustCode(`\text{\bf ABC}`, false),
		mustCode(`\text{\bf\rm ABC}`, false),
		mustCode(`\text{\it ABC}`, false),
		mustCode(`\text{\bf\it ABC}`, false),
		mustCode(`\text{\cal ABC}`, false),
		mustCode(`\text{\cal\rm ABC}`, false),
		mustCode(`{\Huge x}`, false),
		mustCode(`{\Huge\Huge x}`, false),
		mustCode(`{\tiny\Huge x}`, false),
		mustCode(`{\tiny x}`, false),
		mustCode(`{\Huge{\tiny x}}`, false),
		mustCode(`\text{\Huge x}`, false),
		mustCode(`\text{\Huge\Huge x}`, false),
		mustCode(`\text{\tiny\Huge x}`, false),
		mustCode(`\begin{array}{c}a\\b\end{array}`, true),
		mustCode(`\begin{array}{c}a\\[-5pt]b\end{array}`, true),
		mustCode(`\begin{array}{c}a\\[-30pt]b\end{array}`, true),
		mustCode(`{\Huge x}`, false),
		mustCode(`{\tiny\Huge x}`, false),
		mustCode(`\begin{pmatrix}a\\[-30pt]b\end{pmatrix}`, true),
		mustCode(`\begin{array}{|c|}\hline a\\[-12pt]\hdashline b\\ \hline\end{array}`, true),
		mustCode(`\begin{CD}A @>\text> >> B \\ @V\sqrt V VV @AAx^A A \\ \left(C\\D\right) @>\bgroup >\egroup >> E\end{CD}`, true),
	)

	// 先验证无系统字体 compile 零 stderr
	compCmd := exec.Command(typstBin, "compile", "--ignore-system-fonts", "--diagnostic-format", "short", "-", filepath.Join(t.TempDir(), "metrics.pdf"))
	compCmd.Stdin = strings.NewReader(probeSrc)
	if out, err := compCmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("no-system-fonts compile failed (%v): %s", err, string(out))
	}

	evalCmd := exec.Command(typstBin, "eval", "--ignore-system-fonts", "(m: query(<m>).first().value, mdoc: query(<mdoc>).first().value)", "--in", "-")
	evalCmd.Stdin = strings.NewReader(probeSrc)
	evalOut, err := evalCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("typst eval failed (%v): %s", err, string(evalOut))
	}
	type boxM struct {
		W    float64 `json:"w"`
		H    float64 `json:"h"`
		Asc  float64 `json:"asc"`
		Desc float64 `json:"desc"`
	}
	var got struct {
		M struct {
			BareTextX       float64 `json:"bare_text_x"`
			BareFboxX       float64 `json:"bare_fbox_x"`
			BareFboxEmpty   float64 `json:"bare_fbox_empty"`
			BareHboxX       float64 `json:"bare_hbox_x"`
			BareUnderbarX   float64 `json:"bare_underbar_x"`
			BareAnglX       float64 `json:"bare_angl_x"`
			XjRaw           boxM    `json:"xj_raw"`
			XjT             boxM    `json:"xj_t"`
			XjB             boxM    `json:"xj_b"`
			XjTB            boxM    `json:"xj_tb"`
			XjNestedTB      boxM    `json:"xj_nested_tb"`
			XjTextT         boxM    `json:"xj_text_t"`
			XjATB           boxM    `json:"xj_atb"`
			XjBracedT       boxM    `json:"xj_braced_t"`
			FracRaw         boxM    `json:"frac_raw"`
			FracT           boxM    `json:"frac_t"`
			FracB           boxM    `json:"frac_b"`
			TxtGRaw         boxM    `json:"txt_g_raw"`
			TxtGT           boxM    `json:"txt_g_t"`
			TxtGB           boxM    `json:"txt_g_b"`
			TxtGSpaceTB     boxM    `json:"txt_g_space_tb"`
			StyleTextX      float64 `json:"style_text_x"`
			StyleScrX       float64 `json:"style_scr_x"`
			StyleSscrX      float64 `json:"style_sscr_x"`
			ArrDisp         float64 `json:"arr_disp"`
			ArrScr          float64 `json:"arr_scr"`
			ArrSscr         float64 `json:"arr_sscr"`
			DecoDisp        float64 `json:"deco_disp"`
			DecoScr         float64 `json:"deco_scr"`
			DecoSscr        float64 `json:"deco_sscr"`
			SwRm            float64 `json:"sw_rm"`
			SwBf            float64 `json:"sw_bf"`
			SwBfRm          float64 `json:"sw_bf_rm"`
			SwIt            float64 `json:"sw_it"`
			SwBfIt          float64 `json:"sw_bf_it"`
			SwCal           float64 `json:"sw_cal"`
			SwCalRm         float64 `json:"sw_cal_rm"`
			SzHuge          float64 `json:"sz_huge"`
			SzHugeHuge      float64 `json:"sz_huge_huge"`
			SzTinyHuge      float64 `json:"sz_tiny_huge"`
			SzTiny          float64 `json:"sz_tiny"`
			SzHugeGroupTiny float64 `json:"sz_huge_group_tiny"`
			TszHuge         float64 `json:"tsz_huge"`
			TszHugeHuge     float64 `json:"tsz_huge_huge"`
			TszTinyHuge     float64 `json:"tsz_tiny_huge"`
			GapZero         float64 `json:"gap_zero"`
			GapNeg5         float64 `json:"gap_neg5"`
			GapNeg30        float64 `json:"gap_neg30"`
		} `json:"m"`
		MDoc struct {
			DocHuge     float64 `json:"doc_huge"`
			DocTinyHuge float64 `json:"doc_tiny_huge"`
		} `json:"mdoc"`
	}
	if err := json.Unmarshal(evalOut, &got); err != nil {
		t.Fatalf("unmarshal eval output %q: %v", string(evalOut), err)
	}
	near := func(a, b float64) bool { return math.Abs(a-b) <= 0.02 }
	m := got.M

	// 单记号文本参数非空
	if m.BareTextX <= 0 || m.BareHboxX <= 0 || m.BareUnderbarX <= 0 || m.BareAnglX <= 0 || m.BareFboxX <= m.BareFboxEmpty {
		t.Fatalf("bare text arg dropped glyphs: %+v", m)
	}
	// 单边 \smash 精确清零单侧且保留宽度与另一侧
	if !near(m.XjT.W, m.XjRaw.W) || !near(m.XjT.Asc, 0) || !near(m.XjT.Desc, m.XjRaw.Desc) || m.XjT.Desc <= 1 {
		t.Fatalf("\\smash[t]{x_j} bad metrics: got=%+v raw=%+v", m.XjT, m.XjRaw)
	}
	if !near(m.XjB.W, m.XjRaw.W) || !near(m.XjB.Desc, 0) || !near(m.XjB.Asc, m.XjRaw.Asc) || m.XjB.Asc <= 1 {
		t.Fatalf("\\smash[b]{x_j} bad metrics: got=%+v raw=%+v", m.XjB, m.XjRaw)
	}
	if !near(m.XjTB.H, 0) || !near(m.XjNestedTB.H, 0) {
		t.Fatalf("\\smash[tb] bad height: tb=%+v nested=%+v", m.XjTB, m.XjNestedTB)
	}
	if !near(m.XjTextT.H, m.XjRaw.H) || !near(m.XjATB.H, m.XjRaw.H) || !near(m.XjBracedT.H, m.XjT.H) {
		t.Fatalf("\\smash option metrics mismatch: textT=%+v atb=%+v bracedT=%+v raw=%+v t=%+v", m.XjTextT, m.XjATB, m.XjBracedT, m.XjRaw, m.XjT)
	}
	if !near(m.FracT.Asc, 0) || !near(m.FracT.Desc, m.FracRaw.Desc) || !near(m.FracB.Desc, 0) || !near(m.FracB.Asc, m.FracRaw.Asc) {
		t.Fatalf("\\smash on frac bad metrics: raw=%+v t=%+v b=%+v", m.FracRaw, m.FracT, m.FracB)
	}
	if !near(m.TxtGT.Asc, 0) || m.TxtGT.Desc <= 1 || !near(m.TxtGB.Desc, 0) || m.TxtGB.Asc <= 1 || !near(m.TxtGSpaceTB.H, m.TxtGRaw.H) {
		t.Fatalf("text \\smash bad metrics: raw=%+v t=%+v b=%+v spaceTB=%+v", m.TxtGRaw, m.TxtGT, m.TxtGB, m.TxtGSpaceTB)
	}
	// sscript 严格小于 script；箭头与装饰随样式缩小
	if !(m.StyleSscrX < m.StyleScrX && m.StyleScrX < m.StyleTextX) {
		t.Fatalf("script style widths not strictly decreasing: text=%v scr=%v sscr=%v", m.StyleTextX, m.StyleScrX, m.StyleSscrX)
	}
	if !(m.ArrSscr < m.ArrScr && m.ArrScr < m.ArrDisp) {
		t.Fatalf("arrow widths not scaling with style: disp=%v scr=%v sscr=%v", m.ArrDisp, m.ArrScr, m.ArrSscr)
	}
	if !(m.DecoSscr < m.DecoScr && m.DecoScr < m.DecoDisp) {
		t.Fatalf("deco widths not scaling with style: disp=%v scr=%v sscr=%v", m.DecoDisp, m.DecoScr, m.DecoSscr)
	}
	// 文本字体开关逆序覆盖 + \cal 花体
	if !near(m.SwBfRm, m.SwRm) || !(m.SwBf > m.SwRm) {
		t.Fatalf("\\bf\\rm failed to reset bold: rm=%v bf=%v bf_rm=%v", m.SwRm, m.SwBf, m.SwBfRm)
	}
	if !near(m.SwBfIt, m.SwIt) || !near(m.SwCalRm, m.SwRm) || near(m.SwCal, m.SwIt) {
		t.Fatalf("text switch mismatch: it=%v bf_it=%v cal=%v cal_rm=%v rm=%v", m.SwIt, m.SwBfIt, m.SwCal, m.SwCalRm, m.SwRm)
	}
	// 连续字号开关不叠乘（含 1.06em 文档规则下）
	if !near(m.SzHuge, m.SzHugeHuge) || !near(m.SzHuge, m.SzTinyHuge) || !near(m.SzTiny, m.SzHugeGroupTiny) {
		t.Fatalf("math size switch compounded: huge=%v huge2=%v tinyHuge=%v tiny=%v hugeTiny=%v",
			m.SzHuge, m.SzHugeHuge, m.SzTinyHuge, m.SzTiny, m.SzHugeGroupTiny)
	}
	if !near(m.TszHuge, m.TszHugeHuge) || !near(m.TszHuge, m.TszTinyHuge) {
		t.Fatalf("text size switch compounded: huge=%v huge2=%v tinyHuge=%v", m.TszHuge, m.TszHugeHuge, m.TszTinyHuge)
	}
	if !near(got.MDoc.DocHuge, got.MDoc.DocTinyHuge) {
		t.Fatalf("1.06em doc size switch compounded: huge=%v tinyHuge=%v", got.MDoc.DocHuge, got.MDoc.DocTinyHuge)
	}
	// 负行距不再被夹断，且 math.mat 与 grid 基准行高一致（texSize 按 10pt=1em，Typst 默认 11pt 下 -5pt=-5.5pt、-25pt=-27.5pt）
	if !(m.GapNeg30 < m.GapNeg5 && m.GapNeg5 < m.GapZero) || !near(m.GapZero-m.GapNeg5, 5.5) || !near(m.GapNeg5-m.GapNeg30, 27.5) {
		t.Fatalf("negative row gap mismatch: zero=%v neg5=%v neg30=%v", m.GapZero, m.GapNeg5, m.GapNeg30)
	}

	// 无系统字体下批量渲染全部 995 个放行码位（数学 + 文本）与 \cal A-Z，比对 U+1D455 的 .notdef 轮廓
	svgDir := t.TempDir()
	var doc strings.Builder
	doc.WriteString("#set page(width: auto, height: auto, margin: 0pt)\n")
	// Page 1: 数学 .notdef 基准；Page 2: 文本 .notdef 基准（U+1D455 Cn 空洞）
	doc.WriteString("#page[$ \"\U0001D455\" $]\n")
	doc.WriteString("#page[$ #\"\U0001D455\" $]\n")
	var labels []string
	for cp := rune(0x1D400); cp <= 0x1D7FF; cp++ {
		if cp == 0x1D6A4 || mathAlnumUnassigned[cp] {
			continue
		}
		mc := mustCode(string(cp), false)
		doc.WriteString("#page[$ " + mc + " $]\n")
		labels = append(labels, fmt.Sprintf("math:U+%05X", cp))
		tc := mustCode(`\text{`+string(cp)+`}`, false)
		doc.WriteString("#page[$ " + tc + " $]\n")
		labels = append(labels, fmt.Sprintf("text:U+%05X", cp))
	}
	for ch := 'A'; ch <= 'Z'; ch++ {
		cc := mustCode(`\text{\cal `+string(ch)+`}`, false)
		doc.WriteString("#page[$ " + cc + " $]\n")
		labels = append(labels, fmt.Sprintf("cal:%c", ch))
	}
	svgCmd := exec.Command(typstBin, "compile", "--ignore-system-fonts", "--diagnostic-format", "short", "--format", "svg", "-", filepath.Join(svgDir, "p-{p}.svg"))
	svgCmd.Stdin = strings.NewReader(doc.String())
	if out, err := svgCmd.CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
		t.Fatalf("batch SVG compile (--ignore-system-fonts) failed (%v): %s", err, string(out))
	}
	pathRe := regexp.MustCompile(`\sd="([^"]+)"`)
	extractSig := func(page int) string {
		b, err := os.ReadFile(filepath.Join(svgDir, fmt.Sprintf("p-%d.svg", page)))
		if err != nil {
			t.Fatalf("read page %d svg: %v", page, err)
		}
		matches := pathRe.FindAllSubmatch(b, -1)
		var ds []string
		for _, mm := range matches {
			ds = append(ds, string(mm[1]))
		}
		return strings.Join(ds, "|")
	}
	notdefMath := extractSig(1)
	notdefText := extractSig(2)
	if notdefMath == "" || notdefText == "" {
		t.Fatalf("failed to capture .notdef baseline glyph paths (math=%d text=%d)", len(notdefMath), len(notdefText))
	}
	for i, lbl := range labels {
		sig := extractSig(i + 3)
		if sig == "" || sig == notdefMath || sig == notdefText {
			t.Fatalf("empty or .notdef glyph under --ignore-system-fonts for %s", lbl)
		}
	}
	t.Logf("Verified --ignore-system-fonts: all layout invariants + %d glyph pages (995 math + 995 text + 26 cal) clean with 0 .notdef", len(labels))
}

func TestVerbNoLiteralQuotesAndBracketDelims(t *testing.T) {
	// verb() 必须通过 [#"..."] 传入字符串值，不能把字面双引号渲染进内容块
	for _, tc := range []struct {
		tex  string
		want string
	}{
		{`\verb|a|`, `[#"a"]`},
		{`\text{\verb|a b|}`, `[#"a b"]`},
		{`\verb*|a b|`, `[#"a␣b"]`},
	} {
		res := Formula(tc.tex, false)
		if res.Kind != FormulaConverted || !strings.Contains(res.Code, tc.want) {
			t.Fatalf("Formula(%q) = (%v, %q), want substring %q", tc.tex, res.Kind, res.Code, tc.want)
		}
	}
	// 顶层 \[...\] / \(...\) 与行内反引号 `$x$` 在 Typst 文档转换中的端到端一致性
	md := "Code `$x$` and inline \\(a+b\\) and $\\text{$c$}$.\n\n\\[d+e\\]\n"
	out, err := Convert(md, DocOptions{Render: render.Options{NoCoverTitle: true}})
	if err != nil {
		t.Fatalf("Convert failed: %v", err)
	}
	if out.Stats.InlineFormulas != 2 || out.Stats.DisplayFormulas != 1 || out.Stats.FormulaErrors != 0 {
		t.Fatalf("unexpected Typst stats: %+v\ntypst:\n%s", out.Stats, out.Typst)
	}
	if !strings.Contains(out.Typst, `#raw("$x$")`) {
		t.Fatalf("inline code span lost in Typst output:\n%s", out.Typst)
	}

	// URL 主参（\url / \href / \includegraphics）内 % 为字面字符，
	// 而 \includegraphics 可选 [...] 与 \htmlStyle 内 % 仍为 TeX 注释。
	for _, tc := range []struct {
		tex  string
		want FormulaKind
	}{
		{`\url{a%b}`, FormulaConverted},
		{`\href{a%b}{x}`, FormulaConverted},
		{`\includegraphics[width=1em]{a%b.png}`, FormulaConverted},
		{`\url a%b`, FormulaConverted},
		{`\url{a%`, FormulaRed},
		{`\includegraphics[width=50%]{a.png}`, FormulaRed},
		{`\htmlStyle{width:50%}{x}`, FormulaRed},
	} {
		got := Formula(tc.tex, false)
		if got.Kind != tc.want {
			t.Errorf("Formula(%q) = %v (%s), want %v", tc.tex, got.Kind, got.Reason, tc.want)
		}
	}

	// \TextOrMath、嵌套 <sup> 与空 \(\)/\[\] 的 Typst 文档记账一致性
	md2 := "A $\\TextOrMath{$x$}{y}$ B <sup>a<sup>$z$</sup>b</sup> C \\(\\) \\[\\] D\n"
	out2, err := Convert(md2, DocOptions{Render: render.Options{NoCoverTitle: true}})
	if err != nil {
		t.Fatalf("Convert md2 failed: %v", err)
	}
	if out2.Stats.FormulaErrors != 0 || out2.Stats.SpanCheckAccounted != out2.Stats.SpanCheckTotal {
		t.Fatalf("unexpected md2 stats: %+v\ntypst:\n%s", out2.Stats, out2.Typst)
	}
	if !strings.Contains(out2.Typst, "#super[a#super[$z$];b];") {
		t.Fatalf("nested sup broken in Typst output:\n%s", out2.Typst)
	}

	// \verb / \verb* 定界符（] / @ / 换行 / 行终止符 / 非 BMP）及无花括号 \url %
	for _, tc := range []struct {
		tex  string
		want FormulaKind
	}{
		{`\verb*]a]`, FormulaConverted},
		{`\verb@foo@`, FormulaConverted},
		{"\\verb\na\n", FormulaConverted},
		{"\\verb\ra\r", FormulaConverted},
		{"\\verb\u2028a\u2028", FormulaConverted},
		{`\url %`, FormulaConverted},
		{`\href % {x}`, FormulaConverted},
		{"\\verb|a\rb|", FormulaRed},
		{"\\verb|a\u2028b|", FormulaRed},
		{"\\verb|a\u2029b|", FormulaRed},
		{`\verb😀foo😀`, FormulaRed},
		{`\verb*😀foo😀`, FormulaRed},
		{`\verb@unclosed`, FormulaRed},
	} {
		got := Formula(tc.tex, false)
		if got.Kind != tc.want {
			t.Errorf("Formula(%q) = %v (%s), want %v", tc.tex, got.Kind, got.Reason, tc.want)
		}
	}
}

func TestFormulaTextAccentsSizesAndStyles(t *testing.T) {
	// 文本重音、连字隔断与相邻字符串拼接
	for _, tc := range []struct {
		tex      string
		display  bool
		contains string
		forbid   string
	}{
		{`\H{o}`, true, `accent(o, "\u{030b}")`, ``},
		{`\H{ab}`, false, `accent(a b, "\u{030b}")`, `$ `},
		{`\H{}`, false, `accent(#h(0pt), "\u{030b}")`, "$ accent"},
		{`\text{\'{}}`, false, `$accent(#h(0pt), "\u{0301}")$`, ``},
		{`\text{\'{a}}`, false, "a\u0301", `\u{0301}`},
		{`\text{\'{ab}}`, false, `$ accent("ab", "\u{0301}") $`, ``},
		{`\text{\H{o}}`, false, "o\u030b", `\u{030b}`},
		{`\c{c}`, true, "c\u0327", `\u{0327}`},
		{`\text{--\text{}--}`, false, `–`, `—`},
		{`\text{--\smash{}--}`, false, `–`, `—`},
		{`\text{--\smash[b]{}--}`, false, `–`, `—`},
		{`\text{--$x$--}`, false, `"–" + $ x $ + "–"`, `—`},
		{`\text{--\verb|x|--}`, false, `"–" + text(`, `—`},
		{`\text{"}\text{"}`, false, `"\""`, `\\"`},
		{`\operatornamewithlimits*{foo}`, false, `op("*") f o o`, ``},
		{`\operatornamewithlimits{foo}_{i}`, true, `limits(op("foo"))`, ``},
		{`\begin{array}{|c|}a\end{array}`, false, `grid(`, `math.mat(`},
		{`\rule[1em]{1em}{1em}`, false, `baseline: -1em`, `baseline: 1em`},
		{`\raisebox{1em}{x}`, false, `baseline: -1em`, `baseline: 1em`},
		{`\dfrac{\sum_{i=1}^n}{b}`, true, `frac(scripts(∑)`, `limits(∑)`},
		{`\genfrac{}{}{}{0}{\sum_{i=1}^n}{b}`, true, `frac(scripts(∑)`, `limits(∑)`},
		{`\sqrt[\sum_{i=1}^n]{x}`, true, `root(scripts(∑)`, `limits(∑)`},
		{`x^{\sum_{i=1}^n}`, true, `x^(scripts(∑)`, `limits(∑)`},
		{`x¹`, true, `x^(1)`, ``},
		{`\hspace{ 1em foo}`, false, `#h(1em) f o o`, ``},
		{`\tmspace{+}{3mu}{1bad}`, false, `#h(0.1667em)`, ``},
		{`\text{\tmspace{-}{bad}{0.1667em}}`, false, `h(-0.1667em)`, ``},
		{`\tmspace{-}{3mu}{}`, false, `#h(-0.1667em)`, ``},
	} {
		got := Formula(tc.tex, tc.display)
		if got.Kind != FormulaConverted {
			t.Fatalf("Formula(%q, %v) kind=%v reason=%q", tc.tex, tc.display, got.Kind, got.Reason)
		}
		if tc.contains != "" && !strings.Contains(got.Code, tc.contains) {
			t.Errorf("Formula(%q) code=%q want %q", tc.tex, got.Code, tc.contains)
		}
		if tc.forbid != "" && strings.Contains(got.Code, tc.forbid) {
			t.Errorf("Formula(%q) code=%q must not contain %q", tc.tex, got.Code, tc.forbid)
		}
	}
	// 上下标 unicode 样式检验：x^{\text{}\sum_{i=1}^n} 与 x^\sum_{i=1}^n 一致；上标下标 x¹ 内 \sum 不可得
	if r := Formula(`x^{\sum_{i=1}^n}`, true); strings.Contains(r.Code, `limits(sum)`) {
		t.Errorf("superscript display sum should use scripts(), got %s", r.Code)
	}
	// \operatornamewithlimits*\text{x} 中的 * 作为独立字符参数而非星号修饰符；
	// \hspace 与 \tmspace、\includegraphics、\htmlData、\begin{subarray} 参数边界判红
	for _, tc := range []struct {
		tex  string
		want FormulaKind
	}{
		{`\hspace{1e2em}`, FormulaRed},
		{`\hspace{1..2em}`, FormulaRed},
		{`\hspace{abc1em}`, FormulaRed},
		{`\hspace*{ }`, FormulaRed},
		{`\hspace 1em`, FormulaRed},
		{`\hspace{1e\def}`, FormulaUnsupported},
		{`\tmspace{+-}{3mu}{0.1667em}`, FormulaRed},
		{`\text{\tmspace{-}{3mu}{}}`, FormulaRed},
		{`\text{\tmspace{-}{4mu}{-1pt}}`, FormulaRed},
		{`\kern\relax`, FormulaRed},
		{`\rule\relax{1em}`, FormulaRed},
		{`\raisebox\relax{x}`, FormulaRed},
		{`\htmlData{a=}{x}`, FormulaConverted},
		{`\htmlData{=b}{x}`, FormulaConverted},
		{`\htmlData{}{x}`, FormulaRed},
		{`\htmlData{a=b=c}{x}`, FormulaRed},
		{`\includegraphics[width=1in]{a.png}`, FormulaConverted},
		{`\includegraphics[alt=x,width=10]{a.png}`, FormulaConverted},
		{`\includegraphics[width=.5em]{a.png}`, FormulaConverted},
		{`\includegraphics[a=b=c]{a.png}`, FormulaConverted},
		{`\includegraphics[]{a.png}`, FormulaConverted},
		{`\includegraphics[=]{a.png}`, FormulaRed},
		{`\includegraphics[foo=1]{a.png}`, FormulaRed},
		{`\includegraphics[width=]{a.png}`, FormulaRed},
		{`\includegraphics[alt=x,width=10,height=abc]{a.png}`, FormulaRed},
		{`\begin{subarray}{c} a & b \\ c \end{subarray}`, FormulaRed},
		{`\begin{subarray}{c} a \\ b & c \end{subarray}`, FormulaConverted},
		{`\begin{align}a &= b & c &= d\end{align}`, FormulaConverted},
	} {
		got := Formula(tc.tex, tc.want == FormulaConverted && strings.Contains(tc.tex, "align"))
		if got.Kind != tc.want {
			t.Errorf("Formula(%q) = %v (%s), want %v", tc.tex, got.Kind, got.Reason, tc.want)
		}
	}

	// align / align* / alignat{0} 在文档排版中必须传递 PairGap=true 并保留列对间 1em，而 alignat{2} 不加额外对间距
	alignRes := Formula(`\begin{align}a &= b & c &= d\end{align}`, true)
	if !alignRes.PairGap {
		t.Fatalf("expected align PairGap=true, got %+v", alignRes)
	}
	alignat2 := Formula(`\begin{alignat}{2}a &= b & c &= d\end{alignat}`, true)
	if alignat2.PairGap {
		t.Fatalf("expected alignat{2} PairGap=false, got %+v", alignat2)
	}
	docAlign, err := Convert("$$\n\\begin{align}a &= b & c &= d\\end{align}\n$$\n", DocOptions{Render: render.Options{NoCoverTitle: true}})
	if err != nil {
		t.Fatalf("Convert align PairGap failed: %v", err)
	}
	if !strings.Contains(docAlign.Typst, `1em`) {
		t.Fatalf("expected display align output to retain 1em column pair gap:\n%s", docAlign.Typst)
	}

	// verbSep 在常用分隔符全部被占用时仍能选到可用的未占用字符并完整往返
	if sep := verbSep("|/~!@#$%^&+="); sep == "|" || strings.ContainsRune("|/~!@#$%^&+=", rune(sep[0])) {
		t.Fatalf("verbSep failed to avoid occupied delimiters, got %q", sep)
	}

	// 用 typst 编译验证重音、外框、fraction、root、align 与 subarray 等 Typst 产物可实际成图
	if typstBin := findOptionalBin("TYPST_BIN", "typst"); typstBin != "" {
		samples := []string{
			`\text{--\text{}--} \text{--\smash[b]{}--} \text{--$x$--} \text{--\verb|x|--}`,
			`\'{a}+\'{ab}+\'{}+\text{\'{a}}+\text{\'{ab}}+\text{\'{}}+\c{c}`,
			`\dfrac{\sum_{i=1}^n}{b}+\tfrac{\sum_{i=1}^n}{b}+\sqrt[\sum_{i=1}^n]{x}+x^{\sum_{i=1}^n}`,
			`\rule[1em]{1em}{1em}+\raisebox{1em}{x}+\hspace{ 1em foo}+\tmspace{+}{3mu}{x}`,
			`\begin{array}{|c|}a\end{array}+\begin{subarray}{c} a \\ b & c \end{subarray}`,
			`\text{"}\text{"}+\operatornamewithlimits*{foo}_{i}`,
		}
		var typ strings.Builder
		typ.WriteString("#set page(width: auto, height: auto, margin: 4pt)\n")
		for _, s := range samples {
			r := Formula(s, true)
			if r.Kind != FormulaConverted {
				t.Fatalf("sample %q not converted: %+v", s, r)
			}
			typ.WriteString("$ " + r.Code + " $\n\n")
		}
		compileTypstMustPass(t, typstBin, typ.String(), filepath.Join(t.TempDir(), "formula_text_accents.pdf"))
		if requireTypstFontsOrSkip(t, typstBin, "Times New Roman", "SimSun") {
			compileTypstMustPass(t, typstBin, docAlign.Typst, filepath.Join(t.TempDir(), "align-pairgap.pdf"))
		}
	}
}
