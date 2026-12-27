//go:build windows && amd64

package export

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

const (
	initCleanupChildEnv = "LIT_TEST_WV2_INIT_CLEANUP_CHILD"
	initFailureStageEnv = "LIT_TEST_WV2_INIT_FAILURE_STAGE"
	initWindowTraceEnv  = "LIT_TEST_WV2_INIT_WINDOW_TRACE"
	initFailurePrefix   = "TEST_WV2_INIT_FAILURE_"
)

func TestReleaseWV2ResourcesAcquiredReferences(t *testing.T) {
	for _, tc := range []struct {
		name  string
		want  []string
		nav   bool
		res   bool
		crash bool
	}{
		{"none", nil, false, false, false},
		{"env-only", []string{"env"}, false, false, false},
		{"env-and-ctrl", []string{"ctrl.Close", "ctrl.Release", "env"}, false, false, false},
		{"partial-events-nav-only", []string{"removeNav", "ctrl.Close", "ctrl.Release", "wv2", "env"}, true, false, false},
		{"partial-events-nav-and-res", []string{"removeNav", "removeRes", "ctrl.Close", "ctrl.Release", "wv2", "env"}, true, true, false},
		{"all-interfaces-and-events", []string{"removeNav", "removeRes", "removeCrash", "wv2_7", "env6", "ctrl.Close", "ctrl.Release", "wv2", "env"}, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var got []string
			var res wv2OwnedResources
			has := func(tag string) bool {
				for _, w := range tc.want {
					if w == tag {
						return true
					}
				}
				return false
			}

			var rawWV2 *rawICoreWebView2
			var v7 *iCoreWebView2_7
			var env6 *iCoreWebView2Environment6
			var rawCtrl *rawICoreWebView2Controller
			var rawEnv *rawICoreWebView2Environment

			if has("wv2") {
				vtbl := &rawICoreWebView2Vtbl{}
				vtbl.Release = edge.NewComProc(func(_ uintptr) uintptr {
					got = append(got, "wv2")
					return 0
				})
				vtbl.RemoveNavigationCompleted = edge.NewComProc(func(_ uintptr, _ uintptr) uintptr {
					got = append(got, "removeNav")
					return 0
				})
				vtbl.RemoveWebResourceRequested = edge.NewComProc(func(_ uintptr, _ uintptr) uintptr {
					got = append(got, "removeRes")
					return 0
				})
				vtbl.RemoveProcessFailed = edge.NewComProc(func(_ uintptr, _ uintptr) uintptr {
					got = append(got, "removeCrash")
					return 0
				})
				rawWV2 = &rawICoreWebView2{vtbl: vtbl}
				res.wv2 = (*edge.ICoreWebView2)(unsafe.Pointer(rawWV2))
				res.tokens = wv2EventTokens{hasNav: tc.nav, nav: 11, hasRes: tc.res, res: 22, hasCrash: tc.crash, crash: 33}
			}
			if has("wv2_7") {
				vtbl := &iCoreWebView2_7Vtbl{}
				vtbl.Release = edge.NewComProc(func(_ uintptr) uintptr {
					got = append(got, "wv2_7")
					return 0
				})
				v7 = &iCoreWebView2_7{vtbl: vtbl}
				res.wv2_7 = v7
			}
			if has("env6") {
				vtbl := &iCoreWebView2Environment6Vtbl{}
				vtbl.Release = edge.NewComProc(func(_ uintptr) uintptr {
					got = append(got, "env6")
					return 0
				})
				env6 = &iCoreWebView2Environment6{vtbl: vtbl}
				res.env6 = env6
			}
			if has("ctrl.Close") {
				vtbl := &rawICoreWebView2ControllerVtbl{}
				vtbl.Close = edge.NewComProc(func(_ uintptr) uintptr {
					got = append(got, "ctrl.Close")
					return 0
				})
				vtbl.Release = edge.NewComProc(func(_ uintptr) uintptr {
					got = append(got, "ctrl.Release")
					return 0
				})
				rawCtrl = &rawICoreWebView2Controller{vtbl: vtbl}
				res.ctrl = (*edge.ICoreWebView2Controller)(unsafe.Pointer(rawCtrl))
			}
			if has("env") {
				vtbl := &rawICoreWebView2EnvironmentVtbl{}
				vtbl.Release = edge.NewComProc(func(_ uintptr) uintptr {
					got = append(got, "env")
					return 0
				})
				rawEnv = &rawICoreWebView2Environment{vtbl: vtbl}
				res.env = (*edge.ICoreWebView2Environment)(unsafe.Pointer(rawEnv))
			}

			releaseWV2Resources(&res)
			// 幂等防重复释放：二次调用不得再次触发任何 Release / Close / Remove
			releaseWV2Resources(&res)
			runtime.KeepAlive(rawWV2)
			runtime.KeepAlive(v7)
			runtime.KeepAlive(env6)
			runtime.KeepAlive(rawCtrl)
			runtime.KeepAlive(rawEnv)

			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("接口与事件释放顺序或次数不符：got=%v want=%v", got, tc.want)
			}
		})
	}
}

