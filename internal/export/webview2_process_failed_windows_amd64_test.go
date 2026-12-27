//go:build windows && amd64

package export

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"

	"literature-translation/internal/pdftext"
	"literature-translation/internal/render"
)

// 与官方 ICoreWebView2ProcessFailedEventArgs 相同的虚表布局：IUnknown 三个槽位之后是 GetProcessFailedKind。
type fakeProcessFailedVtbl struct {
	iUnknownVtbl
	getProcessFailedKind edge.ComProc
}

func fakeProcessFailedArgs(kind uint32, hr uintptr) *edge.ICoreWebView2ProcessFailedEventArgs {
	v := &fakeProcessFailedVtbl{}
	v.getProcessFailedKind = edge.NewComProc(func(_ uintptr, out *uint32) uintptr {
		if out != nil {
			*out = kind
		}
		return hr
	})
	return (*edge.ICoreWebView2ProcessFailedEventArgs)(unsafe.Pointer(&struct{ vtbl *fakeProcessFailedVtbl }{vtbl: v}))
}

func processFailedFailure(args *edge.ICoreWebView2ProcessFailedEventArgs) error {
	kind, name := readProcessFailedKind(args)
	if kind == edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED {
		return nil
	}
	return &processFailedError{name: name, kindCode: int(kind)}
}

// GPU 进程不承载页面：它退出后由运行时自行重启，打印照常完成，不应把它报成渲染失败。
func TestProcessFailedFailureKeepsGPUExitRecoverable(t *testing.T) {
	if err := processFailedFailure(fakeProcessFailedArgs(uint32(edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED), 0)); err != nil {
		t.Fatalf("GPU 进程退出不应中止导出: %v", err)
	}
	for _, tc := range []struct {
		name string
		kind edge.COREWEBVIEW2_PROCESS_FAILED_KIND
		want string
	}{
		{"browser", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_BROWSER_PROCESS_EXITED, "浏览器进程"},
		{"render", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED, "渲染进程"},
		{"render-unresponsive", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_UNRESPONSIVE, "渲染进程"},
		{"frame-render", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_FRAME_RENDER_PROCESS_EXITED, "框架渲染进程"},
		{"utility", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_UTILITY_PROCESS_EXITED, "辅助进程"},
		{"sandbox-helper", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_SANDBOX_HELPER_PROCESS_EXITED, "沙箱辅助进程"},
		{"unknown", edge.COREWEBVIEW2_PROCESS_FAILED_KIND_UNKNOWN_PROCESS_EXITED, "未知进程"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := processFailedFailure(fakeProcessFailedArgs(uint32(tc.kind), 0))
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "已中止本次导出") {
				t.Fatalf("kind=%d 应中止导出并写明进程类型 %q: %v", tc.kind, tc.want, err)
			}
			// 必须是可识别的引擎故障：报告据此记阻断诊断，用户文案据此补处置建议。
			var ef engineFailureMarker
			if !errors.As(err, &ef) || ef.engineFailureFact() != err.Error() {
				t.Fatalf("kind=%d 应归为引擎故障: %v", tc.kind, err)
			}
		})
	}
	// 类型读不出来时按最严处理：不猜测，照样中止。
	for name, args := range map[string]*edge.ICoreWebView2ProcessFailedEventArgs{
		"nil-args":      nil,
		"read-failed":   fakeProcessFailedArgs(0, 0x80004005),
		"invalid-value": fakeProcessFailedArgs(0xffffffff, 0),
		"unlisted-kind": fakeProcessFailedArgs(77, 0),
	} {
		t.Run(name, func(t *testing.T) {
			if err := processFailedFailure(args); err == nil {
				t.Fatal("无法确认进程类型时必须中止导出")
			}
		})
	}
}

// 给用户看的错误：事实在前、处置建议在后，带发生阶段，并保留原始错误链；其它原因原样透传。
func TestDescribeEngineFailure(t *testing.T) {
	pf := &processFailedError{name: "渲染进程", stage: "navigate"}
	got := describeEngineFailure(pf)
	msg := got.Error()
	if !strings.HasPrefix(msg, "WebView2 渲染进程异常退出，已中止本次导出（阶段：navigate，未生成本次 PDF）。"+engineFailureGuidance) {
		t.Fatalf("文案不符:\n%s", msg)
	}
	if !errors.Is(got, pf) {
		t.Fatal("应保留原始错误链")
	}
	if diag, ok := engineFailureDiagnostic(got); !ok || diag.Severity != "blocking" || !strings.Contains(diag.Summary, "渲染进程异常退出") {
		t.Fatalf("应归为阻断的引擎故障: %+v ok=%v", diag, ok)
	} else if strings.Count(diag.Summary, "未生成本次 PDF") != 1 {
		t.Fatalf("诊断文案不得重复拼接“未生成本次 PDF”: %s", diag.Summary)
	}
	rec := BuildFailureRecord(EngineWebView2, "task-pf", got, ExportReport{Engine: EngineWebView2}, nil, 1, 0, false, false)
	if rec.Stage != "navigate" || rec.ProcessKind != "渲染进程" || rec.ErrorSource != "WebView2.ProcessFailed" {
		t.Fatalf("WebView2 进程故障结构化字段不符: %+v", rec)
	}
	// 文案里不得出现推测性的原因。
	for _, banned := range []string{"沙箱", "权限", "访问被拒绝", "安全策略"} {
		if strings.Contains(msg, banned) {
			t.Fatalf("文案不得写入推测原因 %q: %s", banned, msg)
		}
	}
	other := errors.New("用户取消")
	if describeEngineFailure(other) != other {
		t.Fatal("非引擎故障的原因应原样返回")
	}
}

// ---------- 故障注入夹具 ----------
//
// 故障注入夹具设计原则：
//   1. 导出结果只有一个所有者：导出 goroutine 写一次，测试 goroutine 读；探测方只能观察“结束了没”。
//   2. 只操作能确认属于本次测试的进程：必须是本测试进程的后代，且命令行里带着本测试的临时目录。
//      不读也不碰其它进程，用户自己的浏览器、别的测试的导出都不在候选集里。
//   3. 导出、探测、终止、等待都受同一个带时限的 context 约束；取消能传递。
//   4. 注入没有发生时明确记为“未注入、本次验收无效”，由测试判失败，不能算通过。

