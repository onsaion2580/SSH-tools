// 原生文件拖放（IDropTarget）。
//
// 为什么不用页面的 drag/drop：
// WebView2 把外部拖放转成页面事件时只给 File 对象，文件夹会变成一个 0 字节的「文件」，
// dataTransfer.items 里拿不到 FileSystemEntry，也就读不到真实路径，文件夹根本传不上去。
// 这里直接在窗口上挂自己的 IDropTarget，从 CF_HDROP 里读真实路径（文件和文件夹都有），
// 再交给 Go 侧按本地路径走 SFTP 上传。
package winx

import (
	"fmt"
	"sync"
	"syscall"
	"unsafe"
)

const (
	cfHDrop         = 15
	dvAspectContent = 1
	tymedHGlobal    = 1
	dropeffectCopy  = 1
)

// IID_IDropTarget {00000122-0000-0000-C000-000000000046}
var iidDropTarget = comGUID{
	Data1: 0x00000122,
	Data2: 0x0000,
	Data3: 0x0000,
	Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
}

// IID_IUnknown {00000000-0000-0000-C000-000000000046}
var iidUnknown = comGUID{Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46}}

var (
	modOle32  = syscall.NewLazyDLL("ole32.dll")
	procReg   = modOle32.NewProc("RegisterDragDrop")
	procOleIn = modOle32.NewProc("OleInitialize")
	procRev   = modOle32.NewProc("RevokeDragDrop")
	procRelSt = modOle32.NewProc("ReleaseStgMedium")

	modShell32D = syscall.NewLazyDLL("shell32.dll")
	procDragQ   = modShell32D.NewProc("DragQueryFileW")

	modUser32D = syscall.NewLazyDLL("user32.dll")
	procEnumCh = modUser32D.NewProc("EnumChildWindows")

	dropMu    sync.Mutex
	dropByHwn = map[uintptr]*dropTarget{}
	dropRoots = map[uintptr][]uintptr{}
)

type pointL struct{ X, Y int32 }

type formatEtcW struct {
	cfFormat uint16
	_        [6]byte
	ptd      uintptr
	dwAspect uint32
	lindex   int32
	tymed    uint32
	_        [4]byte
}

type stgMediumW struct {
	tymed   uint32
	_       [4]byte
	hGlobal uintptr
	pUnk    uintptr
}

// dropTarget 就是我们自己的 IDropTarget 实现
type dropTarget struct {
	vtbl    *[7]uintptr
	hwnd    uintptr
	onPaths func([]string)
	onHover func(bool)
}

func newDropTarget(hwnd uintptr, onPaths func([]string), onHover func(bool)) *dropTarget {
	t := &dropTarget{hwnd: hwnd, onPaths: onPaths, onHover: onHover}
	t.vtbl = &[7]uintptr{
		syscall.NewCallback(t.queryInterface),
		syscall.NewCallback(t.addRef),
		syscall.NewCallback(t.release),
		syscall.NewCallback(t.dragEnter),
		syscall.NewCallback(t.dragOver),
		syscall.NewCallback(t.dragLeave),
		syscall.NewCallback(t.drop),
	}
	return t
}

// COM 这三条只需要不为错，窗口活着就一直有效
func (t *dropTarget) queryInterface(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return 0x80004003 // E_POINTER
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = 0
	if riid == 0 {
		return 0x80004003
	}
	guid := (*comGUID)(unsafe.Pointer(riid))
	if *guid != iidUnknown && *guid != iidDropTarget {
		return 0x80004002 // E_NOINTERFACE
	}
	*(*uintptr)(unsafe.Pointer(ppv)) = this
	return 0
}

func (t *dropTarget) addRef(this uintptr) uintptr { return 1 }

func (t *dropTarget) release(this uintptr) uintptr { return 1 }

func (t *dropTarget) dragEnter(this, dataObj, keys, pt, effect uintptr) uintptr {
	if effect != 0 {
		*(*uint32)(unsafe.Pointer(effect)) = dropeffectCopy
	}
	t.hover(true)
	return 0
}
func (t *dropTarget) dragOver(this, keys, pt, effect uintptr) uintptr {
	if effect != 0 {
		*(*uint32)(unsafe.Pointer(effect)) = dropeffectCopy
	}
	return 0
}
func (t *dropTarget) dragLeave(this uintptr) uintptr {
	t.hover(false)
	return 0
}