func TestClassifyWV2InitError(t *testing.T) {
	for _, tc := range []struct {
		name          string
		stage         string
		hr            uintptr
		cause         error
		wantRetryable bool
		wantSource    string
		wantCode      uint32
	}{
		{"invalid-state-hr", "controller_async", 0x8007139F, errors.New("options mismatch"), false, "hresult", 0x8007139F},
		{"invalid-state-win32", "env_sync", 0, windows.Errno(5023), false, "win32", 5023},
		{"access-denied-win32-5", "env_sync", 0, syscall.Errno(5), false, "win32", 5},
		{"access-denied-hr", "env_async", 0x80070005, errors.New("denied"), false, "hresult", 0x80070005},
		{"oom-hr", "env_async", 0x8007000E, errors.New("oom"), false, "hresult", 0x8007000E},
		{"oom-win32-8", "env_sync", 0, windows.Errno(8), false, "win32", 8},
		{"not-found-win32-2", "env_sync", 0, windows.Errno(2), false, "win32", 2},
		{"not-supported-hr", "env_async", 0x80070032, errors.New("unsupported"), false, "hresult", 0x80070032},
		{"no-interface-hr", "interface_attach", 0x80004002, errors.New("nointerface"), false, "hresult", 0x80004002},
		{"com-changed-mode", "com_init", 0x80010106, errors.New("mta"), false, "hresult", 0x80010106},
		{"interface-attach-generic", "interface_attach", 0x80004005, errors.New("qi fail"), false, "hresult", 0x80004005},
		{"ctrl-async-efail-limited-retry", "controller_async", 0x80004005, errors.New("E_FAIL"), true, "hresult", 0x80004005},
		{"env-async-efail-limited-retry", "env_async", 0x80004005, errors.New("E_FAIL"), true, "hresult", 0x80004005},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := classifyWV2InitError(tc.stage, tc.hr, tc.cause)
			var startup *browserStartupError
			gotRetry := errors.As(err, &startup)
			if gotRetry != tc.wantRetryable {
				t.Fatalf("重试分类不符: got=%v want=%v err=%v", gotRetry, tc.wantRetryable, err)
			}
			var initErr *wv2InitError
			if !errors.As(err, &initErr) {
				t.Fatalf("期望包含 *wv2InitError: %v", err)
			}
			if initErr.Stage != tc.stage || initErr.Source != tc.wantSource || initErr.Code != tc.wantCode || initErr.Retryable != tc.wantRetryable {
				t.Fatalf("结构化错误字段不符: got=%+v", initErr)
			}
		})
	}

	// 取消与超时必须直接透传，不得包装成 *browserStartupError
	for _, cancelErr := range []error{context.Canceled, context.DeadlineExceeded} {
		got := classifyWV2InitError("env_async", 0, cancelErr)
		var startup *browserStartupError
		if errors.As(got, &startup) || !errors.Is(got, cancelErr) {
			t.Fatalf("取消/超时不应归类为可重试启动故障: got=%v", got)
		}
	}
}

func TestEnsureSTAModeConflict(t *testing.T) {
	need, err := ensureSTAWith(func() error { return nil })
	if err != nil || !need {
		t.Fatalf("S_OK 应返回 needUninit=true 且无错: need=%v err=%v", need, err)
	}
	need, err = ensureSTAWith(func() error { return syscall.Errno(1) })
	if err != nil || !need {
		t.Fatalf("S_FALSE 应返回 needUninit=true 且无错: need=%v err=%v", need, err)
	}
	need, err = ensureSTAWith(func() error { return syscall.Errno(windows.RPC_E_CHANGED_MODE) })
	if err == nil || need {
		t.Fatalf("RPC_E_CHANGED_MODE 必须拒绝继续且不得要求 CoUninitialize: need=%v err=%v", need, err)
	}
	var startup *browserStartupError
	if errors.As(err, &startup) {
		t.Fatalf("COM 套间模式冲突不应被归类为可重试启动故障: %v", err)
	}
}

