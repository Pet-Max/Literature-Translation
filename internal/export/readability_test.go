package export

import (
	"strings"
	"testing"
)

func TestReadabilityMeasurementIntegrity(t *testing.T) {
	for _, bad := range []typstCmdResult{{stdout: "[0,null]"}, {stdout: "[0]"}, {stdout: "[0,1,2]"}, {stdout: "[0,2]"}, {stdout: "[-1,0]"}, {stdout: "[0,0]", stdioTruncated: true}, {stdout: "[0,0]", stderr: "warning"}} {
		if _, _, ok := parseFormulaSizes(bad, 1); ok {
			t.Errorf("accepted invalid measurement: %+v", bad)
		}
	}
	if d, c, ok := parseFormulaSizes(typstCmdResult{stdout: "[2,1]"}, 1); !ok || d != 2 || c != 1 {
		t.Fatalf("%d %d %t", d, c, ok)
	}
	var rep ExportReport
	for i := 0; i < 2; i++ {
		var child ExportReport
		tableMathQuality{Small: 2, Unknown: 1}.report(&child, nil)
		mergeDiagnostics(&rep, child)
	}
	if rep.FormulaErrors != 0 || len(rep.Diagnostics) != 2 || rep.Diagnostics[0].Count != 4 || rep.Diagnostics[1].Count != 2 || rep.Diagnostics[1].Severity != "warning" {
		t.Fatalf("%+v", rep)
	}
}

func TestWideTablePageCSS(t *testing.T) {
	html, err := injectPrintPageCSS("<html><head></head><body></body></html>", false)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"@page lit-table-wide",
		"size:11.69in 8.27in",
		".lit-table-wide-page{page:lit-table-wide;break-after:page",
	} {
		if !strings.Contains(html, want) {
			t.Fatalf("missing %q in injected print CSS", want)
		}
	}
	if strings.Contains(html, ".lit-table-wide-page{page:lit-table-wide;break-before:page") {
		t.Fatal("wide page must not force a second break after its title/caption already switched page")
	}
}
