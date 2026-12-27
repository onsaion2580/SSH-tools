// Package winx 放 Windows 平台相关的小工具：
// 剪贴板、文件选择框、DPAPI 加解密、消息框、WebView2 运行时检测。
package winx

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"syscall"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

var (
	user32   = syscall.NewLazyDLL("user32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	crypt32  = syscall.NewLazyDLL("crypt32.dll")
	comdlg32 = syscall.NewLazyDLL("comdlg32.dll")
	ole32    = syscall.NewLazyDLL("ole32.dll")
	shell32  = syscall.NewLazyDLL("shell32.dll")

	procOpenClipboard        = user32.NewProc("OpenClipboard")
	procCloseClipboard       = user32.NewProc("CloseClipboard")
	procEmptyClipboard       = user32.NewProc("EmptyClipboard")
	procGetClipboardData     = user32.NewProc("GetClipboardData")
	procSetClipboardData     = user32.NewProc("SetClipboardData")
	procMessageBoxW          = user32.NewProc("MessageBoxW")
	procGlobalAlloc          = kernel32.NewProc("GlobalAlloc")
	procGlobalLock           = kernel32.NewProc("GlobalLock")
	procGlobalUnlock         = kernel32.NewProc("GlobalUnlock")
	procGetOpenFileNameW     = comdlg32.NewProc("GetOpenFileNameW")
	procCommDlgExtendedError = comdlg32.NewProc("CommDlgExtendedError")
	procCoInitializeEx       = ole32.NewProc("CoInitializeEx")
	procCoUninitialize       = ole32.NewProc("CoUninitialize")
	procShellExecuteW        = shell32.NewProc("ShellExecuteW")
	procCryptProtectData     = crypt32.NewProc("CryptProtectData")
	procCryptUnprotectData   = crypt32.NewProc("CryptUnprotectData")
	procLocalFree            = kernel32.NewProc("LocalFree")
	procCoTaskMemFree        = ole32.NewProc("CoTaskMemFree")
	procSHBrowseForFolderW   = shell32.NewProc("SHBrowseForFolderW")
	procSHGetPathFromIDListW = shell32.NewProc("SHGetPathFromIDListW")
)

const (
	cfUnicodeText = 13
	gmemMoveable  = 0x0002

	coinitApartmentThreaded = 0x2
)

/* -------------------------------- 剪贴板 -------------------------------- */

// ReadClipboard 读系统剪贴板文本
func ReadClipboard() string {
	r, _, _ := procOpenClipboard.Call(0)
	if r == 0 {
		return ""
	}
	defer procCloseClipboard.Call()
	h, _, _ := procGetClipboardData.Call(cfUnicodeText)
	if h == 0 {
		return ""
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return ""
	}
	defer procGlobalUnlock.Call(h)
	return windows.UTF16PtrToString((*uint16)(unsafe.Pointer(p)))
}

// WriteClipboard 写系统剪贴板
func WriteClipboard(text string) bool {
	u, err := windows.UTF16FromString(text)
	if err != nil {
		u = append(windows.StringToUTF16(""), 0)
	}
	size := uintptr(len(u) * 2)
	h, _, _ := procGlobalAlloc.Call(gmemMoveable, size)
	if h == 0 {
		return false
	}
	p, _, _ := procGlobalLock.Call(h)
	if p == 0 {
		return false
	}
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(p)), len(u)), u)
	procGlobalUnlock.Call(h)

	if r, _, _ := procOpenClipboard.Call(0); r == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	procEmptyClipboard.Call()
	if r, _, _ := procSetClipboardData.Call(cfUnicodeText, h); r == 0 {
		return false
	}
	return true
}

/* ------------------------------- 窗口图标 ------------------------------- */

var procLoadImageW = user32.NewProc("LoadImageW")
var procSendMessageW = user32.NewProc("SendMessageW")
var procShowWindow = user32.NewProc("ShowWindow")
var procSetForegroundWindow = user32.NewProc("SetForegroundWindow")