func TestWV2InitStateMachineEdgeCases(t *testing.T) {
	fakeEnv := &edge.ICoreWebView2Environment{}
	fakeCtrl := &edge.ICoreWebView2Controller{}
	const fakeHWND uintptr = 0x1234

	baseOps := func(msgCh chan msgW) wv2InitOps {
		return wv2InitOps{
			addRefEnv:     func(*edge.ICoreWebView2Environment) {},
			addRefCtrl:    func(*edge.ICoreWebView2Controller) {},
			closeLateCtrl: func(*edge.ICoreWebView2Controller) {},
			setTimer:      func(hwnd, id, ms uintptr) uintptr { return id },
			killTimer:     func(hwnd, id uintptr) {},
			postMessage: func(hwnd, msg, wp, lp uintptr) bool {
				select {
				case msgCh <- msgW{hwnd: hwnd, message: uint32(msg), wParam: wp, lParam: lp}:
				default:
				}
				return true
			},
			getMessage: func(m *msgW) (int32, error) {
				next, ok := <-msgCh
				if !ok {
					return 0, nil
				}
				*m = next
				return 1, nil
			},
			dispatchMsg: func(*msgW) {},
			cleanup:     func(*wv2OwnedResources) {},
			attachHost:  func(context.Context, *wv2OwnedResources, *wv2Host, func(error)) error { return nil },
		}
	}

	t.Run("环境等待期间取消后收到迟到成功回调不得创建控制器", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		ctx, cancel := context.WithCancel(context.Background())
		var savedOnEnv func(uintptr, *edge.ICoreWebView2Environment)
		var createEnvCalls, addRefEnvCalls, createCtrlCalls, cleanupCalls int

		ops := baseOps(msgCh)
		ops.createEnv = func(_ string, onEnv func(uintptr, *edge.ICoreWebView2Environment)) error {
			createEnvCalls++
			savedOnEnv = onEnv
			// 在已发起环境创建、进入等待循环期间取消任务，确保真实命中迟到回调路径
			go func() {
				time.Sleep(10 * time.Millisecond)
				cancel()
			}()
			return nil
		}
		ops.addRefEnv = func(*edge.ICoreWebView2Environment) { addRefEnvCalls++ }
		ops.createCtrl = func(*edge.ICoreWebView2Environment, uintptr, func(uintptr, *edge.ICoreWebView2Controller)) error {
			createCtrlCalls++
			return nil
		}
		ops.cleanup = func(*wv2OwnedResources) { cleanupCalls++ }

		h, err := runWV2Init(ctx, fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
		if h != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("取消应返回 context.Canceled: h=%v err=%v", h, err)
		}
		if createEnvCalls != 1 || savedOnEnv == nil {
			t.Fatalf("测试必须先发起环境创建并捕获回调: createEnvCalls=%d savedOnEnv=%v", createEnvCalls, savedOnEnv != nil)
		}
		// 模拟取消返回后系统仍投递迟到的环境成功回调
		savedOnEnv(0, fakeEnv)
		if addRefEnvCalls != 0 || createCtrlCalls != 0 || cleanupCalls != 1 {
			t.Fatalf("取消后迟到环境回调不得 AddRef 或创建控制器: addRef=%d createCtrl=%d cleanup=%d", addRefEnvCalls, createCtrlCalls, cleanupCalls)
		}
	})

	t.Run("控制器等待期间取消并在DestroyWindow清理中重入成功回调", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		ctx, cancel := context.WithCancel(context.Background())
		var savedOnEnv func(uintptr, *edge.ICoreWebView2Environment)
		var savedOnCtrl func(uintptr, *edge.ICoreWebView2Controller)
		var addRefCtrlCalls, closeLateCalls, attachCalls, cleanupCalls int

		ops := baseOps(msgCh)
		ops.createEnv = func(_ string, onEnv func(uintptr, *edge.ICoreWebView2Environment)) error {
			savedOnEnv = onEnv
			msgCh <- msgW{hwnd: fakeHWND, message: wmApp + 1}
			return nil
		}
		ops.dispatchMsg = func(m *msgW) {
			if m.message == wmApp+1 && savedOnEnv != nil {
				savedOnEnv(0, fakeEnv)
				cancel()
			}
		}
		ops.createCtrl = func(_ *edge.ICoreWebView2Environment, _ uintptr, onCtrl func(uintptr, *edge.ICoreWebView2Controller)) error {
			savedOnCtrl = onCtrl
			return nil
		}
		ops.addRefCtrl = func(*edge.ICoreWebView2Controller) { addRefCtrlCalls++ }
		ops.closeLateCtrl = func(*edge.ICoreWebView2Controller) { closeLateCalls++ }
		ops.attachHost = func(context.Context, *wv2OwnedResources, *wv2Host, func(error)) error {
			attachCalls++
			return nil
		}
		ops.cleanup = func(res *wv2OwnedResources) {
			cleanupCalls++
			// 模拟 DestroyWindow 返回前同步重入 ControllerCompleted(S_OK, fakeCtrl)
			if savedOnCtrl != nil {
				savedOnCtrl(0, fakeCtrl)
			}
			if res.ctrl != nil {
				t.Errorf("关闭期间重入的迟到控制器不应存入 res.ctrl")
			}
		}

		h, err := runWV2Init(ctx, fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
		if h != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("期望返回取消错误: h=%v err=%v", h, err)
		}
		if closeLateCalls != 1 || addRefCtrlCalls != 0 || attachCalls != 0 || cleanupCalls != 1 {
			t.Fatalf("重入迟到控制器处理异常: closeLate=%d addRef=%d attach=%d cleanup=%d", closeLateCalls, addRefCtrlCalls, attachCalls, cleanupCalls)
		}
	})

	t.Run("环境回调准备创建控制器前检测到ctx取消不得调用createCtrl", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		ctx, cancel := context.WithCancel(context.Background())
		var savedOnEnv func(uintptr, *edge.ICoreWebView2Environment)
		var createCtrlCalls int

		ops := baseOps(msgCh)
		ops.addRefEnv = func(*edge.ICoreWebView2Environment) { cancel() }
		ops.createEnv = func(_ string, onEnv func(uintptr, *edge.ICoreWebView2Environment)) error {
			savedOnEnv = onEnv
			msgCh <- msgW{hwnd: fakeHWND, message: wmApp + 2}
			return nil
		}
		ops.dispatchMsg = func(m *msgW) {
			if m.message == wmApp+2 && savedOnEnv != nil {
				savedOnEnv(0, fakeEnv)
			}
		}
		ops.createCtrl = func(*edge.ICoreWebView2Environment, uintptr, func(uintptr, *edge.ICoreWebView2Controller)) error {
			createCtrlCalls++
			return nil
		}

		h, err := runWV2Init(ctx, fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
		if h != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("期望返回 context.Canceled: h=%v err=%v", h, err)
		}
		if createCtrlCalls != 0 {
			t.Fatalf("取消后不得继续发起 CreateCoreWebView2Controller: calls=%d", createCtrlCalls)
		}
	})

	t.Run("PostMessage投递失败时由初始化定时器兜底唤醒并在清理前停止定时器", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		ctx, cancel := context.WithCancel(context.Background())
		var killTimerCalls int
		var order []string

		ops := baseOps(msgCh)
		ops.createEnv = func(_ string, _ func(uintptr, *edge.ICoreWebView2Environment)) error { return nil }
		ops.postMessage = func(uintptr, uintptr, uintptr, uintptr) bool { return false }
		ops.killTimer = func(uintptr, uintptr) {
			killTimerCalls++
			order = append(order, "killTimer")
		}
		ops.cleanup = func(*wv2OwnedResources) {
			order = append(order, "cleanup")
		}

		go func() {
			time.Sleep(15 * time.Millisecond)
			cancel()
			time.Sleep(15 * time.Millisecond)
			// 模拟非本定时器的杂散消息 + 本初始化定时器的 WM_TIMER
			msgCh <- msgW{hwnd: fakeHWND, message: wmTimer, wParam: 999}
			msgCh <- msgW{hwnd: fakeHWND, message: wmTimer, wParam: initTimerID}
		}()

		h, err := runWV2Init(ctx, fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
		if h != nil || !errors.Is(err, context.Canceled) {
			t.Fatalf("定时器兜底应唤醒退出取消: h=%v err=%v", h, err)
		}
		if killTimerCalls != 1 || !reflect.DeepEqual(order, []string{"killTimer", "cleanup"}) {
			t.Fatalf("必须在销毁窗口清理之前停止定时器一次: killTimer=%d order=%v", killTimerCalls, order)
		}
	})

	t.Run("消息循环异常结束返回非正值不得无限等待", func(t *testing.T) {
		for _, ret := range []int32{0, -1} {
			msgCh := make(chan msgW, 2)
			var cleanupCalls int
			ops := baseOps(msgCh)
			ops.createEnv = func(_ string, _ func(uintptr, *edge.ICoreWebView2Environment)) error { return nil }
			ops.getMessage = func(*msgW) (int32, error) { return ret, errors.New("loop ended") }
			ops.cleanup = func(*wv2OwnedResources) { cleanupCalls++ }

			h, err := runWV2Init(context.Background(), fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
			if h != nil || err == nil || cleanupCalls != 1 {
				t.Fatalf("ret=%d 异常退出应报错并清理: h=%v err=%v cleanup=%d", ret, h, err, cleanupCalls)
			}
			var initErr *wv2InitError
			if !errors.As(err, &initErr) || initErr.Stage != "msg_loop" {
				t.Fatalf("应归类为 msg_loop 错误: %v", err)
			}
		}
	})

	t.Run("全部装配完成后才宣告成功且在装配前停止定时器并保留宿主", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		var savedOnEnv func(uintptr, *edge.ICoreWebView2Environment)
		var cleanupCalls, killTimerCalls, attachCalls int
		var order []string

		ops := baseOps(msgCh)
		ops.createEnv = func(_ string, onEnv func(uintptr, *edge.ICoreWebView2Environment)) error {
			savedOnEnv = onEnv
			msgCh <- msgW{hwnd: fakeHWND, message: wmApp + 3}
			return nil
		}
		ops.dispatchMsg = func(m *msgW) {
			if m.message == wmApp+3 && savedOnEnv != nil {
				savedOnEnv(0, fakeEnv)
			}
		}
		ops.createCtrl = func(_ *edge.ICoreWebView2Environment, _ uintptr, onCtrl func(uintptr, *edge.ICoreWebView2Controller)) error {
			onCtrl(0, fakeCtrl)
			return nil
		}
		ops.killTimer = func(uintptr, uintptr) {
			killTimerCalls++
			order = append(order, "killTimer")
		}
		ops.cleanup = func(*wv2OwnedResources) { cleanupCalls++ }
		ops.attachHost = func(_ context.Context, _ *wv2OwnedResources, _ *wv2Host, _ func(error)) error {
			attachCalls++
			order = append(order, "attachHost")
			return nil
		}

		h, err := runWV2Init(context.Background(), fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
		if err != nil || h == nil {
			t.Fatalf("正常路径应返回有效宿主: h=%v err=%v", h, err)
		}
		if attachCalls != 1 || cleanupCalls != 0 || killTimerCalls != 1 || !reflect.DeepEqual(order, []string{"killTimer", "attachHost"}) {
			t.Fatalf("退出等待后应先停止定时器再装配且不得清理宿主: attach=%d cleanup=%d killTimer=%d order=%v", attachCalls, cleanupCalls, killTimerCalls, order)
		}
	})

	t.Run("装配阶段触发崩溃回调应保留真实原因且不重试", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		ctx, cancelCause := context.WithCancelCause(context.Background())
		defer cancelCause(nil)
		crashErr := errors.New("WebView2渲染子进程异常退出，已中止本次导出")
		var cleanupCalls int

		ops := baseOps(msgCh)
		ops.createEnv = func(_ string, onEnv func(uintptr, *edge.ICoreWebView2Environment)) error {
			onEnv(0, fakeEnv)
			return nil
		}
		ops.createCtrl = func(_ *edge.ICoreWebView2Environment, _ uintptr, onCtrl func(uintptr, *edge.ICoreWebView2Controller)) error {
			onCtrl(0, fakeCtrl)
			return nil
		}
		ops.attachHost = func(_ context.Context, _ *wv2OwnedResources, _ *wv2Host, onFailure func(error)) error {
			if onFailure != nil {
				onFailure(crashErr)
			}
			return nil
		}
		ops.cleanup = func(*wv2OwnedResources) { cleanupCalls++ }

		h, err := runWV2Init(ctx, fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", cancelCause, ops)
		if h != nil || !errors.Is(err, crashErr) || cleanupCalls != 1 {
			t.Fatalf("装配阶段触发崩溃必须清理宿主并保留真实原因: h=%v err=%v cleanup=%d", h, err, cleanupCalls)
		}
		var startup *browserStartupError
		if errors.As(err, &startup) {
			t.Fatalf("渲染子进程崩溃不应被归类为可重试启动故障: %v", err)
		}
	})

	t.Run("装配完成后终检发现已取消必须清理并拒绝成功", func(t *testing.T) {
		msgCh := make(chan msgW, 8)
		ctx, cancel := context.WithCancel(context.Background())
		var cleanupCalls int

		ops := baseOps(msgCh)
		ops.createEnv = func(_ string, onEnv func(uintptr, *edge.ICoreWebView2Environment)) error {
			onEnv(0, fakeEnv)
			return nil
		}
		ops.createCtrl = func(_ *edge.ICoreWebView2Environment, _ uintptr, onCtrl func(uintptr, *edge.ICoreWebView2Controller)) error {
			onCtrl(0, fakeCtrl)
			return nil
		}
		ops.attachHost = func(context.Context, *wv2OwnedResources, *wv2Host, func(error)) error {
			cancel() // 装配刚结束但尚未宣告成功前收到取消
			return nil
		}
		ops.cleanup = func(*wv2OwnedResources) { cleanupCalls++ }

		h, err := runWV2Init(ctx, fakeHWND, &staQueue{}, "dir", "http://127.0.0.1:1", "tok", nil, ops)
		if h != nil || !errors.Is(err, context.Canceled) || cleanupCalls != 1 {
			t.Fatalf("装配后取消应清理宿主并返回取消错误: h=%v err=%v cleanup=%d", h, err, cleanupCalls)
		}
	})
}

