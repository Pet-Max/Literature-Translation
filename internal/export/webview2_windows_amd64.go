//go:build windows && amd64

package export

import (
	"context"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"github.com/wailsapp/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
)

// Win32 window & message constants
var (
	user32DLL            = windows.NewLazySystemDLL("user32.dll")
	procRegisterClassExW = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW  = user32DLL.NewProc("CreateWindowExW")
	procDestroyWindow    = user32DLL.NewProc("DestroyWindow")
	procGetMessageW      = user32DLL.NewProc("GetMessageW")
	procTranslateMessage = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW = user32DLL.NewProc("DispatchMessageW")
	procDefWindowProcW   = user32DLL.NewProc("DefWindowProcW")
	procPostMessageW     = user32DLL.NewProc("PostMessageW")
	procPostQuitMessage  = user32DLL.NewProc("PostQuitMessage")
	procSetTimer         = user32DLL.NewProc("SetTimer")
	procKillTimer        = user32DLL.NewProc("KillTimer")
)

const (
	wmDestroy           = 0x0002
	wmTimer             = 0x0113
	wmApp               = 0x8000
	wmRunTask           = wmApp + 101
	wmInitDone          = wmApp + 102
	initTimerID         = 1
	initTimerIntervalMS = 100
	wsOverlappedWindow  = 0x00CF0000

	wv2BrowserArgs = "--disable-background-networking --disable-component-update --no-first-run --disable-sync"
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type pointW struct{ x, y int32 }
type msgW struct {
	hwnd     uintptr
	message  uint32
	wParam   uintptr
	lParam   uintptr
	time     uint32
	pt       pointW
	lPrivate uint32
}

// --- COM Interfaces & Handlers for WebView2 ---
// Windows x64 ABI：BOOL按值传递，float64参数使用对应的64位位模式。

type iUnknownVtbl struct {
	QueryInterface edge.ComProc
	AddRef         edge.ComProc
	Release        edge.ComProc
}

type rawICoreWebView2EnvironmentVtbl struct {
	iUnknownVtbl
	CreateCoreWebView2Controller     edge.ComProc
	CreateWebResourceResponse        edge.ComProc
	GetBrowserVersionString          edge.ComProc
	AddNewBrowserVersionAvailable    edge.ComProc
	RemoveNewBrowserVersionAvailable edge.ComProc
}
type rawICoreWebView2Environment struct {
	vtbl *rawICoreWebView2EnvironmentVtbl
}

type iCoreWebView2_7Vtbl struct {
	rawICoreWebView2Vtbl
	// ICoreWebView2_2 (7)
	AddWebResourceResponseReceived    edge.ComProc
	RemoveWebResourceResponseReceived edge.ComProc
	NavigateWithWebResourceRequest    edge.ComProc
	AddDOMContentLoaded               edge.ComProc
	RemoveDOMContentLoaded            edge.ComProc
	GetCookieManager                  edge.ComProc
	GetEnvironment                    edge.ComProc
	// ICoreWebView2_3 (5)
	TrySuspend                          edge.ComProc
	Resume                              edge.ComProc
	GetIsSuspended                      edge.ComProc
	SetVirtualHostNameToFolderMapping   edge.ComProc
	ClearVirtualHostNameToFolderMapping edge.ComProc
	// ICoreWebView2_4 (4)
	AddFrameCreated        edge.ComProc
	RemoveFrameCreated     edge.ComProc
	AddDownloadStarting    edge.ComProc
	RemoveDownloadStarting edge.ComProc
	// ICoreWebView2_5 (2)
	AddClientCertificateRequested    edge.ComProc
	RemoveClientCertificateRequested edge.ComProc
	// ICoreWebView2_6 (1)
	OpenTaskManagerWindow edge.ComProc
	// ICoreWebView2_7 (1)
	PrintToPdf edge.ComProc
}
type iCoreWebView2_7 struct {
	vtbl *iCoreWebView2_7Vtbl
}

type iCoreWebView2Environment6Vtbl struct {
	rawICoreWebView2EnvironmentVtbl
	// ICoreWebView2Environment2 (1)
	CreateWebResourceRequest edge.ComProc
	// ICoreWebView2Environment3 (2)
	CreateCoreWebView2CompositionController edge.ComProc
	CreateCoreWebView2PointerInfo           edge.ComProc
	// ICoreWebView2Environment4 (1)
	GetAutomationProviderForWindow edge.ComProc
	// ICoreWebView2Environment5 (2)
	AddBrowserProcessExited    edge.ComProc
	RemoveBrowserProcessExited edge.ComProc
	// ICoreWebView2Environment6 (1)
	CreatePrintSettings edge.ComProc
}
type iCoreWebView2Environment6 struct {
	vtbl *iCoreWebView2Environment6Vtbl
}

type iCoreWebView2PrintSettingsVtbl struct {
	iUnknownVtbl
	GetOrientation                edge.ComProc
	PutOrientation                edge.ComProc
	GetScaleFactor                edge.ComProc
	PutScaleFactor                edge.ComProc
	GetPageWidth                  edge.ComProc
	PutPageWidth                  edge.ComProc
	GetPageHeight                 edge.ComProc
	PutPageHeight                 edge.ComProc
	GetMarginTop                  edge.ComProc
	PutMarginTop                  edge.ComProc
	GetMarginBottom               edge.ComProc
	PutMarginBottom               edge.ComProc
	GetMarginLeft                 edge.ComProc
	PutMarginLeft                 edge.ComProc
	GetMarginRight                edge.ComProc
	PutMarginRight                edge.ComProc
	GetShouldPrintBackgrounds     edge.ComProc
	PutShouldPrintBackgrounds     edge.ComProc
	GetShouldPrintSelectionOnly   edge.ComProc
	PutShouldPrintSelectionOnly   edge.ComProc
	GetShouldPrintHeaderAndFooter edge.ComProc
	PutShouldPrintHeaderAndFooter edge.ComProc
	GetHeaderTitle                edge.ComProc
	PutHeaderTitle                edge.ComProc
	GetFooterUri                  edge.ComProc
	PutFooterUri                  edge.ComProc
}
type iCoreWebView2PrintSettings struct {
	vtbl *iCoreWebView2PrintSettingsVtbl
}

// Generic COM handlers
type printToPdfCompletedHandlerVtbl struct {
	iUnknownVtbl
	Invoke edge.ComProc
}
type printToPdfCompletedHandler struct {
	vtbl *printToPdfCompletedHandlerVtbl
	fn   func(errCode uintptr, isSuccessful bool)
}

var printToPdfVtbl = printToPdfCompletedHandlerVtbl{
	iUnknownVtbl: iUnknownVtbl{
		QueryInterface: edge.NewComProc(callbackQueryInterface),
		AddRef:         edge.NewComProc(callbackAddRef),
		Release:        edge.NewComProc(callbackRelease),
	},
	Invoke: edge.NewComProc(func(this *printToPdfCompletedHandler, errorCode uintptr, isSuccessful uint32) uintptr {
		if this != nil && this.fn != nil {
			defer runtime.KeepAlive(this)
			this.fn(errorCode, isSuccessful != 0)
		}
		return 0
	}),
}

type execScriptCompletedHandlerVtbl struct {
	iUnknownVtbl
	Invoke edge.ComProc
}
type execScriptCompletedHandler struct {
	vtbl *execScriptCompletedHandlerVtbl
	fn   func(errCode uintptr, resultJSON string)
}

var execScriptVtbl = execScriptCompletedHandlerVtbl{
	iUnknownVtbl: iUnknownVtbl{
		QueryInterface: edge.NewComProc(callbackQueryInterface),
		AddRef:         edge.NewComProc(callbackAddRef),
		Release:        edge.NewComProc(callbackRelease),
	},
	Invoke: edge.NewComProc(func(this *execScriptCompletedHandler, errorCode uintptr, resultPtr *uint16) uintptr {
		if this != nil && this.fn != nil {
			defer runtime.KeepAlive(this)
			s := ""
			if resultPtr != nil {
				s = windows.UTF16PtrToString(resultPtr)
			}
			this.fn(errorCode, s)
		}
		return 0
	}),
}

type ctrlCompletedHandlerVtbl struct {
	iUnknownVtbl
	Invoke edge.ComProc
}
type ctrlCompletedHandler struct {
	vtbl *ctrlCompletedHandlerVtbl
	fn   func(errCode uintptr, ctrl *edge.ICoreWebView2Controller)
}

var ctrlCompletedVtbl = ctrlCompletedHandlerVtbl{
	iUnknownVtbl: iUnknownVtbl{
		QueryInterface: edge.NewComProc(callbackQueryInterface),
		AddRef:         edge.NewComProc(callbackAddRef),
		Release:        edge.NewComProc(callbackRelease),
	},
	Invoke: edge.NewComProc(func(this *ctrlCompletedHandler, errorCode uintptr, ctrl *edge.ICoreWebView2Controller) uintptr {
		if this != nil && this.fn != nil {
			defer runtime.KeepAlive(this)
			this.fn(errorCode, ctrl)
		}
		return 0
	}),
}

type navCompletedHandlerVtbl struct {
	iUnknownVtbl
	Invoke edge.ComProc
}
type navCompletedHandler struct {
	vtbl *navCompletedHandlerVtbl
	fn   func(sender *edge.ICoreWebView2, args *edge.ICoreWebView2NavigationCompletedEventArgs)
}

var navCompletedVtbl = navCompletedHandlerVtbl{
	iUnknownVtbl: iUnknownVtbl{
		QueryInterface: edge.NewComProc(callbackQueryInterface),
		AddRef:         edge.NewComProc(callbackAddRef),
		Release:        edge.NewComProc(callbackRelease),
	},
	Invoke: edge.NewComProc(func(this *navCompletedHandler, sender *edge.ICoreWebView2, args *edge.ICoreWebView2NavigationCompletedEventArgs) uintptr {
		if this != nil && this.fn != nil {
			defer runtime.KeepAlive(this)
			this.fn(sender, args)
		}
		return 0
	}),
}

type webResourceReqHandlerVtbl struct {
	iUnknownVtbl
	Invoke edge.ComProc
}
type webResourceReqHandler struct {
	vtbl *webResourceReqHandlerVtbl
	fn   func(sender *edge.ICoreWebView2, args *edge.ICoreWebView2WebResourceRequestedEventArgs)
}

var webResourceReqVtbl = webResourceReqHandlerVtbl{
	iUnknownVtbl: iUnknownVtbl{
		QueryInterface: edge.NewComProc(callbackQueryInterface),
		AddRef:         edge.NewComProc(callbackAddRef),
		Release:        edge.NewComProc(callbackRelease),
	},
	Invoke: edge.NewComProc(func(this *webResourceReqHandler, sender *edge.ICoreWebView2, args *edge.ICoreWebView2WebResourceRequestedEventArgs) uintptr {
		if this != nil && this.fn != nil {
			defer runtime.KeepAlive(this)
			this.fn(sender, args)
		}
		return 0
	}),
}

type processFailedHandlerVtbl struct {
	iUnknownVtbl
	Invoke edge.ComProc
}
type processFailedHandler struct {
	vtbl *processFailedHandlerVtbl
	fn   func(sender *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs)
}

var processFailedVtbl = processFailedHandlerVtbl{
	iUnknownVtbl: iUnknownVtbl{
		QueryInterface: edge.NewComProc(callbackQueryInterface),
		AddRef:         edge.NewComProc(callbackAddRef),
		Release:        edge.NewComProc(callbackRelease),
	},
	Invoke: edge.NewComProc(func(this *processFailedHandler, sender *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs) uintptr {
		if this != nil && this.fn != nil {
			defer runtime.KeepAlive(this)
			this.fn(sender, args)
		}
		return 0
	}),
}

// ICoreWebView2 原始 COM 虚表布局（按 WebView2 ABI 槽位定义）
type rawICoreWebView2 struct {
	vtbl *rawICoreWebView2Vtbl
}
type rawICoreWebView2Vtbl struct {
	iUnknownVtbl
	GetSettings                            edge.ComProc
	GetSource                              edge.ComProc
	Navigate                               edge.ComProc
	NavigateToString                       edge.ComProc
	AddNavigationStarting                  edge.ComProc
	RemoveNavigationStarting               edge.ComProc
	AddContentLoading                      edge.ComProc
	RemoveContentLoading                   edge.ComProc
	AddSourceChanged                       edge.ComProc
	RemoveSourceChanged                    edge.ComProc
	AddHistoryChanged                      edge.ComProc
	RemoveHistoryChanged                   edge.ComProc
	AddNavigationCompleted                 edge.ComProc
	RemoveNavigationCompleted              edge.ComProc
	AddFrameNavigationStarting             edge.ComProc
	RemoveFrameNavigationStarting          edge.ComProc
	AddFrameNavigationCompleted            edge.ComProc
	RemoveFrameNavigationCompleted         edge.ComProc
	AddScriptDialogOpening                 edge.ComProc
	RemoveScriptDialogOpening              edge.ComProc
	AddPermissionRequested                 edge.ComProc
	RemovePermissionRequested              edge.ComProc
	AddProcessFailed                       edge.ComProc
	RemoveProcessFailed                    edge.ComProc
	AddScriptToExecuteOnDocumentCreated    edge.ComProc
	RemoveScriptToExecuteOnDocumentCreated edge.ComProc
	ExecuteScript                          edge.ComProc
	CapturePreview                         edge.ComProc
	Reload                                 edge.ComProc
	PostWebMessageAsJSON                   edge.ComProc
	PostWebMessageAsString                 edge.ComProc
	AddWebMessageReceived                  edge.ComProc
	RemoveWebMessageReceived               edge.ComProc
	CallDevToolsProtocolMethod             edge.ComProc
	GetBrowserProcessID                    edge.ComProc
	GetCanGoBack                           edge.ComProc
	GetCanGoForward                        edge.ComProc
	GoBack                                 edge.ComProc
	GoForward                              edge.ComProc
	GetDevToolsProtocolEventReceiver       edge.ComProc
	Stop                                   edge.ComProc
	AddNewWindowRequested                  edge.ComProc
	RemoveNewWindowRequested               edge.ComProc
	AddDocumentTitleChanged                edge.ComProc
	RemoveDocumentTitleChanged             edge.ComProc
	GetDocumentTitle                       edge.ComProc
	AddHostObjectToScript                  edge.ComProc
	RemoveHostObjectFromScript             edge.ComProc
	OpenDevToolsWindow                     edge.ComProc
	AddContainsFullScreenElementChanged    edge.ComProc
	RemoveContainsFullScreenElementChanged edge.ComProc
	GetContainsFullScreenElement           edge.ComProc
	AddWebResourceRequested                edge.ComProc
	RemoveWebResourceRequested             edge.ComProc
	AddWebResourceRequestedFilter          edge.ComProc
	RemoveWebResourceRequestedFilter       edge.ComProc
	AddWindowCloseRequested                edge.ComProc
	RemoveWindowCloseRequested             edge.ComProc
}

type rawICoreWebView2Controller struct {
	vtbl *rawICoreWebView2ControllerVtbl
}
type rawICoreWebView2ControllerVtbl struct {
	iUnknownVtbl
	GetIsVisible                      edge.ComProc
	PutIsVisible                      edge.ComProc
	GetBounds                         edge.ComProc
	PutBounds                         edge.ComProc
	GetZoomFactor                     edge.ComProc
	PutZoomFactor                     edge.ComProc
	AddZoomFactorChanged              edge.ComProc
	RemoveZoomFactorChanged           edge.ComProc
	SetBoundsAndZoomFactor            edge.ComProc
	MoveFocus                         edge.ComProc
	AddMoveFocusRequested             edge.ComProc
	RemoveMoveFocusRequested          edge.ComProc
	AddGotFocus                       edge.ComProc
	RemoveGotFocus                    edge.ComProc
	AddLostFocus                      edge.ComProc
	RemoveLostFocus                   edge.ComProc
	AddAcceleratorKeyPressed          edge.ComProc
	RemoveAcceleratorKeyPressed       edge.ComProc
	GetParentWindow                   edge.ComProc
	PutParentWindow                   edge.ComProc
	NotifyParentWindowPositionChanged edge.ComProc
	Close                             edge.ComProc
	GetCoreWebView2                   edge.ComProc
}

func queryInterface[T any](unk unsafe.Pointer, guid *windows.GUID) (*T, error) {
	type unkObj struct {
		vtbl *iUnknownVtbl
	}
	var out *T
	hr, _, _ := (*unkObj)(unk).vtbl.QueryInterface.Call(
		uintptr(unk),
		uintptr(unsafe.Pointer(guid)),
		uintptr(unsafe.Pointer(&out)),
	)
	if windows.Handle(hr) != windows.S_OK {
		return nil, fmt.Errorf("QueryInterface failed (HRESULT=0x%08X): %w", uint32(hr), windows.Errno(hr))
	}
	if out == nil {
		return nil, errors.New("QueryInterface 返回空指针")
	}
	return out, nil
}

var (
	iidICoreWebView2_7           = windows.GUID{Data1: 0x79c24d83, Data2: 0x09a3, Data3: 0x45ae, Data4: [8]byte{0x94, 0x18, 0x48, 0x7f, 0x32, 0xa5, 0x87, 0x40}}
	iidICoreWebView2Environment6 = windows.GUID{Data1: 0xe59ee362, Data2: 0xacbd, Data3: 0x4857, Data4: [8]byte{0x9a, 0x8e, 0xd3, 0x64, 0x4d, 0x94, 0x59, 0xa9}}
	iidCtrlCompleted             = windows.GUID{Data1: 0x6c4819f3, Data2: 0xc9b7, Data3: 0x4260, Data4: [8]byte{0x81, 0x27, 0xc9, 0xf5, 0xbd, 0xe7, 0xf6, 0x8c}}
	iidNavCompleted              = windows.GUID{Data1: 0xd33a35bf, Data2: 0x1c49, Data3: 0x4f98, Data4: [8]byte{0x93, 0xab, 0x00, 0x6e, 0x05, 0x33, 0xfe, 0x1c}}
	iidWebResourceReq            = windows.GUID{Data1: 0xab00b74c, Data2: 0x15f1, Data3: 0x4646, Data4: [8]byte{0x80, 0xe8, 0xe7, 0x63, 0x41, 0xd2, 0x5d, 0x71}}
	iidProcessFailed             = windows.GUID{Data1: 0x79e0aea4, Data2: 0x990b, Data3: 0x42d9, Data4: [8]byte{0xaa, 0x1d, 0x0f, 0xcc, 0x2e, 0x5b, 0xc7, 0xf1}}
)

// --- 结构化初始化错误与分类 ---

type wv2InitError struct {
	Stage     string // com_init | window_create | env_sync | env_async | controller_sync | controller_async | interface_attach | msg_loop
	Source    string // win32 | hresult | go
	Code      uint32
	Retryable bool
	Cause     error
}

func (e *wv2InitError) Error() string {
	retryLabel := "不重试"
	if e.Retryable {
		retryLabel = "可有限重试"
	}
	var codePart string
	switch e.Source {
	case "hresult":
		codePart = fmt.Sprintf("HRESULT=0x%08X", e.Code)
	case "win32":
		codePart = fmt.Sprintf("win32=%d", e.Code)
	default:
		codePart = "source=go"
	}
	if e.Cause != nil {
		return fmt.Sprintf("WebView2 初始化失败 [stage=%s %s %s]: %v", e.Stage, codePart, retryLabel, e.Cause)
	}
	return fmt.Sprintf("WebView2 初始化失败 [stage=%s %s %s]", e.Stage, codePart, retryLabel)
}

func (e *wv2InitError) Unwrap() error { return e.Cause }

// classifyWV2InitError 统一归类初始化错误：
// - 取消与超时直接透传，不包装为可重试启动故障；
// - 同时识别裸 Win32 错误码与 0x8007xxxx HRESULT；
// - 确定性错误（缺少 Runtime、权限不足、内存不足、目录状态冲突、COM 套间冲突及接口装配失败）标记为不重试。
func classifyWV2InitError(stage string, hr uintptr, cause error) error {
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	source, code := extractWV2ErrorCode(hr, cause)
	retryable := isWV2InitRetryable(stage, source, code)
	initErr := &wv2InitError{
		Stage:     stage,
		Source:    source,
		Code:      code,
		Retryable: retryable,
		Cause:     cause,
	}
	if retryable {
		return &browserStartupError{initErr}
	}
	return initErr
}

func extractWV2ErrorCode(hr uintptr, cause error) (string, uint32) {
	if hr != 0 {
		return "hresult", uint32(hr)
	}
	var winErr windows.Errno
	if errors.As(cause, &winErr) {
		code := uint32(winErr)
		if code >= 0x80000000 {
			return "hresult", code
		}
		return "win32", code
	}
	var sysErr syscall.Errno
	if errors.As(cause, &sysErr) {
		code := uint32(sysErr)
		if code >= 0x80000000 {
			return "hresult", code
		}
		return "win32", code
	}
	return "go", 0
}

func isWV2InitRetryable(stage, source string, code uint32) bool {
	switch stage {
	case "com_init", "window_create", "interface_attach":
		return false
	}
	var win32Code uint32
	switch source {
	case "win32":
		win32Code = code
	case "hresult":
		if (code & 0xFFFF0000) == 0x80070000 {
			win32Code = code & 0xFFFF
		}
		switch code {
		case 0x80004002, // E_NOINTERFACE
			0x80004003, // E_POINTER
			0x80010106, // RPC_E_CHANGED_MODE
			0x800401F0: // CO_E_NOTINITIALIZED
			return false
		}
	}
	switch win32Code {
	case 2, // ERROR_FILE_NOT_FOUND
		3,    // ERROR_PATH_NOT_FOUND
		5,    // ERROR_ACCESS_DENIED
		6,    // ERROR_INVALID_HANDLE
		8,    // ERROR_NOT_ENOUGH_MEMORY
		14,   // ERROR_OUTOFMEMORY / E_OUTOFMEMORY
		50,   // ERROR_NOT_SUPPORTED
		87,   // ERROR_INVALID_PARAMETER
		5023: // ERROR_INVALID_STATE (0x8007139F，如用户数据目录选项冲突)
		return false
	}
	return true
}

// ensureSTA 显式确保当前锁定线程处于 COM STA 套间模式；
// RPC_E_CHANGED_MODE 表明线程处于不兼容套间模式，拒绝继续初始化且不调用 CoUninitialize。
func ensureSTA() (bool, error) {
	return ensureSTAWith(func() error {
		return windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED)
	})
}

