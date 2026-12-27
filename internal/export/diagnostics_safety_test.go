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
