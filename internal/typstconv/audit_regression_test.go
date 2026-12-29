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
}
