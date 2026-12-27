package winx

import (
	"reflect"
	"testing"
	"unsafe"
)

// OPENFILENAMEW 的字段顺序/大小必须与 Win32 在 x64 下的布局完全一致。
// 排错会让 Windows 按自己的偏移读到垃圾 Flags：
//   - 结构体偏大/指针前置 → OFN_ENABLEHOOK 位被误点亮 → 调野指针闪退；
//   - 结构体偏小（144 字节）→ Flags 读到 0 → GetOpenFileNameW 立刻失败（点浏览没反应）。
//
// 这两个坑都真机踩过，所以这里逐字段钉死。
func TestOpenFileNameLayout(t *testing.T) {
	const wantSize = 152 // x64 下 sizeof(OPENFILENAMEW)
	if got := unsafe.Sizeof(openFileNameW{}); got != wantSize {
		t.Fatalf("openFileNameW 大小 = %d，应为 %d", got, wantSize)
	}

	typ := reflect.TypeOf(openFileNameW{})
	want := map[string]uintptr{
		"lStructSize":       0,
		"hwndOwner":         8,
		"hInstance":         16,
		"lpstrFilter":       24,
		"lpstrCustomFilter": 32,
		"nMaxCustFilter":    40,
		"nFilterIndex":      44,
		"lpstrFile":         48,
		"nMaxFile":          56,
		"lpstrFileTitle":    64,
		"nMaxFileTitle":     72,
		"lpstrInitialDir":   80,
		"lpstrTitle":        88,
		"flags":             96,
		"nFileOffset":       100,
		"nFileExtension":    102,
		"lpstrDefExt":       104,
		"lCustData":         112,
		"lpfnHook":          120,
		"lpTemplateName":    128,
		"pvReserved":        136,
		"dwReserved":        144,
		"flagsEx":           148,
	}
	for name, off := range want {
		f, ok := typ.FieldByName(name)
		if !ok {
			t.Fatalf("缺少字段 %s", name)
		}
		if f.Offset != off {
			t.Fatalf("字段 %s 偏移 = %d，应为 %d", name, f.Offset, off)
		}
	}
}
