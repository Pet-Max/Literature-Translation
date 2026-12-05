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