// SetWindowIcon 用 ico 文件设置窗口标题栏与任务栏图标
func SetWindowIcon(hwnd uintptr, icoPath string) {
	if hwnd == 0 || icoPath == "" {
		return
	}
	p, err := windows.UTF16PtrFromString(icoPath)
	if err != nil {
		return
	}
	const (
		imageIcon      = 1
		lrLoadFromFile = 0x00000010
		lrDefaultSize  = 0x00000040
		wmSetIcon      = 0x0080
	)
	// 大图标：系统标准尺寸；小图标：16x16
	big, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 0, 0, lrLoadFromFile|lrDefaultSize)
	small, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 16, 16, lrLoadFromFile)
	if big != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, 1, big)
	}
	if small != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, 0, small)
	}
}

// NotTopMost 明确取消窗口的「总在最前」属性。
// 本程序从不主动置顶，但如果窗口被外部脚本/工具设成 TOPMOST（会挡住所有其他程序），
// 在每次置前和开窗时顺手清一次，保证它就是个普通窗口。
func NotTopMost(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	const hwndNotTopMost = ^uintptr(1) // = -2，注意不能写 ^uintptr(0)（那是 -1 = HWND_TOPMOST）
	const swpNoMove = 0x0002
	const swpNoSize = 0x0001
	procSetWindowPos.Call(hwnd, hwndNotTopMost, 0, 0, 0, 0, swpNoMove|swpNoSize)
}

var (
	procGetForegroundWindow      = user32.NewProc("GetForegroundWindow")
	procAttachThreadInput        = user32.NewProc("AttachThreadInput")
	procBringWindowToTop         = user32.NewProc("BringWindowToTop")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procGetCurrentThreadID       = kernel32.NewProc("GetCurrentThreadId")
)

// BringToFront 把已经打开的独立窗口还原并置前（再次点同一张卡片时用）。
// 只调 SetForegroundWindow 是没用的：Windows 有「前台锁」，不是当前前台线程调它会被静默忽略，
// 表现就是「窗口明明开着，再点卡片却一动不动」。这里先把输入队列和前台窗口所属线程挂到一起，
// 再调 SetForegroundWindow / BringWindowToTop，最后拆开，这样才会真的抬到最上面。
func BringToFront(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	const (
		swRestore     = 9
		swShowNormal  = 1
		swpNoMove     = 0x0002
		swpNoSize     = 0x0001
		swpShowWindow = 0x0040
		hwndTop       = 0
	)
	NotTopMost(hwnd)
	if r, _, _ := procIsIconic.Call(hwnd); r != 0 {
		procShowWindow.Call(hwnd, swRestore)
	} else {
		procShowWindow.Call(hwnd, swShowNormal)
	}
	procSetWindowPos.Call(hwnd, hwndTop, 0, 0, 0, 0, swpNoMove|swpNoSize|swpShowWindow)

	fg, _, _ := procGetForegroundWindow.Call()
	var fgThread uintptr
	if fg != 0 && fg != hwnd {
		t, _, _ := procGetWindowThreadProcessID.Call(fg, 0)
		fgThread = t
	}
	me, _, _ := procGetCurrentThreadID.Call()
	attached := false
	if fgThread != 0 && fgThread != me {
		if r, _, _ := procAttachThreadInput.Call(me, fgThread, 1); r != 0 {
			attached = true
		}
	}
	procBringWindowToTop.Call(hwnd)
	procSetForegroundWindow.Call(hwnd)
	if attached {
		procAttachThreadInput.Call(me, fgThread, 0)
	}
}

var procPostMessageW = user32.NewProc("PostMessageW")

var procIsIconic = user32.NewProc("IsIconic")

// RestoreIfMinimized 系统文件对话框关掉之后，宿主窗口有时会被顺手最小化，
// 这里把它恢复回来，避免用户看到「点完上传窗口没了」。
func RestoreIfMinimized(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	if r, _, _ := procIsIconic.Call(hwnd); r != 0 {
		const swRestore = 9
		procShowWindow.Call(hwnd, swRestore)
	}
}

// Close 让指定窗口自己走一遍正常的关闭流程（等同点右上角 ✕）
func Close(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	const wmClose = 0x0010
	procPostMessageW.Call(hwnd, wmClose, 0, 0)
}

/* ------------------------------ 窗口位置 ------------------------------ */
type wrect struct {
	L, T, R, B int32
}

var (
	procSetWindowPos          = user32.NewProc("SetWindowPos")
	procGetWindowRect         = user32.NewProc("GetWindowRect")
	procSystemParametersInfoW = user32.NewProc("SystemParametersInfoW")
)