// exportRun 是在后台跑的一次导出。done 只用来广播“结束了”，不传值，谁都可以等，取不走结果。
type exportRun struct {
	done   chan struct{}
	mu     sync.Mutex
	report ExportReport
	err    error
	logs   []string
}

func startExport(run func(ctx context.Context, logf func(string)) (ExportReport, error)) *exportRun {
	r := &exportRun{done: make(chan struct{})}
	go func() {
		// close 放在最后：结果先写好，等 done 的人一定读得到。
		defer close(r.done)
		report, err := run(context.Background(), func(s string) {
			r.mu.Lock()
			r.logs = append(r.logs, s)
			r.mu.Unlock()
		})
		r.mu.Lock()
		r.report, r.err = report, err
		r.mu.Unlock()
	}()
	return r
}

// startExportCtx 同 startExport，但导出使用给定的 context（取消要能传到导出里）。
func startExportCtx(ctx context.Context, run func(context.Context, func(string)) (ExportReport, error)) *exportRun {
	r := &exportRun{done: make(chan struct{})}
	go func() {
		defer close(r.done)
		report, err := run(ctx, func(s string) {
			r.mu.Lock()
			r.logs = append(r.logs, s)
			r.mu.Unlock()
		})
		r.mu.Lock()
		r.report, r.err = report, err
		r.mu.Unlock()
	}()
	return r
}

// Result 等导出结束后取结果。可以重复调用，任何一方都取不走别人的结果。
func (r *exportRun) Result() (ExportReport, error, []string) {
	<-r.done
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.report, r.err, append([]string(nil), r.logs...)
}

// procInfo 是进程快照里的一条。
type procInfo struct {
	pid, ppid uint32
	image     string
}

// processTable 可以被替换，便于在不启动任何进程的情况下测试认领规则。
type processTable struct {
	self     uint32
	needle   string
	baseline map[uint32]bool // 构造时已经存在的候选，之后一律不认

	snapshot  func() (map[uint32]procInfo, error)
	commandLn func(pid uint32) (string, bool)
	sleep     func(ctx context.Context, d time.Duration) error
}

func realSnapshot() (map[uint32]procInfo, error) {
	h, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(h)
	pe := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	out := map[uint32]procInfo{}
	for err := windows.Process32First(h, &pe); err == nil; err = windows.Process32Next(h, &pe) {
		out[pe.ProcessID] = procInfo{pid: pe.ProcessID, ppid: pe.ParentProcessID, image: strings.ToLower(windows.UTF16PtrToString(&pe.ExeFile[0]))}
	}
	return out, nil
}

var (
	modNTDLL                      = windows.NewLazySystemDLL("ntdll.dll")
	procNtQueryInformationProcess = modNTDLL.NewProc("NtQueryInformationProcess")
)

const processCommandLineInformation = 60

// realCommandLine 读另一个进程的命令行。只要 PROCESS_QUERY_LIMITED_INFORMATION，不要内存读权限。
func realCommandLine(pid uint32) (string, bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return "", false
	}
	defer windows.CloseHandle(h)
	size := uint32(2048)
	for range 3 {
		buf := make([]byte, size)
		var need uint32
		ret, _, _ := procNtQueryInformationProcess.Call(uintptr(h), processCommandLineInformation,
			uintptr(unsafe.Pointer(&buf[0])), uintptr(size), uintptr(unsafe.Pointer(&need)))
		if ret != 0 {
			if need > size {
				size = need
				continue
			}
			return "", false
		}
		// UNICODE_STRING（x64）：USHORT Length（字节数）, USHORT MaximumLength, 4 字节对齐, PWSTR Buffer。
		// 按 UTF-16 码元个数（Length/2）直接从 Buffer 解码，不把 UTF-16 长度误当 UTF-8 字节数截断多字节字符。
		if len(buf) < 16 {
			return "", false
		}
		lengthBytes := int(binary.LittleEndian.Uint16(buf[0:2]))
		str := *(**uint16)(unsafe.Pointer(&buf[8]))
		if str == nil || lengthBytes == 0 {
			return "", true
		}
		base := uintptr(unsafe.Pointer(&buf[0]))
		ptr := uintptr(unsafe.Pointer(str))
		if ptr < base+16 || ptr >= base+uintptr(len(buf)) {
			return windows.UTF16PtrToString(str), true
		}
		availBytes := int(base + uintptr(len(buf)) - ptr)
		if lengthBytes > availBytes {
			lengthBytes = availBytes
		}
		return windows.UTF16ToString(unsafe.Slice(str, lengthBytes/2)), true
	}
	return "", false
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// newProcessTable 记下当前已经存在的候选进程；之后只认新出现的，避免认领到更早的测试留下的东西。
func newProcessTable(self uint32, needle string) *processTable {
	p := &processTable{self: self, needle: needle, snapshot: realSnapshot, commandLn: realCommandLine, sleep: sleepCtx}
	p.baseline = map[uint32]bool{}
	if procs, err := p.snapshot(); err == nil {
		for pid, info := range procs {
			if info.image != "system" && p.own(procs, pid) && p.hasNeedle(pid) {
				p.baseline[pid] = true
			}
		}
	}
	return p
}

// own 报告 pid 是否是本测试进程的后代（最多向上找 6 层，防环）。
func (p *processTable) own(procs map[uint32]procInfo, pid uint32) bool {
	for range 6 {
		if pid == 0 {
			return false
		}
		if pid == p.self {
			return true
		}
		info, ok := procs[pid]
		if !ok {
			return false
		}
		pid = info.ppid
	}
	return false
}

func (p *processTable) hasNeedle(pid uint32) bool {
	cmd, ok := p.commandLn(pid)
	return ok && strings.Contains(cmd, p.needle)
}

// findBrowser 找本次导出新启动的浏览器主进程：映像名匹配、是本测试的后代、命令行带本测试目录、
// 且不带 --type=（带 --type= 的是它的子进程）。
func (p *processTable) findBrowser(ctx context.Context, image string) (uint32, bool) {
	want := strings.ToLower(image)
	return p.find(ctx,
		func(pid uint32, info procInfo, procs map[uint32]procInfo) bool {
			return info.image == want && p.own(procs, pid) && !p.baseline[pid]
		},
		func(_ uint32, _ procInfo, _ map[uint32]procInfo, cmd string) bool {
			return strings.Contains(cmd, p.needle) && !strings.Contains(cmd, "--type=")
		})
}

