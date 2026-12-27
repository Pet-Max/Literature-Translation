package export

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestResolveEngineDefaultsToWebView2(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"", EngineWebView2},
		{EngineWebView2, EngineWebView2},
		{EngineLegacy, EngineLegacy},
	} {
		got, err := ResolveEngine(tc.input)
		if err != nil || got != tc.want {
			t.Fatalf("ResolveEngine(%q) = %q, %v; want %q", tc.input, got, err, tc.want)
		}
	}
	if _, err := ResolveEngine("unknown"); err == nil {
		t.Fatal("unknown engine silently selected a default")
	}
}

func TestFormulaCountSeparatesUnknownFromZero(t *testing.T) {
	r := ExportReport{FormulaErrorsKnown: true}
	mergeFormulaStats(&r, ExportReport{FormulaErrors: 2, FormulaErrorsKnown: true})
	mergeFormulaStats(&r, ExportReport{FormulaErrors: 0, FormulaErrorsKnown: true})
	if !r.FormulaErrorsKnown || r.FormulaErrors != 2 {
		t.Fatal(r)
	}
	mergeFormulaStats(&r, ExportReport{FormulaErrors: -1})
	if r.FormulaErrorsKnown || r.FormulaErrors != 2 {
		t.Fatal("unknown count was added as a negative", r)
	}
}

func TestStartupRetryPolicy(t *testing.T) {
	for _, tc := range []struct {
		name    string
		err     error
		cleanup bool
		want    int
	}{
		{"startup", &browserStartupError{errors.New("transient startup")}, false, 3},
		{"layout", errors.New("formula layout error"), false, 1},
		{"timeout", context.DeadlineExceeded, false, 1},
		{"cancelled", context.Canceled, false, 1},
		{"resource", errors.New("资源保护中止"), false, 1},
		{"cleanup", errors.Join(&browserStartupError{errors.New("startup")}, ErrCleanup), false, 1},
		{"retained-temp", &browserStartupError{errors.New("startup")}, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			_, err := retryBrowserStartup(context.Background(), 0, func(context.Context) (ExportReport, error) {
				calls++
				return ExportReport{CleanupIncomplete: tc.cleanup}, tc.err
			}, nil)
			if calls != tc.want || err == nil {
				t.Fatalf("calls=%d err=%v", calls, err)
			}
		})
	}
}

func TestStartupRetrySucceedsAndWaitIsCancellable(t *testing.T) {
	calls := 0
	_, err := retryBrowserStartup(context.Background(), 0, func(context.Context) (ExportReport, error) {
		calls++
		if calls == 1 {
			return ExportReport{}, &browserStartupError{errors.New("startup")}
		}
		return ExportReport{FormulaErrorsKnown: true}, nil
	}, nil)
	if err != nil || calls != 2 {
		t.Fatalf("calls=%d err=%v", calls, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	_, err = retryBrowserStartup(ctx, time.Minute, func(context.Context) (ExportReport, error) {
		cancel()
		return ExportReport{}, &browserStartupError{errors.New("startup")}
	}, nil)
	if err == nil || !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal(err)
	}
}

func TestLogPhaseOutcome(t *testing.T) {
	for _, tc := range []struct {
		name        string
		err         error
		wantContain string
		forbid      string
	}{
		{"success", nil, "补连续总页码完成：12 ms", "失败"},
		{"canceled", context.Canceled, "补连续总页码已取消：耗时 12 ms", "完成"},
		{"timeout", context.DeadlineExceeded, "补连续总页码已超时：耗时 12 ms", "完成"},
		{"failed", errors.New("disk full"), "补连续总页码失败：耗时 12 ms", "完成"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var logs []string
			logPhaseOutcome(func(s string) { logs = append(logs, s) }, "补连续总页码", tc.err, 12*time.Millisecond)
			if len(logs) != 1 {
				t.Fatalf("logs=%v", logs)
			}
			if !strings.Contains(logs[0], tc.wantContain) {
				t.Fatalf("got %q; want %q", logs[0], tc.wantContain)
			}
			if tc.forbid != "" && strings.Contains(logs[0], tc.forbid) {
				t.Fatalf("got %q; must not contain %q", logs[0], tc.forbid)
			}
		})
	}
}

