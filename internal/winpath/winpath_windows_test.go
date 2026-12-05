//go:build windows

package winpath

import (
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestExtendedPath(t *testing.T) {
	shortDrive := `D:\Library\paper_zh.pdf`
	if got := ExtendedPath(shortDrive); got != shortDrive {
		t.Fatalf("短盘符路径不应加 \\\\?\\ 前缀: got=%q want=%q", got, shortDrive)
	}

	// 90 个中文字符占 270 UTF-8 字节，但仅 90 UTF-16 码元，不应被误判为超长路径
	cjkShort := `D:\` + strings.Repeat("量", 90) + `.pdf`
	if got := ExtendedPath(cjkShort); got != cjkShort {
		t.Fatalf("UTF-16 码元未超阈值的中文路径不应加前缀: got=%q", got)
	}

	// >= 248 UTF-16 码元的中文路径应加 \\?\ 前缀
	cjkLong := `D:\` + strings.Repeat("量", 246) + `.pdf`
	if len(utf16.Encode([]rune(cjkLong))) < 248 {
		t.Fatalf("测试夹具 UTF-16 长度不足 248")
	}
	if got := ExtendedPath(cjkLong); got != `\\?\`+cjkLong {
		t.Fatalf("超阈值中文路径应转为 \\\\?\\ 扩展形态: got=%q", got)
	}

	// 含正斜杠与 .. 的超长盘符路径需先归一化再加 \\?\ 前缀
	longDir := `D:/Library/` + strings.Repeat("LongSegment_", 20) + `dir/sub/../final`
	wantClean := filepath.Clean(longDir)
	if len(utf16.Encode([]rune(wantClean))) < 248 {
		t.Fatalf("测试夹具 Clean 后 UTF-16 长度不足 248: %q", wantClean)
	}
	if got := ExtendedPath(longDir); got != `\\?\`+wantClean {
		t.Fatalf("超长路径应先 Clean 再加 \\\\?\\ 前缀: got=%q want=%q", got, `\\?\`+wantClean)
	}

	// 短 UNC 保持原样，超长 UNC 转为 \\?\UNC\
	shortUNC := `\\fileserver\share\book_zh.pdf`
	if got := ExtendedPath(shortUNC); got != shortUNC {
		t.Fatalf("短 UNC 路径不应加前缀: got=%q", got)
	}
	longUNC := `\\fileserver\share\` + strings.Repeat("NestedFolder_", 20) + `book_zh.pdf`
	wantLongUNC := `\\?\UNC\fileserver\share\` + strings.Repeat("NestedFolder_", 20) + `book_zh.pdf`
	if got := ExtendedPath(longUNC); got != wantLongUNC {
		t.Fatalf("超长 UNC 路径应转为 \\\\?\\UNC\\: got=%q want=%q", got, wantLongUNC)
	}

	// 已带 \\?\、\\?\UNC\、\\.\ 前缀时不得重复拼接
	for _, pre := range []string{
		`\\?\D:\` + strings.Repeat("A", 260) + `.pdf`,
		`\\?\UNC\fileserver\share\` + strings.Repeat("A", 260) + `.pdf`,
		`\\.\pipe\demo`,
	} {
		if got := ExtendedPath(pre); got != pre {
			t.Fatalf("已带 Win32 前缀的路径应保持原样: in=%q got=%q", pre, got)
		}
	}

	if got := ExtendedPath(""); got != "" {
		t.Fatalf("空路径应返回空串: got=%q", got)
	}
}
