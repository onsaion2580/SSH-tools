// Package mon 采集远端 Linux 指标并计算速率。
// 这里的解析函数都是从 Electron 版的 app/monitor.js 一对一翻译过来的，
// 保证前端拿到的事件字段完全一致。
package mon

import (
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var ignoredIface = regexp.MustCompile(`^(lo|docker.*|veth.*|br-.*|virbr.*|cbni.*|cni.*|flannel.*|kube.*|tun.*|tap.*)$`)

// 只统计整盘设备，跳过分区（sdX1）与 loop/ram
var wholeDisk = regexp.MustCompile(`^(sd[a-z]+|hd[a-z]+|vd[a-z]+|xvd[a-z]+|nvme\d+n\d+|mmcblk\d+|dm-\d+|md\d+)$`)

/* ---------------------------------- 类型 ---------------------------------- */

type cpuRow struct {
	idle, total float64
}

// CPUSnap 是一次 /proc/stat 快照
type CPUSnap struct {
	agg  cpuRow
	per  []cpuRow
	NCPU int
}

// CPUUse 是前端要的 CPU 占用
type CPUUse struct {
	Total float64   `json:"total"`
	Cores []float64 `json:"cores"`
}

// Mem 内存
type Mem struct {
	TotalKb     float64 `json:"totalKb"`
	UsedKb      float64 `json:"usedKb"`
	AvailKb     float64 `json:"availKb"`
	FreeKb      float64 `json:"freeKb"`
	CachedKb    float64 `json:"cachedKb"`
	SwapTotalKb float64 `json:"swapTotalKb"`
	SwapUsedKb  float64 `json:"swapUsedKb"`
	UsedPercent float64 `json:"usedPercent"`
}

// Iface 单张网卡
type Iface struct {
	Name string `json:"name"`
	Rx   uint64 `json:"rx"`
	Tx   uint64 `json:"tx"`
}

// Net 网速
type Net struct {
	RxSpeed *float64 `json:"rxSpeed"`
	TxSpeed *float64 `json:"txSpeed"`
	RxTotal uint64   `json:"rxTotal"`
	TxTotal uint64   `json:"txTotal"`
	Ifaces  []Iface  `json:"ifaces"`
}

// Disk 磁盘读写
type Disk struct {
	ReadSpeed  float64 `json:"readSpeed"`
	WriteSpeed float64 `json:"writeSpeed"`
	IOPS       float64 `json:"iops"`
	Latency    float64 `json:"latency"`
	Util       float64 `json:"util"`
}

// Stats 基础指标事件
type Stats struct {
	Type string  `json:"type"`
	CPU  *CPUUse `json:"cpu"`
	NCPU int     `json:"ncpu"`
	Mem  Mem     `json:"mem"`
	Disk *Disk   `json:"disk"`
	Net  Net     `json:"net"`
	TS   int64   `json:"ts"`
}

// SysInfo 系统信息事件
type SysInfo struct {
	Type     string `json:"type"`
	OS       string `json:"os"`
	Kernel   string `json:"kernel"`
	Hostname string `json:"hostname"`
	NCPU     int    `json:"ncpu"`
	PageSize int    `json:"pageSize"`
	IsRoot   bool   `json:"isRoot"`
}

// Proc 单个进程
type Proc struct {
	PID        int     `json:"pid"`
	Name       string  `json:"name"`
	State      string  `json:"state"`
	CPU        float64 `json:"cpu"`
	RssKb      float64 `json:"rssKb"`
	MemPercent float64 `json:"memPercent"`
	Threads    int     `json:"threads"`
}

// ProcsEvent 进程排行事件
type ProcsEvent struct {
	Type string `json:"type"`
	List []Proc `json:"list"`
	TS   int64  `json:"ts"`
}

// Conn 单条连接
type Conn struct {
	Key       string   `json:"key"`
	Proto     string   `json:"proto"`
	State     string   `json:"state"`
	Local     string   `json:"local"`
	Peer      string   `json:"peer"`
	PID       int      `json:"pid"`
	Name      string   `json:"name"`
	Up        *float64 `json:"up"`
	Down      *float64 `json:"down"`
	UpTotal   *float64 `json:"upTotal"`
	DownTotal *float64 `json:"downTotal"`
}

// ConnsEvent 连接信息事件
type ConnsEvent struct {
	Type     string `json:"type"`
	List     []Conn `json:"list"`
	TS       int64  `json:"ts"`
	HasBytes bool   `json:"hasBytes"`
}

// ErrorEvent 采集错误
type ErrorEvent struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

// Vol 单个挂载点的容量（字节）
type Vol struct {
	FS      string  `json:"fs"`      // 设备名，如 /dev/vda1
	Mount   string  `json:"mount"`   // 挂载点，如 /
	Total   float64 `json:"total"`   // 总容量
	Avail   float64 `json:"avail"`   // 可用容量（普通用户可写）
	UsedPct float64 `json:"usedPct"` // df 给出的已用百分比
}

// VolsEvent 磁盘容量事件（连上时一次，之后每 30 秒一次）
type VolsEvent struct {
	Type string `json:"type"`
	List []Vol  `json:"list"`
	TS   int64  `json:"ts"`
}

type procRow struct {
	pid      int
	name     string
	state    string
	utime    float64
	stime    float64
	threads  int
	rssPages float64
}

type procSnap struct {
	total float64
	m     map[int]*procRow
}

type connRow struct {
	key   string
	proto string
	state string
	local string
	peer  string
	pid   int
	name  string
	sent  *float64
	recv  *float64
}

/* -------------------------------- 工具函数 -------------------------------- */

func round1(v float64) float64 { return math.Round(v*10) / 10 }
func round2(v float64) float64 { return math.Round(v*100) / 100 }
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
func atof(s string) float64 {
	v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
	return v
}
func atou(s string) uint64 {
	v, _ := strconv.ParseUint(strings.TrimSpace(s), 10, 64)
	return v
}

/* ---------------------------------- CPU ---------------------------------- */

// ParseProcStat 解析 /proc/stat
func ParseProcStat(text string) *CPUSnap {
	var rows []struct {
		name string
		row  cpuRow
	}
	for _, line := range strings.Split(text, "\n") {
		if !strings.HasPrefix(line, "cpu") {
			continue
		}
		f := strings.Fields(line)
		if len(f) < 5 {
			continue
		}
		v := make([]float64, 0, 8)
		for i := 1; i < len(f) && i <= 8; i++ {
			v = append(v, atof(f[i]))
		}
		var idle, total float64
		if len(v) > 3 {
			idle = v[3]
		}
		if len(v) > 4 {
			idle += v[4]
		}
		for _, x := range v {
			total += x
		}
		rows = append(rows, struct {
			name string
			row  cpuRow
		}{f[0], cpuRow{idle: idle, total: total}})
	}
	if len(rows) == 0 {
		return nil
	}
	snap := &CPUSnap{}
	found := false
	for _, r := range rows {
		if r.name == "cpu" {
			snap.agg = r.row
			found = true
		} else {
			snap.per = append(snap.per, r.row)
		}
	}
	if !found {
		var idle, total float64
		for _, r := range snap.per {
			idle += r.idle
			total += r.total
		}
		snap.agg = cpuRow{idle: idle, total: total}
	}
	snap.NCPU = len(snap.per)
	if snap.NCPU == 0 {
		snap.NCPU = 1
	}
	return snap
}

// CPUDelta 两次快照求占用
func CPUDelta(prev, cur *CPUSnap) *CPUUse {
	if prev == nil || cur == nil {
		return nil
	}
	pct := func(a, b cpuRow) float64 {
		dTotal := b.total - a.total
		if dTotal <= 0 {
			return 0
		}
		return clamp((1-(b.idle-a.idle)/dTotal)*100, 0, 100)
	}
	out := &CPUUse{Total: round1(pct(prev.agg, cur.agg)), Cores: []float64{}}
	n := len(cur.per)
	if len(prev.per) < n {
		n = len(prev.per)
	}
	for i := 0; i < n; i++ {
		out.Cores = append(out.Cores, round1(pct(prev.per[i], cur.per[i])))
	}
	return out
}

/* --------------------------------- 内存 ---------------------------------- */

// ParseMeminfo 解析 /proc/meminfo
func ParseMeminfo(text string) Mem {
	m := map[string]float64{}
	for _, line := range strings.Split(text, "\n") {
		i := strings.Index(line, ":")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		rest := strings.Fields(line[i+1:])
		if len(rest) == 0 {
			continue
		}
		m[key] = atof(rest[0])
	}
	total := m["MemTotal"]
	avail, ok := m["MemAvailable"]
	if !ok {
		avail = m["MemFree"] + m["Buffers"] + m["Cached"]
	}
	used := math.Max(0, total-avail)
	swapTotal := m["SwapTotal"]
	swapFree := m["SwapFree"]
	out := Mem{
		TotalKb:     total,
		UsedKb:      used,
		AvailKb:     avail,
		FreeKb:      m["MemFree"],
		CachedKb:    m["Cached"] + m["Buffers"],
		SwapTotalKb: swapTotal,
		SwapUsedKb:  math.Max(0, swapTotal-swapFree),
	}
	if total > 0 {
		out.UsedPercent = round1(used / total * 100)
	}
	return out
}

/* --------------------------------- 网卡 ---------------------------------- */

// ParseNetDev 解析 /proc/net/dev
func ParseNetDev(text string) (rx, tx uint64, ifaces []Iface) {
	ifaces = []Iface{}
	for _, line := range strings.Split(text, "\n") {
		i := strings.Index(line, ":")
		if i < 0 {
			continue
		}
		name := strings.TrimSpace(line[:i])
		if name == "" || strings.Contains(name, "|") {
			continue
		}
		f := strings.Fields(line[i+1:])
		if len(f) < 9 {
			continue
		}
		it := Iface{Name: name, Rx: atou(f[0]), Tx: atou(f[8])}
		ifaces = append(ifaces, it)
		if !ignoredIface.MatchString(name) {
			rx += it.Rx
			tx += it.Tx
		}
	}
	return
}

/* --------------------------------- 磁盘 ---------------------------------- */

type diskSnap struct {
	readBytes, writeBytes uint64
	rio, wio              float64
	ioMs, ioBusyMs        float64
}

func parseDiskstats(text string) diskSnap {
	var s diskSnap
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 14 {
			continue
		}
		if !wholeDisk.MatchString(f[2]) {
			continue
		}
		r := atof(f[3])
		rs := atof(f[5])
		rms := atof(f[6])
		w := atof(f[7])
		ws := atof(f[9])
		wms := atof(f[10])
		io := atof(f[12])
		s.readBytes += uint64(rs * 512)
		s.writeBytes += uint64(ws * 512)
		s.rio += r
		s.wio += w
		s.ioMs += rms + wms
		s.ioBusyMs += io
	}
	return s
}

