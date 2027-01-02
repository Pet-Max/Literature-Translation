package render

import "testing"

func TestGeneralityValidArraySpacingIdentity(t *testing.T) {
	tex := "\\begin{array}{cc}a&b\\\\\\qquad&\\qquad\\\\c&d\\end{array}"
	got, stats := sanitizeTex(tex)
	t.Logf("before=%q after=%q stats=%v", tex, got, stats)
	if got != tex {
		t.Errorf("valid array row count was changed")
	}
}

func TestGeneralitySpacingOnlyRowsPreserved(t *testing.T) {
	for _, tex := range []string{
		`\begin{array}{c}a\\\qquad\qquad\qquad\\b\end{array}`,
		`\begin{array}{cc}a&b\\\quad&\quad\quad\quad\\c&d\end{array}`,
		`\begin{aligned}a&=b\\\qquad\qquad\qquad&\qquad\\c&=d\end{aligned}`,
	} {
		if got, _ := sanitizeTex(tex); got != tex {
			t.Errorf("valid spacing row changed from %q to %q", tex, got)
		}
	}
}