func TestAddDiagnosticCrossChunkAggregation(t *testing.T) {
	// 1. 跨段 GPU 退出从 info 升级为 warning（正序与倒序均一致）
	for _, seq := range [][]int{{2, 2}, {3, 2}, {2, 3}} {
		var rep ExportReport
		for _, n := range seq {
			var child ExportReport
			reportGPUExits(&child, n)
			mergeDiagnostics(&rep, child)
		}
		if len(rep.Diagnostics) != 1 {
			t.Fatalf("seq=%v 应合并为单条诊断: %+v", seq, rep.Diagnostics)
		}
		d := rep.Diagnostics[0]
		wantCount := seq[0] + seq[1]
		if d.Code != "webview2_gpu_exit_recovered" || d.Severity != "warning" || d.Count != wantCount {
			t.Fatalf("seq=%v 合并后应升级为 warning count=%d: %+v", seq, wantCount, d)
		}
		if !strings.Contains(d.Summary, "重复退出") || !strings.Contains(d.Summary, "次") ||
			!strings.Contains(d.Summary, strings.TrimSpace(strings.Split(d.Summary, "次")[0])) {
			t.Fatalf("seq=%v 摘要应反映重复退出: %s", seq, d.Summary)
		}
		if !strings.Contains(d.Summary, " "+string(rune('0'+wantCount))+" ") {
			t.Fatalf("seq=%v 摘要计数未更新到 %d: %s", seq, wantCount, d.Summary)
		}
	}

	// 2. table_landscape 跨段累加计数并更新摘要
	var landRep ExportReport
	landRep.AddDiagnostic(ContentDiagnostic{Code: "table_landscape", Severity: "info", Count: 1, Summary: "1 张表内公式过窄，已局部切换为横向宽页"})
	landRep.AddDiagnostic(ContentDiagnostic{Code: "table_landscape", Severity: "info", Count: 2, Summary: "2 张表内公式过窄，已局部切换为横向宽页"})
	if len(landRep.Diagnostics) != 1 || landRep.Diagnostics[0].Count != 3 || !strings.Contains(landRep.Diagnostics[0].Summary, "3 ") {
		t.Fatalf("table_landscape 跨段未更新计数与摘要: %+v", landRep.Diagnostics)
	}

	// 3. table_math_small 保持无前置数字基文（前端拼 d.count + " 处"）
	var mathRep ExportReport
	mathRep.AddDiagnostic(ContentDiagnostic{Code: "table_math_small", Severity: "warning", Count: 2, Summary: "表内公式字号偏小，请复核可读性"})
	mathRep.AddDiagnostic(ContentDiagnostic{Code: "table_math_small", Severity: "warning", Count: 3, Summary: "表内公式字号偏小，请复核可读性"})
	if len(mathRep.Diagnostics) != 1 || mathRep.Diagnostics[0].Count != 5 || mathRep.Diagnostics[0].Summary != "表内公式字号偏小，请复核可读性" {
		t.Fatalf("table_math_small 不应重复拼接前置数字: %+v", mathRep.Diagnostics)
	}

	// 4. 未知诊断码级别或文案不同时保留各自条目，不盲目覆盖
	var unkRep ExportReport
	unkRep.AddDiagnostic(ContentDiagnostic{Code: "custom_probe", Severity: "info", Count: 1, Summary: "第一类说明"})
	unkRep.AddDiagnostic(ContentDiagnostic{Code: "custom_probe", Severity: "warning", Count: 2, Summary: "第二类风险"})
	if len(unkRep.Diagnostics) != 2 {
		t.Fatalf("未知诊断码不同级别/文案不应互相覆盖: %+v", unkRep.Diagnostics)
	}
}