func TestQueryInterfacePreservesStructuredHRESULTAndNilPointer(t *testing.T) {
	type fakeUnk struct{ vtbl *iUnknownVtbl }

	t.Run("失败HRESULT保留在错误链中供分类提取", func(t *testing.T) {
		unk := &fakeUnk{vtbl: &iUnknownVtbl{
			QueryInterface: edge.NewComProc(func(_, _, _ uintptr) uintptr { return 0x80004002 }),
		}}
		out, err := queryInterface[iCoreWebView2_7](unsafe.Pointer(unk), &iidICoreWebView2_7)
		runtime.KeepAlive(unk)
		if out != nil || err == nil {
			t.Fatalf("E_NOINTERFACE 必须报错: out=%v err=%v", out, err)
		}
		classified := classifyWV2InitError("interface_attach", 0, err)
		var initErr *wv2InitError
		if !errors.As(classified, &initErr) || initErr.Source != "hresult" || initErr.Code != 0x80004002 || initErr.Retryable {
			t.Fatalf("QueryInterface 失败应保留结构化 HRESULT=0x80004002 且不重试: got=%+v", initErr)
		}
	})

	t.Run("返回S_OK但输出指针为空时返回独立错误", func(t *testing.T) {
		unk := &fakeUnk{vtbl: &iUnknownVtbl{
			QueryInterface: edge.NewComProc(func(_, _, _ uintptr) uintptr { return 0 }),
		}}
		out, err := queryInterface[iCoreWebView2_7](unsafe.Pointer(unk), &iidICoreWebView2_7)
		runtime.KeepAlive(unk)
		if out != nil || err == nil {
			t.Fatalf("S_OK 但空指针必须报错: out=%v err=%v", out, err)
		}
		classified := classifyWV2InitError("interface_attach", 0, err)
		var initErr *wv2InitError
		if !errors.As(classified, &initErr) || initErr.Source != "go" || initErr.Code != 0 || initErr.Retryable {
			t.Fatalf("空指针错误不应被误解为 win32/hresult=0: got=%+v", initErr)
		}
	})
}