// Center 把窗口摆到屏幕工作区正中。
// 独立窗口（WebView2 新建的第二个窗口）默认会被系统丢到屏幕边角，甚至跑到屏幕外，
// 必须自己算一次位置，用户点卡片才看得见。
func Center(hwnd uintptr) {
	if hwnd == 0 {
		return
	}
	const spiGetWorkArea = 0x0030
	var wa wrect
	procSystemParametersInfoW.Call(spiGetWorkArea, 0, uintptr(unsafe.Pointer(&wa)), 0)
	var r wrect
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
	w := r.R - r.L
	h := r.B - r.T
	if w <= 0 || h <= 0 || wa.R <= wa.L || wa.B <= wa.T {
		return
	}
	x := int32(wa.L + (wa.R-wa.L-w)/2)
	y := int32(wa.T + (wa.B-wa.T-h)/2)
	const swpNoZOrder = 0x0004
	const swpNoSize = 0x0001
	procSetWindowPos.Call(hwnd, 0, uintptr(uint32(x)), uintptr(uint32(y)), 0, 0, swpNoZOrder|swpNoSize)
}

/* -------------------------------- 消息框 -------------------------------- */
// MessageBox 弹一个原生消息框
func MessageBox(title, text string, flags uintptr) int {
	t, _ := windows.UTF16PtrFromString(text)
	c, _ := windows.UTF16PtrFromString(title)
	r, _, _ := procMessageBoxW.Call(0, uintptr(unsafe.Pointer(t)), uintptr(unsafe.Pointer(c)), flags)
	return int(r)
}

// OpenURL 用系统默认浏览器打开链接
func OpenURL(url string) {
	verb, _ := windows.UTF16PtrFromString("open")
	u, _ := windows.UTF16PtrFromString(url)
	procShellExecuteW.Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(u)), 0, 0, 1)
}

/* ------------------------------ 文件选择框 ------------------------------ */

// openFileNameW 必须与 Win32 的 OPENFILENAMEW 在 x64 下逐字段对齐，总长 152 字节。
// C 里的顺序是 lpstrFile → nMaxFile → lpstrFileTitle → nMaxFileTitle，
// 中间有两个 4 字节空洞（为了让后面的指针 8 字节对齐）：
//
//	lpstrFile(48) nMaxFile(56) [空洞 60] lpstrFileTitle(64) nMaxFileTitle(72) [空洞 76] lpstrInitialDir(80) ...
//
// 之前把 nMaxFileTitle 直接放在 nMaxFile 后面（共 144 字节），整个结构体被压短，
// Windows 按它自己的偏移去读 Flags 时读到 0，于是 GetOpenFileNameW 立刻返回失败
// （CommDlgExtendedError=0x1 FNERR_INVALIDFILENAME），表现就是「点浏览没反应」。
// 更早一版把指针排在前面，Flags 错位读到垃圾值，OFN_ENABLEHOOK 位被误点亮 → 闪退。
// 现在由 openfile_test.go 逐字段钉死偏移与总大小。
type openFileNameW struct {
	lStructSize       uint32
	_                 uint32 // C 结构里这里的 4 字节空洞
	hwndOwner         uintptr
	hInstance         uintptr
	lpstrFilter       *uint16
	lpstrCustomFilter *uint16
	nMaxCustFilter    uint32
	nFilterIndex      uint32
	lpstrFile         *uint16
	nMaxFile          uint32
	_                 uint32 // 空洞：下一个字段是指针
	lpstrFileTitle    *uint16
	nMaxFileTitle     uint32
	_                 uint32 // 空洞：下一个字段是指针
	lpstrInitialDir   *uint16
	lpstrTitle        *uint16
	flags             uint32
	nFileOffset       uint16
	nFileExtension    uint16
	lpstrDefExt       *uint16
	lCustData         uintptr
	lpfnHook          uintptr
	lpTemplateName    *uint16
	pvReserved        unsafe.Pointer
	dwReserved        uint32
	flagsEx           uint32
}

const (
	ofnReadOnly     = 0x00000001
	ofnHideReadOnly = 0x00000004
	ofnNoChangeDir  = 0x00000008
	ofnPathMustExit = 0x00000800
	ofnFileMustExit = 0x00001000
	ofnExplorer     = 0x00080000
)

var pickMu sync.Mutex