/* ------------------------------ 进程快照 ------------------------------ */

// ParseProcStatAll 解析 /proc/*/stat 的拼接输出
func ParseProcStatAll(text string) map[int]*procRow {
	out := map[int]*procRow{}
	for _, line := range strings.Split(text, "\n") {
		open := strings.Index(line, "(")
		closeIdx := strings.LastIndex(line, ")")
		if open < 0 || closeIdx <= open {
			continue
		}
		pid, err := strconv.Atoi(strings.TrimSpace(line[:open]))
		if err != nil {
			continue
		}
		name := line[open+1 : closeIdx]
		rest := strings.Fields(line[closeIdx+1:])
		if len(rest) < 22 {
			continue
		}
		out[pid] = &procRow{
			pid:      pid,
			name:     name,
			state:    rest[0],
			utime:    atof(rest[11]),
			stime:    atof(rest[12]),
			threads:  int(atof(rest[17])),
			rssPages: atof(rest[21]),
		}
	}
	return out
}

func diffProcs(prev *procSnap, cur map[int]*procRow, curTotal float64, ncpu int, pageSize, memTotalKb float64) []Proc {
	var prevTotal float64
	var prevMap map[int]*procRow
	if prev != nil {
		prevTotal = prev.total
		prevMap = prev.m
	}
	dTotal := curTotal - prevTotal
	list := make([]Proc, 0, len(cur))
	for pid, p := range cur {
		var cpu float64
		if q, ok := prevMap[pid]; ok && dTotal > 0 {
			dProc := p.utime + p.stime - (q.utime + q.stime)
			if dProc > 0 {
				cpu = dProc / dTotal * 100 * float64(ncpu)
			}
		}
		rssKb := p.rssPages * pageSize / 1024
		var memPct float64
		if memTotalKb > 0 {
			memPct = round2(rssKb / memTotalKb * 100)
		}
		list = append(list, Proc{
			PID:        pid,
			Name:       p.name,
			State:      p.state,
			CPU:        round1(clamp(cpu, 0, 100*float64(ncpu))),
			RssKb:      math.Round(rssKb),
			MemPercent: memPct,
			Threads:    p.threads,
		})
	}
	return list
}