// findChild 找浏览器主进程 parent 的指定类型子进程（--type=<kind>），同样要求带本测试目录。
func (p *processTable) findChild(ctx context.Context, parent uint32, kind string) (uint32, bool) {
	return p.find(ctx,
		func(_ uint32, info procInfo, _ map[uint32]procInfo) bool {
			return info.ppid == parent
		},
		func(_ uint32, _ procInfo, _ map[uint32]procInfo, cmd string) bool {
			return strings.Contains(cmd, p.needle) && strings.Contains(cmd, "--type="+kind)
		})
}

// find 轮询进程表直到 pred 命中或 ctx 结束。每轮只读一次快照，先经 preFilter 排除非候选进程后再读命令行。
func (p *processTable) find(ctx context.Context, preFilter func(pid uint32, info procInfo, procs map[uint32]procInfo) bool, pred func(pid uint32, info procInfo, procs map[uint32]procInfo, cmd string) bool) (uint32, bool) {
	for {
		if ctx.Err() != nil {
			return 0, false
		}
		if procs, err := p.snapshot(); err == nil {
			for pid, info := range procs {
				if pid == p.self || p.baseline[pid] || info.image == "system" {
					continue
				}
				if preFilter != nil && !preFilter(pid, info, procs) {
					continue
				}
				if cmd, ok := p.commandLn(pid); ok && pred(pid, info, procs, cmd) {
					return pid, true
				}
			}
		}
		if p.sleep(ctx, 40*time.Millisecond) != nil {
			return 0, false
		}
	}
}

// terminateProcess 结束一个进程。它已经自己退出时不算错误。
func terminateProcess(pid uint32) error {
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("打开进程 %d 失败: %w", pid, err)
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err == nil && code != stillActive {
		return nil
	}
	return windows.TerminateProcess(h, 1)
}

// stillActive 是 GetExitCodeProcess 对“尚未退出”的进程给出的值（STILL_ACTIVE）。
const stillActive = 259

// 注入结果的几种结局。只有“已注入”才算注入成功；其余都要让测试明确判无效，不能算通过。
const (
	injectDone   = "已注入"
	injectEarly  = "导出在找到目标进程前结束，未注入"
	injectBudget = "在时限内没有找到目标进程，未注入"
	injectKilled = "目标进程结束失败，未注入"
)

type injectOutcome struct {
	killed []uint32
	reason string
	err    error
}

// injector 在一次导出期间找到并终止本测试自己的一个浏览器子进程。
// 依赖都做成可替换的，便于不用真实浏览器就能测它的结局分支。
// kind 为空表示终止浏览器主进程本身（Legacy 路线的浏览器被外部结束时用）。
type injector struct {
	finder    processFinder
	browser   string // 浏览器主进程的映像名
	kind      string // 要终止的子进程类型（--type= 后面的那一段）
	readyKind string // 可选：先等这个类型的子进程出现再动手（例如 renderer，说明页面已在加载）
	kill      func(uint32) error
	wait      func(ctx context.Context) error // 两次尝试之间的等待，默认 100 ms
}

type processFinder interface {
	findBrowser(ctx context.Context, image string) (uint32, bool)
	findChild(ctx context.Context, parent uint32, kind string) (uint32, bool)
}

func (in *injector) run(ctx context.Context, done <-chan struct{}, maxKills int) injectOutcome {
	out := injectOutcome{}
	if in.wait == nil {
		in.wait = func(ctx context.Context) error { return sleepCtx(ctx, 100*time.Millisecond) }
	}
	for len(out.killed) < maxKills {
		select {
		case <-done:
			out.reason = injectEarly
			return out
		case <-ctx.Done():
			out.reason, out.err = injectBudget, ctx.Err()
			return out
		default:
		}
		browserPID, ok := in.finder.findBrowser(ctx, in.browser)
		target := browserPID
		if ok && in.readyKind != "" {
			// 页面子进程出现之前，宿主可能还没挂上进程失败事件；那时终止进程，产品观察不到，
			// 注入等于没发生。所以先等到就绪信号。
			_, ok = in.finder.findChild(ctx, browserPID, in.readyKind)
		}
		if ok && in.kind != "" {
			target, ok = in.finder.findChild(ctx, browserPID, in.kind)
		}
		if !ok {
			// find* 只在 ctx 结束时返回 false；导出恰好同时结束则按未注入处理。
			select {
			case <-done:
				out.reason = injectEarly
			default:
				out.reason, out.err = injectBudget, ctx.Err()
			}
			return out
		}
		if err := in.kill(target); err != nil {
			out.reason, out.err = injectKilled, err
			return out
		}
		out.killed = append(out.killed, target)
		if in.wait(ctx) != nil {
			out.reason, out.err = injectBudget, ctx.Err()
			return out
		}
	}
	out.reason = injectDone
	return out
}

// ---------- 夹具单测（不启动任何进程） ----------

// 结果只有一个所有者：导出先结束时，多个观察方都能拿到同一个结果，没有人能把它取走。
func TestFixtureExportResultHasSingleOwner(t *testing.T) {
	sentinel := errors.New("导出失败样例")
	before := runtime.NumGoroutine()
	run := startExport(func(_ context.Context, logf func(string)) (ExportReport, error) {
		logf("日志一")
		time.Sleep(20 * time.Millisecond)
		return ExportReport{ElapsedMS: 7}, sentinel
	})
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err, _ := run.Result()
			errs[i] = err
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if !errors.Is(err, sentinel) {
			t.Fatalf("观察方 %d 没拿到导出结果: %v", i, err)
		}
	}
	report, err, logs := run.Result()
	if !errors.Is(err, sentinel) || report.ElapsedMS != 7 || strings.Join(logs, "|") != "日志一" {
		t.Fatalf("重复读取应得到同一份结果: %+v %v %v", report, err, logs)
	}
	// 导出 goroutine 已经退出，不泄漏。
	deadline := time.Now().Add(2 * time.Second)
	for runtime.NumGoroutine() > before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n := runtime.NumGoroutine(); n > before {
		t.Fatalf("导出结束后泄漏 goroutine: 之前 %d，之后 %d", before, n)
	}
}

