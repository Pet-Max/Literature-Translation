package engine

import (
	"strings"
	"testing"
)

func TestScientificSpans(t *testing.T) {
	for _, raw := range []string{`\(a+\text{$x$}\)`, `$a+\text{$inner$}+b$`, `$a+\$b$`, "\\[a\n\nb\\]", "\\begin{equation}\nx=1\n\n+y\n\\end{equation}", "\\begin{align*}a&=b\\\\\nc&=d\\end{align*}", "`code $x$`", "<sup>−3</sup>"} {
		s := "论文\n\n" + raw + "\n\n后文"
		fr := Freeze(s, 1)
		if len(fr.Mapping) != 1 || fr.Mapping[1] != raw || Unfreeze(fr.Text, fr.Mapping) != s {
			t.Errorf("%q: %+v", s, fr)
		}
		spans := ProtectedSpans(s)
		if len(spans) != 1 || string([]rune(s)[spans[0].Start:spans[0].End]) != raw {
			t.Errorf("%s %v", s, spans)
		}
		if !strings.Contains(strings.Join(Split(s, 6), "||"), raw) {
			t.Errorf("split %q", raw)
		}
	}
}

func TestLitTableMetadataFreezeRoundtrip(t *testing.T) {
	s := "| Metric | Value |\n| --- | --- |\n| Speed | $v_0$ |\n\n<!-- lit-table: v1 h=1 r=2 c=2 m=0,0:1,2 cap=1 -->\n"
	fr := Freeze(s, 1)
	if !strings.Contains(fr.Text, "Speed") {
		t.Fatalf("table cell text unexpectedly frozen: %q", fr.Text)
	}
	if strings.Contains(fr.Text, "lit-table:") {
		t.Fatalf("lit-table metadata must be frozen intact: %q", fr.Text)
	}
	if len(fr.Mapping) != 2 {
		t.Fatalf("expected 2 frozen tokens (formula + lit-table), got %+v", fr.Mapping)
	}
	if got := Unfreeze(fr.Text, fr.Mapping); got != s {
		t.Fatalf("Unfreeze roundtrip mismatch:\ngot:  %q\nwant: %q", got, s)
	}
}
