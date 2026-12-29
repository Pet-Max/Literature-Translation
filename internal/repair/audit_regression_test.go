package repair

import (
	"strings"
	"testing"
)

func TestAuditRegressionRepairPipeline(t *testing.T) {
	t.Run("smallcaps_sub_protects_math_vars_tables_and_trailing_sub", func(t *testing.T) {
		for _, keep := range []string{
			"Variables X<sub>i</sub>, Y<sub>j</sub>, Z<sub>k</sub> are positive.",
			"| V<sub>in</sub> | V<sub>out</sub> | I<sub>max</sub> |",
		} {
			got, st := NormalizeStructure(keep)
			if got != keep || st.SupSub != 0 {
				t.Fatalf("non-smallcaps sub mangled: in=%q got=%q st=%+v", keep, got, st)
			}
		}
		mixed := "N<sub>o</sub>t<sub>es :</sub> Si<sub>mu</sub>l<sub>a</sub>ti<sub>on resu</sub>lt<sub>s</sub> show x<sub>i</sub>."
		got, _ := NormalizeStructure(mixed)
		if !strings.Contains(got, "Notes : Simulation results") || !strings.Contains(got, "x<sub>i</sub>") {
			t.Fatalf("expected small-caps unwrapped while keeping trailing x<sub>i</sub>, got %q", got)
		}
	})

	t.Run("vocab_ligature_softhyphen_dehyphenate_and_post_accent", func(t *testing.T) {
		orig := "The \uFB01\u00AD\nnding is self-in-\nduced in one-to-\none time\u2010domain tests."
		vocab := BuildVocab(orig)
		for _, want := range []string{"finding", "induced", "one", "time", "domain"} {
			if _, ok := vocab[want]; !ok {
				t.Fatalf("vocab missing %q", want)
			}
		}
		// we´ve / O´Brien 不应误触发后置重音文档模式
		if detectPostAccentDoc("In O´Brien´s paper, we´ve checked all terms.") {
			t.Fatal("apostrophe degraded to acute accent falsely triggered postMode")
		}
		if !detectPostAccentDoc("Schro¨dinger and Mu¨ller studied u¨ber.") {
			t.Fatal("true post-accent document should be detected")
		}
	})

	t.Run("algoblock_edge_cases_and_star_italics", func(t *testing.T) {
		selfClose := "<div class=\"mineru-algorithm\"/>\nKeep this text.\n</div>"
		if got, st := NormalizeStructure(selfClose); got != selfClose || st.AlgoBlocks != 0 {
			t.Fatalf("self-closing div should be untouched: got=%q st=%+v", got, st)
		}

		in := "Before\n<div class=\"mineru-algorithm\">\n*Input:* $x &lt; y$ and <eq>a+b</eq>\n*Output:* <sub>$u &lt; v$</sub>\n1) item\n---\n```py\nx = 1\n```\n$$\na = 1\nb = 2\n$$\n</div>\nAfter"
		got, st := NormalizeStructure(in)
		if st.AlgoBlocks != 1 {
			t.Fatalf("expected 1 algo block unwrapped, got %+v", st)
		}
		for _, want := range []string{
			"Before\n\n*Input:* $x < y$ and $a+b$",
			"*Output:* <sub>$u < v$</sub>",
			`1\) item`,
			`\---`,
			"```py\nx = 1\n```",
			"$$\na = 1\nb = 2\n$$",
			"\n\nAfter",
		} {
			if !strings.Contains(got, want) {
				t.Fatalf("missing %q in:\n%s", want, got)
			}
		}
		if strings.Contains(got, `\*Input:*`) || strings.Contains(got, "<br>\n$$") {
			t.Fatalf("paired italic mangled or display math glued with <br>:\n%s", got)
		}
	})

	t.Run("spelling_1b_guards_and_context_orcid_paren_math", func(t *testing.T) {
		vocab := BuildVocab("offset strictlycoupled strictly coupled fastattention subgroups")
		md := "Turn off SET with strictly coupled FastAt tention and sub groups."
		res, err := Markdown(md, vocab)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "off SET") || !strings.Contains(res.Text, "strictly coupled") {
			t.Fatalf("1b lookahead falsely merged protected pair: %q", res.Text)
		}
		if !strings.Contains(res.Text, "FastAttention") || !strings.Contains(res.Text, "subgroups") {
			t.Fatalf("1b lookahead missed valid merge: %q", res.Text)
		}

		// 短姓氏 ORCID 污染（Li -> Liid）拦截
		if !isORCIDContamination("Li", "li", "liid") || !isORCIDContamination("Wu", "wu", "wuid") {
			t.Fatal("short surname ORCID contamination should be blocked")
		}
		// \(...\) 公式紧邻防粘连
		orig := "We compute limr in this test."
		calMD := `We compute li \(m_r\) in this test.`
		cal, err := Calibrate(calMD, orig, both)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(cal.Text, `li \(m_r\)`) {
			t.Fatalf("paren math adjacency guard failed: %q", cal.Text)
		}
	})
}