func ensureSTAWith(coInit func() error) (bool, error) {
	coErr := coInit()
	if coErr == nil {
		return true, nil
	}
	var errno syscall.Errno
	if errors.As(coErr, &errno) {
		code := uint32(errno)
		if code == 1 { // S_FALSE: 线程已按 STA 初始化，本次成功调用仍需配对 CoUninitialize
			return true, nil
		}
		if code == uint32(windows.RPC_E_CHANGED_MODE) {
			return false, classifyWV2InitError("com_init", uintptr(code), fmt.Errorf("当前线程 COM 套间模式非 STA（RPC_E_CHANGED_MODE）"))
		}
		return false, classifyWV2InitError("com_init", uintptr(code), coErr)
	}
	return false, classifyWV2InitError("com_init", 0, coErr)
}

// --- STA task queue ---

type staQueue struct {
	hwnd uintptr
	mu   sync.Mutex
	q    []func()
}

func (s *staQueue) post(fn func()) {
	s.mu.Lock()
	s.q = append(s.q, fn)
	s.mu.Unlock()
	procPostMessageW.Call(s.hwnd, wmRunTask, 0, 0)
}

func (s *staQueue) drain() {
	for {
		s.mu.Lock()
		if len(s.q) == 0 {
			s.mu.Unlock()
			return
		}
		fn := s.q[0]
		s.q = s.q[1:]
		s.mu.Unlock()
		fn()
	}
}

