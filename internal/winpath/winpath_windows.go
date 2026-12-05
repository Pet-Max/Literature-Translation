//go:build windows

// Package winpath 提供面向 Windows 文件系统 API（如 CreateFile）的长路径扩展辅助。
// 注意：\\?\ 前缀仅用于底层文件系统 API，不得直接传给资源管理器 Shell 接口。
package winpath

import (
	"path/filepath"
	"strings"
	"unicode/utf16"
)

// win32ShortPathLimit 采用 248 个 UTF-16 码元作为保守扩展阈值
// （同时覆盖目录 API 的 248 上限与文件 API 的 260 上限）。
const win32ShortPathLimit = 248

// ExtendedPath 将接近或超过传统路径上限的 Windows 路径转为 \\?\ 或 \\?\UNC\ 扩展形态，
// 供直接调用 windows.CreateFile 等 Win32 文件系统 API 时与 Go os 包保持一致的长路径兼容。
// 短路径（UTF-16 码元数 < 248）与已带扩展/设备前缀的路径保持原样语义。
func ExtendedPath(path string) string {
	if path == "" {
		return ""
	}
	if hasWin32Prefix(path) {
		return path
	}

	// \\?\ 前缀会关闭 Win32 的斜杠转换与 "."/".." 归一化，因此加前缀前必须先转绝对路径并 Clean。
	normalized := path
	if abs, err := filepath.Abs(path); err == nil {
		normalized = abs
	}
	clean := filepath.Clean(normalized)
	if hasWin32Prefix(clean) {
		return clean
	}
	if len(utf16.Encode([]rune(clean))) < win32ShortPathLimit {
		return clean
	}

	if strings.HasPrefix(clean, `\\`) {
		return `\\?\UNC\` + strings.TrimPrefix(clean, `\\`)
	}
	if len(clean) >= 3 && isASCIIAlpha(clean[0]) && clean[1] == ':' && clean[2] == '\\' {
		return `\\?\` + clean
	}
	return clean
}

func hasWin32Prefix(p string) bool {
	return strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) || strings.HasPrefix(p, `\??\`)
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}
