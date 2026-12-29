package repair

import (
	"strings"
	"testing"
)

// TestAccentMapAndDirectionRegression 验证分离重音映射及文档级前/后置重音判定的正反用例。
func TestAccentMapAndDirectionRegression(t *testing.T) {
	t.Run("tilde_n_and_pre_accent_preserved", func(t *testing.T) {
		orig := "Authors Ca˜non, Novi´nski, Erwin Schr¨odinger, Paul L´evy, and Petˇr´ık studied LˆO and Nˇ."
		md := "Authors Ca˜non, Novi´nski, Erwin Schr¨odinger, Paul L´evy, and Petˇr´ık studied."
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Cañon", "Noviński", "Schrödinger", "Lévy", "Petřík"} {
			if !strings.Contains(res.Text, want) {
				t.Errorf("前置重音合成缺失 %q\ngot: %s", want, res.Text)
			}
		}
		if strings.Contains(res.Text, "Caãon") {
			t.Errorf("˜n 拼写缺陷未修复: %s", res.Text)
		}
	})

	t.Run("post_accent_doc_composed_cleanly", func(t *testing.T) {
		orig := "Names: Ferna´ndez, Va´zquez-Pe´rez, Maı´a, Co¨lner, So¨ren, and Nikkla¨."
		md := orig
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"Fernández", "Vázquez-Pérez", "Maía", "Cölner", "Sören", "Nikklä"} {
			if !strings.Contains(res.Text, want) {
				t.Errorf("后置重音文档合成缺失 %q\ngot: %s", want, res.Text)
			}
		}
		if strings.Contains(res.Text, "Fernańdez") || strings.Contains(res.Text, "Vaźquez") {
			t.Errorf("后置重音误按前置合成: %s", res.Text)
		}
	})

	t.Run("displaced_word_final_accents_not_corrupted_in_non_post_doc", func(t *testing.T) {
		// 反例：非后置重音文档中的词尾错位重音不得误合成
		orig := "The phase¨ and power¨ converters bypass´ the forms´ of control."
		md := orig
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"phasë", "powër", "bypasś", "formś"} {
			if strings.Contains(res.Text, bad) {
				t.Errorf("词尾错位重音被误合成 %q: %s", bad, res.Text)
			}
		}
	})
}

// TestDehyphenatePrefixFunctionWordRegression 验证移除前段功能词误判分支后的正反用例。
func TestDehyphenatePrefixFunctionWordRegression(t *testing.T) {
	orig := "An in-\nadequate model leads to an-\nother result be-\nlow the short-\nand long-time one-to-\none time-\ndomain limit. " +
		"The adequate other low and one time-domain terms also appear standalone."
	vocab := BuildVocab(orig)

	for _, want := range []string{"inadequate", "another", "below", "short", "and", "one", "time", "domain"} {
		if _, ok := vocab[want]; !ok {
			t.Errorf("期望词表包含 %q", want)
		}
	}
	// 短语与链式复合词仍保持分离，不造假词
	for _, bad := range []string{"shortand", "timedomain", "toone"} {
		if _, ok := vocab[bad]; ok {
			t.Errorf("不应制造假词 %q", bad)
		}
	}
}

