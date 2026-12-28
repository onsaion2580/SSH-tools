//go:build windows

package winx

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unsafe"

	webviewloader "github.com/jchv/go-webview2/webviewloader"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// 微软官方 Evergreen 引导安装器固定下载地址（约 2MB，安装时自动拉取对应架构最新运行时）
const webview2SetupURL = "https://go.microsoft.com/fwlink/p/?LinkId=2124703"
const webview2GUID = "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

// HasWebView2 用 WebView2Loader 官方接口检测运行时是否真实可用。
// 注意不能只查目录或 Clients 键：loader 实际读的是 ClientState 里的 EBWebView 路径。
func HasWebView2() bool {
	ver, err := webviewloader.GetInstalledVersion()
	return err == nil && ver != "" && ver != "0.0.0.0"
}

// InstallWebView2 打开微软官方 Evergreen 引导安装器下载页（手动兜底）
func InstallWebView2() {
	OpenURL(webview2SetupURL)
}

// RepairLocalWebView2 处理「运行时文件其实已在磁盘上，但注册表指向损坏版本」的情况（Windows Sandbox 典型问题）。
// 典型病灶：ClientState 里 EBWebView 指向不存在的 159.0.4402.72，而磁盘实际目录是 159.0.4402.78。
// 原地修正注册表后官方 loader 立即识别，无需下载安装、无需重启进程。健康电脑不会写注册表。
func RepairLocalWebView2() bool {
	if HasWebView2() {
		return true
	}
	dir, ver, appRoot := findLocalWebView2Runtime()
	if dir == "" {
		return false // 磁盘上确实没有运行时文件，交回正常下载安装流程
	}

	// 1) 修 ClientState（loader 真正读取的路径）
	for _, sub := range []string{
		`SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\ClientState\` + webview2GUID,
		`SOFTWARE\Microsoft\EdgeUpdate\ClientState\` + webview2GUID,
	} {
		// 64 位非 WOW6432Node 路径仅在键已存在时写，避免造出多余键
		if !strings.Contains(sub, "WOW6432Node") && !regKeyExists(registry.LOCAL_MACHINE, sub) {
			continue
		}
		k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, sub, registry.QUERY_VALUE|registry.SET_VALUE)
		if err != nil {
			continue
		}
		_ = k.SetStringValue("pv", ver)
		_ = k.SetStringValue("EBWebView", dir)
		if setupExe := filepath.Join(dir, "Installer", "setup.exe"); fileExists(setupExe) {
			_ = k.SetStringValue("UninstallString", setupExe)
		}
		k.Close()
	}

	// 2) 同步 Clients 元数据（卸载列表、名称与 location）
	for _, sub := range []string{
		`SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\` + webview2GUID,
		`SOFTWARE\Microsoft\EdgeUpdate\Clients\` + webview2GUID,
	} {
		if !strings.Contains(sub, "WOW6432Node") && !regKeyExists(registry.LOCAL_MACHINE, sub) {
			continue
		}
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, sub, registry.SET_VALUE)
		if err != nil {
			continue
		}
		_ = k.SetStringValue("name", "Microsoft Edge WebView2 Runtime")
		_ = k.SetStringValue("pv", ver)
		_ = k.SetStringValue("location", appRoot)
		k.Close()
	}

	return HasWebView2()
}

// findLocalWebView2Runtime 在常见安装目录里找真实存在 msedgewebview2.exe 的最高版本运行时目录
func findLocalWebView2Runtime() (dir, ver, appRoot string) {
	var roots []string
	if pf86 := os.Getenv("ProgramFiles(x86)"); pf86 != "" {
		roots = append(roots, filepath.Join(pf86, "Microsoft", "EdgeWebView", "Application"))
	}
	if pf := os.Getenv("ProgramFiles"); pf != "" {
		roots = append(roots, filepath.Join(pf, "Microsoft", "EdgeWebView", "Application"))
	}
	if la := os.Getenv("LOCALAPPDATA"); la != "" {
		roots = append(roots, filepath.Join(la, "Microsoft", "EdgeWebView", "Application"))
	}

	type cand struct{ dir, ver, root string }
	var cands []cand
	seen := map[string]bool{}
	for _, r := range roots {
		ents, err := os.ReadDir(r)
		if err != nil {
			continue
		}
		for _, e := range ents {
			name := e.Name()
			if !e.IsDir() || parseVersion(name) == nil {
				continue
			}
			full := filepath.Join(r, name)
			if seen[full] {
				continue
			}
			exe := filepath.Join(full, "msedgewebview2.exe")
			if st, err := os.Stat(exe); err == nil && st.Size() > 1024*1024 {
				seen[full] = true
				cands = append(cands, cand{full, name, r})
			}
		}
	}
	if len(cands) == 0 {
		return "", "", ""
	}
	sort.Slice(cands, func(i, j int) bool { return compareVersion(cands[i].ver, cands[j].ver) > 0 })
	return cands[0].dir, cands[0].ver, cands[0].root
}

func parseVersion(s string) []int {
	parts := strings.Split(s, ".")
	if len(parts) < 3 {
		return nil
	}
	nums := make([]int, 0, len(parts))
	for _, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return nil
		}
		nums = append(nums, n)
	}
	return nums
}

func compareVersion(a, b string) int {
	na, nb := parseVersion(a), parseVersion(b)
	for i := 0; i < len(na) && i < len(nb); i++ {
		if na[i] != nb[i] {
			return na[i] - nb[i]
		}
	}
	return len(na) - len(nb)
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

func regKeyExists(root registry.Key, sub string) bool {
	k, err := registry.OpenKey(root, sub, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	k.Close()
	return true
}

// AutoInstallWebView2 自动下载微软官方引导安装器并运行安装，装完二次确认运行时可用。
func AutoInstallWebView2() error {
	// 能原地修好就不必运行安装器（沙盒场景下安装器本身反而容易卡死）
	if RepairLocalWebView2() {
		return nil
	}

	setupPath := filepath.Join(os.TempDir(), "MicrosoftEdgeWebView2Setup.exe")
	if err := downloadWebView2Setup(setupPath); err != nil {
		return fmt.Errorf("下载安装器失败：%w", err)
	}

	// 静默自动安装，并加 3 分钟硬超时：避免安装器卡住时软件无限期挂死无反馈
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	cmd := exec.CommandContext(ctx, setupPath, "/silent", "/install")
	runErr := cmd.Run()
	cancel()

	// 引导程序退出后 EdgeUpdate 可能仍在后台收尾注册，轮询最多 90 秒确认结果；
	// 部分电脑安装器解包后卡在收尾界面，再试一次本地原地自愈。
	deadline := time.Now().Add(90 * time.Second)
	for {
		if HasWebView2() || RepairLocalWebView2() {
			_ = os.Remove(setupPath)
			return nil
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("安装超过 3 分钟未完成（已自动终止卡住的安装器）")
	}
	if runErr != nil {
		return fmt.Errorf("安装程序退出异常：%v", runErr)
	}
	return fmt.Errorf("安装已结束，但系统仍未检测到 WebView2 运行时")
}

// downloadWebView2Setup 优先走系统代理下载，失败再直连一次，并校验文件头与微软数字签名。
func downloadWebView2Setup(dst string) error {
	proxies := []*url.URL{nil} // nil = 直连兜底
	if p := systemProxyURL(); p != nil {
		proxies = []*url.URL{p, nil} // 先系统代理，再直连
	}

	var lastErr error
	for _, proxy := range proxies {
		err := fetchToFile(webview2SetupURL, dst, proxy)
		if err == nil {
			if verr := verifyMicrosoftSignature(dst); verr != nil {
				return verr
			}
			return nil
		}
		lastErr = err
	}
	return lastErr
}

func fetchToFile(rawURL, dst string, proxy *url.URL) error {
	var proxyFn func(*http.Request) (*url.URL, error)
	if proxy != nil {
		proxyFn = http.ProxyURL(proxy)
	}
	transport := &http.Transport{
		Proxy: proxyFn,
		DialContext: (&net.Dialer{
			Timeout:   20 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		TLSHandshakeTimeout:   20 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
	}
	defer transport.CloseIdleConnections()

	client := &http.Client{
		Transport: transport,
		Timeout:   180 * time.Second,
	}
	resp, err := client.Get(rawURL)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("服务器返回 HTTP %d", resp.StatusCode)
	}

	tmp := dst + ".part"
	defer os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	n, err := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if n < 500000 {
		return fmt.Errorf("下载文件体积异常（%d 字节）", n)
	}
	head := make([]byte, 2)
	hf, err := os.Open(tmp)
	if err != nil {
		return err
	}
	_, rerr := io.ReadFull(hf, head)
	hf.Close()
	if rerr != nil || head[0] != 'M' || head[1] != 'Z' {
		return fmt.Errorf("下载内容不是有效的可执行程序")
	}
	_ = os.Remove(dst)
	return os.Rename(tmp, dst)
}

// systemProxyURL 读取 Windows「Internet 设置」中的系统代理（Go 默认只读环境变量，读不到系统代理）
func systemProxyURL() *url.URL {
	k, err := registry.OpenKey(registry.CURRENT_USER,
		`Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()

	enabled, _, err := k.GetIntegerValue("ProxyEnable")
	if err != nil || enabled == 0 {
		return nil
	}
	raw, _, err := k.GetStringValue("ProxyServer")
	if err != nil || strings.TrimSpace(raw) == "" {
		return nil
	}
	raw = strings.TrimSpace(raw)

	// 兼容 "http=host:port;https=host:port" 或 "socks=host:port" 形式
	if strings.Contains(raw, "=") {
		picked := ""
		for _, part := range strings.Split(raw, ";") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) != 2 {
				continue
			}
			proto := strings.ToLower(kv[0])
			if proto == "https" {
				picked = kv[1]
			} else if proto == "http" && picked == "" {
				picked = kv[1]
			}
		}
		if picked == "" {
			return nil
		}
		raw = picked
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return nil
	}
	return u
}