/* --------------------------- 连接信息 --------------------------- */

// ParseSs 解析 ss -tinap / ss -uanp
func ParseSs(text string) []*connRow {
	var out []*connRow
	var cur *connRow
	for _, raw := range strings.Split(text, "\n") {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		if strings.HasPrefix(raw, " ") || strings.HasPrefix(raw, "\t") {
			if cur != nil {
				if m := reBytesSent.FindStringSubmatch(raw); m != nil {
					v := atof(m[1])
					cur.sent = &v
				}
				if m := reBytesRecv.FindStringSubmatch(raw); m != nil {
					v := atof(m[1])
					cur.recv = &v
				}
			}
			continue
		}
		t := strings.Fields(raw)
		if len(t) == 0 {
			continue
		}
		if strings.EqualFold(t[0], "Netid") || strings.EqualFold(t[0], "State") {
			cur = nil
			continue
		}
		proto := "tcp"
		i := 0
		if reProto.MatchString(t[0]) {
			proto = strings.ToLower(t[0])
			i = 1
		}
		var state, local, peer, rest string
		if i < len(t) {
			state = t[i]
		}
		if i+3 < len(t) {
			local = t[i+3]
		}
		if i+4 < len(t) {
			peer = t[i+4]
		}
		if i+5 <= len(t) {
			rest = strings.Join(t[i+5:], " ")
		}
		if local == "" || !strings.Contains(local, ":") {
			continue
		}
		c := &connRow{proto: proto, state: state, local: local, peer: peer}
		if m := reUsers.FindStringSubmatch(rest); m != nil {
			c.name = m[1]
			c.pid = int(atof(m[2]))
		}
		c.key = connKey(c)
		out = append(out, c)
		cur = c
	}
	return out
}