// 认领规则：必须是本测试进程的后代、命令行带本测试目录；主进程不带 --type=，子进程的父进程和类型都要对上。
func TestFixtureProcessTableOwnsOnlyOwnDescendants(t *testing.T) {
	procs := map[uint32]procInfo{
		10: {pid: 10, image: "export.test.exe"},
		11: {pid: 11, ppid: 10, image: "export.test.exe"},     // 工作进程
		12: {pid: 12, ppid: 11, image: "msedgewebview2.exe"},  // 浏览器主进程
		13: {pid: 13, ppid: 12, image: "msedgewebview2.exe"},  // GPU 子进程
		14: {pid: 14, ppid: 12, image: "msedgewebview2.exe"},  // 渲染子进程
		15: {pid: 15, ppid: 900, image: "msedgewebview2.exe"}, // 用户自己的浏览器
		16: {pid: 16, ppid: 11, image: "msedgewebview2.exe"},  // 本测试的后代，但目录不是本测试的
		17: {pid: 17, ppid: 12, image: "msedge.exe"},          // 映像名不符
	}
	cmds := map[uint32]string{
		11: `export.test.exe --worker C:\t\job-1\req.json`,
		12: `msedgewebview2.exe --embedded-browser-webview=1 --user-data-dir="C:\t\job-1\webview-profile"`,
		13: `msedgewebview2.exe --type=gpu-process --user-data-dir="C:\t\job-1\webview-profile"`,
		14: `msedgewebview2.exe --type=renderer --user-data-dir="C:\t\job-1\webview-profile"`,
		15: `msedgewebview2.exe --user-data-dir="C:\Users\x\AppData\Local\X" --type=gpu-process`,
		16: `msedgewebview2.exe --user-data-dir="C:\other\job-9\webview-profile"`,
	}
	p := &processTable{self: 10, needle: `C:\t\job-1`, baseline: map[uint32]bool{},
		snapshot:  func() (map[uint32]procInfo, error) { return procs, nil },
		commandLn: func(pid uint32) (string, bool) { c, ok := cmds[pid]; return c, ok },
		sleep:     func(context.Context, time.Duration) error { return nil }}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()

	if pid, ok := p.findBrowser(ctx, "msedgewebview2.exe"); !ok || pid != 12 {
		t.Fatalf("应只认领本测试的浏览器主进程 12: pid=%d ok=%v", pid, ok)
	}
	if _, ok := p.findChild(ctx, 12, "gpu-process"); !ok {
		t.Fatal("应找到浏览器 12 的 GPU 子进程")
	}
	if pid, ok := p.findChild(ctx, 12, "renderer"); !ok || pid != 14 {
		t.Fatalf("应按类型找到渲染子进程 14: pid=%d ok=%v", pid, ok)
	}
	// 用户的浏览器 15 不是本测试的后代；即使把它的父进程伪造成本测试，目录不符也不认。
	procs[15] = procInfo{pid: 15, ppid: 11, image: "msedgewebview2.exe"}
	if pid, _ := p.findChild(ctx, 11, "gpu-process"); pid != 0 {
		t.Fatalf("目录不是本测试的进程不得被认领: %d", pid)
	}
	// 主进程不能是带 --type= 的子进程。
	procs[12], cmds[12] = procInfo{pid: 12, ppid: 11, image: "msedgewebview2.exe"}, `msedgewebview2.exe --type=gpu-process --user-data-dir="C:\t\job-1\x"`
	if pid, ok := p.findBrowser(ctx, "msedgewebview2.exe"); ok {
		t.Fatalf("带 --type= 的进程不是浏览器主进程: %d", pid)
	}
	// 已经存在的候选不认领。
	p.baseline[13] = true
	if pid, ok := p.findChild(ctx, 12, "gpu-process"); ok {
		t.Fatalf("构造前已存在的进程不得被认领: %d", pid)
	}
}

// 中文路径下的 realCommandLine 不得按 UTF-16 码元数错误截断 UTF-8 字节串，且 find() 不得读取无关进程的命令行。
func TestFixtureRealCommandLineCJKNotTruncatedAndPreFilter(t *testing.T) {
	want := windows.UTF16PtrToString(windows.GetCommandLine())
	got, ok := realCommandLine(uint32(os.Getpid()))
	if !ok {
		t.Fatal("realCommandLine(self) failed")
	}
	if got != want {
		t.Fatalf("realCommandLine 截断或损坏命令行:\ngot  (%d B)=%q\nwant (%d B)=%q", len(got), got, len(want), want)
	}
	// 确认 findBrowser 在预过滤阶段就跳过非本测试后代与非目标映像进程，不调用 commandLn。
	procs := map[uint32]procInfo{
		10: {pid: 10, image: "export.test.exe"},
		11: {pid: 11, ppid: 10, image: "export.test.exe"},
		12: {pid: 12, ppid: 11, image: "msedgewebview2.exe"},
		99: {pid: 99, ppid: 1, image: "unrelated.exe"},
		98: {pid: 98, ppid: 900, image: "msedgewebview2.exe"},
	}
	queried := map[uint32]bool{}
	p := &processTable{
		self: 10, needle: `C:\t\job-1`, baseline: map[uint32]bool{},
		snapshot: func() (map[uint32]procInfo, error) { return procs, nil },
		commandLn: func(pid uint32) (string, bool) {
			queried[pid] = true
			if pid == 12 {
				return `msedgewebview2.exe --user-data-dir="C:\t\job-1\webview-profile"`, true
			}
			return "", false
		},
		sleep: func(context.Context, time.Duration) error { return nil },
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if pid, ok := p.findBrowser(ctx, "msedgewebview2.exe"); !ok || pid != 12 {
		t.Fatalf("findBrowser failed: pid=%d ok=%v", pid, ok)
	}
	if queried[99] || queried[98] || queried[11] {
		t.Fatalf("find() 不得对无关或非目标映像进程调用 commandLn: queried=%v", queried)
	}
}

func TestFixtureInjectorOutcomes(t *testing.T) {
	noWait := func(context.Context) error { return nil }

	t.Run("export-finished-first", func(t *testing.T) {
		done := make(chan struct{})
		close(done)
		start := time.Now()
		out := (&injector{finder: fixedFinder{found: true, browser: 12, child: 13}, kill: func(uint32) error { return nil }, wait: noWait}).
			run(context.Background(), done, 1)
		if out.reason != injectEarly || len(out.killed) != 0 || time.Since(start) > time.Second {
			t.Fatalf("导出已结束就不得再找进程: %+v 耗时 %v", out, time.Since(start))
		}
	})
	t.Run("budget-exhausted", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
		defer cancel()
		// 找不到时 find* 只在 ctx 结束时返回 false。
		out := (&injector{finder: fixedFinder{}, kill: func(uint32) error { return nil }, wait: noWait}).
			run(ctx, make(chan struct{}), 1)
		if out.reason != injectBudget || !errors.Is(out.err, context.DeadlineExceeded) {
			t.Fatalf("时限内找不到应记预算耗尽: %+v", out)
		}
	})
	t.Run("kill-failure-stops", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		killErr := errors.New("拒绝访问")
		calls := 0
		out := (&injector{finder: fixedFinder{found: true, browser: 12, child: 13}, kill: func(uint32) error { calls++; return killErr }, wait: noWait}).
			run(ctx, make(chan struct{}), 3)
		if out.reason != injectKilled || !errors.Is(out.err, killErr) || calls != 1 || len(out.killed) != 0 {
			t.Fatalf("终止失败应立即停止并带出原因: %+v calls=%d", out, calls)
		}
	})
	t.Run("kills-up-to-limit", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		var killed []uint32
		next := uint32(20)
		in := &injector{finder: seqFinder{browser: 12, next: &next}, kind: "gpu-process", kill: func(pid uint32) error { killed = append(killed, pid); return nil }, wait: noWait}
		out := in.run(ctx, make(chan struct{}), 3)
		if out.reason != injectDone || len(killed) != 3 || killed[0] != 20 || killed[2] != 22 {
			t.Fatalf("应按上限终止 3 次: %+v killed=%v", out, killed)
		}
	})
	t.Run("cancel-stops", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		out := (&injector{finder: fixedFinder{}, kill: func(uint32) error { return nil }, wait: noWait}).
			run(ctx, make(chan struct{}), 1)
		if out.reason != injectBudget || !errors.Is(out.err, context.Canceled) {
			t.Fatalf("取消后应立即结束: %+v", out)
		}
	})
}

