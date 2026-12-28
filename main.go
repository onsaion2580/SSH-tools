// SSH Console（Go + WebView2 版）
//
// 单文件可执行程序：前端（HTML/CSS/xterm.js）全部嵌进 exe，
// 后端用 Go 实现 SSH 会话、远端 /proc 采集与本机 ICMP 路由探测。
//
// 支持同时连多台服务器：每个主机一条会话（id = 主机 id），
// 事件里都带 sid，前端按 sid 分桶；主窗口用「设备」标签切换，
// 卡片明细（进程 / 连接 / 路由 / 设备信息）可以另开独立窗口。
package main

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"io/fs"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	webview2 "github.com/jchv/go-webview2"

	"sshconsole/internal/files"
	"sshconsole/internal/geo"
	"sshconsole/internal/latency"
	"sshconsole/internal/ltrace"
	"sshconsole/internal/mon"
	"sshconsole/internal/sshx"
	"sshconsole/internal/store"
	"sshconsole/internal/winx"
)

//go:generate echo "web assets are embedded"

var version = "2.0.0"

var (
	win    webview2.WebView
	winMu  sync.Mutex
	uiRoot string

	sessMu   sync.Mutex
	sessions = map[string]*session{}

	panelMu sync.Mutex
	panels  = map[string]*panelHandle{}

	themeMu   sync.Mutex
	themeMode = "light"
)

type panelHandle struct {
	hwnd uintptr
	view webview2.WebView
}

func main() {
	appendLog("boot v" + version)
	if os.Getenv("SSHCONSOLE_DEBUG") == "1" {
		if f, err := os.OpenFile(filepath.Join(os.TempDir(), "sshconsole-lib.log"),
			os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644); err == nil {
			log.SetOutput(f)
		}
	}
	store.InitSettings()
	// 先尝试原地自愈「文件已存在但注册表指向损坏版本」的运行时（Windows Sandbox 常见）
	winx.RepairLocalWebView2()
	if !ensureWebView2Flow(winx.HasWebView2, winx.AutoInstallWebView2, askInstallWebView2) {
		return // 用户点「取消」或关闭提示框，直接结束进程
	}

	dir, err := extractUI()
	if err != nil {
		winx.MessageBox("SSH Console", "释放界面资源失败："+err.Error(), 0x00000010)
		return
	}
	uiRoot = dir

	newMainWindow := func() webview2.WebView {
		return webview2.NewWithOptions(webview2.WebViewOptions{
			Debug:     false,
			AutoFocus: true,
			DataPath:  filepath.Join(os.Getenv("LOCALAPPDATA"), "SSH Console", "webview"),
			WindowOptions: webview2.WindowOptions{
				Title:  "SSH Console",
				Width:  1360,
				Height: 860,
				Center: true,
			},
		})
	}
	win = newMainWindow()
	if win == nil {
		// 极端情况：检测通过但建窗失败（如运行时损坏），允许一键修复后重试一次
		if askInstallWebView2("创建窗口失败，WebView2 运行时可能未正确安装。\n\n点「确定」尝试自动修复安装，点「取消」结束程序。") {
			if err := winx.AutoInstallWebView2(); err == nil {
				win = newMainWindow()
			}
		}
	}
	if win == nil {
		winx.MessageBox("SSH Console", "创建窗口失败，可能是 WebView2 运行时未正确安装。", 0x00000010)
		return
	}
	defer win.Destroy()

	// 窗口/任务栏图标（exe 自身图标由 rsrc_windows_amd64.syso 提供）
	if icoPath, err := extractIcon(); err == nil {
		winx.SetWindowIcon(uintptr(win.Window()), icoPath)
	}
	// 保证是普通窗口，任何情况下都不会「总在最前」挡住别的程序
	winx.NotTopMost(uintptr(win.Window()))

	// 允许把文件/文件夹从资源管理器拖进窗口（关着的话页面收不到任何 drag 事件）
	if !winx.EnableExternalDrop(winx.ControllerOf(win)) {
		appendLog("external drop: 未能打开")
	}

	// 绑定回调要知道「这条请求是哪个窗口发的」，异步结果才能推回原窗口
	if err := win.Bind("hostCall", func(raw string) (string, error) { return handleCallFrom(win, raw) }); err != nil {
		winx.MessageBox("SSH Console", "绑定宿主接口失败："+err.Error(), 0x00000010)
		return
	}
	win.Navigate(fileURL("index.html"))
	win.Run()
	closeAllSessions()
}

/* ------------------------------ 界面资源释放 ------------------------------ */

//go:embed web
var webFS embed.FS

//go:embed assets/app.ico
var appIcon []byte

func fileURL(name string) string {
	return "file:///" + filepath.ToSlash(filepath.Join(uiRoot, name))
}

// extractIcon 把内嵌图标写到本地，供 LoadImage 使用
func extractIcon() (string, error) {
	dir := filepath.Join(os.Getenv("LOCALAPPDATA"), "SSH Console")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	p := filepath.Join(dir, "app.ico")
	if err := os.WriteFile(p, appIcon, 0o644); err != nil {
		return "", err
	}
	return p, nil
}

func extractUI() (string, error) {
	root := filepath.Join(os.Getenv("LOCALAPPDATA"), "SSH Console", "ui")
	if err := os.MkdirAll(root, 0o755); err != nil {
		return "", err
	}
	err := fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := strings.TrimPrefix(strings.TrimPrefix(p, "web"), "/")
		if rel == "" {
			return nil
		}
		dst := filepath.Join(root, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		b, err := webFS.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		return "", err
	}
	return root, nil
}

/* -------------------------------- 事件下发 -------------------------------- */

// askInstallWebView2 在窗口创建前弹出原生确认框：确定（返回 true）继续安装，取消/关闭（false）退出。
func askInstallWebView2(text string) bool {
	const flags uintptr = 0x00000020 | 0x00000001 | 0x00010000 | 0x00040000 // MB_ICONQUESTION | MB_OKCANCEL | MB_SETFOREGROUND | MB_TOPMOST
	return winx.MessageBox("SSH Console", text, flags) == 1                 // IDOK == 1
}

// ensureWebView2Flow 启动时检测 WebView2 运行时，缺失时确认后自动下载安装，取消则返回 false。
// 拆成纯逻辑函数便于单元测试覆盖确认、取消、重试各分支。
func ensureWebView2Flow(has func() bool, install func() error, ask func(text string) bool) bool {
	prompt := "缺少 WebView2 运行时框架（Microsoft Edge WebView2 界面框架），是否安装？\n\n点「确定」自动下载安装，点「取消」结束程序。"
	for {
		if has() {
			return true // 已安装（或刚装好）直接继续启动，不弹窗
		}
		if !ask(prompt) {
			return false
		}
		err := install()
		if err == nil && has() {
			return true
		}
		if err != nil {
			prompt = "WebView2 运行时安装未完成：\n" + err.Error() + "\n\n点「确定」重试安装，点「取消」结束程序。"
		} else {
			prompt = "安装后仍未检测到 WebView2 运行时。\n\n点「确定」重试安装，点「取消」结束程序。"
		}
	}
}

