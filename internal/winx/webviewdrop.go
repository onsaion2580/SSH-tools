// WebView2 的「允许从外部拖入」开关。
//
// 窗口模式的 WebView2 默认就是允许拖入的，但一旦被关掉（某些运行时/宿主实现里会），
// 资源管理器往窗口里拖文件、文件夹会**完全没有反应**：Chromium 自己的 OLE 拖放目标
// 直接返回 DROPEFFECT_NONE，页面收不到 dragenter/drop，底层的 WM_DROPFILES 也轮不到。
// 所以每次建窗都显式把这个属性置真，并且读写一次做校验。
//
// 这条属性只在 ICoreWebView2Controller4 上（1.0.1185.39 起），
// 该接口的方法表索引固定：3~25 是 Controller，26~27 是 Controller2，
// 28~35 是 Controller3，36 = get_AllowExternalDrop，37 = put_AllowExternalDrop。
package winx

import (
	"syscall"
	"unsafe"
)

// comGUID 对应 Win32 的 GUID 布局
type comGUID struct {
	Data1 uint32
	Data2 uint16
	Data3 uint16
	Data4 [8]byte
}

// IID_ICoreWebView2Controller4 {97D418D5-A426-4E49-A151-E1A10F327D9E}
var iidController4 = comGUID{
	Data1: 0x97D418D5,
	Data2: 0xA426,
	Data3: 0x4E49,
	Data4: [8]byte{0xA1, 0x51, 0xE1, 0xA1, 0x0F, 0x32, 0x7D, 0x9E},
}

const (
	vtblQueryInterface       = 0
	vtblRelease              = 2
	vtblGetAllowExternalDrop = 36
	vtblPutAllowExternalDrop = 37
)

// comCall 调 COM 对象方法表里的第 idx 个方法（0 起，包含 IUnknown 的三个）
func comCall(obj unsafe.Pointer, idx int, args ...uintptr) uintptr {
	if obj == nil {
		return 1 // E_FAIL
	}
	vtbl := *(*unsafe.Pointer)(obj)
	fn := *(*uintptr)(unsafe.Add(vtbl, uintptr(idx)*unsafe.Sizeof(uintptr(0))))
	all := make([]uintptr, 0, len(args)+1)
	all = append(all, uintptr(obj))
	all = append(all, args...)
	r, _, _ := syscall.SyscallN(fn, all...)
	return r
}

// EnableExternalDrop 打开 WebView2 的「允许从外部拖入」，返回是否处于打开状态。
// controller 是 CoreWebView2Controller 的裸指针（见 ControllerOf）。
func EnableExternalDrop(controller unsafe.Pointer) (ok bool) {
	if controller == nil {
		return false
	}
	defer func() {
		if recover() != nil {
			ok = false // 接口布局对不上时宁可当没开，也不能把进程带走
		}
	}()

	var c4 unsafe.Pointer
	if hr := comCall(controller, vtblQueryInterface,
		uintptr(unsafe.Pointer(&iidController4)),
		uintptr(unsafe.Pointer(&c4))); hr != 0 || c4 == nil {
		return false // 运行时太老，没有 Controller4
	}
	defer comCall(c4, vtblRelease)

	var cur int32
	if hr := comCall(c4, vtblGetAllowExternalDrop, uintptr(unsafe.Pointer(&cur))); hr != 0 {
		return false
	}
	if cur != 0 {
		return true // 本来就是开的，不用动
	}
	if hr := comCall(c4, vtblPutAllowExternalDrop, 1); hr != 0 {
		return false
	}
	var now int32
	if hr := comCall(c4, vtblGetAllowExternalDrop, uintptr(unsafe.Pointer(&now))); hr != 0 {
		return false
	}
	return now != 0
}

// 下面这段是「从 webview2.WebView 里把 Controller 指针掏出来」用的内存布局。
// webview2 库没有导出 controller，只能按结构体布局取：
//
//	webview  { hwnd, mainthread, browser(interface{tab,data}) ... }
//	Chromium { hwnd, focusOnInit(bool+padding), controller ... }
type webview2Iface struct {
	tab  unsafe.Pointer
	data unsafe.Pointer
}

type webview2Layout struct {
	hwnd       uintptr
	mainthread uintptr
	browserTab unsafe.Pointer
	browserPtr unsafe.Pointer
}

type chromiumLayout struct {
	hwnd        uintptr
	focusOnInit bool
	pad         [7]byte
	controller  unsafe.Pointer
}

// ControllerOf 取 WebView2 的 CoreWebView2Controller 裸指针，取不到返回 nil。
func ControllerOf(webview any) (p unsafe.Pointer) {
	defer func() {
		if recover() != nil {
			p = nil
		}
	}()
	if webview == nil {
		return nil
	}
	iv := (*webview2Iface)(unsafe.Pointer(&webview))
	if iv.data == nil {
		return nil
	}
	wl := (*webview2Layout)(iv.data)
	if wl.browserPtr == nil {
		return nil
	}
	cl := (*chromiumLayout)(wl.browserPtr)
	return cl.controller
}
