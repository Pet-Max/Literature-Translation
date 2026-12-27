package repair

import (
	"strings"
	"testing"
)

func TestScientificCalibrationBoundaries(t *testing.T) {
	md := "⟦:1⟧ " + `\(a+\text{diferent $x$}\) and $x+\text{diferent $y$}$` + "\n\n\\begin{align}\n\\text{diferent}&=1\n\\end{align}\n\n" + "`diferent`"
	for _, spell := range []bool{false, true} {
		res, err := Calibrate(md, "different different different", Options{Symbols: true, Spelling: spell})
		if err != nil || res.Text != md {
			t.Fatalf("calibration %v: %q", err, res.Text)
		}
	}
}
func TestCellPreservation(t *testing.T) {
	md, st := NormalizeStructure(`<TABLE><caption>Results</caption><tr><th rowspan="2">H<sub>2</sub>O<br/>A<sup>+</sup></th><th>F</th></tr><tr><td><IMG SRC="images/图.jpg" onerror="x"></td><td>tail</td></tr></TABLE>`)
	for _, want := range []string{"Results\n\n", "H<sub>2</sub>O<br>A<sup>+</sup>", "![](images/图.jpg)", "tail"} {
		if st.Tables != 1 || !strings.Contains(md, want) || strings.Contains(md, "onerror") {
			t.Errorf("missing %s: %q", want, md)
		}
	}
	if again, _ := NormalizeStructure(md); again != md {
		t.Errorf("second pass %q", again)
	}
	for _, src := range []string{"https://example.invalid/a.png", "../x.jpg", "/x.png", "data:x", "file:///a.JPG", "images/x.png)"} {
		if got := cleanCell(`<img src="` + src + `">`); got != "【图片未嵌入】" {
			t.Errorf("unsafe src %q: %s", src, got)
		}
	}
}

func TestCellMarkupInCodeIsLiteral(t *testing.T) {
	s := "`<img src='images/x.png'><br> | $a$`"
	if got := cleanCell(s); got != strings.Replace(s, "|", "\\|", 1) {
		t.Errorf("cell code changed: %q", got)
	}
}

func TestScientificCalibrationPreservesCodeUnclosedAndNested(t *testing.T) {
	orig := "Reaction \\ce{Co + CO} and $\\pdv{f}{x}{y}$ and \\eqref{eq:1}."
	md := strings.Join([]string{
		"Text <sup>\\eqref{eq:1}</sup> and $\\ce{2H2 + O2 -> 2H2O}$ and $\\SI{9.81}{\\meter\\per\\second\\squared}$.",
		"",
		"Code `\\ce{Co+CO} \\eqref{eq:1} $x$` and unclosed $a + \\unknownmacro{b}",
		"",
		"~~~tex",
		"$$x\\tag{1}\\label{k}$$",
		"~~~",
	}, "\n")
	res, err := Calibrate(md, orig, Options{Symbols: true, Spelling: true})
	if err != nil {
		t.Fatalf("Calibrate failed: %v", err)
	}
	for _, want := range []string{
		"<sup>\\eqref{eq:1}</sup>",
		"$\\ce{2H2 + O2 -> 2H2O}$",
		"$\\SI{9.81}{\\meter\\per\\second\\squared}$",
		"`\\ce{Co+CO} \\eqref{eq:1} $x$`",
		"$a + \\unknownmacro{b}",
		"$$x\\tag{1}\\label{k}$$",
	} {
		if !strings.Contains(res.Text, want) {
			t.Errorf("Calibrate damaged or dropped %q in:\n%s", want, res.Text)
		}
	}
}