// --- 资源所有权与对称释放 ---

type wv2EventTokens struct {
	hasNav   bool
	nav      int64
	hasRes   bool
	res      int64
	hasCrash bool
	crash    int64
}

type wv2OwnedResources struct {
	hwnd     uintptr
	env      *edge.ICoreWebView2Environment
	ctrl     *edge.ICoreWebView2Controller
	wv2      *edge.ICoreWebView2
	wv2_7    *iCoreWebView2_7
	env6     *iCoreWebView2Environment6
	tokens   wv2EventTokens
	released bool
}

// releaseWV2Resources 按逆序同步移除已注册事件、释放已取得接口、关闭并释放控制器、释放环境并销毁窗口。
// 必须在创建资源的 STA 线程调用，且具备幂等防重复释放保护。
// 注：事件处理器在 Add* 返回后已释放 Go 侧初始引用，Remove* 与 ctrl.Close() 由原生侧释放剩余引用，不得额外 callbackRelease。
func releaseWV2Resources(res *wv2OwnedResources) {
	if res == nil || res.released {
		return
	}
	res.released = true
	if res.wv2 != nil {
		raw := (*rawICoreWebView2)(unsafe.Pointer(res.wv2))
		if res.tokens.hasNav && raw.vtbl != nil && raw.vtbl.RemoveNavigationCompleted != 0 {
			raw.vtbl.RemoveNavigationCompleted.Call(uintptr(unsafe.Pointer(raw)), uintptr(res.tokens.nav))
			res.tokens.hasNav = false
		}
		if res.tokens.hasRes && raw.vtbl != nil && raw.vtbl.RemoveWebResourceRequested != 0 {
			raw.vtbl.RemoveWebResourceRequested.Call(uintptr(unsafe.Pointer(raw)), uintptr(res.tokens.res))
			res.tokens.hasRes = false
		}
		if res.tokens.hasCrash && raw.vtbl != nil && raw.vtbl.RemoveProcessFailed != 0 {
			raw.vtbl.RemoveProcessFailed.Call(uintptr(unsafe.Pointer(raw)), uintptr(res.tokens.crash))
			res.tokens.hasCrash = false
		}
	}
	if res.wv2_7 != nil {
		res.wv2_7.vtbl.Release.Call(uintptr(unsafe.Pointer(res.wv2_7)))
		res.wv2_7 = nil
	}
	if res.env6 != nil {
		res.env6.vtbl.Release.Call(uintptr(unsafe.Pointer(res.env6)))
		res.env6 = nil
	}
	if res.ctrl != nil {
		raw := (*rawICoreWebView2Controller)(unsafe.Pointer(res.ctrl))
		if raw.vtbl != nil && raw.vtbl.Close != 0 {
			raw.vtbl.Close.Call(uintptr(unsafe.Pointer(raw)))
		}
		if raw.vtbl != nil && raw.vtbl.Release != 0 {
			raw.vtbl.Release.Call(uintptr(unsafe.Pointer(raw)))
		}
		res.ctrl = nil
	}
	if res.wv2 != nil {
		res.wv2.Release()
		res.wv2 = nil
	}
	if res.env != nil {
		raw := (*rawICoreWebView2Environment)(unsafe.Pointer(res.env))
		if raw.vtbl != nil && raw.vtbl.Release != 0 {
			raw.vtbl.Release.Call(uintptr(unsafe.Pointer(raw)))
		}
		res.env = nil
	}
	if res.hwnd != 0 {
		procDestroyWindow.Call(res.hwnd)
		res.hwnd = 0
	}
}

