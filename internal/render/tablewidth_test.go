package render

import (
	"strings"
	"testing"
)

func TestTableWidthRecovery(t *testing.T) {
	for _, md := range []string{"A | B\n--- | ---\nabc | 23 | $x$ | last", "|A|B|\r\n|--|--|\r\n|a\\|b|2|$x$|last|", "> |A|B|\n> |---|---|\n> |1|2|$x$|last|"} {
		doc := Parse(md, Options{})
		body := doc.html()
		if doc.TableAudit.Incomplete || doc.TableAudit.Widened != 1 || !strings.Contains(body, "last") || !strings.Contains(body, `data-tex="x"`) {
			t.Errorf("%s %+v", body, doc.TableAudit)
		}
	}
	md := "|A|B|\n|-|-|\n|a\\|b|$a|b$|\n\n```\nA|B\n---|---\n1|2|extra\n```"
	if audit := Parse(md, Options{}).TableAudit; audit.Warning() != "" {
		t.Errorf("escaped pipe or fence: %+v", audit)
	}
}

func TestRowWidthEscapedBackslashes(t *testing.T) {
	cases := []struct {
		line string
		want int
	}{
		{`|a|b|`, 2},      // 0 个反斜杠
		{`|a\|b|c|`, 2},   // 1 个反斜杠：第一个 | 被转义
		{`|a\\|b|`, 2},    // 2 个反斜杠：偶数反斜杠，| 是真实分隔符
		{`|a\\\|b|c|`, 2}, // 3 个反斜杠：奇数反斜杠，第一个 | 被转义
		{`|a\\|b|c|`, 3},  // 2 个反斜杠 + 3 列
	}
	for _, tc := range cases {
		if got := rowWidth([]byte(tc.line)); got != tc.want {
			t.Fatalf("rowWidth(%q) = %d, want %d", tc.line, got, tc.want)
		}
	}
}