var (
	reBytesSent = regexp.MustCompile(`bytes_sent:(\d+)`)
	reBytesRecv = regexp.MustCompile(`bytes_received:(\d+)`)
	reProto     = regexp.MustCompile(`(?i)^(tcp|udp|raw|sctp|icmp)`)
	reUsers     = regexp.MustCompile(`\(\("([^"]*)",pid=(\d+)`)
)

// ParseNetstat 解析 netstat -tunap
func ParseNetstat(text string) []*connRow {
	var out []*connRow
	for _, raw := range strings.Split(text, "\n") {
		t := strings.Fields(raw)
		if len(t) < 6 || !reNetstatProto.MatchString(t[0]) {
			continue
		}
		stateTok := ""
		procTok := ""
		if len(t) > 5 {
			stateTok = t[5]
		}
		if len(t) > 6 {
			procTok = t[6]
		}
		if procTok == "" && strings.Contains(stateTok, "/") {
			procTok = stateTok
			stateTok = ""
			_ = stateTok
		}
		c := &connRow{
			proto: strings.ToLower(reDigitsSuffix.ReplaceAllString(t[0], "")),
			state: stateTok,
			local: t[3],
			peer:  t[4],
		}
		if m := rePIDName.FindStringSubmatch(procTok); m != nil {
			c.pid = int(atof(m[1]))
			c.name = m[2]
		}
		c.key = connKey(c)
		out = append(out, c)
	}
	return out
}