func currentWin() webview2.WebView {
	winMu.Lock()
	defer winMu.Unlock()
	return win
}

// evalOn 回到对应窗口的 UI 线程执行脚本；窗口恰好关闭时不能再带崩主进程。
func evalOn(w webview2.WebView, js string) {
	if w == nil {
		return
	}
	defer func() { _ = recover() }()
	w.Dispatch(func() {
		defer func() { _ = recover() }()
		w.Eval(js)
	})
}

func emit(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	js := "__hostEmit(" + string(b) + ")"
	winMu.Lock()
	w := win
	winMu.Unlock()
	if w == nil {
		return
	}
	evalOn(w, js)
}

// broadcast 把一条事件同时推给主窗口和所有独立窗口
func broadcast(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	js := "__hostEmit(" + string(b) + ")"

	winMu.Lock()
	w := win
	winMu.Unlock()
	if w != nil {
		evalOn(w, js)
	}

	panelMu.Lock()
	list := make([]webview2.WebView, 0, len(panels))
	for _, p := range panels {
		list = append(list, p.view)
	}
	panelMu.Unlock()
	for _, pv := range list {
		v := pv
		evalOn(v, js)
	}
}

// broadcastTheme 把主题同步给主窗口和所有已弹出的独立窗口
func broadcastTheme(mode string) {
	broadcast(map[string]any{"type": "theme", "mode": mode})
}

// toMap 把结构体事件转成 map，方便塞进会话快照
func toMap(v any) map[string]any {
	b, err := json.Marshal(v)
	if err != nil {
		return map[string]any{}
	}
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	return m
}

/* -------------------------------- 会话 -------------------------------- */

type session struct {
	id   string // = 主机 id
	rec  store.Host
	gen  int64
	mu   sync.Mutex
	conn *sshx.Conn
	mon  *mon.Monitor
	ping *latency.Pinger
	data chan []byte
	snap *snap

	fsMu sync.Mutex
	fs   *files.Client // SFTP 懒开：第一次打开文件管理窗口时才建
}

// fileClient 返回这条会话的 SFTP 客户端，没有就开一个（复用同一根 SSH 连接）
func (s *session) fileClient() (*files.Client, error) {
	s.fsMu.Lock()
	defer s.fsMu.Unlock()
	if s.fs != nil {
		return s.fs, nil
	}
	conn := s.connOrNil()
	if conn == nil {
		return nil, fmt.Errorf("未连接")
	}
	c, err := files.New(conn.Client())
	if err != nil {
		return nil, err
	}
	s.fs = c
	return c, nil
}

// closeFiles 会话断开时顺手关掉 SFTP 子系统
func (s *session) closeFiles() {
	s.fsMu.Lock()
	c := s.fs
	s.fs = nil
	s.fsMu.Unlock()
	if c != nil {
		_ = c.Close()
	}
}

func (s *session) pushData(b []byte) {
	select {
	case s.data <- b:
	default: // 缓冲区满了就丢，避免拖死 SSH 读循环
	}
}

// pump 把终端输出合并后成批下发，避免每个数据包都注入一次脚本
func (s *session) pump() {
	for first := range s.data {
		buf := first
		timer := time.After(6 * time.Millisecond)
	collect:
		for {
			select {
			case more, ok := <-s.data:
				if !ok {
					break collect
				}
				buf = append(buf, more...)
			case <-timer:
				break collect
			}
			if len(buf) > 128*1024 {
				break
			}
		}
		emit(map[string]any{
			"type": "ssh:data",
			"sid":  s.id,
			"data": base64.StdEncoding.EncodeToString(buf),
		})
	}
}

// close 关掉这条会话的所有后台动作（不推进 gen，正在拨号的会话由 gen 自己作废）
func (s *session) close() {
	s.mu.Lock()
	m, p, c := s.mon, s.ping, s.conn
	s.mon, s.ping, s.conn = nil, nil, nil
	s.mu.Unlock()
	if m != nil {
		m.Stop()
	}
	if p != nil {
		p.Stop()
	}
	if c != nil {
		c.Close()
	}
	s.closeFiles()
}

func getSession(id string) *session {
	sessMu.Lock()
	defer sessMu.Unlock()
	return sessions[id]
}

func newSession(id string, rec store.Host) *session {
	s := &session{
		id:   id,
		rec:  rec,
		gen:  time.Now().UnixNano(),
		data: make(chan []byte, 256),
		snap: newSnap(),
	}
	s.snap.set("host", rec.Host)
	s.snap.set("name", rec.Name)
	sessMu.Lock()
	old := sessions[id]
	sessions[id] = s
	sessMu.Unlock()
	if old != nil {
		old.close()
	}
	go s.pump()
	return s
}

func (s *session) isCurrent(gen int64) bool {
	sessMu.Lock()
	defer sessMu.Unlock()
	cur := sessions[s.id]
	return cur == s && s.gen == gen
}

// emit 只发送当前会话的事件，避免旧连接的数据污染重连后的快照。
func (s *session) emit(ev map[string]any) {
	if getSession(s.id) != s {
		return
	}
	emitSess(s.id, ev)
}

// installConn 在会话表锁内完成有效性检查和安装，连接成功后立即断开也不会泄漏。
func (s *session) installConn(gen int64, c *sshx.Conn) bool {
	sessMu.Lock()
	defer sessMu.Unlock()
	if sessions[s.id] != s || s.gen != gen {
		return false
	}
	s.mu.Lock()
	s.conn = c
	s.mu.Unlock()
	return true
}

func removeSession(id string) {
	removeSessionIf(id, nil)
}

// removeSessionIf 只删除指定会话；旧连接异步结束时不能误删同 ID 的新连接。
func removeSessionIf(id string, expected *session) {
	sessMu.Lock()
	s := sessions[id]
	if expected == nil || s == expected {
		delete(sessions, id)
	} else {
		s = nil
	}
	sessMu.Unlock()
	if s != nil {
		s.close()
	}
}

func closeAllSessions() {
	sessMu.Lock()
	list := make([]*session, 0, len(sessions))
	for _, s := range sessions {
		list = append(list, s)
	}
	sessions = map[string]*session{}
	sessMu.Unlock()
	for _, s := range list {
		s.close()
	}
}