// closeControllerOnly 仅关闭迟到到达的控制器而不调用 AddRef/Release：
// COM 回调入参的所有权归调用方（WebView2 运行时），回调返回后由原生侧负责释放引用。
func closeControllerOnly(ctrl *edge.ICoreWebView2Controller) {
	if ctrl == nil {
		return
	}
	raw := (*rawICoreWebView2Controller)(unsafe.Pointer(ctrl))
	if raw.vtbl != nil && raw.vtbl.Close != 0 {
		raw.vtbl.Close.Call(uintptr(unsafe.Pointer(raw)))
	}
}

type wv2Host struct {
	res    wv2OwnedResources
	rawWV2 *rawICoreWebView2
	wv2_7  *iCoreWebView2_7
	env6   *iCoreWebView2Environment6
	sta    *staQueue
	navMu  sync.Mutex
	navCh  chan error
	// curToken 与 origin 在宿主构造后保持只读，供请求拦截器校验同源访问。
	curToken  string
	origin    string
	browserID uint32
	// closing 的读写均限定在同一 STA 消息循环线程（事件回调与 closeSTA），不可在普通 goroutine 中无锁访问。
	closing bool

	// 故障诊断。ProcessFailed 回调只把事实记在这里，不在回调里写日志（回调跑在 STA 消息循环里，
	// 也不能阻塞）；任务结束后由 printWebView2 统一整理成日志和错误。
	diagMu    sync.Mutex
	stage     string              // renderHTML 推进的当前阶段；进程退出发生在哪一步，诊断里就写哪一步
	gpuExits  int                 // GPU 进程退出次数。它不承载页面，运行时会自行重启，不中止导出
	procFails []processFailedNote // 每次进程失败一条，有上限
}

// processFailedNote 是一次 WebView2 ProcessFailed 事件的结构化记录。
type processFailedNote struct {
	kind  string // 进程类型的中文说明
	code  int    // ProcessFailedKind 的枚举值，原样记录
	stage string // 事件发生时导出所处的阶段
	fatal bool   // 是否中止了导出
}

// 诊断条数上限：浏览器反复崩溃时不让日志无界增长。
const maxProcessFailedNotes = 20

func (h *wv2Host) setStage(stage string) {
	h.diagMu.Lock()
	h.stage = stage
	h.diagMu.Unlock()
}

// noteProcessFailedKind 记一次进程失败。GPU 进程退出累计次数（它不承载页面，运行时会自行重启）；
// 每次事件都留一条痕，是否中止导出由 fatal 区分。
func (h *wv2Host) noteProcessFailedKind(kind edge.COREWEBVIEW2_PROCESS_FAILED_KIND, kindName string) string {
	h.diagMu.Lock()
	defer h.diagMu.Unlock()
	stage := h.currentStageLocked()
	gpu := kind == edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED
	if gpu {
		h.gpuExits++
	}
	if len(h.procFails) < maxProcessFailedNotes {
		h.procFails = append(h.procFails, processFailedNote{kind: kindName, code: int(kind), stage: stage, fatal: !gpu})
	}
	return stage
}

func (h *wv2Host) currentStageLocked() string {
	if h.stage == "" {
		return "init"
	}
	return h.stage
}