func TestHandleWebResourceRequestedFailClosed(t *testing.T) {
	type rawArgsVtbl struct {
		iUnknownVtbl
		GetRequest         edge.ComProc
		GetResponse        edge.ComProc
		PutResponse        edge.ComProc
		GetDeferral        edge.ComProc
		GetResourceContext edge.ComProc
	}
	type rawArgs struct{ vtbl *rawArgsVtbl }

	type rawReqVtbl struct {
		iUnknownVtbl
		GetUri     edge.ComProc
		PutUri     edge.ComProc
		GetMethod  edge.ComProc
		PutMethod  edge.ComProc
		GetContent edge.ComProc
		PutContent edge.ComProc
		GetHeaders edge.ComProc
	}
	type rawReq struct{ vtbl *rawReqVtbl }

	type rawRespVtbl struct {
		iUnknownVtbl
		GetContent      edge.ComProc
		PutContent      edge.ComProc
		GetHeaders      edge.ComProc
		GetStatusCode   edge.ComProc
		PutStatusCode   edge.ComProc
		GetReasonPhrase edge.ComProc
		PutReasonPhrase edge.ComProc
	}
	type rawResp struct{ vtbl *rawRespVtbl }

	t.Run("GetRequest失败设置403并中止导出", func(t *testing.T) {
		var respReleased, putRespCalled atomic.Int32
		respObj := &rawResp{vtbl: &rawRespVtbl{
			iUnknownVtbl: iUnknownVtbl{Release: edge.NewComProc(func(uintptr) uintptr { respReleased.Add(1); return 0 })},
		}}
		envObj := &rawICoreWebView2Environment{vtbl: &rawICoreWebView2EnvironmentVtbl{
			CreateWebResourceResponse: edge.NewComProc(func(_ uintptr, _ uintptr, _ uintptr, _ uintptr, _ uintptr, out **rawResp) uintptr {
				*out = respObj
				return 0
			}),
		}}
		argsObj := &rawArgs{vtbl: &rawArgsVtbl{
			GetRequest: edge.NewComProc(func(_, _ uintptr) uintptr { return 0x80004005 }),
			PutResponse: edge.NewComProc(func(_, _ uintptr) uintptr {
				putRespCalled.Add(1)
				return 0
			}),
		}}
		var failErr error
		h := &wv2Host{origin: "http://127.0.0.1:9999", curToken: "secret"}
		handleWebResourceRequested(
			h,
			(*edge.ICoreWebView2Environment)(unsafe.Pointer(envObj)),
			(*edge.ICoreWebView2WebResourceRequestedEventArgs)(unsafe.Pointer(argsObj)),
			func(err error) { failErr = err },
		)
		runtime.KeepAlive(respObj)
		runtime.KeepAlive(envObj)
		runtime.KeepAlive(argsObj)
		if failErr == nil || putRespCalled.Load() != 1 || respReleased.Load() != 1 {
			t.Fatalf("GetRequest 失败必须尝试拒绝并明确中止: failErr=%v put=%d release=%d", failErr, putRespCalled.Load(), respReleased.Load())
		}
	})

	t.Run("非同源请求释放req并在PutResponse失败时中止导出", func(t *testing.T) {
		var reqReleased, respReleased atomic.Int32
		respObj := &rawResp{vtbl: &rawRespVtbl{
			iUnknownVtbl: iUnknownVtbl{Release: edge.NewComProc(func(uintptr) uintptr { respReleased.Add(1); return 0 })},
		}}
		envObj := &rawICoreWebView2Environment{vtbl: &rawICoreWebView2EnvironmentVtbl{
			CreateWebResourceResponse: edge.NewComProc(func(_ uintptr, _ uintptr, _ uintptr, _ uintptr, _ uintptr, out **rawResp) uintptr {
				*out = respObj
				return 0
			}),
		}}
		// GetUri 返回外域 URL：通过 CoTaskMemAlloc + RtlMoveMemory 写入，以便 edge.GetUri 正常 CoTaskMemFree
		ole32 := windows.NewLazySystemDLL("ole32.dll")
		coAlloc := ole32.NewProc("CoTaskMemAlloc")
		rtlMove := windows.NewLazySystemDLL("kernel32.dll").NewProc("RtlMoveMemory")
		u16, _ := windows.UTF16FromString("https://example.invalid/leak.js")
		reqObj := &rawReq{vtbl: &rawReqVtbl{
			iUnknownVtbl: iUnknownVtbl{Release: edge.NewComProc(func(uintptr) uintptr { reqReleased.Add(1); return 0 })},
			GetUri: edge.NewComProc(func(_ uintptr, out *uintptr) uintptr {
				mem, _, _ := coAlloc.Call(uintptr(len(u16) * 2))
				rtlMove.Call(mem, uintptr(unsafe.Pointer(&u16[0])), uintptr(len(u16)*2))
				*out = mem
				return 0
			}),
		}}
		argsObj := &rawArgs{vtbl: &rawArgsVtbl{
			GetRequest: edge.NewComProc(func(_ uintptr, out **rawReq) uintptr {
				*out = reqObj
				return 0
			}),
			PutResponse: edge.NewComProc(func(_, _ uintptr) uintptr { return 0x80004005 }),
		}}
		var failErr error
		h := &wv2Host{origin: "http://127.0.0.1:9999", curToken: "secret"}
		handleWebResourceRequested(
			h,
			(*edge.ICoreWebView2Environment)(unsafe.Pointer(envObj)),
			(*edge.ICoreWebView2WebResourceRequestedEventArgs)(unsafe.Pointer(argsObj)),
			func(err error) { failErr = err },
		)
		runtime.KeepAlive(reqObj)
		runtime.KeepAlive(respObj)
		runtime.KeepAlive(envObj)
		runtime.KeepAlive(argsObj)
		if failErr == nil || reqReleased.Load() != 1 || respReleased.Load() != 1 {
			t.Fatalf("PutResponse 失败时必须释放 req/resp 并中止导出: failErr=%v reqRel=%d respRel=%d", failErr, reqReleased.Load(), respReleased.Load())
		}
	})
}

