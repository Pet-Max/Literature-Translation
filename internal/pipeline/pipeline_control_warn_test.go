package pipeline

import (
	"strings"
	"testing"
)

func TestPipelineWarnUnanchoredControlChars(t *testing.T) {
	var logs []string
	p := &Pipeline{
		CB: Callbacks{
			Log: func(level, msg string) {
				if level == "warn" {
					logs = append(logs, msg)
				}
			},
		},
	}

	p.warnUnanchoredControlChars([]string{
		"控制码 U+000C 清除（版式/分隔控制符）",
		"控制码 U+000F 清除（无法唯一锚定，疑有 PDF 字符映射缺失，锚 x|y 命中 2 处）",
		"控制码 U+0003 清除（无法唯一锚定，疑有 PDF 字符映射缺失，锚 a|b 命中 -1 处）",
	})
	if len(logs) != 1 || !strings.Contains(logs[0], "U+000F") || !strings.Contains(logs[0], "U+0003") || strings.Contains(logs[0], "U+000C") {
		t.Fatalf("unexpected warning output: %v", logs)
	}

	// Clean details must emit zero warnings
	logs = nil
	p.warnUnanchoredControlChars([]string{"控制码 U+0003 → \"Λ\"", "控制码 U+000C 清除（版式/分隔控制符）"})
	if len(logs) != 0 {
		t.Fatalf("clean calibration unexpectedly warned: %v", logs)
	}
}

func TestPipelineWarnReplacementChars(t *testing.T) {
	var logs []string
	p := &Pipeline{
		CB: Callbacks{
			Log: func(level, msg string) {
				if level == "warn" {
					logs = append(logs, msg)
				}
			},
		},
	}
	p.warnReplacementChars(0)
	if len(logs) != 0 {
		t.Fatalf("expected no warning for 0 replacement chars, got %v", logs)
	}
	p.warnReplacementChars(42)
	if len(logs) != 1 || !strings.Contains(logs[0], "42") || !strings.Contains(logs[0], "U+FFFD") {
		t.Fatalf("unexpected replacement-char warning: %v", logs)
	}
}

func TestPipelineWarnPUAChars(t *testing.T) {
	var logs []string
	p := &Pipeline{
		CB: Callbacks{
			Log: func(level, msg string) {
				if level == "warn" {
					logs = append(logs, msg)
				}
			},
		},
	}
	p.warnPUAChars(0)
	if len(logs) != 0 {
		t.Fatalf("expected no warning for 0 PUA chars, got %v", logs)
	}
	p.warnPUAChars(7)
	if len(logs) != 1 || !strings.Contains(logs[0], "7") || !strings.Contains(logs[0], "PUA") {
		t.Fatalf("unexpected PUA warning: %v", logs)
	}
}