// PickFileAsync 在独立线程上弹文件对话框，立即返回一个只会收到一次结果的通道。
// 调用方是 WebView2 的回调线程，绝不能在它上面同步等对话框关闭（会整窗假死）。
func PickFileAsync(owner uintptr, title string) <-chan string {
	ch := make(chan string, 1)
	go func() {
		pickMu.Lock()
		defer pickMu.Unlock()
		ch <- pickFileLocked(owner, title)
	}()
	return ch
}

func pickFileLocked(owner uintptr, title string) string {
	done := make(chan string, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		// Explorer 风格对话框要求线程初始化 COM（STA）
		hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
		if int32(hr) >= 0 {
			defer procCoUninitialize.Call()
		}
		done <- pickFileModal(owner, title)
	}()
	return <-done
}

func pickFileModal(owner uintptr, title string) string {
	buf := make([]uint16, windows.MAX_PATH*2)
	title16, err := windows.UTF16PtrFromString(title)
	if err != nil {
		title16, _ = windows.UTF16PtrFromString("选择文件")
	}
	// 过滤串是「说明\0通配\0说明\0通配\0\0」，不能整串丢给 UTF16FromString
	// （它遇到内部的 \0 会直接报错返回 nil，对话框就永远弹不出来）。
	filter16 := make([]uint16, 0, 128)
	for _, part := range []string{
		"所有文件 (*.*)", "*.*",
		"私钥 (*.pem;*.key;*.ppk;id_*)", "*.pem;*.key;*.ppk;id_*",
		"",
	} {
		u, err := windows.UTF16FromString(part)
		if err != nil {
			continue
		}
		filter16 = append(filter16, u...)
	}

	ofn := openFileNameW{
		hwndOwner:   owner,
		lpstrFilter: &filter16[0],
		lpstrFile:   &buf[0],
		nMaxFile:    uint32(len(buf)),
		lpstrTitle:  title16,
		flags:       ofnExplorer | ofnFileMustExit | ofnPathMustExit | ofnNoChangeDir | ofnHideReadOnly,
	}
	ofn.lStructSize = uint32(unsafe.Sizeof(ofn))
	if ofn.lStructSize != 152 {
		// 结构体一旦被改坏，Windows 会按自己的偏移读到垃圾 Flags，直接返回失败
		logPickError(0xFFFF0000 | uintptr(ofn.lStructSize))
		return ""
	}

	r, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(ofn)
	runtime.KeepAlive(filter16)
	if r == 0 {
		if code, _, _ := procCommDlgExtendedError.Call(); code != 0 {
			logPickError(code)
		}
		return ""
	}
	return windows.UTF16ToString(buf)
}

/* ------------------------------ 目录选择框 ------------------------------ */

// browseInfoW 对应 Win32 BROWSEINFOW（x64 对齐 72 字节）
type browseInfoW struct {
	hwndOwner      uintptr
	pidlRoot       uintptr
	pszDisplayName *uint16
	lpszTitle      *uint16
	ulFlags        uint32
	_              uint32
	lpfn           uintptr
	lParam         uintptr
	iImage         int32
	_              uint32
}

// PickDirAsync 弹系统「选择文件夹」对话框（支持「新建文件夹」按钮），取消返回空串。
// 与 PickFileAsync 一样跑在后台独立线程并复用 pickMu，绝不阻塞 WebView2 回调线程。
func PickDirAsync(owner uintptr, title string) <-chan string {
	ch := make(chan string, 1)
	go func() {
		pickMu.Lock()
		defer pickMu.Unlock()
		done := make(chan string, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
			if int32(hr) >= 0 {
				defer procCoUninitialize.Call()
			}
			done <- pickDirModal(owner, title)
		}()
		ch <- <-done
	}()
	return ch
}

func pickDirModal(owner uintptr, title string) string {
	title16, err := windows.UTF16PtrFromString(title)
	if err != nil {
		title16, _ = windows.UTF16PtrFromString("选择文件夹")
	}
	display := make([]uint16, 512)
	// BIF_RETURNONLYFSDIRS | BIF_NEWDIALOGSTYLE
	const bfFlags = 0x0001 | 0x0040
	bi := browseInfoW{
		hwndOwner:      owner,
		pszDisplayName: &display[0],
		lpszTitle:      title16,
		ulFlags:        bfFlags,
	}
	pidl, _, _ := procSHBrowseForFolderW.Call(uintptr(unsafe.Pointer(&bi)))
	runtime.KeepAlive(bi)
	if pidl == 0 {
		return ""
	}
	defer procCoTaskMemFree.Call(pidl)

	buf := make([]uint16, windows.MAX_PATH*4)
	r, _, _ := procSHGetPathFromIDListW.Call(pidl, uintptr(unsafe.Pointer(&buf[0])))
	runtime.KeepAlive(buf)
	if r == 0 {
		return ""
	}
	return windows.UTF16ToString(buf)
}