// fixedFinder 永远返回同一个结果；found 为假时等 ctx 结束再返回 false（和真实实现一致）。
type fixedFinder struct {
	browser, child uint32
	found          bool
}

func (f fixedFinder) findBrowser(ctx context.Context, image string) (uint32, bool) {
	if !f.found {
		<-ctx.Done()
		return 0, false
	}
	return f.browser, true
}

func (f fixedFinder) findChild(ctx context.Context, parent uint32, kind string) (uint32, bool) {
	if !f.found {
		<-ctx.Done()
		return 0, false
	}
	return f.child, true
}

// seqFinder 每次给出下一个 PID，模拟浏览器不断重启子进程。
type seqFinder struct {
	browser uint32
	next    *uint32
}

func (s seqFinder) findBrowser(ctx context.Context, image string) (uint32, bool) {
	return s.browser, true
}
func (s seqFinder) findChild(ctx context.Context, parent uint32, kind string) (uint32, bool) {
	pid := *s.next
	*s.next++
	return pid, true
}

// ---------- 真实故障注入（按需开启） ----------

const faultMarker = "GPUMARK"

func faultMarkdown() string {
	var md strings.Builder
	md.WriteString("# 进程故障注入\n\n")
	for i := 1; i <= 120; i++ {
		fmt.Fprintf(&md, "\n公式 %d：$x^{%d} + \\frac{a_{%d}}{b+%d} = \\sum_{k=1}^{n} k^{%d}$ %s%03d。\n", i, i, i, i, i, faultMarker, i)
	}
	return md.String()
}

// 故障注入的总时限。到点即判失败，绝不无限等。
const faultBudget = 240 * time.Second

// diagOf 取报告里指定代码的诊断。
func diagOf(report ExportReport, code string) (ContentDiagnostic, bool) {
	for _, d := range report.Diagnostics {
		if d.Code == code {
			return d, true
		}
	}
	return ContentDiagnostic{}, false
}