// TestSmallCapsSubUnwrapRegression 验证交替小型大写 <sub> 还原与严苛反例保护。
func TestSmallCapsSubUnwrapRegression(t *testing.T) {
	t.Run("unwraps_shredded_small_caps_captions", func(t *testing.T) {
		in := "N<sub>o</sub>t<sub>es :</sub> Si<sub>mu</sub>l<sub>a</sub>ti<sub>on resu</sub>lt<sub>s</sub>.\n" +
			"T<sub>a</sub>bl<sub>e</sub> 4 <sub>:</sub> M<sub>on</sub>t <sub>e</sub> C <sub>ar</sub>l<sub>o</sub>."
		st := Stats{}
		got := unwrapProseSupSub(in, &st)
		if strings.Contains(got, "<sub>") {
			t.Fatalf("小型大写 <sub> 未完全还原: %q", got)
		}
		if !strings.Contains(got, "Notes : Simulation results.") {
			t.Fatalf("还原文本不符: %q", got)
		}
		if st.SupSub == 0 {
			t.Fatalf("SupSub 计数应 > 0")
		}
	})

	t.Run("preserves_chemical_uppercase_and_math_var_subscripts", func(t *testing.T) {
		keep := "Oxide Fe<sub>2</sub>O<sub>3</sub> with <sub>ID</sub> and <sub>ATP</sub>.\n" +
			"Bounds max<sub>i</sub>, max<sub>t</sub>, max<sub>h</sub>, and ψ<sub>a</sub>, ψ<sub>b</sub>, ψ<sub>c</sub>."
		st := Stats{}
		got := unwrapProseSupSub(keep, &st)
		if got != keep || st.SupSub != 0 {
			t.Fatalf("合法化学式/大写/数学角标被误解包:\n got: %q (SupSub=%d)\nwant: %q", got, st.SupSub, keep)
		}
	})
}

// TestSpellingLookaheadAnchorAndShortGuardRegression 验证前瞻合并、三段单趟合并、Split 二元组锚点与短词防护。
func TestSpellingLookaheadAnchorAndShortGuardRegression(t *testing.T) {
	t.Run("merge_before_edit1_fixes_split_words", func(t *testing.T) {
		orig := "We study production, reactions, FastAttention, and subgroups alongside produce, real, sum, and groups."
		md := "We study produc tion, reac tions, FastAt tention, and sub groups alongside produce, real, sum, and groups."
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		for _, want := range []string{"production", "reactions", "FastAttention", "subgroups"} {
			if !strings.Contains(res.Text, want) {
				t.Errorf("前瞻合并未还原 %q\ngot: %s", want, res.Text)
			}
		}
	})

	t.Run("single_pass_three_piece_merge_preserves_camel_case", func(t *testing.T) {
		vocab := BuildVocab("We compare transform, transformers, AutoGrad, and AutoGrading models.")
		res, err := Markdown("We compare trans form ers and Auto Grad ing models.", vocab)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "transformers") || !strings.Contains(res.Text, "AutoGrading") || res.Stats.Merged != 4 {
			t.Fatalf("三段拆词未在单趟内完整合并或丢失驼峰: text=%q stats=%+v", res.Text, res.Stats)
		}
	})

	t.Run("split_requires_orig_pair_anchor_but_preserves_true_splits", func(t *testing.T) {
		// 原文中 "of Newton" 与 "GPU based" 相邻出现，"up" 与 "dates" 分处不同位置（非相邻二元组）
		orig := "The paper uses of Newton and GPU based methods. Values go up over time; dates vary widely."
		md := "The paper uses ofNewton and GPUbased methods, and updates records separately."
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(strings.ToLower(res.Text), "of newton") || !strings.Contains(strings.ToLower(res.Text), "gpu based") {
			t.Errorf("有原文锚点的真拆分被误杀: %s", res.Text)
		}
		if strings.Contains(res.Text, "up dates") || !strings.Contains(res.Text, "updates") {
			t.Errorf("无原文锚点的 updates 被误拆: %s", res.Text)
		}
	})

	t.Run("three_letter_blind_edit1_blocked_while_3_to_4_preserved", func(t *testing.T) {
		vocab := BuildVocab("We have sum and per and re in this report.")
		res, err := Markdown("We hav sub and par and rep in this report.", vocab)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "We have ") {
			t.Errorf("3→4 真实补字 hav→have 被误杀: %s", res.Text)
		}
		for _, keep := range []string{"sub", "par", "rep"} {
			if !strings.Contains(res.Text, keep) {
				t.Errorf("3→≤3 短词 %q 被盲改: %s", keep, res.Text)
			}
		}
	})
}