var (
	reNetstatProto = regexp.MustCompile(`(?i)^(tcp|udp|tcp6|udp6)$`)
	reDigitsSuffix = regexp.MustCompile(`\d+$`)
	rePIDName      = regexp.MustCompile(`^(\d+)/(.*)$`)
)

func connKey(c *connRow) string {
	return strconv.Itoa(c.pid) + "|" + c.proto + "|" + c.local + "|" + c.peer
}

func diffConns(prev map[string]*connRow, cur []*connRow, dtSeconds float64) ([]Conn, map[string]*connRow) {
	next := map[string]*connRow{}
	list := []Conn{}
	for _, c := range cur {
		if c.state == "LISTEN" || c.state == "UNCONN" {
			continue
		}
		// 上下行各自独立判断：ss 有的套接字只有 bytes_sent 没有 bytes_received
		// （半关闭、刚建连、内核没统计到），以前四个指针只判了两个，
		// 碰到这种套接字就会在 *c.recv 上解空指针，整个进程直接闪退。
		var up, down *float64
		if dtSeconds > 0 {
			if p, ok := prev[c.key]; ok {
				if c.sent != nil && p.sent != nil {
					u := math.Max(0, (*c.sent-*p.sent)/dtSeconds)
					up = &u
				}
				if c.recv != nil && p.recv != nil {
					d := math.Max(0, (*c.recv-*p.recv)/dtSeconds)
					down = &d
				}
			}
		}
		next[c.key] = c
		name := c.name
		if name == "" {
			name = "—"
		}
		list = append(list, Conn{
			Key: c.key, Proto: c.proto, State: c.state, Local: c.local,
			Peer: c.peer, PID: c.pid, Name: name,
			Up: up, Down: down, UpTotal: c.sent, DownTotal: c.recv,
		})
	}
	return list, next
}

/* ------------------------------- 采集命令 ------------------------------- */

const (
	cmdBase = `export LC_ALL=C; echo '@@STAT'; cat /proc/stat 2>/dev/null; ` +
		`echo '@@MEM'; cat /proc/meminfo 2>/dev/null; ` +
		`echo '@@NET'; cat /proc/net/dev 2>/dev/null; ` +
		`echo '@@DISK'; cat /proc/diskstats 2>/dev/null; ` +
		`echo '@@END'`

	cmdProcs = `export LC_ALL=C; echo '@@STAT'; cat /proc/stat 2>/dev/null; ` +
		`echo '@@PS'; cat /proc/[0-9]*/stat 2>/dev/null; echo '@@END'`

	cmdConns = `export LC_ALL=C; ` +
		`if command -v ss >/dev/null 2>&1; then echo '@@SS'; ss -tinap 2>/dev/null; echo '@@UDP'; ss -uanp 2>/dev/null; ` +
		`else echo '@@NETSTAT'; netstat -tunap 2>/dev/null; fi; echo '@@END'`

	cmdSysinfo = `export LC_ALL=C; ` +
		`echo '@@OS'; (cat /etc/os-release 2>/dev/null | grep -E '^(PRETTY_NAME)=' || cat /etc/issue 2>/dev/null | head -1); ` +
		`echo '@@KERNEL'; uname -sr; echo '@@HOST'; hostname; ` +
		`echo '@@NPROC'; nproc 2>/dev/null || grep -c '^processor' /proc/cpuinfo; ` +
		`echo '@@PAGE'; getconf PAGESIZE 2>/dev/null || echo 4096; ` +
		`echo '@@UID'; id -u; echo '@@END'`

	// -P POSIX 固定列、-k 以 1K 块、-l 只看本地文件系统（避免卡在失联的 NFS 上）
	cmdDF = `export LC_ALL=C; echo '@@DF'; df -Pkl 2>/dev/null; echo '@@END'`
)