func TestWebView2InitializationFailureCleanup(t *testing.T) {
	if testing.Short() {
		t.Skip("短测试不启动真实 WebView2")
	}
	requireWebView2(t)
	if os.Getenv(initCleanupChildEnv) == "1" {
		testWebView2InitializationFailures(t)
		return
	}

	// 仅将临时源码副本交给 Go overlay 编译；正式源码和正常发行构建不含故障开关。
	dir := t.TempDir()
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	sourcePath := filepath.Join(cwd, "webview2_windows_amd64.go")
	data, err := os.ReadFile(sourcePath)
	if err != nil {
		t.Fatal(err)
	}
	source := strings.ReplaceAll(string(data), "\r\n", "\n")
	source = replaceInitTestSourceOnce(t, source, "\t\"fmt\"\n", "\t\"fmt\"\n\t\"os\"\n")

	// 注入覆盖：环境同步失败、环境异步失败、控制器异步失败（不可重试与可有限重试）、接口获取失败与安全事件注册失败
	envCall := "\t\t\treturn webviewloader.CreateCoreWebView2EnvironmentWithOptions(\n\t\t\t\tadapter,\n\t\t\t\twebviewloader.WithUserDataFolder(dataDir),\n\t\t\t\twebviewloader.WithAdditionalBrowserArguments(wv2BrowserArgs),\n\t\t\t)"
	source = replaceInitTestSourceOnce(t, source, envCall, `			switch os.Getenv("`+initFailureStageEnv+`") {
			case "env-sync":
				return fmt.Errorf("`+initFailurePrefix+`env-sync: %w", windows.Errno(5))
			case "env-async":
				onEnv(0x8007139F, nil)
				return nil
			}
`+envCall)

	ctrlCall := "\t\t\thr, _, _ := rawEnv.vtbl.CreateCoreWebView2Controller.Call(\n\t\t\t\tuintptr(unsafe.Pointer(rawEnv)),\n\t\t\t\thwnd,\n\t\t\t\tptr,\n\t\t\t)"
	source = replaceInitTestSourceOnce(t, source, ctrlCall, `			switch os.Getenv("`+initFailureStageEnv+`") {
			case "ctrl-async-denied":
				callbackRelease(ptr)
				onCtrl(0x80070005, nil)
				return nil
			case "ctrl-async-retryable":
				callbackRelease(ptr)
				onCtrl(0x80004005, nil)
				return nil
			}
`+ctrlCall)

	for _, point := range []struct{ stage, call string }{
		{"get-core", "\twv2, err := res.ctrl.GetCoreWebView2()"},
		{"qi7", "\twv2_7, err := queryInterface[iCoreWebView2_7](unsafe.Pointer(wv2), &iidICoreWebView2_7)"},
		{"env6", "\tenv6, err := queryInterface[iCoreWebView2Environment6](unsafe.Pointer(res.env), &iidICoreWebView2Environment6)"},
	} {
		lhs := strings.SplitN(strings.TrimSpace(point.call), " := ", 2)[0]
		replacement := "\tvar err error\n\tvar " + strings.SplitN(lhs, ",", 2)[0] + " " + initVarType(point.stage) + "\n\tif os.Getenv(\"" + initFailureStageEnv + "\") == \"" + point.stage + "\" {\n" +
			"\t\terr = fmt.Errorf(\"" + initFailurePrefix + point.stage + "\")\n\t} else {\n\t\t" + strings.Replace(strings.TrimSpace(point.call), " := ", " = ", 1) + "\n\t}"
		if point.stage != "get-core" {
			// get-core 已声明 err，其余复用 err 避免重复声明
			replacement = "\tvar " + strings.SplitN(lhs, ",", 2)[0] + " " + initVarType(point.stage) + "\n\tif os.Getenv(\"" + initFailureStageEnv + "\") == \"" + point.stage + "\" {\n" +
				"\t\terr = fmt.Errorf(\"" + initFailurePrefix + point.stage + "\")\n\t} else {\n\t\t" + strings.Replace(strings.TrimSpace(point.call), " := ", " = ", 1) + "\n\t}"
		}
		source = replaceInitTestSourceOnce(t, source, point.call, replacement)
	}

	addResCall := "\tif tok, err := addWV2Event(raw.vtbl.AddWebResourceRequested, raw, resH, iidWebResourceReq); err != nil {"
	source = replaceInitTestSourceOnce(t, source, addResCall, `	if os.Getenv("`+initFailureStageEnv+`") == "add-resource-req" {
		return classifyWV2InitError("interface_attach", 0x80004005, fmt.Errorf("`+initFailurePrefix+`add-resource-req"))
	}
`+addResCall)

	// 在清理前记录已取得资源与事件令牌快照，销毁窗口后核对 IsWindow==0 与释放轨迹
	source = replaceInitTestSourceOnce(t, source, "\tres.released = true\n", "\tres.released = true\n\tsnapEnv, snapCtrl, snapWV2, snapV7, snapEnv6, snapNav, snapRes := res.env != nil, res.ctrl != nil, res.wv2 != nil, res.wv2_7 != nil, res.env6 != nil, res.tokens.hasNav, res.tokens.hasRes\n")
	cleanupLine := "\tif res.hwnd != 0 {\n\t\tprocDestroyWindow.Call(res.hwnd)\n\t\tres.hwnd = 0\n\t}"
	source = replaceInitTestSourceOnce(t, source, cleanupLine, `	traceHWND := res.hwnd
	if res.hwnd != 0 {
		procDestroyWindow.Call(res.hwnd)
		res.hwnd = 0
	}
	if path := os.Getenv("`+initWindowTraceEnv+`"); path != "" && traceHWND != 0 {
		alive, _, _ := user32DLL.NewProc("IsWindow").Call(traceHWND)
		_ = os.WriteFile(path, []byte(fmt.Sprintf("%d/%t/%t/%t/%t/%t/%t/%t", alive, snapEnv, snapCtrl, snapWV2, snapV7, snapEnv6, snapNav, snapRes)), 0600)
	}`)

	copyPath := filepath.Join(dir, "webview2_windows_amd64.go")
	if err := os.WriteFile(copyPath, []byte(source), 0600); err != nil {
		t.Fatal(err)
	}
	overlay, err := json.Marshal(struct {
		Replace map[string]string
	}{map[string]string{sourcePath: copyPath}})
	if err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(overlayPath, overlay, 0600); err != nil {
		t.Fatal(err)
	}

	goPath, err := exec.LookPath("go")
	if err != nil {
		t.Fatal("初始化故障回归需要本机已有 Go 工具链：", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, goPath, "test", "-p", "1", "-overlay", overlayPath,
		"-run", "^TestWebView2InitializationFailureCleanup$", "-count=1", "-timeout=150s", "-v", ".")
	cmd.Dir = cwd
	cmd.WaitDelay = 3 * time.Second
	cmd.Env = append(os.Environ(), initCleanupChildEnv+"=1", "GOTOOLCHAIN=local", "GOPROXY=off",
		"GOSUMDB=off", "GOWORK=off", "GOFLAGS=-mod=readonly", "GOTELEMETRY=off", "GIT_OPTIONAL_LOCKS=0")
	output, err := cmd.CombinedOutput()
	t.Logf("初始化失败子测试：\n%s", output)
	if err != nil {
		t.Fatalf("初始化失败回归未通过：%v；超时状态：%v", err, ctx.Err())
	}
}

func initVarType(stage string) string {
	switch stage {
	case "get-core":
		return "*edge.ICoreWebView2"
	case "qi7":
		return "*iCoreWebView2_7"
	case "env6":
		return "*iCoreWebView2Environment6"
	default:
		return "any"
	}
}

func replaceInitTestSourceOnce(t *testing.T, source, old, replacement string) string {
	t.Helper()
	if strings.Count(source, old) != 1 {
		t.Fatalf("初始化源码结构已变化，请更新测试注入位置：%q (count=%d)", old, strings.Count(source, old))
	}
	return strings.Replace(source, old, replacement, 1)
}

func testWebView2InitializationFailures(t *testing.T) {
	t.Helper()
	for _, tc := range []struct {
		stage       string
		wantContain string
		trace       string // alive/env/ctrl/wv2/wv2_7/env6/hasNav/hasRes
		maxElapsed  time.Duration
		wantRetries bool
	}{
		{"env-sync", "win32=5 不重试", "0/false/false/false/false/false/false/false", 10 * time.Second, false},
		{"env-async", "HRESULT=0x8007139F 不重试", "0/false/false/false/false/false/false/false", 10 * time.Second, false},
		{"ctrl-async-denied", "HRESULT=0x80070005 不重试", "0/true/false/false/false/false/false/false", 10 * time.Second, false},
		{"ctrl-async-retryable", "HRESULT=0x80004005 可有限重试", "0/true/false/false/false/false/false/false", 25 * time.Second, true},
		{"get-core", initFailurePrefix + "get-core", "0/true/true/false/false/false/false/false", 15 * time.Second, false},
		{"add-resource-req", initFailurePrefix + "add-resource-req", "0/true/true/true/false/false/true/false", 15 * time.Second, false},
		{"qi7", initFailurePrefix + "qi7", "0/true/true/true/false/false/true/true", 15 * time.Second, false},
		{"env6", initFailurePrefix + "env6", "0/true/true/true/true/false/true/true", 15 * time.Second, false},
	} {
		t.Run(tc.stage, func(t *testing.T) {
			dir := t.TempDir()
			trace := filepath.Join(dir, "window-state.txt")
			t.Setenv(initFailureStageEnv, tc.stage)
			t.Setenv(initWindowTraceEnv, trace)
			md := filepath.Join(dir, "sample.md")
			stagedOut := filepath.Join(dir, "staged-out.pdf")
			existingPDF := filepath.Join(dir, "existing-finished.pdf")
			if err := os.WriteFile(md, []byte("# 初始化失败回收测试\n\n中文正文。\n"), 0600); err != nil {
				t.Fatal(err)
			}
			// 模拟归档目录已存在的旧 PDF：初始化失败时绝不得被覆盖或删除
			if err := os.WriteFile(existingPDF, []byte("%PDF-1.7\nOLD-KEEP\n%%EOF\n"), 0600); err != nil {
				t.Fatal(err)
			}
			oldStat, err := os.Stat(existingPDF)
			if err != nil {
				t.Fatal(err)
			}

			start := time.Now()
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			var logs []string
			_, err = PrintMarkdown(ctx, md, dir, stagedOut, MarkdownOptions{}, func(s string) {
				logs = append(logs, s)
				t.Log(s)
			})
			elapsed := time.Since(start)
			t.Logf("stage=%s 响应耗时=%s", tc.stage, elapsed)
			if err == nil || !strings.Contains(err.Error(), tc.wantContain) {
				t.Fatalf("未返回预期分类错误: got=%v wantContain=%q", err, tc.wantContain)
			}
			if elapsed > tc.maxElapsed {
				t.Fatalf("初始化失败退出过慢（疑似退回 30 秒空等）: elapsed=%s limit=%s", elapsed, tc.maxElapsed)
			}
			joined := strings.Join(logs, "\n")
			hasRetryLog := strings.Contains(joined, "等待后重试")
			if hasRetryLog != tc.wantRetries {
				t.Fatalf("重试行为不符: gotRetryLog=%v wantRetries=%v\nlogs:\n%s", hasRetryLog, tc.wantRetries, joined)
			}
			data, err := os.ReadFile(trace)
			if err != nil || string(data) != tc.trace {
				t.Fatalf("未同步销毁窗口或已取得资源轨迹不符：got=%q want=%q err=%v", data, tc.trace, err)
			}
			if !strings.Contains(joined, "所属进程已全部退出（0残留）") {
				t.Fatal("未确认所属进程清零")
			}
			if _, err := os.Stat(stagedOut); !os.IsNotExist(err) {
				t.Fatalf("初始化失败后不应产生暂存 PDF：%v", err)
			}
			// 核对旧成品 PDF 原样保留
			kept, err := os.ReadFile(existingPDF)
			keptStat, statErr := os.Stat(existingPDF)
			if err != nil || statErr != nil || string(kept) != "%PDF-1.7\nOLD-KEEP\n%%EOF\n" || !keptStat.ModTime().Equal(oldStat.ModTime()) {
				t.Fatalf("旧 PDF 遭到意外修改: content=%q err=%v statErr=%v", kept, err, statErr)
			}
		})
	}

	// 故障注入全部完成后，在同一父进程内立刻执行真实正常导出，验证主进程未受污染且可正常恢复。
	t.Run("故障注入后同父进程恢复真实正常导出", func(t *testing.T) {
		t.Setenv(initFailureStageEnv, "")
		t.Setenv(initWindowTraceEnv, "")
		dir := t.TempDir()
		md, out := filepath.Join(dir, "recover.md"), filepath.Join(dir, "recover.pdf")
		if err := os.WriteFile(md, []byte("# 恢复验证\n\n公式 $a^2+b^2=c^2$，RECOVERYOK。\n"), 0600); err != nil {
			t.Fatal(err)
		}
		report, err := PrintMarkdown(context.Background(), md, dir, out, MarkdownOptions{}, func(s string) { t.Log(s) })
		if err != nil {
			t.Fatalf("故障后真实正常导出失败: %v", err)
		}
		if report.Engine != EngineWebView2 || !report.FormulaErrorsKnown || report.FormulaErrors != 0 {
			t.Fatalf("恢复导出报告异常: %+v", report)
		}
		if st, err := os.Stat(out); err != nil || st.Size() < 100 {
			t.Fatalf("恢复导出未生成有效 PDF: st=%v err=%v", st, err)
		}
	})
}

func TestWV2InitErrorFailureRecordMapping(t *testing.T) {
	nonRetryable := &wv2InitError{
		Stage:     "com_init",
		Source:    "hresult",
		Code:      0x80010106,
		Retryable: false,
		Cause:     errors.New("RPC_E_CHANGED_MODE"),
	}
	rec := BuildFailureRecordWithCancel(EngineWebView2, "task-init-nr", nonRetryable, ExportReport{Engine: EngineWebView2}, CancelReasonNone, false, 1, 0, false, false)
	if rec.Stage != "com_init" || rec.ProcessKind != "browser" || rec.ErrorSource != "WebView2.Init" || rec.ErrorCode != "hresult=0x80010106" {
		t.Fatalf("不可重试初始化失败字段未映射: %+v", rec)
	}

	retryable := &browserStartupError{&wv2InitError{
		Stage:     "env_async",
		Source:    "win32",
		Code:      170,
		Retryable: true,
		Cause:     windows.ERROR_BUSY,
	}}
	recRetry := BuildFailureRecordWithCancel(EngineWebView2, "task-init-r", retryable, ExportReport{Engine: EngineWebView2}, CancelReasonNone, false, 3, 0, false, false)
	if recRetry.Stage != "startup" || recRetry.ProcessKind != "browser" || recRetry.ErrorSource != "BrowserStartup" || recRetry.ErrorCode != "startup_failed" {
		t.Fatalf("可重试启动故障应保留 BrowserStartup 契约: %+v", recRetry)
	}
}