// emitSess 下发一条属于某会话的事件，同时更新该会话的快照（给弹出的独立窗口用）
func emitSess(sid string, ev map[string]any) {
	if sid != "" {
		if s := getSession(sid); s != nil {
			s.snap.apply(ev)
		}
	}
	if sid != "" {
		ev["sid"] = sid
	}
	emit(map[string]any{"type": "mon:event", "event": ev})
}

// emitMon 下发一条与具体会话无关的事件（例如选完私钥文件）
func emitMon(ev map[string]any) {
	emit(map[string]any{"type": "mon:event", "event": ev})
}

/* -------------------------------- 快照 -------------------------------- */

// snap 保存一条会话最近的全部指标，弹出的独立窗口按 sid 拉取它
type snap struct {
	mu   sync.Mutex
	data map[string]any
}

func newSnap() *snap {
	return &snap{data: map[string]any{
		"state":    "connecting",
		"message":  "",
		"stats":    nil,
		"info":     nil,
		"procs":    []any{},
		"conns":    []any{},
		"vols":     []any{},
		"detail":   nil,
		"banner":   "",
		"hist":     map[string]any{"cpu": []any{}, "down": []any{}, "up": []any{}},
		"ping":     []any{},
		"pingLast": nil,
		"route": map[string]any{
			"running": false, "hops": []any{}, "target": "", "tool": "",
			"err": "", "ms": 0, "count": 0, "geoBusy": false, "local": "",
		},
	}}
}

func (s *snap) set(k string, v any) {
	s.mu.Lock()
	s.data[k] = v
	s.mu.Unlock()
}

func (s *snap) get(k string) any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.data[k]
}

// dump 返回可直接 marshal 的浅拷贝
func (s *snap) dump() map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]any, len(s.data))
	for k, v := range s.data {
		out[k] = v
	}
	return out
}

func pushRing(arr []any, v any, max int) []any {
	arr = append(arr, v)
	if len(arr) > max {
		arr = arr[len(arr)-max:]
	}
	return arr
}

func (s *snap) apply(ev map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	switch ev["type"] {
	case "state":
		if v, ok := ev["state"]; ok {
			s.data["state"] = v
		}
		if v, ok := ev["message"]; ok {
			s.data["message"] = v
		}
		if v, ok := ev["host"]; ok {
			s.data["host"] = v
		}
		if v, ok := ev["name"]; ok {
			s.data["name"] = v
		}
	case "stats":
		s.data["stats"] = ev
		if h, ok := s.data["hist"].(map[string]any); ok {
			h["cpu"] = pushRing(toAnySlice(h["cpu"]), subNum(ev, "cpu", "total"), 15)
			h["down"] = pushRing(toAnySlice(h["down"]), subNum(ev, "net", "rxSpeed"), 15)
			h["up"] = pushRing(toAnySlice(h["up"]), subNum(ev, "net", "txSpeed"), 15)
		}
	case "procs":
		s.data["procs"] = ev["list"]
	case "conns":
		s.data["conns"] = ev["list"]
		s.data["hasBytes"] = ev["hasBytes"]
	case "vol":
		s.data["vols"] = ev["list"]
	case "ping":
		ok, _ := ev["ok"].(bool)
		var v any
		if ok {
			ms, _ := ev["ms"].(float64)
			v = ms
			s.data["pingLast"] = ms
		}
		s.data["ping"] = pushRing(toAnySlice(s.data["ping"]), v, 15)
	case "sysinfo":
		s.data["info"] = ev
	case "banner":
		s.data["banner"] = ev["text"]
	case "route":
		s.applyRoute(ev)
	}
}

func (s *snap) applyRoute(ev map[string]any) {
	r, _ := s.data["route"].(map[string]any)
	if r == nil {
		return
	}
	switch ev["phase"] {
	case "start":
		r["running"] = true
		r["hops"] = []any{}
		r["target"] = ev["target"]
		r["local"] = ev["local"]
		r["tool"] = ""
		r["err"] = ""
		r["ms"] = 0
		r["count"] = 0
	case "hop":
		// 事件里的 hop 可能是结构体（走快照时没过 JSON），统一转成 map 再存
		if h := toMap(ev["hop"]); len(h) > 0 {
			r["hops"] = append(toAnySlice(r["hops"]), h)
		}
	case "geo":
		h, _ := r["hops"].([]any)
		for _, item := range h {
			m, _ := item.(map[string]any)
			if m != nil && m["ip"] == ev["ip"] && (m["geo"] == nil || m["geo"] == "") {
				m["geo"] = ev["text"]
			}
		}
	case "asn":
		h, _ := r["hops"].([]any)
		for _, item := range h {
			m, _ := item.(map[string]any)
			if m != nil && m["ip"] == ev["ip"] {
				if v, ok := ev["asn"]; ok {
					m["asn"] = v
				}
				if v, ok := ev["asnName"]; ok {
					m["asnName"] = v
				}
			}
		}
	case "geoStart":
		r["geoBusy"] = true
	case "geoDone":
		r["geoBusy"] = false
	case "done":
		r["running"] = false
		if v, ok := ev["tool"]; ok {
			r["tool"] = v
		}
		if v, ok := ev["ms"]; ok {
			r["ms"] = v
		}
		if v, ok := ev["err"]; ok {
			r["err"] = v
		}
		if v, ok := ev["hops"]; ok {
			r["count"] = v
		}
	}
}

func toAnySlice(v any) []any {
	if a, ok := v.([]any); ok {
		return a
	}
	return []any{}
}

func subNum(ev map[string]any, k1, k2 string) any {
	m, _ := ev[k1].(map[string]any)
	if m == nil {
		return 0
	}
	return m[k2]
}

/* -------------------------------- 宿主调用 -------------------------------- */

type callReq struct {
	Method string            `json:"m"`
	Args   []json.RawMessage `json:"a"`
	N      int64             `json:"n"` // 前端自己的请求号，异步回包按它认领
}

// emitTo 只把事件推给某个窗口（异步回包必须回到发起请求的那个窗口）
func emitTo(v webview2.WebView, val any) {
	if v == nil {
		return
	}
	b, err := json.Marshal(val)
	if err != nil {
		return
	}
	js := "__hostEmit(" + string(b) + ")"
	evalOn(v, js)
}