// PickFilesAsync 多选版本（上传用）：返回所有选中的本地路径
func PickFilesAsync(owner uintptr, title string) <-chan []string {
	ch := make(chan []string, 1)
	go func() {
		pickMu.Lock()
		defer pickMu.Unlock()
		done := make(chan []string, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
			if int32(hr) >= 0 {
				defer procCoUninitialize.Call()
			}
			done <- pickFilesModal(owner, title)
		}()
		ch <- <-done
	}()
	return ch
}

// PickSaveAsync 另存为对话框（下载用）：返回目标本地路径
func PickSaveAsync(owner uintptr, title, defName string) <-chan string {
	ch := make(chan string, 1)
	go func() {
		pickMu.Lock()
		defer pickMu.Unlock()
		done := make(chan string, 1)
		go func() {
			runtime.LockOSThread()
			defer runtime.UnlockOSThread()
			hr, _, _ := procCoInitializeEx.Call(0, coinitApartmentThreaded)
			if int32(hr) >= 0 {
				defer procCoUninitialize.Call()
			}
			done <- saveFileModal(owner, title, defName)
		}()
		ch <- <-done
	}()
	return ch
}

const ofnAllowMultiSelect = 0x00000200
const ofnOverwritePrompt = 0x00000002

var procGetSaveFileNameW = comdlg32.NewProc("GetSaveFileNameW")

// pickFilesModal 多选打开：选一个文件时 buf 只有文件名；选多个时是
// 「目录\0文件1\0文件2\0\0」这种老式双 NUL 列表。
func pickFilesModal(owner uintptr, title string) []string {
	buf := make([]uint16, 64*1024)
	title16, _ := windows.UTF16PtrFromString(title)
	filter16 := make([]uint16, 0, 64)
	for _, part := range []string{"所有文件 (*.*)", "*.*", ""} {
		if u, err := windows.UTF16FromString(part); err == nil {
			filter16 = append(filter16, u...)
		}
	}
	ofn := openFileNameW{
		hwndOwner:   owner,
		lpstrFilter: &filter16[0],
		lpstrFile:   &buf[0],
		nMaxFile:    uint32(len(buf)),
		lpstrTitle:  title16,
		flags:       ofnExplorer | ofnFileMustExit | ofnPathMustExit | ofnNoChangeDir | ofnHideReadOnly | ofnAllowMultiSelect,
	}
	ofn.lStructSize = uint32(unsafe.Sizeof(ofn))
	if ofn.lStructSize != 152 {
		logPickError(0xFFFF0000 | uintptr(ofn.lStructSize))
		return nil
	}
	r, _, _ := procGetOpenFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(ofn)
	runtime.KeepAlive(filter16)
	if r == 0 {
		if code, _, _ := procCommDlgExtendedError.Call(); code != 0 {
			logPickError(code)
		}
		return nil
	}
	// 逐段取出 NUL 分隔的字符串
	var parts []string
	start := 0
	for i, v := range buf {
		if v != 0 {
			continue
		}
		if i > start {
			parts = append(parts, string(utf16.Decode(buf[start:i])))
		}
		start = i + 1
		if len(parts) >= 2 && start < len(buf) && buf[start] == 0 {
			break
		}
	}
	if len(parts) == 0 {
		return nil
	}
	if len(parts) == 1 {
		return parts
	}
	dir := parts[0]
	out := make([]string, 0, len(parts)-1)
	for _, name := range parts[1:] {
		out = append(out, filepath.Join(dir, name))
	}
	return out
}