// TestContextAnchorAndSpaceGroupGuardsRegression 验证上下文锚定保护与晶体学空间群保护。
func TestContextAnchorAndSpaceGroupGuardsRegression(t *testing.T) {
	t.Run("defer_to_merge_prevents_half_word_mutation", func(t *testing.T) {
		orig := "We analyze signaling pathways and mesh refinement with signals and refined controls."
		md := "We analyze signal ing pathways and mesh refine ment with signals and refined controls."
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "signaling") || !strings.Contains(res.Text, "refinement") {
			t.Errorf("anchorRepair 未让路给合并: %s", res.Text)
		}
	})

	t.Run("math_glue_and_two_char_truncation_blocked_while_true_fixes_preserved", func(t *testing.T) {
		// 模拟文本层与公式粘连的污染（trueo/limn/Itemj/krdiv）与合法词保护
		orig := "In general true and lim and Item and div appear cleanly. " +
			"The statement is trueo in the limn limit of Itemj and krdiv operators. " +
			"The system works ficiently with wave speed. " +
			"Consider euclidean geometry for probability bounds and inequality proofs in appendix sections that may transform cleanly."
		md := "In general true and lim and Item and div appear cleanly. " +
			"The statement is true in the lim $n$ limit of Item $j$ and $k_r$ div operators. " +
			"The system works efficiently with mmwave speed. " +
			"Consider clidean geometry for probabili $\\infty$ bounds and inequali $\\infty$ proofs in $\\alpha$ pendix sections that emay etransform cleanly."
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"trueo", "limn", "Itemj", "krdiv", " ficiently"} {
			if strings.Contains(res.Text, bad) {
				t.Errorf("PDF 粘连/截断污染 %q 未被拦截: %s", bad, res.Text)
			}
		}
		for _, keep := range []string{"efficiently", "mmwave"} {
			if !strings.Contains(res.Text, keep) {
				t.Errorf("合法词 %q 被 2 字符截断误改: %s", keep, res.Text)
			}
		}
		for _, want := range []string{"euclidean", "probability", "inequality", "appendix", "may", "transform"} {
			if !strings.Contains(res.Text, want) {
				t.Errorf("真修复 %q 被误杀: %s", want, res.Text)
			}
		}
	})

	t.Run("space_groups_and_two_char_tokens_not_split_by_concatSplitWord", func(t *testing.T) {
		orig := "Crystals in P bcm and P nnm with p f factor and nodes K values."
		md := "Crystals in Pbcm and Pnnm with pf factor and nodesK values."
		res, err := Calibrate(md, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		for _, keep := range []string{"Pbcm", "Pnnm", "pf"} {
			if !strings.Contains(res.Text, keep) {
				t.Errorf("空间群/短词 %q 被误拆: %s", keep, res.Text)
			}
		}
		if !strings.Contains(res.Text, "nodes K") {
			t.Errorf("真拆分 nodesK→nodes K 被误杀: %s", res.Text)
		}
	})

	t.Run("local_context_repair_matches_anchor_guards", func(t *testing.T) {
		orig := "The PyTorchx engine evaluates limr values cleanly."
		vocab := BuildVocab(orig)
		frozen, protect := freeze("The PyTorch engine evaluates li $m_r$ values cleanly.", true)
		locs := alignWordRe.FindAllStringIndex(frozen, -1)
		suspect := map[int]bool{}
		for i := range locs {
			suspect[i] = true
		}
		var st Stats
		got := localContextRepair(frozen, orig, vocab, protect, &st, suspect)
		got = unfreeze(got, protect)
		if strings.Contains(got, "PyTorchx") {
			t.Errorf("localContextRepair overwrote camelCase identifier PyTorch: %s", got)
		}
		if strings.Contains(got, "limr") {
			t.Errorf("localContextRepair glued adjacent math variable onto li: %s", got)
		}
	})
}