// asyncTo 把一段可能很慢的活儿（远端命令、打包、查库）丢到后台跑：
// 桥调用立刻返回 {__pending:true}，跑完按请求号把结果推回发起窗口。
// WebView2 的绑定回调是在窗口自己的 UI 线程上跑的，在里面同步等网络 = 整个窗口卡住。
func asyncTo(src webview2.WebView, n int64, fn func() any) string {
	go func() {
		defer func() {
			if r := recover(); r != nil {
				appendLog("async panic: " + fmt.Sprint(r))
				emitTo(src, map[string]any{"type": "reply", "n": n,
					"data": map[string]any{"ok": false, "message": fmt.Sprintf("内部错误：%v", r)}})
			}
		}()
		emitTo(src, map[string]any{"type": "reply", "n": n, "data": fn()})
	}()
	s, _ := jsonResult(map[string]any{"__pending": true})
	return s
}

func handleCallFrom(src webview2.WebView, raw string) (out string, err error) {
	var req callReq
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		appendLog("bad call: " + raw[:min(len(raw), 200)])
		return jsonResult(map[string]any{"ok": false, "message": "参数错误：" + err.Error()})
	}
	// 任何一个桥调用里踩到边角数据，都不该把整个窗口带走
	defer func() {
		if r := recover(); r != nil {
			appendLog("panic in " + req.Method + ": " + fmt.Sprint(r) + "\n" + string(debug.Stack()))
			s, _ := jsonResult(map[string]any{"ok": false, "message": fmt.Sprintf("内部错误：%v", r)})
			out, err = s, nil
		}
	}()
	switch req.Method {
	case "hosts.list":
		return jsonResult(store.List())
	case "hosts.save":
		var in store.HostView
		if err := arg(req.Args, 0, &in); err != nil {
			return jsonResult(map[string]any{"ok": false, "message": err.Error()})
		}
		list, err := store.Save(in)
		if err != nil {
			return jsonResult(map[string]any{"ok": false, "message": err.Error()})
		}
		emit(map[string]any{"type": "hosts", "hosts": list})
		return jsonResult(list)
	case "hosts.delete":
		var id string
		_ = arg(req.Args, 0, &id)
		removeSession(id)
		list, err := store.Delete(id)
		if err != nil {
			return jsonResult(map[string]any{"ok": false, "message": err.Error()})
		}
		emit(map[string]any{"type": "hosts", "hosts": list})
		return jsonResult(list)
	case "files.home", "files.list", "files.mkdir", "files.newfile", "files.remove", "files.rename",
		"files.paste", "files.chmod", "files.compress", "files.extract",
		"files.upload", "files.uploadpaths", "files.uploaddata", "files.download", "files.read", "files.write":
		// 文件管理全部异步：远端网络一慢，如果同步跑就会把界面线程卡住。
		// 前端带 req 号过来，做完了按 req 广播结果。
		var in fileReq
		_ = arg(req.Args, 0, &in)
		go runFileOp(req.Method, in)
		return jsonResult(map[string]any{"ok": true, "pending": true})
	case "hosts.pickKey":
		var owner uintptr
		if w := currentWin(); w != nil {
			owner = uintptr(w.Window())
		}
		// 对话框是模态的，同样不能堵住回调线程：立刻返回，选完再把路径推给前端
		go func() {
			p := <-winx.PickFileAsync(owner, "选择私钥文件")
			if p != "" {
				emitMon(map[string]any{"type": "keyfile", "path": p})
			}
		}()
		return jsonResult(map[string]any{"ok": true, "pending": true})
	case "hosts.checkKey":
		var in struct {
			ID         string `json:"id"`
			KeyText    string `json:"keyText"`
			KeyPath    string `json:"keyPath"`
			Passphrase string `json:"passphrase"`
		}
		_ = arg(req.Args, 0, &in)
		keyPath := strings.TrimSpace(in.KeyPath)
		keyText, pass := in.KeyText, in.Passphrase
		// 编辑已有主机时前端拿不到旧凭据：用保存着的加密备份和口令来校验，
		// 这样原私钥文件已经不在了也能正常保存。
		if in.ID != "" {
			if rec, ok := store.Resolve(in.ID); ok {
				if keyText == "" && rec.KeyText() != "" {
					keyText = rec.KeyText()
				}
				if pass == "" {
					pass = rec.Passphrase()
				}
			}
		}
		sig, err := sshx.LoadKey(keyPath, keyText, pass)
		if err != nil {
			return jsonResult(map[string]any{"ok": false, "message": err.Error()})
		}
		return jsonResult(map[string]any{"ok": true, "info": sshx.KeyInfo(sig)})
	case "ssh.connect":
		var in struct {
			ID   string `json:"id"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		if err := arg(req.Args, 0, &in); err != nil {
			return jsonResult(map[string]any{"ok": false, "message": err.Error()})
		}
		cfg, ok := store.Resolve(in.ID)
		if !ok {
			return jsonResult(map[string]any{"ok": false, "message": "主机不存在"})
		}
		sess := newSession(in.ID, cfg.Rec)
		// 连接必须异步：回调线程被占住的话 WebView2 的消息循环也跟着停，
		// 表现就是「点了连接，整个窗口卡住不动」。结果通过 state 事件回送。
		go func() {
			defer func() {
				if r := recover(); r != nil {
					appendLog("panic in doConnect: " + fmt.Sprint(r) + "\n" + string(debug.Stack()))
					sess.emit(map[string]any{"type": "state", "state": "error", "message": fmt.Sprintf("连接出错：%v", r)})
				}
			}()
			// 老记录只有私钥路径、没有加密备份：连之前补一份再重新读配置，
			// 这样本次连接就已经走备份，以后私钥文件丢了也还能连。
			if err := store.BackfillKeyBackup(sess.id); err != nil {
				appendLog("补写私钥备份失败: " + err.Error())
			} else if fresh, ok := store.Resolve(sess.id); ok {
				cfg = fresh
			}
			res := doConnect(sess, cfg, in.Cols, in.Rows)
			if ok, _ := res["ok"].(bool); !ok {
				msg, _ := res["message"].(string)
				if msg == "" {
					msg = "连接失败"
				}
				sess.emit(map[string]any{"type": "state", "state": "error", "message": msg})
				if msg == "已取消" {
					removeSessionIf(sess.id, sess)
				}
			}
		}()
		return jsonResult(map[string]any{"ok": true, "pending": true, "sid": in.ID})
	case "ssh.disconnect":
		var sid string
		_ = arg(req.Args, 0, &sid)
		if sid == "" {
			closeAllSessions()
		} else {
			removeSession(sid)
			emitSess(sid, map[string]any{"type": "state", "state": "closed", "message": "已断开"})
		}
		return jsonResult(map[string]any{"ok": true})
	case "ssh.send":
		var in struct {
			Sid  string `json:"sid"`
			Data string `json:"data"`
		}
		_ = arg(req.Args, 0, &in)
		raw, err := base64.StdEncoding.DecodeString(in.Data)
		if err != nil {
			raw = []byte(in.Data)
		}
		if s := getSession(in.Sid); s != nil {
			if c := s.connOrNil(); c != nil {
				c.Write(string(raw))
			}
		}
		return jsonResult(map[string]any{"ok": true})
	case "ssh.resize":
		var in struct {
			Sid  string `json:"sid"`
			Cols int    `json:"cols"`
			Rows int    `json:"rows"`
		}
		_ = arg(req.Args, 0, &in)
		if s := getSession(in.Sid); s != nil {
			if c := s.connOrNil(); c != nil {
				c.Resize(in.Cols, in.Rows)
			}
		}
		return jsonResult(map[string]any{"ok": true})
	case "proc.kill":
		var in struct {
			Sid    string `json:"sid"`
			PID    int    `json:"pid"`
			Signal string `json:"signal"`
		}
		_ = arg(req.Args, 0, &in)
		sig := strings.TrimSpace(in.Signal)
		if sig == "" {
			sig = "TERM"
		}
		sig = strings.TrimPrefix(sig, "SIG")
		if in.PID <= 0 {
			return jsonResult(map[string]any{"ok": false, "message": "PID 必须是正整数"})
		}
		if sig != "TERM" && sig != "KILL" {
			return jsonResult(map[string]any{"ok": false, "message": "只允许发送 TERM 或 KILL 信号"})
		}
		if sessionConn(in.Sid) == nil {
			return jsonResult(map[string]any{"ok": false, "message": "未连接"})
		}
		return asyncTo(src, req.N, func() any {
			c := sessionConn(in.Sid)
			if c == nil {
				return map[string]any{"ok": false, "message": "未连接"}
			}
			out, err := c.Exec(fmt.Sprintf("kill -%s %d 2>&1; echo \"@@RC:$?\"", sig, in.PID))
			if err != nil {
				return map[string]any{"ok": false, "message": err.Error()}
			}
			if i := strings.Index(out, "@@RC:"); i >= 0 {
				rc := strings.TrimSpace(out[i+5:])
				if rc != "0" {
					return map[string]any{"ok": false, "message": strings.TrimSpace(out[:i])}
				}
			}
			return map[string]any{"ok": true}
		}), nil
	case "sys.detail":
		var sid string
		_ = arg(req.Args, 0, &sid)
		if sessionConn(sid) == nil {
			return jsonResult(map[string]any{"ok": false, "message": "未连接"})
		}
		// 设备信息要跑好几条远端命令，绝不能压在窗口 UI 线程上（否则整窗卡住）
		return asyncTo(src, req.N, func() any {
			c := sessionConn(sid)
			if c == nil {
				return map[string]any{"ok": false, "message": "未连接"}
			}
			d, err := mon.Collect(c.Exec)
			if err != nil {
				return map[string]any{"ok": false, "message": err.Error()}
			}
			if s := getSession(sid); s != nil {
				s.snap.set("detail", d)
			}
			return map[string]any{"ok": true, "data": d}
		}), nil
	case "route.trace":
		var sid string
		_ = arg(req.Args, 0, &sid)
		go doTrace(sid)
		return jsonResult(map[string]any{"ok": true})
	case "panel.open":
		var in struct {
			Kind  string `json:"kind"`
			Sid   string `json:"sid"`
			Sort  string `json:"sort"`
			Extra string `json:"extra"`
		}
		_ = arg(req.Args, 0, &in)
		// WebView2 冷启动可能耗时数秒，openPanelSort 内部还会等窗口 ready。
		// 绝不能把这段等待压在主窗口的 hostCall 回调线程上，否则主窗口跟着假死。
		// 挂起当前 Promise 后立即归还 UI 线程，创建结果只回给发起打开操作的窗口。
		return asyncTo(src, req.N, func() any {
			ok := openPanelSort(in.Kind, in.Sid, in.Sort, in.Extra)
			return map[string]any{"ok": ok, "message": okIf(ok, "无法创建独立窗口", "已打开")}
		}), nil
	case "panel.closeSelf":
		// 关闭发起调用的那个窗口自己（WM_CLOSE 异步投递，不会把回调线程连同窗口一起拆没）
		if hwnd := uintptr(src.Window()); hwnd != 0 {
			winx.Close(hwnd)
		}
		return jsonResult(map[string]any{"ok": true})
	case "panel.close":
		var kind string
		_ = arg(req.Args, 0, &kind)
		panelMu.Lock()
		for k, p := range panels {
			if strings.HasPrefix(k, kind+"|") {
				winx.Close(p.hwnd)
			}
		}
		panelMu.Unlock()
		return jsonResult(map[string]any{"ok": true})
	case "geo.batch":
		// 归属地查询要走公网，快的几十毫秒、慢的可能好几秒。
		// 放到后台跑，查完再广播回去，绝不阻塞界面调用。
		var ips []string
		_ = arg(req.Args, 0, &ips)
		if len(ips) > 64 {
			ips = ips[:64]
		}
		list := append([]string(nil), ips...)
		go func() {
			clean := make([]string, 0, len(list))
			for _, raw := range list {
				clean = append(clean, stripPort(raw))
			}
			out := geo.LookupBatch(clean)
			if len(out) > 0 {
				broadcast(map[string]any{"type": "geo", "geo": out})
			}
		}()
		return jsonResult(map[string]any{"ok": true, "async": true})
	case "panel.snapshot":
		var sid string
		_ = arg(req.Args, 0, &sid)
		s := getSession(sid)
		if s == nil {
			return jsonResult(map[string]any{"ok": false, "message": "会话已关闭"})
		}
		return jsonResult(map[string]any{"ok": true, "snap": s.snap.dump()})
	case "sessions.list":
		sessMu.Lock()
		out := make([]map[string]any, 0, len(sessions))
		for _, s := range sessions {
			state, _ := s.snap.get("state").(string)
			name, _ := s.snap.get("name").(string)
			out = append(out, map[string]any{
				"sid":   s.id,
				"name":  name,
				"host":  s.rec.Host,
				"state": state,
			})
		}
		sessMu.Unlock()
		return jsonResult(map[string]any{"ok": true, "sessions": out})
	case "clip.read":
		return jsonResult(winx.ReadClipboard())
	case "clip.write":
		var text string
		_ = arg(req.Args, 0, &text)
		return jsonResult(winx.WriteClipboard(text))
	case "win.theme":
		// 主题以主进程为准：任一窗口切换后广播给主窗口与所有独立窗口
		var mode string
		_ = arg(req.Args, 0, &mode)
		mode = strings.ToLower(strings.TrimSpace(mode))
		themeMu.Lock()
		if mode == "light" || mode == "dark" {
			themeMode = mode
		}
		cur := themeMode
		themeMu.Unlock()
		if mode == "light" || mode == "dark" {
			broadcastTheme(cur)
		}
		return jsonResult(map[string]any{"ok": true, "mode": cur})
	case "settings.get":
		cur, def := store.KeyDirInfo()
		return jsonResult(map[string]any{"ok": true, "keyDir": cur, "defaultKeyDir": def})
	case "settings.pickKeyDir":
		// 选目录与目录迁移都放后台，选完把结果回给发起窗口；绝不阻塞界面线程
		var owner uintptr
		if w := currentWin(); w != nil {
			owner = uintptr(w.Window())
		}
		if hwnd := uintptr(src.Window()); hwnd != 0 {
			owner = hwnd
		}
		return asyncTo(src, req.N, func() any {
			picked := <-winx.PickDirAsync(owner, "选择密钥存放目录")
			winx.RestoreIfMinimized(owner)
			if strings.TrimSpace(picked) == "" {
				return map[string]any{"ok": true, "cancel": true}
			}
			dir, err := store.SetKeyDir(picked)
			if err != nil {
				return map[string]any{"ok": false, "message": err.Error()}
			}
			_, def := store.KeyDirInfo()
			return map[string]any{"ok": true, "keyDir": dir, "defaultKeyDir": def}
		}), nil
	case "settings.setKeyDir":
		var dir string
		_ = arg(req.Args, 0, &dir)
		return asyncTo(src, req.N, func() any {
			got, err := store.SetKeyDir(dir)
			if err != nil {
				return map[string]any{"ok": false, "message": err.Error()}
			}
			_, def := store.KeyDirInfo()
			return map[string]any{"ok": true, "keyDir": got, "defaultKeyDir": def}
		}), nil
	case "settings.openKeyDir":
		dir := store.Dir()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return jsonResult(map[string]any{"ok": false, "message": err.Error()})
		}
		winx.OpenURL(dir)
		return jsonResult(map[string]any{"ok": true})
	case "shell.open":
		var u string
		_ = arg(req.Args, 0, &u)
		u = strings.TrimSpace(u)
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			return jsonResult(map[string]any{"ok": false, "message": "只允许打开网页链接"})
		}
		winx.OpenURL(u)
		return jsonResult(map[string]any{"ok": true})
	case "app.info":
		return jsonResult(map[string]any{"version": version, "platform": "windows"})
	case "log":
		var text string
		_ = arg(req.Args, 0, &text)
		appendLog(text)
		return jsonResult(true)
	}
	return jsonResult(map[string]any{"ok": false, "message": "未知方法：" + req.Method})
}

func okIf(ok bool, bad, good string) string {
	if ok {
		return good
	}
	return bad
}

func (s *session) connOrNil() *sshx.Conn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.conn
}

func sessionConn(sid string) *sshx.Conn {
	if s := getSession(sid); s != nil {
		return s.connOrNil()
	}
	return nil
}

// stripPort 把 "1.2.3.4:5678"、"[::1]:22" 这类带端口的地址还原成纯 IP
func stripPort(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, "[") {
		if i := strings.Index(s, "]"); i > 0 {
			return s[1:i]
		}
	}
	if net.ParseIP(s) != nil {
		return s
	}
	if i := strings.LastIndex(s, ":"); i > 0 {
		host := s[:i]
		if net.ParseIP(host) != nil {
			return host
		}
	}
	return s
}

func arg(args []json.RawMessage, i int, dst any) error {
	if i >= len(args) {
		return fmt.Errorf("缺少参数")
	}
	return json.Unmarshal(args[i], dst)
}

func jsonResult(v any) (string, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return "null", nil
	}
	return string(b), nil
}

// appendLog 把前端错误写到 %TEMP%\sshconsole.log，方便排查
func appendLog(text string) {
	f, err := os.OpenFile(filepath.Join(os.TempDir(), "sshconsole.log"),
		os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "[%s] %s\n", time.Now().Format("15:04:05"), text)
}

/* -------------------------------- 连接流程 -------------------------------- */

func doConnect(sess *session, cfg *store.Resolved, cols, rows int) map[string]any {
	gen := sess.gen
	c, err := sshx.Dial(sshx.Config{
		Host:       cfg.Rec.Host,
		Port:       cfg.Rec.Port,
		User:       cfg.Rec.Username,
		AuthType:   cfg.Rec.AuthType,
		Password:   cfg.Password,
		KeyPath:    cfg.Rec.KeyPath,
		KeyText:    cfg.KeyText(),
		Passphrase: cfg.Passphrase(),
		Cols:       cols,
		Rows:       rows,
		OnData:     sess.pushData,
		OnClosed: func(msg string) {
			if sess.isCurrent(gen) {
				sess.emit(map[string]any{"type": "state", "state": "closed", "message": msg})
				sess.close()
			}
		},
	})
	if err != nil {
		return map[string]any{"ok": false, "message": err.Error()}
	}
	// 拨号期间用户可能又点了断开/重连；检查和安装必须是一段原子操作。
	if !sess.installConn(gen, c) {
		c.Close()
		return map[string]any{"ok": false, "message": "已取消"}
	}

	sess.emit(map[string]any{"type": "state", "state": "ready", "host": cfg.Rec.Host, "name": cfg.Rec.Name})

	m := mon.New(c.Exec, func(v any) {
		if ev, ok := v.(map[string]any); ok {
			sess.emit(ev)
		} else {
			sess.emit(toMap(v))
		}
	})
	p := latency.Start(cfg.Rec.Host, cfg.Rec.Port, func(ev latency.Event) {
		sess.emit(toMap(ev))
	})
	// 监控与延迟探测也在会话表锁内安装，断开时能可靠拿到并停止它们。
	sessMu.Lock()
	valid := sessions[sess.id] == sess && sess.gen == gen
	if valid {
		sess.mu.Lock()
		sess.mon, sess.ping = m, p
		sess.mu.Unlock()
	}
	sessMu.Unlock()
	if !valid {
		m.Stop()
		p.Stop()
		c.Close()
		return map[string]any{"ok": false, "message": "已取消"}
	}
	m.Start()

	go fetchBanner(sess)
	return map[string]any{"ok": true, "sid": sess.id, "host": cfg.Rec.Host, "name": cfg.Rec.Name}
}

// fetchBanner 取登录横幅：系统版本、运行时长、上次登录、/etc/motd
func fetchBanner(sess *session) {
	defer func() {
		if r := recover(); r != nil {
			appendLog("panic in fetchBanner: " + fmt.Sprint(r))
		}
	}()
	c := sess.connOrNil()
	if c == nil {
		return
	}
	cmd := `printf 'OS='; (. /etc/os-release 2>/dev/null; printf '%s' "$PRETTY_NAME"); ` +
		`printf '\nHOSTNAME='; hostname 2>/dev/null; ` +
		`printf '\nUPTIME='; (uptime -p 2>/dev/null || uptime 2>/dev/null); ` +
		`printf '\nLAST='; (last -n 1 2>/dev/null | head -n 1); ` +
		`printf '\n@@MOTD@@\n'; (cat /etc/motd 2>/dev/null | head -n 40)`
	out, err := c.Exec(cmd)
	if err != nil {
		return
	}
	osName, hostname, uptime, lastLogin, motd := "", "", "", "", ""
	if i := strings.Index(out, "@@MOTD@@"); i >= 0 {
		motd = strings.TrimSpace(out[i+len("@@MOTD@@"):])
		out = out[:i]
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "OS="):
			osName = strings.TrimSpace(line[3:])
		case strings.HasPrefix(line, "HOSTNAME="):
			hostname = strings.TrimSpace(line[9:])
		case strings.HasPrefix(line, "UPTIME="):
			uptime = strings.TrimSpace(line[7:])
		case strings.HasPrefix(line, "LAST="):
			lastLogin = strings.TrimSpace(line[5:])
		}
	}
	var b strings.Builder
	b.WriteString("\r\n\x1b[32m● 已连接 " + sess.rec.Host)
	if sess.rec.Port != 22 {
		b.WriteString(fmt.Sprintf(":%d", sess.rec.Port))
	}
	b.WriteString("（" + sess.rec.Username + "）\x1b[0m\r\n")
	var meta []string
	if osName != "" {
		meta = append(meta, osName)
	}
	if hostname != "" {
		meta = append(meta, hostname)
	}
	if uptime != "" {
		meta = append(meta, uptime)
	}
	if len(meta) > 0 {
		b.WriteString("\x1b[90m  " + strings.Join(meta, " · ") + "\x1b[0m\r\n")
	}
	if lastLogin != "" && !strings.HasPrefix(lastLogin, "wtmp") {
		b.WriteString("\x1b[90m  上次登录：" + strings.ReplaceAll(lastLogin, "  ", " ") + "\x1b[0m\r\n")
	}
	if motd != "" {
		for _, line := range strings.Split(motd, "\n") {
			b.WriteString("\x1b[90m  " + line + "\x1b[0m\r\n")
		}
	}
	b.WriteString("\r\n")
	sess.emit(map[string]any{"type": "banner", "text": b.String()})
}

/* ------------------------------- 路由跟踪 ------------------------------- */

// doTrace 从本机发起 ICMP 逐跳探测（本机 → 路由器 → 运营商 → 目标）
func doTrace(sid string) {
	defer func() {
		if r := recover(); r != nil {
			appendLog("panic in doTrace: " + fmt.Sprint(r) + "\n" + string(debug.Stack()))
			emitSess(sid, map[string]any{"type": "route", "phase": "done", "err": fmt.Sprintf("内部错误：%v", r), "ms": 0})
		}
	}()
	s := getSession(sid)
	if s == nil {
		emitSess(sid, map[string]any{"type": "route", "phase": "done", "err": "未连接", "ms": 0})
		return
	}
	target := s.rec.Host
	start := time.Now()
	local := ltrace.LocalIP(target)
	emitSess(sid, map[string]any{"type": "route", "phase": "start", "target": target, "local": local})
	if local != "" {
		emitSess(sid, map[string]any{"type": "route", "phase": "hop", "hop": ltrace.Hop{N: 0, IP: local, Note: "本机"}})
	}

	pump := newGeoPump(sid)
	var count int
	res, err := ltrace.Trace(target, 30, 3, func(h ltrace.Hop) {
		count++
		emitSess(sid, map[string]any{"type": "route", "phase": "hop", "hop": h})
		if h.IP != "" {
			pump.push(h.IP) // 归属地在探测过程中就开始查，不用等全部跳跑完
		}
	})
	pump.close()

	out := map[string]any{
		"type":  "route",
		"phase": "done",
		"tool":  "本机 ICMP",
		"ms":    time.Since(start).Milliseconds(),
		"hops":  count,
	}
	if res != nil && res.Target != "" {
		out["target"] = res.Target
	}
	if err != nil {
		out["err"] = err.Error()
	}
	emitSess(sid, out)
}

/* ------------------------------ 归属地补充器 ------------------------------ */

// geoPump 攒 IP、攒够一小批就查一次：ip-api 从国内访问一次往返 0.5~3 秒，
// 逐跳串行查会慢到没法看，批量 + 边跟踪边查才能让「位置」列跟得上。
type geoPump struct {
	sid   string
	ch    chan string
	mu    sync.Mutex
	sent  map[string]bool
	queue []string
}

const geoQuiet = 500 * time.Millisecond

func newGeoPump(sid string) *geoPump {
	p := &geoPump{sid: sid, ch: make(chan string, 96), sent: map[string]bool{}}
	go p.run()
	return p
}

func (p *geoPump) push(ip string) {
	if ip == "" {
		return
	}
	select {
	case p.ch <- ip:
	default:
	}
}

func (p *geoPump) close() { close(p.ch) }

func (p *geoPump) already(ip string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.sent[ip]
}

func (p *geoPump) mark(ip string) {
	p.mu.Lock()
	p.sent[ip] = true
	p.mu.Unlock()
}

func (p *geoPump) inQueue(ip string) bool {
	for _, q := range p.queue {
		if q == ip {
			return true
		}
	}
	return false
}

func (p *geoPump) flush(started *bool) {
	if len(p.queue) == 0 {
		return
	}
	if !*started {
		*started = true
		emitSess(p.sid, map[string]any{"type": "route", "phase": "geoStart"})
	}
	batch := append([]string(nil), p.queue...)
	p.queue = p.queue[:0]
	found := geo.LookupBatch(batch)
	for _, ip := range batch {
		p.mark(ip) // 查不到也算查过，避免反复重试拖慢
		if g := found[ip]; g != "" {
			emitSess(p.sid, map[string]any{"type": "route", "phase": "geo", "ip": ip, "text": g})
		}
	}
	// ASN 单独走 DNS 接口，和归属地一样一批一起查
	asns := geo.ASNLookupBatch(batch)
	for _, ip := range batch {
		if a, ok := asns[ip]; ok && a.ASN != 0 {
			emitSess(p.sid, map[string]any{"type": "route", "phase": "asn", "ip": ip, "asn": a.ASN, "asnName": a.Name})
		}
	}
}

func (p *geoPump) run() {
	var started bool
	timer := time.NewTimer(time.Hour)
	if !timer.Stop() {
		<-timer.C
	}
	for {
		select {
		case ip, ok := <-p.ch:
			if !ok {
				p.flush(&started)
				if started {
					emitSess(p.sid, map[string]any{"type": "route", "phase": "geoDone"})
				}
				return
			}
			if p.already(ip) || p.inQueue(ip) {
				continue
			}
			p.queue = append(p.queue, ip)
			// 每来一个新 IP 就重置计时：等 500ms 没有新 IP 再发这一批
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(geoQuiet)
		case <-timer.C:
			p.flush(&started)
		}
	}
}

/* ------------------------------ 独立明细窗口 ------------------------------ */

// panelOwner 取某个独立窗口的顶层句柄，拿它给系统文件对话框当 owner。
// 直接拿 WebView2 控件句柄当 owner，对话框关掉后窗口状态会被搞乱。
func panelOwner(kind, sid string) uintptr {
	panelMu.Lock()
	defer panelMu.Unlock()
	if p := panels[kind+"|"+sid]; p != nil {
		return p.hwnd
	}
	// 同类但带了额外 key 的窗口（如编辑器 editor|sid|hash）兜底匹配一个
	prefix := kind + "|" + sid + "|"
	for k, p := range panels {
		if strings.HasPrefix(k, prefix) {
			return p.hwnd
		}
	}
	return 0
}

// openPanelSort 给卡片明细开一个真正的独立窗口（第二个 WebView2 实例，独立线程），
// 可带默认排序（CPU / 内存两张卡现在共用一个「进程排行」窗口）。
// kind=editor 时 extra 为文件路径：不同文件各自独立开窗，同一文件再开只置前已有窗口。
func openPanelSort(kind, sid, sortKey, extra string) bool {
	if kind == "" {
		return false
	}
	key := kind + "|" + sid
	if kind == "editor" && extra != "" {
		h := fnv.New64a()
		_, _ = h.Write([]byte(extra))
		key += "|" + strconv.FormatUint(h.Sum64(), 16)
	}
	panelMu.Lock()
	if p := panels[key]; p != nil {
		panelMu.Unlock()
		winx.BringToFront(p.hwnd)
		if sortKey != "" && p.view != nil {
			js := "__procSort(" + strconv.Quote(sortKey) + ")"
			v := p.view
			evalOn(v, js)
		}
		return true
	}
	panelMu.Unlock()

	title, w, h := panelMeta(kind)
	// 每个独立窗口用自己的 user data 目录：共用一个目录时，
	// 关掉其中一个窗口会连带把共享的浏览器进程带走，剩下的窗口就一起废了。
	dataDir := filepath.Join(os.Getenv("LOCALAPPDATA"), "SSH Console", "webview-panel", safeDir(key))
	_ = os.MkdirAll(dataDir, 0o755)
	ready := make(chan bool, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		v := webview2.NewWithOptions(webview2.WebViewOptions{
			AutoFocus: true,
			DataPath:  dataDir,
			WindowOptions: webview2.WindowOptions{
				Title:  title,
				Width:  uint(w),
				Height: uint(h),
			},
		})
		if v == nil {
			ready <- false
			return
		}
		if err := v.Bind("hostCall", func(raw string) (string, error) { return handleCallFrom(v, raw) }); err != nil {
			appendLog("panel bind: " + err.Error())
			v.Destroy()
			ready <- false
			return
		}
		panelMu.Lock()
		panels[key] = &panelHandle{hwnd: uintptr(v.Window()), view: v}
		panelMu.Unlock()

		// 新窗口默认位置是系统随手给的（可能贴边甚至跑出屏幕），摆到屏幕正中
		winx.Center(uintptr(v.Window()))
		winx.BringToFront(uintptr(v.Window()))
		// 独立窗口也要用同一个应用图标，否则标题栏/任务栏是 Windows 默认图标
		if icoPath, err := extractIcon(); err == nil {
			winx.SetWindowIcon(uintptr(v.Window()), icoPath)
		}
		// 文件管理窗口要能接住从资源管理器拖进来的文件/文件夹
		if !winx.EnableExternalDrop(winx.ControllerOf(v)) && kind == "files" {
			appendLog("panel external drop: 未能打开 " + key)
		}
		// 页面里拿不到真实路径（文件夹会变成 0 字节 File），所以在窗口上自己接管拖放，
		// 从 CF_HDROP 读路径再交给页面 → 后端按本地路径上传，文件夹也能整棵传上去
		if kind == "files" {
			cnt, msg := winx.RegisterFileDropDeep(uintptr(v.Window()), func(paths []string) {
				b, jerr := json.Marshal(paths)
				if jerr != nil {
					return
				}
				js := "window.nativeDrop && window.nativeDrop(" + string(b) + ")"
				evalOn(v, js)
			}, func(on bool) {
				js := "window.nativeDrag && window.nativeDrag(" + strconv.FormatBool(on) + ")"
				evalOn(v, js)
			})
			appendLog(fmt.Sprintf("panel native drop: %d 个窗口 OK %s%s", cnt, msg, key))
			if cnt == 0 {
				appendLog("panel native drop: 未能接管 " + key)
			}
		}

		target := fileURL("index.html") + "?panel=" + url.QueryEscape(kind) + "&sid=" + url.QueryEscape(sid)
		if sortKey != "" {
			target += "&sort=" + url.QueryEscape(sortKey)
		}
		if extra != "" {
			target += "&extra=" + url.QueryEscape(extra)
		}
		v.Navigate(target)
		ready <- true
		v.Run() // 关窗后返回
		if kind == "files" {
			winx.UnregisterFileDropDeep(uintptr(v.Window()))
		}

		panelMu.Lock()
		delete(panels, key)
		panelMu.Unlock()
		v.Destroy()
	}()

	select {
	case ok := <-ready:
		return ok
	case <-time.After(8 * time.Second):
		appendLog("panel window timeout: " + key)
		return false
	}
}

func panelMeta(kind string) (string, int, int) {
	switch kind {
	case "proc":
		return "进程排行", 980, 700
	case "cpu": // 老参数兼容：CPU / 内存两张卡已合并成「进程排行」
		return "进程排行", 980, 700
	case "mem":
		return "进程排行", 980, 700
	case "net":
		return "连接信息", 1240, 700
	case "route":
		return "路由跟踪", 940, 660
	case "files":
		return "文件管理", 1120, 720
	case "editor":
		return "编辑器", 1000, 720
	case "info":
		return "服务器信息", 1040, 760
	case "hostnew":
		return "新增主机", 680, 720
	default:
		return "SSH Console", 900, 640
	}
}

// safeDir 把 "cpu|111.2.3.4" 这种 key 变成能当目录名的字符串
func safeDir(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	out := b.String()
	if out == "" {
		out = "panel"
	}
	return out
}