func saveFileModal(owner uintptr, title, defName string) string {
	buf := make([]uint16, windows.MAX_PATH*2)
	for i, c := range utf16.Encode([]rune(defName)) {
		if i >= len(buf)-1 {
			break
		}
		buf[i] = c
	}
	title16, _ := windows.UTF16PtrFromString(title)
	filter16 := make([]uint16, 0, 64)
	for _, part := range []string{"所有文件 (*.*)", "*.*", ""} {
		if u, err := windows.UTF16FromString(part); err == nil {
			filter16 = append(filter16, u...)
		}
	}
	ofn := openFileNameW{
		hwndOwner:   owner,
		lpstrFilter: &filter16[0],
		lpstrFile:   &buf[0],
		nMaxFile:    uint32(len(buf)),
		lpstrTitle:  title16,
		flags:       ofnExplorer | ofnPathMustExit | ofnOverwritePrompt | ofnNoChangeDir | ofnHideReadOnly,
	}
	ofn.lStructSize = uint32(unsafe.Sizeof(ofn))
	if ofn.lStructSize != 152 {
		logPickError(0xFFFF0000 | uintptr(ofn.lStructSize))
		return ""
	}
	r, _, _ := procGetSaveFileNameW.Call(uintptr(unsafe.Pointer(&ofn)))
	runtime.KeepAlive(ofn)
	runtime.KeepAlive(filter16)
	if r == 0 {
		if code, _, _ := procCommDlgExtendedError.Call(); code != 0 {
			logPickError(code)
		}
		return ""
	}
	return windows.UTF16ToString(buf)
}

// logPickError 把对话框的错误码写进调试日志，方便以后再排查
func logPickError(code uintptr) {
	if os.Getenv("SSHCONSOLE_DEBUG") != "1" {
		return
	}
	if f, err := os.OpenFile(os.TempDir()+`\sshconsole.log`, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
		fmt.Fprintf(f, "[pickfile] CommDlgExtendedError=0x%X\n", code)
		f.Close()
	}
}

/* ------------------------------- DPAPI -------------------------------- */

type dataBlob struct {
	cbData uint32
	pbData *byte
}

func newBlob(d []byte) dataBlob {
	if len(d) == 0 {
		return dataBlob{}
	}
	return dataBlob{cbData: uint32(len(d)), pbData: &d[0]}
}

func (b *dataBlob) bytes() []byte {
	if b.pbData == nil || b.cbData == 0 {
		return nil
	}
	out := make([]byte, b.cbData)
	copy(out, unsafe.Slice(b.pbData, b.cbData))
	return out
}

func (b *dataBlob) free() {
	if b.pbData != nil {
		procLocalFree.Call(uintptr(unsafe.Pointer(b.pbData)))
	}
}

// Protect 用当前用户的 DPAPI 加密（与 Electron safeStorage 在 Windows 上等价）
func Protect(plain string) ([]byte, error) {
	if plain == "" {
		return nil, nil
	}
	in := newBlob([]byte(plain))
	var out dataBlob
	r, _, err := procCryptProtectData.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return nil, fmt.Errorf("加密失败：%v", err)
	}
	defer out.free()
	return out.bytes(), nil
}

// Unprotect DPAPI 解密
func Unprotect(data []byte) (string, error) {
	if len(data) == 0 {
		return "", nil
	}
	in := newBlob(data)
	var out dataBlob
	r, _, err := procCryptUnprotectData.Call(
		uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(&out)),
	)
	if r == 0 {
		return "", fmt.Errorf("解密失败：%v", err)
	}
	defer out.free()
	return string(out.bytes()), nil
}

/* --------------------------- WebView2 运行时 --------------------------- */

var edgeClientKeys = []string{
	`SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
	`SOFTWARE\Microsoft\EdgeUpdate\Clients\{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}`,
}

// HasWebView2 检测系统是否装了 WebView2 运行时
func HasWebView2() bool {
	for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
		for _, path := range edgeClientKeys {
			k, err := registry.OpenKey(root, path, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			v, _, err := k.GetStringValue("pv")
			k.Close()
			if err == nil && v != "" && v != "0.0.0.0" {
				return true
			}
		}
	}
	// 兜底：Edge 自带的 WebView2 目录
	if _, err := os.Stat(os.Getenv("ProgramFiles(x86)") + `\Microsoft\EdgeWebView\Application`); err == nil {
		return true
	}
	return false
}

// InstallWebView2 打开微软官方 Evergreen 引导安装器下载页
func InstallWebView2() {
	OpenURL("https://go.microsoft.com/fwlink/p/?LinkId=2124703")
}