// 目标位置已有文件时，导出在启动浏览器之前就拒绝，旧文件一个字节都不动。
// 这是“既有成品不被破坏”的第一道保证，不需要真实浏览器就能验证。
func TestExistingOutputIsNeverTouched(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	out := filepath.Join(dir, "existing.pdf")
	sentinel := []byte("以前生成的成品")
	if err := os.WriteFile(out, sentinel, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := PrintHTML(context.Background(), dir, "<html><body>x</body></html>", out, "", EngineWebView2, true, nil)
	if err == nil || !strings.Contains(err.Error(), "暂存输出必须是新文件") {
		t.Fatalf("目标位置已有文件时应拒绝导出: %v", err)
	}
	if got, readErr := os.ReadFile(out); readErr != nil || string(got) != string(sentinel) {
		t.Fatalf("既有成品被破坏: readErr=%v content=%q", readErr, got)
	}
}

// 真实故障注入：终止本测试自己启动的 WebView2 的 GPU 进程，导出应照常完成；
// 报告里记一条 info（恢复过，但不是内容风险）。按需开启，常规单测不依赖进程时序。
func TestWebView2GPUProcessExitRecovery(t *testing.T) {
	if os.Getenv("LIT_EXPORT_FAULT_INJECTION") != "1" {
		t.Skip("set LIT_EXPORT_FAULT_INJECTION=1 for a real GPU-process fault injection")
	}
	requireWebView2(t)
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	html := render.Build(faultMarkdown(), render.Options{})
	out := filepath.Join(dir, "gpu-exit.pdf")
	ctx, cancel := context.WithTimeout(context.Background(), faultBudget)
	defer cancel()
	run := startExportCtx(ctx, func(ctx context.Context, logf func(string)) (ExportReport, error) {
		return PrintHTML(ctx, dir, html, out, "", EngineWebView2, true, logf)
	})
	table := newProcessTable(uint32(os.Getpid()), dir)
	// 等页面渲染进程出现再结束 GPU 进程：太早结束时宿主还没挂上进程失败事件，产品观察不到这次退出。
	out1 := (&injector{finder: table, browser: "msedgewebview2.exe", readyKind: "renderer", kind: "gpu-process", kill: terminateProcess}).run(ctx, run.done, 1)
	report, err, logs := run.Result()
	for _, l := range logs {
		t.Logf("导出日志: %s", l)
	}
	if out1.reason != injectDone {
		t.Fatalf("故障未注入（%s），本次验收无效", out1.reason)
	}
	t.Logf("已终止本次任务的 GPU 进程 pid=%v", out1.killed)
	if err != nil {
		t.Fatalf("GPU 进程退出后导出被中止: %v", err)
	}
	text, err := pdftext.ExtractText(out)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(text, faultMarker); got != 120 {
		t.Fatalf("故障注入后的 PDF 内容不完整: %s x%d", faultMarker, got)
	}
	// 恢复不是无条件的成功：报告里必须有据可查，级别是 info，不是 warning，也不是阻断。
	diag, ok := diagOf(report, "webview2_gpu_exit_recovered")
	if !ok || diag.Severity != "info" || diag.Count < 1 {
		t.Fatalf("GPU 进程退出后应记 info 诊断: ok=%v %+v", ok, diag)
	}
	if d, ok := diagOf(report, "engine_failed"); ok {
		t.Fatalf("导出成功时不得记引擎故障: %+v", d)
	}
	// 日志里也要有据可查：结构化行记下这次 GPU 进程退出（fatal=false）；
	// info 文案进导出日志——界面卡片不列 info，命令行输出和界面日志靠这一行才看得到。
	joined := strings.Join(logs, "\n")
	if !strings.Contains(joined, "webview2_process_failed kind=GPU进程") || !strings.Contains(joined, "fatal=false") {
		t.Fatalf("GPU 进程退出应留下结构化日志（fatal=false）:\n%s", joined)
	}
	if !strings.Contains(joined, diag.Summary) {
		t.Fatalf("GPU 恢复的 info 文案应写进导出日志:\n%s", joined)
	}
}

// 真实故障注入：结构化的进程诊断行不得经“警告”闭包发出。打印函数拿到的日志函数是 warn 闭包，
// 从那里写会把 info 级的事实（GPU 进程退出后已恢复）显示成警告、塞进警告列表。这些行应随统计返回
// （htmlPrintStats.DiagLines），由 executeWorker 按 info 写出。
func TestWebView2DiagLinesAreNotWarnings(t *testing.T) {
	if os.Getenv("LIT_EXPORT_FAULT_INJECTION") != "1" {
		t.Skip("set LIT_EXPORT_FAULT_INJECTION=1 for a real GPU-process fault injection")
	}
	requireWebView2(t)
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	html := render.Build(faultMarkdown(), render.Options{})
	out := filepath.Join(dir, "diag-lines.pdf")
	ctx, cancel := context.WithTimeout(context.Background(), faultBudget)
	defer cancel()
	var mu sync.Mutex
	var warned []string
	var diagLines []string
	run := startExportCtx(ctx, func(ctx context.Context, _ func(string)) (ExportReport, error) {
		ps, err := printWebView2(ctx, workerRequest{Kind: "html", Root: dir, WorkDir: dir, OutPDF: out, Footer: true,
			Options: MarkdownOptions{Engine: EngineWebView2}}, html, func(s string) {
			mu.Lock()
			warned = append(warned, s)
			mu.Unlock()
		})
		diagLines = ps.DiagLines
		return ExportReport{Engine: EngineWebView2}, err
	})
	table := newProcessTable(uint32(os.Getpid()), dir)
	res := (&injector{finder: table, browser: "msedgewebview2.exe", readyKind: "renderer", kind: "gpu-process", kill: terminateProcess}).run(ctx, run.done, 1)
	_, err, _ := run.Result()
	if res.reason != injectDone {
		t.Fatalf("故障未注入（%s），本次验收无效", res.reason)
	}
	if err != nil {
		t.Fatalf("GPU 进程退出后导出被中止: %v", err)
	}
	joined := strings.Join(diagLines, "\n")
	if !strings.Contains(joined, "webview2_process_failed kind=GPU进程") || !strings.Contains(joined, "fatal=false") {
		t.Fatalf("结构化诊断行应随统计返回:\n%s", joined)
	}
	mu.Lock()
	bad := strings.Join(warned, "\n")
	mu.Unlock()
	if strings.Contains(bad, "webview2_process_failed") || strings.Contains(bad, "GPU 进程退出") {
		t.Fatalf("结构化诊断行和 GPU 恢复的 info 不得经“警告”闭包发出:\n%s", bad)
	}
}

// 真实故障注入：渲染进程或浏览器进程在运行中退出，导出必须阻断——
// 没有成品、目标位置的旧文件逐字节不变、报告记阻断诊断、错误以事实开头；连续两次都如此。
func TestWebView2FatalProcessExitBlocksExport(t *testing.T) {
	if os.Getenv("LIT_EXPORT_FAULT_INJECTION") != "1" {
		t.Skip("set LIT_EXPORT_FAULT_INJECTION=1 for a real process fault injection")
	}
	requireWebView2(t)
	for _, tc := range []struct{ kind, name string }{
		{"renderer", "渲染进程"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("TEMP", dir)
			t.Setenv("TMP", dir)
			html := render.Build(faultMarkdown(), render.Options{})
			out := filepath.Join(dir, tc.kind+".pdf")
			for round := 1; round <= 2; round++ {
				ctx, cancel := context.WithTimeout(context.Background(), faultBudget)
				// 目标位置必须事先不存在（已存在时产品会直接拒绝，见 TestExistingOutputIsNeverTouched）。
				if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
					t.Fatalf("第%d轮：目标位置不应事先存在: %v", round, statErr)
				}
				run := startExportCtx(ctx, func(ctx context.Context, logf func(string)) (ExportReport, error) {
					return PrintHTML(ctx, dir, html, out, "", EngineWebView2, true, logf)
				})
				table := newProcessTable(uint32(os.Getpid()), dir)
				res := (&injector{finder: table, browser: "msedgewebview2.exe", kind: tc.kind, kill: terminateProcess}).run(ctx, run.done, 1)
				report, err, logs := run.Result()
				cancel()
				for _, l := range logs {
					t.Logf("第%d轮导出日志: %s", round, l)
				}
				if res.reason != injectDone {
					t.Fatalf("第%d轮故障未注入（%s），本次验收无效", round, res.reason)
				}
				assertBlockedExport(t, round, out, report, err, logs, tc.name)
			}
		})
	}
}

