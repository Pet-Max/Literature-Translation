package typstconv

import (
	"strings"
	"testing"
)

func TestOperatornameSubParseAndEscapedBackslash(t *testing.T) {
	// 1. \operatorname{\mathbb{E}} 走 subParse 继承解析上下文与 \tag
	res := Formula(`\operatorname{\mathbb{E}}[X] \tag{9}`, true)
	if res.Kind != FormulaConverted {
		t.Fatalf("expected converted, got %+v", res)
	}
	if !strings.Contains(res.Code, `op(upright(`) || res.Tag != `"9"` {
		t.Fatalf("unexpected operatorname subParse result: code=%q tag=%q", res.Code, res.Tag)
	}

	// 2. 控制符号 \\ 后紧跟字母 mathbb 不应误判为 \mathbb 样式命令
	if operatornameHasMathStyle(`a\\mathbb`) {
		t.Fatal(`a\\mathbb should not be detected as math style command`)
	}
	if !operatornameHasMathStyle(`\mathbb{E}`) {
		t.Fatal(`\mathbb{E} should be detected as math style command`)
	}

	// 3. 非字母 Unicode 符号与 escaped 控制符号（\#/\%/\&）转交 subParse，而无效控制符/未定义宏仍应报错
	for _, tc := range []struct {
		name string
		tex  string
	}{
		{"operatorname_text_endash", `\operatorname{non\text{–}zero}`},
		{"operatorname_text_emdash", `\operatorname{a\text{—}b}`},
		{"operatorname_text_degree", `\operatorname{a\text{°}b}`},
		{"operatorname_hash", `\operatorname{a\#b}`},
		{"operatorname_percent", `\operatorname{a\%b}`},
		{"operatorname_amp", `\operatorname{a\&b}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := Formula(tc.tex, false)
			if got.Kind != FormulaConverted || !strings.Contains(got.Code, `op(upright(`) {
				t.Fatalf("Formula(%q) = %+v, want converted op(upright(...))", tc.tex, got)
			}
		})
	}
	if got := Formula(`\operatorname{\nosuchcmd}`, false); got.Kind != FormulaRed {
		t.Fatalf("Formula(\\operatorname{\\nosuchcmd}) = %+v, want FormulaRed", got)
	}
	if got := Formula(`\operatorname{a\\b}`, false); got.Kind != FormulaUnsupported {
		t.Fatalf("Formula(\\operatorname{a\\\\b}) = %+v, want FormulaUnsupported", got)
	}
}