var reMark = regexp.MustCompile(`^@@([A-Z0-9]+)\s*$`)

// SplitSections 按 @@MARK 切分脚本输出
func SplitSections(text string) map[string]string {
	out := map[string]string{}
	key := ""
	var buf []string
	flush := func() {
		if key != "" {
			out[key] = strings.Join(buf, "\n")
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if m := reMark.FindStringSubmatch(line); m != nil {
			flush()
			key = m[1]
			buf = buf[:0]
			if key == "END" {
				return out
			}
			continue
		}
		if key != "" {
			buf = append(buf, line)
		}
	}
	flush()
	return out
}

/* --------------------------------- 轮询器 --------------------------------- */

// Monitor 周期性采集，结果通过 emit 回调抛出
type Monitor struct {
	exec       func(string) (string, error)
	emit       func(any)
	stopCh     chan struct{}
	wg         sync.WaitGroup
	pageSize   float64
	ncpu       int
	memTotalKb float64

	prevCPU *CPUSnap
	prevNet struct {
		rx, tx  uint64
		ts      int64
		disk    diskSnap
		hasDisk bool
	}
	prevNetSet bool
	prevProcs  *procSnap
	prevConns  map[string]*connRow
	lastConnTs int64

	busyBase, busyProc, busyConn sync.Mutex
}

// New 创建采集器；exec 负责在远端执行命令
func New(exec func(string) (string, error), emit func(any)) *Monitor {
	return &Monitor{exec: exec, emit: emit, stopCh: make(chan struct{}), ncpu: 1, pageSize: 4096}
}

// Start 启动采集循环
func (m *Monitor) Start() {
	m.wg.Add(4)
	go m.loop(1000*time.Millisecond, m.tickBase) // 1 秒一次：前端图表按 15 秒窗口取 15 个点
	go m.loop(3000*time.Millisecond, m.tickProcs)
	go m.loop(2000*time.Millisecond, m.tickConns)
	go m.loop(30*time.Second, m.tickVol) // 连上先跑一次，之后每 30 秒一次
	go m.sysinfo()
}

// Stop 停止采集
func (m *Monitor) Stop() {
	select {
	case <-m.stopCh:
		return
	default:
		close(m.stopCh)
	}
	m.wg.Wait()
}

func (m *Monitor) loop(iv time.Duration, fn func()) {
	defer m.wg.Done()
	safe := func() {
		// 一次采集出错（远端输出奇怪、解析踩到边角数据）不该整个程序陪葬：
		// 兜住 panic，下一拍继续采
		defer func() { _ = recover() }()
		fn()
	}
	safe()
	t := time.NewTicker(iv)
	defer t.Stop()
	for {
		select {
		case <-m.stopCh:
			return
		case <-t.C:
			safe()
		}
	}
}

func (m *Monitor) alive() bool {
	select {
	case <-m.stopCh:
		return false
	default:
		return true
	}
}

func (m *Monitor) sysinfo() {
	sec, err := m.run(cmdSysinfo)
	if err != nil {
		m.emit(ErrorEvent{Type: "error", Message: "系统信息采集失败：" + err.Error()})
		return
	}
	if v := atof(sec["PAGE"]); v > 0 {
		m.pageSize = v
	}
	if v := atof(sec["NPROC"]); v > 0 {
		m.ncpu = int(v)
	}
	osName := strings.Trim(strings.TrimPrefix(sec["OS"], "PRETTY_NAME="), "\"' ")
	osName = strings.TrimSpace(osName)
	if osName == "" {
		osName = "Linux"
	}
	m.emit(SysInfo{
		Type:     "sysinfo",
		OS:       osName,
		Kernel:   strings.TrimSpace(sec["KERNEL"]),
		Hostname: strings.TrimSpace(sec["HOST"]),
		NCPU:     m.ncpu,
		PageSize: int(m.pageSize),
		IsRoot:   strings.TrimSpace(sec["UID"]) == "0",
	})
}

func (m *Monitor) run(cmd string) (map[string]string, error) {
	out, err := m.exec(cmd)
	if err != nil {
		return nil, err
	}
	return SplitSections(out), nil
}

func (m *Monitor) tickBase() {
	if !m.alive() {
		return
	}
	sec, err := m.run(cmdBase)
	if err != nil {
		m.emit(ErrorEvent{Type: "error", Message: "指标采集失败：" + err.Error()})
		return
	}
	cpu := ParseProcStat(sec["STAT"])
	mem := ParseMeminfo(sec["MEM"])
	rx, tx, ifaces := ParseNetDev(sec["NET"])
	disk := parseDiskstats(sec["DISK"])
	if mem.TotalKb > 0 {
		m.memTotalKb = mem.TotalKb
	}
	now := time.Now().UnixMilli()
	var cpuUse *CPUUse
	if cpu != nil && m.prevCPU != nil {
		cpuUse = CPUDelta(m.prevCPU, cpu)
	}
	if cpu != nil {
		m.prevCPU = cpu
	}
	ncpu := m.ncpu
	if cpu != nil {
		ncpu = cpu.NCPU
	}

	stats := Stats{Type: "stats", CPU: cpuUse, NCPU: ncpu, Mem: mem, TS: now}
	stats.Net.RxTotal = rx
	stats.Net.TxTotal = tx
	stats.Net.Ifaces = ifaces
	if len(stats.Net.Ifaces) > 6 {
		stats.Net.Ifaces = stats.Net.Ifaces[:6]
	}
	if m.prevNetSet {
		dt := float64(now-m.prevNet.ts) / 1000
		if dt > 0.2 {
			r := math.Max(0, float64(rx-m.prevNet.rx)/dt)
			t := math.Max(0, float64(tx-m.prevNet.tx)/dt)
			stats.Net.RxSpeed = &r
			stats.Net.TxSpeed = &t
			if m.prevNet.hasDisk {
				pd := m.prevNet.disk
				dRead := float64(disk.readBytes) - float64(pd.readBytes)
				if dRead < 0 {
					dRead = 0
				}
				dWrite := float64(disk.writeBytes) - float64(pd.writeBytes)
				if dWrite < 0 {
					dWrite = 0
				}
				dIO := disk.rio + disk.wio - pd.rio - pd.wio
				if dIO < 0 {
					dIO = 0
				}
				dIoMs := disk.ioMs - pd.ioMs
				if dIoMs < 0 {
					dIoMs = 0
				}
				dBusy := disk.ioBusyMs - pd.ioBusyMs
				if dBusy < 0 {
					dBusy = 0
				}
				d := &Disk{ReadSpeed: dRead / dt, WriteSpeed: dWrite / dt, IOPS: dIO / dt}
				if dIO > 0 {
					d.Latency = round2(dIoMs / dIO)
				}
				d.Util = clamp(dBusy/(dt*1000)*100, 0, 100*64)
				stats.Disk = d
			}
		}
	}
	m.prevNet.rx, m.prevNet.tx, m.prevNet.ts = rx, tx, now
	m.prevNet.disk = disk
	m.prevNet.hasDisk = true
	m.prevNetSet = true
	m.emit(stats)
}

func (m *Monitor) tickProcs() {
	if !m.alive() {
		return
	}
	sec, err := m.run(cmdProcs)
	if err != nil {
		m.emit(ErrorEvent{Type: "error", Message: "进程采集失败：" + err.Error()})
		return
	}
	cpu := ParseProcStat(sec["STAT"])
	procs := ParseProcStatAll(sec["PS"])
	if cpu == nil || len(procs) == 0 {
		return
	}
	ncpu := cpu.NCPU
	list := diffProcs(m.prevProcs, procs, cpu.agg.total, ncpu, m.pageSize, m.memTotalKb)
	m.prevProcs = &procSnap{total: cpu.agg.total, m: procs}
	m.emit(ProcsEvent{Type: "procs", List: list, TS: time.Now().UnixMilli()})
}

func (m *Monitor) tickConns() {
	if !m.alive() {
		return
	}
	sec, err := m.run(cmdConns)
	if err != nil {
		m.emit(ErrorEvent{Type: "error", Message: "连接采集失败：" + err.Error()})
		return
	}
	var conns []*connRow
	if _, ok := sec["SS"]; ok {
		conns = append(conns, ParseSs(sec["SS"])...)
		conns = append(conns, ParseSs(sec["UDP"])...)
	} else if v, ok := sec["NETSTAT"]; ok {
		conns = ParseNetstat(v)
	}
	now := time.Now().UnixMilli()
	dt := 0.0
	if m.lastConnTs > 0 {
		dt = float64(now-m.lastConnTs) / 1000
	}
	list, snap := diffConns(m.prevConns, conns, dt)
	m.prevConns = snap
	m.lastConnTs = now
	hasBytes := false
	for _, c := range conns {
		if c.sent != nil {
			hasBytes = true
			break
		}
	}
	m.emit(ConnsEvent{Type: "conns", List: list, TS: now, HasBytes: hasBytes})
}

func (m *Monitor) tickVol() {
	if !m.alive() {
		return
	}
	sec, err := m.run(cmdDF)
	if err != nil {
		m.emit(ErrorEvent{Type: "error", Message: "容量采集失败：" + err.Error()})
		return
	}
	m.emit(VolsEvent{Type: "vol", List: ParseDF(sec["DF"]), TS: time.Now().UnixMilli()})
}

// 伪文件系统不进列表（容量对用户没意义，还占位置）
var pseudoFS = regexp.MustCompile(`^(tmpfs|devtmpfs|devpts|proc|sysfs|debugfs|tracefs|pstore|bpf|configfs|cgroup2?|hugetlbfs|mqueue|autofs|ramfs|nsfs|fusectl|efivarfs|binfmt_misc|none|overlay|squashfs|systemd-1)$`)

// ParseDF 解析 `df -Pkl` 的输出
func ParseDF(text string) []Vol {
	list := []Vol{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || f[0] == "Filesystem" {
			continue
		}
		totalKb := atof(f[1])
		availKb := atof(f[3])
		if totalKb <= 0 {
			continue
		}
		mount := strings.Join(f[5:], " ")
		if mount == "" {
			continue
		}
		v := Vol{FS: f[0], Mount: mount, Total: totalKb * 1024, Avail: availKb * 1024}
		if p := strings.TrimSuffix(f[4], "%"); p != f[4] {
			v.UsedPct = round1(atof(p))
		} else {
			v.UsedPct = round1((totalKb - availKb) / totalKb * 100)
		}
		list = append(list, v)
	}
	// 过滤：真实块设备、根分区、非伪文件系统都保留（NFS/ZFS/btrfs 之类也要看）
	kept := []Vol{}
	for _, v := range list {
		if strings.HasPrefix(v.FS, "/dev/") || v.Mount == "/" || !pseudoFS.MatchString(v.FS) {
			kept = append(kept, v)
		}
	}
	out := kept
	if len(out) == 0 {
		out = list // 极端情况（全被过滤掉）时退回完整列表，宁可多显示
	}
	// 同一挂载点只留一份
	seen := map[string]bool{}
	uniq := []Vol{}
	for _, v := range out {
		if seen[v.Mount] {
			continue
		}
		seen[v.Mount] = true
		uniq = append(uniq, v)
	}
	// "/" 排最前，其余按挂载点字典序
	sort.SliceStable(uniq, func(i, j int) bool {
		if (uniq[i].Mount == "/") != (uniq[j].Mount == "/") {
			return uniq[i].Mount == "/"
		}
		return uniq[i].Mount < uniq[j].Mount
	})
	// 侧栏固定露出 5 条，更多靠鼠标滚轮滑动查看，所以这里保留到 12 条
	if len(uniq) > 12 {
		uniq = uniq[:12]
	}
	return uniq
}