// assertBlockedExport 断言一次“引擎进程退出”的导出被干净地阻断：有说明、报告记阻断、
// 目标位置没有新文件、任务目录没有暂存 PDF。
func assertBlockedExport(t *testing.T, round int, out string, report ExportReport, err error, logs []string, wantKind string) {
	t.Helper()
	if err == nil {
		t.Fatalf("第%d轮：进程退出后导出不得成功", round)
	}
	msg := err.Error()
	if !strings.Contains(msg, engineFailureGuidance) {
		t.Fatalf("第%d轮：错误应给出处置建议: %v", round, err)
	}
	if strings.HasPrefix(msg, "context canceled") || msg == context.Canceled.Error() {
		t.Fatalf("第%d轮：不得只剩 context canceled", round)
	}
	// 不发布残缺成品：目标位置不得出现任何文件。
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("第%d轮：导出被阻断后目标位置出现了文件: %v", round, statErr)
	}
	// 报告按阻断记，界面不会显示成成功。
	if d, ok := diagOf(report, "engine_failed"); !ok || d.Severity != "blocking" {
		t.Fatalf("第%d轮：报告应含阻断的 engine_failed 诊断: ok=%v %+v", round, ok, d)
	}
	// 结束进程的时刻不同，会落到两种已确认的时序之一，错误和结构化日志必须对得上：
	//   进程退出事件先到 → 事实写明进程类型，留 webview2_process_failed 行（含枚举值、阶段、浏览器进程号；
	//                      取不到的原因和退出码照实记 unknown）；
	//   导航失败先到     → 此时没有进程退出事件可引用，事实只写“页面导航失败（状态码 N）”，留 webview2_navigation_failed 行。
	joined := strings.Join(logs, "\n")
	byProcess := strings.Contains(msg, wantKind) && strings.Contains(joined, "webview2_process_failed kind="+wantKind)
	byNavigation := strings.Contains(msg, "页面导航失败（状态码") && strings.Contains(joined, "webview2_navigation_failed status=")
	switch {
	case byProcess:
		for _, want := range []string{"kind_code=", "stage=", "browser_pid=", "fatal=true", "reason=unknown", "exit_code=unknown"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("第%d轮：结构化的进程退出日志缺少 %q:\n%s", round, want, joined)
			}
		}
		t.Logf("第%d轮：时序 = 进程退出事件先到", round)
	case byNavigation:
		t.Logf("第%d轮：时序 = 页面导航失败先到（没有进程退出事件可引用）", round)
	default:
		t.Fatalf("第%d轮：错误与日志应对应两种已确认的时序之一（进程退出 / 页面导航失败）:\n错误: %v\n日志:\n%s", round, err, joined)
	}
	// 任务目录里不留暂存 PDF。
	left, _ := filepath.Glob(filepath.Join(os.TempDir(), "literature-export-jobs-v1", "*", "*.pdf"))
	if len(left) > 0 {
		t.Fatalf("第%d轮：任务目录残留暂存 PDF: %v", round, left)
	}
}

// 真实故障注入（Legacy）：打印中途结束本测试自己启动的无头浏览器，导出必须阻断，
// 错误以事实开头而不是只剩 context canceled，既有成品不被破坏。
func TestLegacyBrowserKilledBlocksExport(t *testing.T) {
	if os.Getenv("LIT_EXPORT_FAULT_INJECTION") != "1" {
		t.Skip("set LIT_EXPORT_FAULT_INJECTION=1 for a real process fault injection")
	}
	browser, err := FindBrowser()
	if err != nil {
		t.Skipf("没有可用的 Chromium 系浏览器: %v", err)
	}
	dir := t.TempDir()
	t.Setenv("TEMP", dir)
	t.Setenv("TMP", dir)
	html := render.Build(faultMarkdown(), render.Options{})
	out := filepath.Join(dir, "legacy-killed.pdf")
	ctx, cancel := context.WithTimeout(context.Background(), faultBudget)
	defer cancel()
	run := startExportCtx(ctx, func(ctx context.Context, logf func(string)) (ExportReport, error) {
		return PrintHTML(ctx, dir, html, out, "", EngineLegacy, true, logf)
	})
	table := newProcessTable(uint32(os.Getpid()), dir)
	// 等页面开始渲染（出现渲染子进程）再结束浏览器主进程：这样落的是“运行中退出”，
	// 而不是启动失败（启动失败走另一条既有的重试路径）。
	browserPID, ok := table.findBrowser(ctx, filepath.Base(browser))
	if !ok {
		t.Fatalf("导出结束前没有等到本任务的浏览器主进程，故障未注入，本次验收无效")
	}
	if _, ok := table.findChild(ctx, browserPID, "renderer"); !ok {
		t.Fatalf("导出结束前没有等到页面渲染进程，故障未注入，本次验收无效")
	}
	if err := terminateProcess(browserPID); err != nil {
		t.Fatalf("故障未注入: %v", err)
	}
	t.Logf("已终止本次任务的浏览器主进程 pid=%d", browserPID)
	report, err, logs := run.Result()
	for _, l := range logs {
		t.Logf("导出日志: %s", l)
	}
	if err == nil {
		t.Fatal("浏览器主进程被结束后导出不得成功")
	}
	// 结束浏览器主进程的时刻不同，会落到两种已确认的时序之一：调试连接已经建立（打印完成前中止），
	// 或者还没建立（启动阶段中断）。两种都必须以事实开头、带处置建议，而不是只剩 chromedp 的原始错误。
	msg := err.Error()
	switch {
	case strings.HasPrefix(msg, legacyExitedFact):
		t.Logf("时序 = 调试连接已建立，浏览器在打印完成前中止")
	case strings.HasPrefix(msg, legacyStartupLostFact):
		t.Logf("时序 = 调试连接尚未建立，浏览器在启动阶段中断")
	default:
		t.Fatalf("错误应以已确认的事实开头并给出处置建议，而不是只剩原始错误: %v", err)
	}
	if !strings.Contains(msg, engineFailureGuidance) {
		t.Fatalf("错误应给出处置建议: %v", err)
	}
	// 命令行和界面拿到的是经工人进程 JSON 传回的文本：这里走同一条编码路径，再把原文写进日志文件，
	// 供人核对中文系统信息是否可读。是否出现中文取决于系统语言，所以不对文字做断言，只保证传回后是合法 UTF-8、
	// 事实开头还在、长度有上限。
	b, err := json.Marshal(workerEvent{Type: "result", Error: msg})
	if err != nil {
		t.Fatal(err)
	}
	var crossed workerEvent
	if err := json.Unmarshal(b, &crossed); err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(crossed.Error) {
		t.Fatalf("跨进程后的错误文本应是合法 UTF-8（无效字节已替换）: %q", crossed.Error)
	}
	if !strings.HasPrefix(crossed.Error, legacyExitedFact) && !strings.HasPrefix(crossed.Error, legacyStartupLostFact) {
		t.Fatalf("跨进程后错误文本仍应以事实开头: %q", crossed.Error)
	}
	if len(crossed.Error) > 8<<10 {
		t.Fatalf("引擎故障文本 %d 字节，超过 8 KiB 上限", len(crossed.Error))
	}
	t.Logf("引擎故障文本（跨进程后 %d 字节）:\n%s", len(crossed.Error), crossed.Error)
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Fatalf("导出被阻断后目标位置出现了文件: %v", statErr)
	}
	if d, ok := diagOf(report, "engine_failed"); !ok || d.Severity != "blocking" {
		t.Fatalf("报告应含阻断的 engine_failed 诊断: ok=%v %+v", ok, d)
	}
	left, _ := filepath.Glob(filepath.Join(dir, "literature-export-jobs-v1", "*", "*.pdf"))
	if len(left) > 0 {
		t.Fatalf("任务目录残留暂存 PDF: %v", left)
	}
}

