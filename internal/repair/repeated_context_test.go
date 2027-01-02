package repair

import (
	"strings"
	"testing"
)

func TestAnchorRepeatedSourceContextKeepsVerbatimWords(t *testing.T) {
	cases := []struct{ name, md, orig string }{
		{"caption_reorder", "An introduction is given here. The measured energy levels of the particle remain discrete. The measured energy level of the particle is shown in the caption.", "An introduction is given here. The measured energy level of the particle is shown in the caption. The measured energy levels of the particle remain discrete."},
		{"similar_table_captions", "First dataset. All comparison methods are test against attacks in the first experiment. Second dataset. All comparison methods are tested against attacks in the second experiment.", "Second dataset. All comparison methods are tested against attacks in the second experiment. First dataset. All comparison methods are test against attacks in the first experiment."},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res, e := Calibrate(tc.md, tc.orig, both)
			if e != nil {
				t.Fatal(e)
			}
			if res.Text != tc.md {
				t.Fatalf("verbatim source context changed\ngot %s\nwant %s\ndetails %v", res.Text, tc.md, res.Stats.Details)
			}
			again, e := Calibrate(res.Text, tc.orig, both)
			if e != nil || again.Text != res.Text {
				t.Fatal("not idempotent", e)
			}
		})
	}
}
func TestAnchorUniqueRealWordDamageStillRepaired(t *testing.T) {
	orig := "The authors offer a useful method for stable signals. Earlier work mentions that a beam travels over the sample."
	md := strings.Replace(orig, "authors offer", "authors over", 1)
	r, e := Calibrate(md, orig, both)
	if e != nil || r.Text != orig {
		t.Fatalf("%s %v %v", r.Text, e, r.Stats.Details)
	}
	again, e := Calibrate(r.Text, orig, both)
	if e != nil || again.Text != r.Text {
		t.Fatal("repaired real word is not idempotent", e)
	}
}

func TestAnchorShortRepeatedContextDoesNotHideDamage(t *testing.T) {
	orig := "Frequencies are defined by the energy differences between the Hamiltonian eigenvalues. Importantly regardless of the energy difference between the two states the conclusion holds."
	md := strings.Replace(orig, "energy differences", "energy difference", 1)
	r, err := Calibrate(md, orig, both)
	if err != nil || r.Text != orig {
		t.Fatalf("short repeated context hid damage: %s %v %v", r.Text, err, r.Stats.Details)
	}
	again, err := Calibrate(r.Text, orig, both)
	if err != nil || again.Text != r.Text {
		t.Fatal("repaired repeated-context damage is not idempotent", err)
	}
}

func TestVerbatimContextComparesBothSides(t *testing.T) {
	left := []string{"a", "b", "c", "d"}
	right := []string{"e", "f", "g", "h"}
	md := append(append(append([]string{}, left...), "word"), right...)
	for _, tc := range []struct {
		name                        string
		verbatimLeft, verbatimRight int
		alignedLeft, alignedRight   int
		preserve                    bool
	}{
		{"replacement_stronger_both_sides", 2, 2, 4, 4, false},
		{"replacement_stronger_one_equal_side", 2, 3, 4, 3, false},
		{"verbatim_stronger_left", 4, 2, 2, 4, true},
		{"verbatim_stronger_right", 2, 4, 4, 2, true},
		{"equal_evidence", 3, 3, 3, 3, true},
		{"one_sided_occurrence", 1, 4, 2, 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			source := append([]string{}, left[4-tc.verbatimLeft:]...)
			source = append(source, "word")
			source = append(source, right[:tc.verbatimRight]...)
			source = append(source, "boundary")
			source = append(source, left[4-tc.alignedLeft:]...)
			aligned := len(source)
			source = append(source, "replacement")
			source = append(source, right[:tc.alignedRight]...)
			got := preferVerbatimSourceContext(md, source, 4, aligned, []int{tc.verbatimLeft})
			if got != tc.preserve {
				t.Fatalf("preserve=%v, want %v", got, tc.preserve)
			}
		})
	}
}
