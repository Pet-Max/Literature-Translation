package export

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"literature-translation/internal/typstconv"
)

func TestReview02SafeDiagnostics(t *testing.T) {
	if got := formulaErrorKind(`ParseError: Undefined control sequence: \unknown at position 13: secret_data`); got != "未识别命令 unknown" {
		t.Error(got)
	}
	if got := formulaErrorKind(`secret \frac{A} file:///path`); got != "公式无法排版" {
		t.Error(got)
	}
	err := fmt.Errorf("worker: %w", printBlocked("layout_overflow", "blocked", 3))
	var typed *printContentError
	if !errors.As(err, &typed) || typed.diagnostic.Code != "layout_overflow" || typed.diagnostic.Count != 3 || typed.diagnostic.Severity != "blocking" {
		t.Fatal(err)
	}
}

func TestReview02ConversionErrorHasNoSource(t *testing.T) {
	e := &typstconv.ConvertError{Reason: "unknown SECRET", Snippet: "sensitive text", HasPos: true, Pos: 17}
	msg := conversionFailureMessage(fmt.Errorf("wrapped: %w", e))
	if strings.Contains(msg, "SECRET") || strings.Contains(msg, "sensitive") || !strings.Contains(msg, "17") {
		t.Fatal(msg)
	}
}

func TestValidateHTMLPrintAssetsKaTeXMissingGate(t *testing.T) {
	if err := validateHTMLPrintAssets(0, false, nil, nil); err != nil {
		t.Fatalf("total=0 without math should not fail when katexLoaded=false: %v", err)
	}
	err := validateHTMLPrintAssets(12, false, nil, nil)
	var typed *printContentError
	if !errors.As(err, &typed) || typed.diagnostic.Code != "missing_asset" || typed.diagnostic.Count != 12 {
		t.Fatalf("expected missing_asset count=12 when katex failed to load, got: %v", err)
	}
	if err := validateHTMLPrintAssets(12, true, nil, nil); err != nil {
		t.Fatalf("loaded assets should pass: %v", err)
	}
}