/* --------------------------- Authenticode 签名校验 --------------------------- */

type wintrustFileInfo struct {
	cbStruct       uint32
	pcwszFilePath  *uint16
	hFile          windows.Handle
	pgKnownSubject *windows.GUID
}

type wintrustData struct {
	cbStruct            uint32
	pPolicyCallbackData uintptr
	pSIPClientData      uintptr
	dwUIChoice          uint32
	fdwRevocationChecks uint32
	dwUnionChoice       uint32
	pFile               *wintrustFileInfo
	dwStateAction       uint32
	hWVTStateData       windows.Handle
	pwszURLReference    *uint16
	dwProvFlags         uint32
	dwUIContext         uint32
}

var guidActionVerifyV2 = windows.GUID{
	Data1: 0x00AAC56B, Data2: 0xCD44, Data3: 0x11D0,
	Data4: [8]byte{0x8C, 0xC2, 0x00, 0xC0, 0x4F, 0xC2, 0x95, 0xEE},
}

// verifyMicrosoftSignature 确认下载文件带有效 Authenticode 数字签名（微软官方 HTTPS 地址下载）
func verifyMicrosoftSignature(path string) error {
	wintrust := windows.NewLazySystemDLL("wintrust.dll")
	proc := wintrust.NewProc("WinVerifyTrust")

	pathPtr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	fi := wintrustFileInfo{
		cbStruct:      uint32(unsafe.Sizeof(wintrustFileInfo{})),
		pcwszFilePath: pathPtr,
	}
	data := wintrustData{
		cbStruct:      uint32(unsafe.Sizeof(wintrustData{})),
		dwUIChoice:    2, // WTD_UI_NONE
		dwUnionChoice: 1, // WTD_CHOICE_FILE
		pFile:         &fi,
		dwStateAction: 1, // WTD_STATEACTION_VERIFY
	}
	r, _, _ := proc.Call(0, uintptr(unsafe.Pointer(&guidActionVerifyV2)), uintptr(unsafe.Pointer(&data)))
	data.dwStateAction = 2 // WTD_STATEACTION_CLOSE
	_, _, _ = proc.Call(0, uintptr(unsafe.Pointer(&guidActionVerifyV2)), uintptr(unsafe.Pointer(&data)))
	if r != 0 {
		return fmt.Errorf("安装器签名校验未通过（错误码 0x%X）", uint32(r))
	}
	return nil
}
