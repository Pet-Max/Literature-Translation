package render

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestBatchDP21HTMLCarriesOriginalRawForExpandedFormula(t *testing.T) {
	inlineRaw := `$\SI{1e3}{\meter} + \equivq$`
	dispRaw := `$$\num{2.5e-4} + \equivq$$`
	bracketRaw := `\[\ce{H2O} + \equivq\]`
	xssRaw := `$\SI{1e3}{\meter} + \equivq + <script>alert(1)</script>$`
	md := inlineRaw + "\n\n" + dispRaw + "\n\n" + bracketRaw + "\n\n" + xssRaw + "\n"

	out := Build(md, Options{NoCoverTitle: true})
	for _, raw := range []string{inlineRaw, dispRaw, bracketRaw, xssRaw} {
		wantAttr := `data-raw-b64="` + base64.StdEncoding.EncodeToString([]byte(raw)) + `"`
		if !strings.Contains(out, wantAttr) {
			t.Fatalf("missing %q for raw %q in HTML output:\n%s", wantAttr, raw, out)
		}
	}
	if !strings.Contains(out, "overflow-wrap:anywhere") {
		t.Fatalf("missing overflow-wrap:anywhere on .formula-error CSS")
	}
	if strings.Contains(out, "<script>alert(1)</script>") {
		t.Fatalf("raw script leaked unescaped into HTML")
	}
}