// processFailedLines 把每次进程失败整理成日志行（每条一行）：进程类型及其枚举值、发生阶段、浏览器进程号、
// 是否中止了导出。GPU 进程退出也在这里留痕（fatal=false），次数另经 htmlPrintStats.GPUExits 交给报告按级别处理。
// 现有依赖只暴露进程类型，取不到退出原因和退出码，照实记 unknown，不猜。
func (h *wv2Host) processFailedLines() []string {
	h.diagMu.Lock()
	defer h.diagMu.Unlock()
	lines := make([]string, 0, len(h.procFails))
	for _, n := range h.procFails {
		lines = append(lines, fmt.Sprintf("webview2_process_failed kind=%s kind_code=%d stage=%s browser_pid=%d fatal=%t reason=unknown exit_code=unknown source=WebView2.ProcessFailed",
			n.kind, n.code, n.stage, h.browserID, n.fatal))
	}
	return lines
}

// describeEngineFailure 给引擎一侧的故障补上处置建议；其它原因（用户取消、超时、被拒绝的请求）原样返回。
func describeEngineFailure(cause error) error {
	var pf *processFailedError
	if errors.As(cause, &pf) {
		return &engineFailureError{cause: pf, fact: fmt.Sprintf("%s（阶段：%s，未生成本次 PDF）", pf.Error(), pf.stage)}
	}
	var nf *navigationFailedError
	if errors.As(cause, &nf) {
		return &engineFailureError{cause: nf, fact: fmt.Sprintf("%s（阶段：navigate，未生成本次 PDF）", nf.Error())}
	}
	return cause
}

// navigationFailedError：页面导航没有成功（NavigationCompleted 报告失败）。文档由本程序直接交给引擎，
// 没有网络环节，导航失败属于引擎一侧的故障。这里只陈述状态码，不断言是哪个进程、为什么；
// 若此前已经记到承载页面的进程退出，那条路径会先一步以进程退出的事实返回。
type navigationFailedError struct {
	status uint32
}

func (e *navigationFailedError) Error() string {
	return fmt.Sprintf("WebView2 页面导航失败（状态码 %d），已中止本次导出", e.status)
}

func (e *navigationFailedError) engineFailureFact() string { return e.Error() }

func (h *wv2Host) gpuExitCount() int {
	h.diagMu.Lock()
	defer h.diagMu.Unlock()
	return h.gpuExits
}

func createHiddenWindow(sta *staQueue) (uintptr, error) {
	className, _ := windows.UTF16PtrFromString("LitTransExportWV2Host")
	title, _ := windows.UTF16PtrFromString("WebView2 Hidden Print View")
	// 当前每个导出子进程仅创建一次宿主窗口；若未来改为单进程复用宿主，须改为包级静态窗口过程以避免回调槽位累积。
	wndProc := syscall.NewCallback(func(hwnd, msg, wp, lp uintptr) uintptr {
		switch msg {
		case wmRunTask:
			sta.drain()
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		}
		r, _, _ := procDefWindowProcW.Call(hwnd, msg, wp, lp)
		return r
	})

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   wndProc,
		lpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, err := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(title)),
		wsOverlappedWindow, // 不设置WS_VISIBLE，窗口只用于消息分发。
		0, 0, 820, 1020,
		0, 0, 0, 0,
	)
	if hwnd == 0 {
		return 0, classifyWV2InitError("window_create", 0, fmt.Errorf("CreateWindowExW failed: %w", err))
	}
	sta.hwnd = hwnd
	return hwnd, nil
}

// --- 自控 WebView2 初始化状态机 ---

// wv2InitPhase 表示自控初始化状态机阶段，仅在所属 STA 消息循环线程内读写；
// 跨线程取消监听仅通过 atomic.Bool（canceled）与 PostMessage(wmInitDone) 唤醒 STA 循环，绝不跨线程访问 COM。
type wv2InitPhase int

const (
	initPhaseWaiting wv2InitPhase = iota
	initPhaseCtrlReady
	initPhaseAttaching
	initPhaseSucceeded
	initPhaseFailed
	initPhaseCanceled
	initPhaseClosing
)

type envCompletedAdapter struct {
	fn func(hr webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment)
}

func (a *envCompletedAdapter) EnvironmentCompleted(errorCode webviewloader.HRESULT, createdEnvironment *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if a != nil && a.fn != nil {
		a.fn(errorCode, createdEnvironment)
	}
	return 0
}

type wv2InitOps struct {
	createEnv     func(dataDir string, onEnv func(hr uintptr, env *edge.ICoreWebView2Environment)) error
	createCtrl    func(env *edge.ICoreWebView2Environment, hwnd uintptr, onCtrl func(hr uintptr, ctrl *edge.ICoreWebView2Controller)) error
	addRefEnv     func(env *edge.ICoreWebView2Environment)
	addRefCtrl    func(ctrl *edge.ICoreWebView2Controller)
	closeLateCtrl func(ctrl *edge.ICoreWebView2Controller)
	setTimer      func(hwnd, id, ms uintptr) uintptr
	killTimer     func(hwnd, id uintptr)
	postMessage   func(hwnd, msg, wp, lp uintptr) bool
	getMessage    func(m *msgW) (int32, error)
	dispatchMsg   func(m *msgW)
	cleanup       func(res *wv2OwnedResources)
	attachHost    func(ctx context.Context, res *wv2OwnedResources, h *wv2Host, onFailure func(error)) error
}

func defaultWV2InitOps() wv2InitOps {
	return wv2InitOps{
		createEnv: func(dataDir string, onEnv func(hr uintptr, env *edge.ICoreWebView2Environment)) error {
			adapter := &envCompletedAdapter{
				fn: func(hr webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) {
					onEnv(uintptr(hr), (*edge.ICoreWebView2Environment)(unsafe.Pointer(env)))
				},
			}
			return webviewloader.CreateCoreWebView2EnvironmentWithOptions(
				adapter,
				webviewloader.WithUserDataFolder(dataDir),
				webviewloader.WithAdditionalBrowserArguments(wv2BrowserArgs),
			)
		},
		createCtrl: func(env *edge.ICoreWebView2Environment, hwnd uintptr, onCtrl func(hr uintptr, ctrl *edge.ICoreWebView2Controller)) error {
			handler := &ctrlCompletedHandler{
				vtbl: &ctrlCompletedVtbl,
				fn:   onCtrl,
			}
			ptr := uintptr(unsafe.Pointer(handler))
			registerCallback(handler, ptr, iidCtrlCompleted)
			rawEnv := (*rawICoreWebView2Environment)(unsafe.Pointer(env))
			hr, _, _ := rawEnv.vtbl.CreateCoreWebView2Controller.Call(
				uintptr(unsafe.Pointer(rawEnv)),
				hwnd,
				ptr,
			)
			// 立即交还 Go 侧初始引用；若原生调用成功则会自行 AddRef 直到回调结束并 Release，若同步失败则立刻归零清理。
			callbackRelease(ptr)
			if int32(hr) < 0 {
				return windows.Errno(hr)
			}
			return nil
		},
		addRefEnv: func(env *edge.ICoreWebView2Environment) {
			rawEnv := (*rawICoreWebView2Environment)(unsafe.Pointer(env))
			rawEnv.vtbl.AddRef.Call(uintptr(unsafe.Pointer(rawEnv)))
		},
		addRefCtrl: func(ctrl *edge.ICoreWebView2Controller) {
			ctrl.AddRef()
		},
		closeLateCtrl: closeControllerOnly,
		setTimer: func(hwnd, id, ms uintptr) uintptr {
			r, _, _ := procSetTimer.Call(hwnd, id, ms, 0)
			return r
		},
		killTimer: func(hwnd, id uintptr) {
			procKillTimer.Call(hwnd, id)
		},
		postMessage: func(hwnd, msg, wp, lp uintptr) bool {
			r, _, _ := procPostMessageW.Call(hwnd, msg, wp, lp)
			return r != 0
		},
		getMessage: func(m *msgW) (int32, error) {
			r, _, err := procGetMessageW.Call(uintptr(unsafe.Pointer(m)), 0, 0, 0)
			return int32(r), err
		},
		dispatchMsg: func(m *msgW) {
			procTranslateMessage.Call(uintptr(unsafe.Pointer(m)))
			procDispatchMessageW.Call(uintptr(unsafe.Pointer(m)))
		},
		cleanup:    releaseWV2Resources,
		attachHost: attachWV2Interfaces,
	}
}