// WebView2 页面导航失败：按引擎故障报告，只陈述状态码，不断言是哪个进程；
// 不进既有的启动类重试名单；其它原因原样返回。
func TestNavigationFailedIsEngineFailure(t *testing.T) {
	err := describeEngineFailure(error(&navigationFailedError{status: 9}))
	msg := err.Error()
	if !strings.HasPrefix(msg, "WebView2 页面导航失败（状态码 9），已中止本次导出（阶段：navigate，未生成本次 PDF）。"+engineFailureGuidance) {
		t.Fatalf("导航失败应以事实和处置建议开头:\n%s", msg)
	}
	if strings.Contains(msg, "渲染进程") {
		t.Fatalf("没有进程退出的证据时不得断言是渲染进程: %s", msg)
	}
	diag, ok := engineFailureDiagnostic(err)
	if !ok || diag.Code != "engine_failed" || diag.Severity != "blocking" || !strings.Contains(diag.Summary, "状态码 9") {
		t.Fatalf("应归为阻断的引擎故障并带状态码: %+v ok=%v", diag, ok)
	}
	if strings.Count(diag.Summary, "未生成本次 PDF") != 1 {
		t.Fatalf("导航失败诊断文案不得重复拼接“未生成本次 PDF”: %s", diag.Summary)
	}
	rec := BuildFailureRecord(EngineWebView2, "task-nav", err, ExportReport{Engine: EngineWebView2}, nil, 1, 0, false, false)
	if rec.Stage != "navigate" || rec.ErrorCode != "status=9" || rec.ErrorSource != "WebView2.NavigationCompleted" {
		t.Fatalf("WebView2 导航失败结构化字段不符: %+v", rec)
	}
	if isBrowserStartupMessage(msg) {
		t.Fatal("不得把导航失败算进既有的启动类重试名单")
	}
	other := describeEngineFailure(context.Canceled)
	if _, ok := engineFailureDiagnostic(other); ok || other != context.Canceled {
		t.Fatal("用户取消不得被包装成引擎故障")
	}
}

func TestWebView2HandleProcessFailedClosingVsActive(t *testing.T) {
	host := &wv2Host{browserID: 4321}
	host.setStage("print")

	var failures []error
	onFailure := func(err error) { failures = append(failures, err) }

	// 活动期间 GPU 进程退出：累计 GPU 退出次数与诊断行，但不触发 onFailure 中止
	host.handleProcessFailed(fakeProcessFailedArgs(uint32(edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED), 0), onFailure)
	if host.gpuExitCount() != 1 || len(host.processFailedLines()) != 1 || len(failures) != 0 {
		t.Fatalf("active GPU exit state mismatch: gpu=%d lines=%v failures=%v", host.gpuExitCount(), host.processFailedLines(), failures)
	}

	// closing=true 收尾期间：无论是 GPU 还是非 GPU 退出都必须直接忽略，不得污染统计或轨迹
	host.closing = true
	host.handleProcessFailed(fakeProcessFailedArgs(uint32(edge.COREWEBVIEW2_PROCESS_FAILED_KIND_GPU_PROCESS_EXITED), 0), onFailure)
	host.handleProcessFailed(fakeProcessFailedArgs(uint32(edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED), 0), onFailure)
	if host.gpuExitCount() != 1 || len(host.processFailedLines()) != 1 || len(failures) != 0 {
		t.Fatalf("closing=true 期间迟到 ProcessFailed 不得污染 GPU 计数或轨迹: gpu=%d lines=%v failures=%v", host.gpuExitCount(), host.processFailedLines(), failures)
	}

	// 活动期间非 GPU 退出：记入诊断轨迹并回调中止导出
	host.closing = false
	host.handleProcessFailed(fakeProcessFailedArgs(uint32(edge.COREWEBVIEW2_PROCESS_FAILED_KIND_RENDER_PROCESS_EXITED), 0), onFailure)
	if len(failures) != 1 || len(host.processFailedLines()) != 2 {
		t.Fatalf("active render exit should trigger onFailure and record trace: failures=%v lines=%v", failures, host.processFailedLines())
	}

	// finishWebView2Print 在等待打印协程超时的退化场景下（printErr = context.Cause(ctx)）仍须收集 GPUExits、DiagLines 并包装引擎事实
	ctx, cancelCause := context.WithCancelCause(context.Background())
	cancelCause(failures[0])
	stats, finErr := finishWebView2Print(ctx, htmlPrintStats{}, context.Cause(ctx), host)
	if stats.GPUExits != 1 || len(stats.DiagLines) != 2 {
		t.Fatalf("finishWebView2Print 未采集完整诊断: stats=%+v", stats)
	}
	if finErr == nil || !strings.Contains(finErr.Error(), "WebView2 渲染进程异常退出") {
		t.Fatalf("finishWebView2Print 应经过 describeEngineFailure 包装事实: err=%v", finErr)
	}
}
