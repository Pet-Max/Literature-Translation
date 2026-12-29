package engine

import (
	"strings"
	"testing"
)

func TestCrossFormatSkipReferencesAndStandaloneExemption(t *testing.T) {
	refChunks := []struct {
		name  string
		chunk string
	}{
		{
			name:  "vancouver_numbered",
			chunk: "13. Alpha TV, Beta AI, Gamma VE. Signal response in experimental animal tissue models under controlled protocols. J Sample Physiol. 2007;132(3):1104-16. PMID: 17383431.",
		},
		{
			name:  "numbered_monograph_url",
			chunk: "31. Sample Author O. Behavioral cost of choice under uncertainty. Example City: Example Institute Press. 1996. https://example.invalid/monograph.",
		},
		{
			name:  "full_name_unnumbered",
			chunk: "Alex Carter and Jamie Rivera (2018). Optimization dynamics of overparameterized models on structured data. In Proc Sample Conf.\n\nTaylor Brooks, Morgan Reed, Jordan Hayes, and Casey Price. Unsupervised Representation Learning Methods. Tech Report, 2019.",
		},
		{
			name:  "harvard_dotless_initials",
			chunk: "Alder, R 1977 The Structure of Narrative Voice. Sample Studies Press. London: Example House.\n\nBram, S S 1992 Authority and Discourse Patterns in Modern Fiction. Ithaca: Example University Press.\n\nde Valois, C 1995 Form and Criticism in Contemporary Essays. Oxford: Sample Press.",
		},
		{
			name:  "author_year_doi",
			chunk: "Miller, Helena. 2003. Typological patterns in lexical categorization. Example University Press. DOI: https://doi.org/10.5555/sample.2003.001\n\nde Vries, Clara & Bakker, Jan. 2007. Nominal reference and quantificational capacity. Linguistics Journal 25(1). 33–63.",
		},
		{
			name:  "em_dash_repeat_author",
			chunk: "— 1981a. Structural Roles and Conceptual Frames. In Collected Philosophical Essays. Cambridge, Mass.: Example University Press: 1–23.\n\n— forthcoming. Inquiry into Semantics. Cambridge, Mass.: Example University Press.",
		},
	}

	det := newRefDetector(true)
	if det.detect("## References") {
		t.Fatalf("heading-only References chunk should not be skipped as body")
	}
	for _, tc := range refChunks {
		if !det.detect(tc.chunk) {
			t.Errorf("%s: refDetector failed to skip reference chunk inside ## References", tc.name)
		}
		if isUntranslatedProse(tc.chunk, tc.chunk) {
			t.Errorf("%s: validator wrongly flagged standalone reference chunk as untranslated prose", tc.name)
		}
	}

	// 多位全名作者且无年份（如技术报告/预印本条目）在参考节内同样应被识别
	multiAuthorNoYear := "Taylor Brooks, Morgan Reed, Jordan Hayes, and Casey Price. Unsupervised Representation Learning Methods. Technical Note, pp. 12."
	if !det.detect(multiAuthorNoYear) {
		t.Fatalf("multi-author full-name entry without year inside ## References should be detected")
	}

	// 单段超长换行引文列表中偶发 1 行 OCR 折行缺年份时仍按 ≥80% 口径命中
	longWrapped := strings.Join([]string{
		"1. Alpha A. First entry on system stability analysis. Sample Press, 2020.",
		"2. Beta B. Second entry on numerical integration schemes. Sample Press, 2021.",
		"3. Gamma C. Third entry on adaptive step selection methods. Sample Press, 2022.",
		"4. Delta D. Fourth entry on convergence bounds for iterative solvers. Sample Press, 2023.",
		"5. Epsilon E. Fifth entry with long subtitle spanning next wrapped line",
		"continued institutional report title without repeated year.",
		"6. Zeta F. Sixth entry on boundary condition discretization. Sample Press, 2024.",
	}, "\n")
	for runeLen(longWrapped) <= refMaxRunes {
		longWrapped += "\n7. Eta G. Additional entry on grid refinement verification. Sample Press, 2024."
	}
	if !det.detect(longWrapped) {
		t.Fatalf("single long multiline reference block with 1 wrapped line should be detected")
	}

	// 反例防护：各类普通英文散文（含年份、首词逗号+大写词、全大写标题+罗马数字、缩写+逗号、编号定理项、编号正文引用年份）
	// 均不得被误豁免为独立参考文献或绕过漏译拦截。
	proseGuards := []struct {
		name string
		text string
	}{
		{
			name: "ordinary_year_prose",
			text: "In this paper we present a comprehensive empirical study of digital payment adoption across multiple urban regions in 2023. Our analysis demonstrates that transaction transparency significantly alters consumer willingness to pay across both private and public social payment channels, confirming our main theoretical predictions.",
		},
		{
			name: "title_case_and_bare_numbers",
			text: "General Relativity and Quantum Mechanics provide distinct mathematical foundations for modern computational field modeling when large numerical simulations accurately target 1920 pixels in 2024 across several nested grid domains with mixed precision boundary conditions.",
		},
		{
			name: "adverb_comma_capitalized_with_year",
			text: "However, Bayesian methods provide an effective statistical framework for evaluating empirical parameters in modern neural network modeling tasks across diverse experimental domains, repeated evaluation splits, and ablation baselines throughout recent benchmarks (2020).",
		},
		{
			name: "city_comma_country_with_year",
			text: "New York, United States hosted the annual conference on computational linguistics and machine translation research across twenty participating academic institutions, international working groups, open benchmark workshops, and shared evaluation tracks in 2024.",
		},
		{
			name: "acronym_comma_vancouver_lookalike",
			text: "Using DTW, we calculated the acoustic distance between each pair of audio recordings across every language family and speaker group after extracting normalized spectral features for all baseline comparisons and robustness checks.",
		},
		{
			name: "all_caps_table_roman_numeral",
			text: "TABLE I. Traces of the double valued representations of the symmetry groups under inversion and rotation operations across all measured crystal classes in the low temperature regime, summarized together with the corresponding boundary conditions and error bounds.",
		},
		{
			name: "adverb_comma_eq_citation",
			text: "Importantly, Eq. (12.3.28) is not restricted to the ground state of the system and applies directly to every normalized eigenvector constructed within the reduced subspace representation whenever the coupling terms remain bounded and continuous.",
		},
		{
			name: "in_section_roman_comma_pronoun",
			text: "In Section I, I will expand on the foregoing argument regarding formal semantic expressibility and demonstrate how the standard hierarchy behaves under weaker syntactic assumptions, alternative truth predicates, and recursive definitions (1986).",
		},
		{
			name: "numbered_theorem_with_single_letter_sentence_end",
			text: "3. (Bounded): More generally, consider any bounded random variable X, thus its magnitude is bounded almost surely by some constant M. Then X is a sub-gaussian random variable satisfying the standard tail inequality across every parameter range and sample size.",
		},
		{
			name: "numbered_prose_citing_year",
			text: "1. Following the evaluation framework introduced by Smith (2020), we benchmark all baseline architectures under identical random seeds, batch schedules, learning rate warmups, and data normalization protocols across the entire held-out test set.",
		},
	}
	detOutside := newRefDetector(true)
	for _, tc := range proseGuards {
		if looksLikeStandaloneRefs(tc.text) {
			t.Errorf("%s: prose falsely matched looksLikeStandaloneRefs", tc.name)
		}
		if !isUntranslatedProse(tc.text, tc.text) {
			t.Errorf("%s: untranslated prose was falsely exempted", tc.name)
		}
		if detOutside.detect(tc.text) {
			t.Errorf("%s: prose outside References was falsely skipped", tc.name)
		}
	}

	// 反例防护：参考节内若混入仅含空格分隔测量值（如 1920 pixels / in 2024）的普通陈述句，不得仅凭数字命中年份特征
	inRef := newRefDetector(true)
	if inRef.detect("## References") {
		t.Fatalf("heading-only References chunk should not be skipped")
	}
	if inRef.detect("The baseline camera captured 1920 pixels per frame during the test in 2024 without external calibration.") {
		t.Fatalf("prose sentence with isolated integers inside ref section falsely matched refSectionYearRe")
	}
}

func TestHardSplitAvoidsMidWordCut(t *testing.T) {
	// Single long paragraph with no newlines (> 120 runes)
	para := strings.Repeat("The assumption is that the decomposition proceeds smoothly across grain boundaries. ", 5)
	parts := hardSplit(para, 120)
	if len(parts) < 2 {
		t.Fatalf("expected >=2 parts, got %d", len(parts))
	}
	for i := 0; i < len(parts)-1; i++ {
		tail := parts[i]
		head := parts[i+1]
		if len(tail) > 0 && len(head) > 0 {
			last := tail[len(tail)-1]
			first := head[0]
			if ((last >= 'a' && last <= 'z') || (last >= 'A' && last <= 'Z')) &&
				((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
				t.Errorf("hardSplit cut mid-word between part %d (%q) and part %d (%q)", i, tail[max(0, len(tail)-15):], i+1, head[:min(15, len(head))])
			}
		}
	}
}