type wv2InitSession struct {
	ctx      context.Context
	ops      wv2InitOps
	res      wv2OwnedResources
	phase    wv2InitPhase
	err      error
	canceled atomic.Bool
}

func (s *wv2InitSession) isTerminal() bool {
	return s.phase != initPhaseWaiting
}

func (s *wv2InitSession) markFailed(err error) {
	if s.phase != initPhaseWaiting {
		return
	}
	s.phase = initPhaseFailed
	s.err = err
	s.ops.postMessage(s.res.hwnd, wmInitDone, 0, 0)
}

func (s *wv2InitSession) markCanceled(err error) {
	if s.phase != initPhaseWaiting {
		return
	}
	if err == nil {
		err = context.Canceled
	}
	s.phase = initPhaseCanceled
	s.err = err
	s.ops.postMessage(s.res.hwnd, wmInitDone, 0, 0)
}

func (s *wv2InitSession) cleanupOnce() {
	s.phase = initPhaseClosing
	s.ops.cleanup(&s.res)
}

func cancelCause(ctx context.Context) error {
	if ctx == nil || ctx.Err() == nil {
		return nil
	}
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	return ctx.Err()
}

func (s *wv2InitSession) onEnvironmentCompleted(hr uintptr, env *edge.ICoreWebView2Environment) {
	// 已取消/失败/清理中到达的迟到回调：不得 AddRef，也不得继续创建控制器。
	// 加载器在回调返回后负责释放其临时持有的 env 引用。
	if s.isTerminal() || s.canceled.Load() || s.ctx.Err() != nil {
		if !s.isTerminal() {
			s.markCanceled(cancelCause(s.ctx))
		}
		return
	}
	if int32(hr) < 0 || env == nil {
		cause := error(windows.Errno(hr))
		if hr == 0 {
			cause = errors.New("WebView2 环境回调返回空指针")
		}
		s.markFailed(classifyWV2InitError("env_async", hr, fmt.Errorf("创建 WebView2 环境失败: %w", cause)))
		return
	}

	s.ops.addRefEnv(env)
	s.res.env = env

	// 准备创建控制器前再次检查取消，避免仅等取消消息排队后再中止。
	if s.canceled.Load() || s.ctx.Err() != nil {
		s.markCanceled(cancelCause(s.ctx))
		return
	}

	if err := s.ops.createCtrl(env, s.res.hwnd, s.onControllerCompleted); err != nil {
		var hrCode uintptr
		var winErr windows.Errno
		if errors.As(err, &winErr) && uint32(winErr) >= 0x80000000 {
			hrCode = uintptr(winErr)
		}
		s.markFailed(classifyWV2InitError("controller_sync", hrCode, fmt.Errorf("发起创建 WebView2 控制器失败: %w", err)))
	}
}

func (s *wv2InitSession) onControllerCompleted(hr uintptr, ctrl *edge.ICoreWebView2Controller) {
	// 若在等待取消或 DestroyWindow 清理期间收到迟到的控制器成功回调：
	// 仅调用 Close 关闭该控制器并直接返回，不 AddRef、不存入宿主、不装配接口。
	if s.isTerminal() || s.canceled.Load() || s.ctx.Err() != nil {
		if int32(hr) >= 0 && ctrl != nil {
			s.ops.closeLateCtrl(ctrl)
		}
		if !s.isTerminal() {
			s.markCanceled(cancelCause(s.ctx))
		}
		return
	}
	if int32(hr) < 0 || ctrl == nil {
		cause := error(windows.Errno(hr))
		if hr == 0 {
			cause = errors.New("WebView2 控制器回调返回空指针")
		}
		s.markFailed(classifyWV2InitError("controller_async", hr, fmt.Errorf("创建 WebView2 控制器失败: %w", cause)))
		return
	}

	s.ops.addRefCtrl(ctrl)
	s.res.ctrl = ctrl
	s.phase = initPhaseCtrlReady
	s.ops.postMessage(s.res.hwnd, wmInitDone, 0, 0)
}

func runWV2Init(ctx context.Context, hwnd uintptr, sta *staQueue, dataDir, origin, token string, onFailure func(error), ops wv2InitOps) (*wv2Host, error) {
	s := &wv2InitSession{
		ctx:   ctx,
		ops:   ops,
		res:   wv2OwnedResources{hwnd: hwnd},
		phase: initPhaseWaiting,
	}

	if err := cancelCause(ctx); err != nil {
		s.cleanupOnce()
		return nil, err
	}

	// 阶段 1：启动环境创建
	if err := ops.createEnv(dataDir, s.onEnvironmentCompleted); err != nil {
		s.cleanupOnce()
		return nil, classifyWV2InitError("env_sync", 0, fmt.Errorf("调用 WebView2 加载器失败: %w", err))
	}

	// 仅在初始化等待阶段挂载辅助定时器和取消监听；退出等待后立刻停止，且取消监听绝不跨线程碰 COM。
	if s.phase == initPhaseWaiting {
		timerArmed := ops.setTimer(hwnd, initTimerID, initTimerIntervalMS) != 0
		disarmTimer := func() {
			if timerArmed {
				timerArmed = false
				ops.killTimer(hwnd, initTimerID)
			}
		}
		defer disarmTimer()

		stopWatch := make(chan struct{})
		watchDone := make(chan struct{})
		go func() {
			defer close(watchDone)
			select {
			case <-ctx.Done():
				s.canceled.Store(true)
				ops.postMessage(hwnd, wmInitDone, 0, 0)
			case <-stopWatch:
			}
		}()

		var msg msgW
		for s.phase == initPhaseWaiting {
			if s.canceled.Load() || ctx.Err() != nil {
				s.markCanceled(cancelCause(ctx))
				break
			}
			r, getErr := ops.getMessage(&msg)
			if r <= 0 {
				if s.canceled.Load() || ctx.Err() != nil {
					s.markCanceled(cancelCause(ctx))
				} else if s.phase == initPhaseWaiting {
					s.markFailed(classifyWV2InitError("msg_loop", 0, fmt.Errorf("WebView2 初始化消息循环异常退出 (ret=%d, err=%v)", r, getErr)))
				}
				break
			}
			if msg.message == wmInitDone && msg.hwnd == hwnd {
				if s.canceled.Load() || ctx.Err() != nil {
					s.markCanceled(cancelCause(ctx))
				}
				continue
			}
			if timerArmed && msg.message == wmTimer && msg.hwnd == hwnd && msg.wParam == initTimerID {
				if s.canceled.Load() || ctx.Err() != nil {
					s.markCanceled(cancelCause(ctx))
				}
				continue
			}
			ops.dispatchMsg(&msg)
		}

		close(stopWatch)
		<-watchDone
		disarmTimer()
	}

	if s.phase != initPhaseCtrlReady {
		err := s.err
		if err == nil {
			err = cancelCause(ctx)
		}
		if err == nil {
			err = classifyWV2InitError("env_async", 0, errors.New("WebView2 初始化未完成"))
		}
		s.cleanupOnce()
		return nil, err
	}

	// 阶段 3：完整装配接口、设置、事件与请求安全拦截
	s.phase = initPhaseAttaching
	h := &wv2Host{
		sta:      sta,
		origin:   origin,
		curToken: token,
	}
	if err := ops.attachHost(ctx, &s.res, h, onFailure); err != nil {
		s.cleanupOnce()
		return nil, err
	}

	// 所有接口与请求拦截装配完成后再次确认任务未取消，再宣告初始化成功。
	if err := cancelCause(ctx); err != nil {
		s.cleanupOnce()
		return nil, err
	}

	s.phase = initPhaseSucceeded
	h.res = s.res
	h.wv2_7 = s.res.wv2_7
	h.env6 = s.res.env6
	return h, nil
}