func (t *dropTarget) drop(this, dataObj, keys, pt, effect uintptr) uintptr {
	if effect != 0 {
		*(*uint32)(unsafe.Pointer(effect)) = dropeffectCopy
	}
	t.hover(false)
	paths := pathsFromDataObject(dataObj)
	if len(paths) > 0 && t.onPaths != nil {
		go t.onPaths(paths) // COM 线程里别干重活
	}
	return 0
}
func (t *dropTarget) hover(on bool) {
	if t.onHover == nil {
		return
	}
	defer func() { recover() }()
	t.onHover(on)
}

// RegisterFileDrop 在该窗口上接管拖放：先把 WebView2（或别的宿主）已注册的拖放目标摘掉，再挂我们的。
// 返回值里带一段诊断信息，出问题时能直接写进日志。
// onPaths 在独立 goroutine 里回调，参数是本地绝对路径（文件或文件夹）。
func RegisterFileDrop(hwnd uintptr, onPaths func([]string), onHover func(bool)) (bool, string) {
	if hwnd == 0 {
		return false, "hwnd=0"
	}
	defer func() { recover() }()
	// RegisterDragDrop 要求调用线程初始化过 OLE；面板窗口跑在自己的线程上，先确保一次
	hrInit, _, _ := procOleIn.Call(0)
	t := newDropTarget(hwnd, onPaths, onHover)
	hrRev, _, _ := procRev.Call(hwnd)
	hr, _, _ := procReg.Call(hwnd, uintptr(unsafe.Pointer(t)))
	msg := fmt.Sprintf("ole=%#x revoke=%#x register=%#x", int32(hrInit), int32(hrRev), int32(hr))
	if int32(hr) != 0 {
		return false, msg
	}
	dropMu.Lock()
	dropByHwn[hwnd] = t
	dropMu.Unlock()
	return true, msg
}

// RegisterFileDropDeep 在父窗口和它所有子窗口上都注册一遍：
// 鼠标下真正接拖放的是 WebView2 自己的子窗口，只挂父窗口是白挂。
func RegisterFileDropDeep(hwnd uintptr, onPaths func([]string), onHover func(bool)) (int, string) {
	n := 0
	msgs := ""
	registered := make([]uintptr, 0, 8)
	if ok, msg := RegisterFileDrop(hwnd, onPaths, onHover); ok {
		n++
		registered = append(registered, hwnd)
		msgs += "self:" + msg + " "
	}
	cb := syscall.NewCallback(func(child, lparam uintptr) uintptr {
		if ok, _ := RegisterFileDrop(child, onPaths, onHover); ok {
			n++
			registered = append(registered, child)
		}
		return 1
	})
	procEnumCh.Call(hwnd, cb, 0)
	dropMu.Lock()
	dropRoots[hwnd] = registered
	dropMu.Unlock()
	return n, msgs
}

// UnregisterFileDropDeep 释放顶层窗口和所有子窗口的 Go 回调引用。
// 即使窗口已经销毁、RevokeDragDrop 返回无效句柄，也必须清掉 map，避免反复开窗后泄漏。
func UnregisterFileDropDeep(hwnd uintptr) {
	dropMu.Lock()
	list := dropRoots[hwnd]
	delete(dropRoots, hwnd)
	for _, child := range list {
		delete(dropByHwn, child)
	}
	dropMu.Unlock()
	for _, child := range list {
		procRev.Call(child)
	}
}

// pathsFromDataObject 从 IDataObject 里取 CF_HDROP 的路径列表
func pathsFromDataObject(dataObj uintptr) (out []string) {
	if dataObj == 0 {
		return nil
	}
	defer func() { recover() }()
	fe := formatEtcW{cfFormat: cfHDrop, dwAspect: dvAspectContent, lindex: -1, tymed: tymedHGlobal}
	var med stgMediumW
	if hr := comCall(unsafe.Pointer(dataObj), 3, uintptr(unsafe.Pointer(&fe)), uintptr(unsafe.Pointer(&med))); int32(hr) != 0 {
		return nil
	}
	defer procRelSt.Call(uintptr(unsafe.Pointer(&med)))
	if med.hGlobal == 0 {
		return nil
	}
	n, _, _ := procDragQ.Call(med.hGlobal, 0xFFFFFFFF, 0, 0)
	total := int(uint32(n))
	for i := 0; i < total; i++ {
		ln, _, _ := procDragQ.Call(med.hGlobal, uintptr(i), 0, 0)
		l := int(uint32(ln))
		if l == 0 {
			continue
		}
		buf := make([]uint16, l+1)
		if r, _, _ := procDragQ.Call(med.hGlobal, uintptr(i), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf))); int(uint32(r)) == 0 {
			continue
		}
		out = append(out, syscall.UTF16ToString(buf))
	}
	return out
}
