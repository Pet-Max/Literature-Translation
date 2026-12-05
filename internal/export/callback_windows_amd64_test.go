//go:build windows && amd64

package export

import (
	"runtime"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestCOMCallbackInterfaceAndDelayedRelease(t *testing.T) {
	for _, printHandler := range []bool{false, true} {
		var owner any
		var ptr uintptr
		var iid windows.GUID
		called := false
		if printHandler {
			h := &printToPdfCompletedHandler{vtbl: &printToPdfVtbl, fn: func(uintptr, bool) { called = true }}
			owner, ptr, iid = h, uintptr(unsafe.Pointer(h)), iidPrintCompleted
		} else {
			h := &execScriptCompletedHandler{vtbl: &execScriptVtbl, fn: func(uintptr, string) { called = true }}
			owner, ptr, iid = h, uintptr(unsafe.Pointer(h)), iidScriptCompleted
		}
		registerCallback(owner, ptr, iid)
		query := execScriptVtbl.QueryInterface
		if printHandler {
			query = printToPdfVtbl.QueryInterface
		}
		// 通过原生回调入口验证参数 ABI，而不只直接调用 Go 函数。
		queryInterface := func(id *windows.GUID, output *uintptr) uintptr {
			hr, _, _ := query.Call(ptr, uintptr(unsafe.Pointer(id)), uintptr(unsafe.Pointer(output)))
			return hr
		}
		for _, q := range []windows.GUID{iid, iidIUnknown} {
			var result uintptr
			if hr := queryInterface(&q, &result); hr != 0 || result != ptr {
				t.Fatalf("QI hr=%x result=%x", hr, result)
			}
			callbackRelease(result)
		}
		var result uintptr = 1
		bad := windows.GUID{Data1: 12345}
		if queryInterface(&bad, &result) != 0x80004002 || result != 0 {
			t.Fatal("unsupported IID accepted")
		}
		if queryInterface(&iid, nil) != 0x80004003 {
			t.Fatal("null output pointer accepted")
		}
		result = 1
		if queryInterface(nil, &result) != 0x80004002 || result != 0 {
			t.Fatal("null IID accepted or output not cleared")
		}
		if callbackAddRef(ptr) != 2 {
			t.Fatal("native reference not counted")
		}
		// 模拟调用者释放、原生异步调用，然后延迟到GC之后才最终Release。
		callbackRelease(ptr)
		if printHandler {
			h := owner.(*printToPdfCompletedHandler)
			h.vtbl.Invoke.Call(ptr, 0, 1)
		} else {
			h := owner.(*execScriptCompletedHandler)
			h.vtbl.Invoke.Call(ptr, 0, 0)
		}
		owner = nil
		runtime.GC()
		if !called {
			t.Fatal("callback not invoked")
		}
		if _, ok := callbackRoots.Load(ptr); !ok {
			t.Fatal("callback root removed at Invoke rather than final Release")
		}
		if callbackRelease(ptr) != 0 {
			t.Fatal("last release did not reach zero")
		}
		if _, ok := callbackRoots.Load(ptr); ok {
			t.Fatal("released callback retained")
		}
	}
}