// attachWV2Interfaces 在取得 env 与 ctrl 后完成全部接口、设置、事件与安全拦截装配。
// 任何一步失败都返回错误，由调用方在 STA 线程执行对称清理。
func attachWV2Interfaces(ctx context.Context, res *wv2OwnedResources, h *wv2Host, onFailure func(error)) error {
	if err := cancelCause(ctx); err != nil {
		return err
	}
	if res.ctrl == nil || res.env == nil {
		return classifyWV2InitError("interface_attach", 0, errors.New("WebView2 控制器或环境为空"))
	}

	// 固定 1.0 栅格缩放与原始像素视口（860px 宽，高于 A4 可排宽 659.5px）。
	// 注意：go-webview2@v1.0.22 的 PutRasterizationScale / PutShouldDetectMonitorScaleChanges
	// 封装错误地把值参数按指针传入，此处复用 PrintToPdf 的正确 ABI 直接调 COM vtable 并回读校验。
	if ctrl3 := res.ctrl.GetICoreWebView2Controller3(); ctrl3 != nil {
		defer ctrl3.Vtbl.Release.Call(uintptr(unsafe.Pointer(ctrl3)))
		if err := ctrl3.PutBoundsMode(edge.COREWEBVIEW2_BOUNDS_MODE_USE_RAW_PIXELS); err != nil {
			return classifyWV2InitError("interface_attach", 0, fmt.Errorf("PutBoundsMode: %w", err))
		}
		hr, _, _ := ctrl3.Vtbl.PutShouldDetectMonitorScaleChanges.Call(uintptr(unsafe.Pointer(ctrl3)), 0)
		if int32(hr) < 0 {
			return classifyWV2InitError("interface_attach", hr, fmt.Errorf("PutShouldDetectMonitorScaleChanges: 0x%x", hr))
		}
		hr, _, _ = ctrl3.Vtbl.PutRasterizationScale.Call(uintptr(unsafe.Pointer(ctrl3)), uintptr(math.Float64bits(1.0)))
		if int32(hr) < 0 {
			return classifyWV2InitError("interface_attach", hr, fmt.Errorf("PutRasterizationScale: 0x%x", hr))
		}
		if detect, err := ctrl3.GetShouldDetectMonitorScaleChanges(); err != nil || detect {
			return classifyWV2InitError("interface_attach", 0, fmt.Errorf("自动缩放关闭校验失败: detect=%v err=%v", detect, err))
		}
		if scale, err := ctrl3.GetRasterizationScale(); err != nil || math.Abs(scale-1.0) > 1e-3 {
			return classifyWV2InitError("interface_attach", 0, fmt.Errorf("栅格缩放回读不符: scale=%v err=%v", scale, err))
		}
	}
	if err := res.ctrl.PutBounds(edge.Rect{Left: 0, Top: 0, Right: 860, Bottom: 1000}); err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("PutBounds: %w", err))
	}
	_ = res.ctrl.PutIsVisible(false)

	wv2, err := res.ctrl.GetCoreWebView2()
	if err != nil || wv2 == nil {
		if err == nil {
			err = errors.New("GetCoreWebView2 返回空指针")
		}
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("GetCoreWebView2: %w", err))
	}
	res.wv2 = wv2

	if settings, sErr := wv2.GetSettings(); sErr == nil && settings != nil {
		_ = settings.PutAreDefaultScriptDialogsEnabled(false)
		_ = settings.PutIsStatusBarEnabled(false)
		_ = settings.PutAreDevToolsEnabled(false)
		// GetSettings 返回独立 AddRef 的设置接口，设置完成后立即释放。
		settings.Release()
	}

	raw := (*rawICoreWebView2)(unsafe.Pointer(wv2))
	h.rawWV2 = raw

	// 1) NavigationCompleted
	navH := &navCompletedHandler{
		vtbl: &navCompletedVtbl,
		fn: func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2NavigationCompletedEventArgs) {
			var navErr error
			if args != nil {
				type rawNavArgsVtbl struct {
					iUnknownVtbl
					GetIsSuccess      edge.ComProc
					GetWebErrorStatus edge.ComProc
					GetNavigationId   edge.ComProc
				}
				type rawNavArgs struct{ vtbl *rawNavArgsVtbl }
				ra := (*rawNavArgs)(unsafe.Pointer(args))
				var okInt int32
				hr, _, _ := ra.vtbl.GetIsSuccess.Call(uintptr(unsafe.Pointer(ra)), uintptr(unsafe.Pointer(&okInt)))
				if windows.Handle(hr) == windows.S_OK && okInt == 0 {
					var status uint32
					ra.vtbl.GetWebErrorStatus.Call(uintptr(unsafe.Pointer(ra)), uintptr(unsafe.Pointer(&status)))
					navErr = &navigationFailedError{status: status}
				}
			}
			h.navMu.Lock()
			ch := h.navCh
			h.navCh = nil
			h.navMu.Unlock()
			if ch != nil {
				select {
				case ch <- navErr:
				default:
				}
			}
		},
	}
	if tok, err := addWV2Event(raw.vtbl.AddNavigationCompleted, raw, navH, iidNavCompleted); err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("AddNavigationCompleted: %w", err))
	} else {
		res.tokens.hasNav = true
		res.tokens.nav = tok
	}

	// 2) WebResourceRequested + 过滤器（同源令牌校验与外域拒绝，安全装配失败不得宣告初始化成功）
	envRef := res.env
	resH := &webResourceReqHandler{
		vtbl: &webResourceReqVtbl,
		fn: func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2WebResourceRequestedEventArgs) {
			handleWebResourceRequested(h, envRef, args, onFailure)
		},
	}
	if tok, err := addWV2Event(raw.vtbl.AddWebResourceRequested, raw, resH, iidWebResourceReq); err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("AddWebResourceRequested: %w", err))
	} else {
		res.tokens.hasRes = true
		res.tokens.res = tok
	}
	if err := wv2.AddWebResourceRequestedFilter("*", edge.COREWEBVIEW2_WEB_RESOURCE_CONTEXT_ALL); err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("AddWebResourceRequestedFilter: %w", err))
	}

	// 3) ProcessFailed
	crashH := &processFailedHandler{
		vtbl: &processFailedVtbl,
		fn: func(_ *edge.ICoreWebView2, args *edge.ICoreWebView2ProcessFailedEventArgs) {
			h.handleProcessFailed(args, onFailure)
		},
	}
	if tok, err := addWV2Event(raw.vtbl.AddProcessFailed, raw, crashH, iidProcessFailed); err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("AddProcessFailed: %w", err))
	} else {
		res.tokens.hasCrash = true
		res.tokens.crash = tok
	}

	var bpid uint32
	_, _, _ = raw.vtbl.GetBrowserProcessID.Call(uintptr(unsafe.Pointer(raw)), uintptr(unsafe.Pointer(&bpid)))
	h.browserID = bpid

	wv2_7, err := queryInterface[iCoreWebView2_7](unsafe.Pointer(wv2), &iidICoreWebView2_7)
	if err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("QI ICoreWebView2_7: %w", err))
	}
	res.wv2_7 = wv2_7

	env6, err := queryInterface[iCoreWebView2Environment6](unsafe.Pointer(res.env), &iidICoreWebView2Environment6)
	if err != nil {
		return classifyWV2InitError("interface_attach", 0, fmt.Errorf("QI ICoreWebView2Environment6: %w", err))
	}
	res.env6 = env6

	return nil
}

// readProcessFailedKind 读出失败的进程类型及其说明。读不到时按“未知进程”处理，
// 调用方据此走最严分支（中止导出），不猜测是哪一种进程。
func readProcessFailedKind(args *edge.ICoreWebView2ProcessFailedEventArgs) (edge.COREWEBVIEW2_PROCESS_FAILED_KIND, string) {
	var kind edge.COREWEBVIEW2_PROCESS_FAILED_KIND = edge.COREWEBVIEW2_PROCESS_FAILED_KIND_UNKNOWN_PROCESS_EXITED
	if args != nil {
		if got, err := args.GetProcessFailedKind(); err == nil {
			kind = got
		}
	}
	name, ok := processFailedKindNames[kind]
	if !ok {
		name = processFailedKindNames[edge.COREWEBVIEW2_PROCESS_FAILED_KIND_UNKNOWN_PROCESS_EXITED]
	}
	return kind, name
}

// processFailedError：承载页面的进程（浏览器、渲染等）退出了。同一个 WebView2 实例里恢复不了，
// 导出必须中止；stage 记录事件发生时导出走到了哪一步，kindCode 记录原生枚举值，供结构化故障记录使用。
type processFailedError struct {
	name     string
	kindCode int
	stage    string
}

func (h *wv2Host) handleProcessFailed(args *edge.ICoreWebView2ProcessFailedEventArgs, onFailure func(error)) {
	// 收尾阶段（closing）忽略迟到的进程退出，不污染 GPU 计数与诊断轨迹；
	// 活动期间无论 GPU 与否都先记入统计/轨迹，再由 GPU 标志决定是否中止导出。
	if h == nil || h.closing {
		return
	}
	kind, name := readProcessFailedKind(args)
	stage := h.noteProcessFailedKind(kind, name)
	gpu := kind == edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED
	if gpu || onFailure == nil {
		return
	}
	onFailure(&processFailedError{name: name, kindCode: int(kind), stage: stage})
}

func fillPlatformFailureRecord(rec *ExportFailureRecord, err error) bool {
	var pf *processFailedError
	if errors.As(err, &pf) {
		if pf.stage != "" {
			rec.Stage = pf.stage
		}
		if pf.name != "" {
			rec.ProcessKind = pf.name
		}
		rec.ErrorCode = fmt.Sprintf("kind_code=%d", pf.kindCode)
		rec.ErrorSource = "WebView2.ProcessFailed"
		return true
	}
	var nf *navigationFailedError
	if errors.As(err, &nf) {
		rec.Stage = "navigate"
		rec.ProcessKind = "unknown"
		rec.ErrorCode = fmt.Sprintf("status=%d", nf.status)
		rec.ErrorSource = "WebView2.NavigationCompleted"
		return true
	}
	// 可重试启动错误（*browserStartupError）保留 BrowserStartup 主分类契约，
	// 仅对直接返回的不可重试 *wv2InitError 映射初始化阶段、来源和错误码。
	var startup *browserStartupError
	var initErr *wv2InitError
	if !errors.As(err, &startup) && errors.As(err, &initErr) {
		if strings.TrimSpace(initErr.Stage) != "" {
			rec.Stage = initErr.Stage
		}
		rec.ProcessKind = "browser"
		switch initErr.Source {
		case "hresult":
			rec.ErrorCode = fmt.Sprintf("hresult=0x%08X", initErr.Code)
		case "win32":
			rec.ErrorCode = fmt.Sprintf("win32=%d", initErr.Code)
		default:
			rec.ErrorCode = "go_error"
		}
		rec.ErrorSource = "WebView2.Init"
		return true
	}
	return false
}

func (e *processFailedError) Error() string {
	return fmt.Sprintf("WebView2 %s异常退出，已中止本次导出", e.name)
}

// engineFailureFact 把这次故障已确认的事实交给报告：哪个进程退出了。
func (e *processFailedError) engineFailureFact() string { return e.Error() }

var processFailedKindNames = map[edge.COREWEBVIEW2_PROCESS_FAILED_KIND]string{
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED:        "浏览器进程",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED:         "渲染进程",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_UNRESPONSIVE:   "渲染进程（无响应）",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_FRAME_RENDER_PROCESS_EXITED:   "框架渲染进程",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_UTILITY_PROCESS_EXITED:        "辅助进程",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_SANDBOX_HELPER_PROCESS_EXITED: "沙箱辅助进程",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED:            "GPU进程",
	edge.COREWEBVIEW2_PROCESS_FAILED_KIND_UNKNOWN_PROCESS_EXITED:        "未知进程",
}

func addWV2Event[T any](addProc edge.ComProc, raw *rawICoreWebView2, handler *T, iid windows.GUID) (int64, error) {
	ptr := uintptr(unsafe.Pointer(handler))
	registerCallback(handler, ptr, iid)
	var token int64
	hr, _, _ := addProc.Call(
		uintptr(unsafe.Pointer(raw)),
		ptr,
		uintptr(unsafe.Pointer(&token)),
	)
	// 注册调用返回后立即释放 Go 侧初始引用；原生侧已 AddRef 的引用将在 Remove* 或 Controller.Close() 时自动释放归零。
	callbackRelease(ptr)
	if int32(hr) < 0 {
		return 0, windows.Errno(hr)
	}
	return token, nil
}

// handleWebResourceRequested 执行同源令牌注入与非同源 403 拦截；
// 请求对象、请求头与响应对象均严格配对 Release；任何拦截失败都显式中止导出，不静默放行。
func handleWebResourceRequested(h *wv2Host, env *edge.ICoreWebView2Environment, args *edge.ICoreWebView2WebResourceRequestedEventArgs, onFailure func(error)) {
	failClosed := func(msg string) {
		if !h.closing && onFailure != nil {
			onFailure(errors.New(msg))
		}
	}
	deny403 := func(reason string) {
		if env == nil || args == nil {
			failClosed("WebView2 安全拦截环境不可用（" + reason + "），已中止本次导出")
			return
		}
		resp, err := env.CreateWebResourceResponse(nil, 403, "Forbidden", "")
		if err != nil || resp == nil {
			failClosed(fmt.Sprintf("WebView2 构造安全拒绝响应失败（%s）：%v", reason, err))
			return
		}
		defer resp.Release()
		if err := args.PutResponse((*edge.ICoreWebView2WebResourceResponse)(unsafe.Pointer(resp))); err != nil {
			failClosed(fmt.Sprintf("WebView2 设置安全拒绝响应失败（%s）：%v", reason, err))
		}
	}

	if args == nil {
		failClosed("WebView2 资源请求参数为空，已中止本次导出")
		return
	}
	req, err := args.GetRequest()
	if err != nil || req == nil {
		deny403("GetRequest 失败")
		failClosed(fmt.Sprintf("WebView2 获取资源请求对象失败，已中止本次导出：%v", err))
		return
	}
	defer req.Release()

	uri, err := req.GetUri()
	if err != nil {
		deny403("GetUri 失败")
		failClosed(fmt.Sprintf("WebView2 读取请求 URI 失败，已中止本次导出：%v", err))
		return
	}

	tok := h.curToken
	origin := h.origin

	if tok != "" && origin != "" && strings.HasPrefix(uri, origin+"/") {
		hdrs, err := req.GetHeaders()
		if err != nil || hdrs == nil {
			deny403("GetHeaders 失败")
			failClosed(fmt.Sprintf("WebView2 读取同源请求头失败，已中止本次导出：%v", err))
			return
		}
		setErr := hdrs.SetHeader("X-Lit-Token", tok)
		_ = hdrs.Release()
		if setErr != nil {
			deny403("SetHeader 失败")
			failClosed(fmt.Sprintf("WebView2 写入同源访问令牌失败，已中止本次导出：%v", setErr))
		}
		return
	}

	deny403("拒绝非同源请求")
}

func newWV2Host(ctx context.Context, dataDir, origin, token string, onFailure func(error)) (*wv2Host, error) {
	sta := &staQueue{}
	hwnd, err := createHiddenWindow(sta)
	if err != nil {
		return nil, err
	}
	return runWV2Init(ctx, hwnd, sta, dataDir, origin, token, onFailure, defaultWV2InitOps())
}
