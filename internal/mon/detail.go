package mon

import (
	"fmt"
	"strings"
	"time"
)

// CPUModel 是同型号 CPU 合并后的一行（/proc/cpuinfo 里每个逻辑核一段）
type CPUModel struct {
	Model string `json:"model"`
	Cores int    `json:"cores"`
	MHz   string `json:"mhz"`
	Cache string `json:"cache"`
	Bogo  string `json:"bogo"`
}

// ModeRow 是 CPU 分项占用（用户 / 系统 / Nice / 空闲 / IO / 中断…）
type ModeRow struct {
	Name  string  `json:"name"`
	Value float64 `json:"value"`
}

// DetailIface 单张网卡（含速率）
type DetailIface struct {
	Name    string  `json:"name"`
	Rx      uint64  `json:"rx"`
	Tx      uint64  `json:"tx"`
	RxSpeed float64 `json:"rxSpeed"`
	TxSpeed float64 `json:"txSpeed"`
}

// DFRow 是 df 的一行（含伪文件系统，供「设备信息」里的文件系统表用）
type DFRow struct {
	FS      string  `json:"fs"`
	Total   float64 `json:"total"`
	Used    float64 `json:"used"`
	Avail   float64 `json:"avail"`
	UsedPct float64 `json:"usedPct"`
	Mount   string  `json:"mount"`
}

// Detail 是「设备信息」页面需要的完整快照
type Detail struct {
	Sysname  string        `json:"sysname"`
	OS       string        `json:"os"`
	Kernel   string        `json:"kernel"`
	Arch     string        `json:"arch"`
	Hostname string        `json:"hostname"`
	Uptime   string        `json:"uptime"`
	NCPU     int           `json:"ncpu"`
	CPUs     []CPUModel    `json:"cpus"`
	Modes    []ModeRow     `json:"modes"`
	Mem      Mem           `json:"mem"`
	Ifaces   []DetailIface `json:"ifaces"`
	Vols     []DFRow       `json:"vols"`
	TS       int64         `json:"ts"`
}

// cmdDetail 一次拿齐「设备信息」要的所有数据。
// 中间 sleep 1 秒，用两次 /proc/stat 与 /proc/net/dev 求 CPU 分项和网卡速率。
const cmdDetail = `export LC_ALL=C; ` +
	`echo '@@OSREL'; cat /etc/os-release 2>/dev/null; ` +
	`echo '@@SYSNAME'; uname -s 2>/dev/null; ` +
	`echo '@@KERNEL'; uname -r 2>/dev/null; ` +
	`echo '@@ARCH'; uname -m 2>/dev/null; ` +
	`echo '@@HOST'; hostname 2>/dev/null; ` +
	`echo '@@UPTIME'; cat /proc/uptime 2>/dev/null; ` +
	`echo '@@NPROC'; nproc 2>/dev/null || grep -c '^processor' /proc/cpuinfo 2>/dev/null; ` +
	`echo '@@CPUINFO'; cat /proc/cpuinfo 2>/dev/null; ` +
	`echo '@@STAT1'; grep '^cpu ' /proc/stat 2>/dev/null; ` +
	`echo '@@MEM'; cat /proc/meminfo 2>/dev/null; ` +
	`echo '@@NET1'; cat /proc/net/dev 2>/dev/null; ` +
	`sleep 1; ` +
	`echo '@@STAT2'; grep '^cpu ' /proc/stat 2>/dev/null; ` +
	`echo '@@NET2'; cat /proc/net/dev 2>/dev/null; ` +
	`echo '@@DF'; df -Plk 2>/dev/null; ` +
	`echo '@@END'`

// Collect 采集一次设备信息快照
func Collect(exec func(string) (string, error)) (*Detail, error) {
	out, err := exec(cmdDetail)
	if err != nil && strings.TrimSpace(out) == "" {
		return nil, err
	}
	sec := SplitSections(out)
	d := &Detail{TS: time.Now().UnixMilli()}
	d.Sysname = strings.TrimSpace(sec["SYSNAME"])
	d.Kernel = strings.TrimSpace(sec["KERNEL"])
	d.Arch = strings.TrimSpace(sec["ARCH"])
	d.Hostname = strings.TrimSpace(sec["HOST"])
	d.Uptime = FormatUptime(sec["UPTIME"])
	d.NCPU = int(atof(sec["NPROC"]))
	d.OS = ParseOSRelease(sec["OSREL"])
	d.CPUs = ParseCPUInfo(sec["CPUINFO"])
	if len(d.CPUs) == 0 && d.NCPU > 0 {
		d.CPUs = []CPUModel{{Model: "未知", Cores: d.NCPU}}
	}
	if d.NCPU <= 0 {
		for _, c := range d.CPUs {
			d.NCPU += c.Cores
		}
	}
	d.Modes = ModePercent(ParseStatModes(sec["STAT1"]), ParseStatModes(sec["STAT2"]))
	d.Mem = ParseMeminfo(sec["MEM"])
	first := parseNetRows(sec["NET1"])
	second := parseNetRows(sec["NET2"])
	spd := map[string]DetailIface{}
	for _, it := range second {
		spd[it.Name] = it
	}
	for _, it := range first {
		cur, ok := spd[it.Name]
		if !ok {
			cur = it
		}
		row := DetailIface{Name: it.Name, Rx: cur.Rx, Tx: cur.Tx}
		if row.Rx >= it.Rx {
			row.RxSpeed = round1(float64(row.Rx - it.Rx)) // 采样间隔 1 秒，字节数即 B/s
		}
		if row.Tx >= it.Tx {
			row.TxSpeed = round1(float64(row.Tx - it.Tx))
		}
		d.Ifaces = append(d.Ifaces, row)
	}
	d.Vols = ParseDFAll(sec["DF"])
	return d, nil
}

// FormatUptime 把 /proc/uptime 首列的秒数格式化成中文时长（如「3 天 2 小时 15 分钟」）
func FormatUptime(raw string) string {
	fields := strings.Fields(raw)
	if len(fields) == 0 {
		return ""
	}
	sec := int64(atof(fields[0]))
	if sec < 60 {
		return "不足 1 分钟"
	}
	d := sec / 86400
	h := (sec % 86400) / 3600
	m := (sec % 3600) / 60
	parts := []string{}
	if d > 0 {
		parts = append(parts, fmt.Sprintf("%d 天", d))
	}
	if h > 0 {
		parts = append(parts, fmt.Sprintf("%d 小时", h))
	}
	if m > 0 {
		parts = append(parts, fmt.Sprintf("%d 分钟", m))
	}
	return strings.Join(parts, " ")
}

// ParseOSRelease 从 /etc/os-release 里取 PRETTY_NAME，取不到退回 NAME
func ParseOSRelease(text string) string {
	var name, pretty string
	for _, line := range strings.Split(text, "\n") {
		i := strings.Index(line, "=")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		val := strings.Trim(strings.TrimSpace(line[i+1:]), "\"' ")
		switch key {
		case "PRETTY_NAME":
			pretty = val
		case "NAME":
			name = val
		}
	}
	if pretty != "" {
		return pretty
	}
	if name != "" {
		return name
	}
	return "Linux"
}

// ParseCPUInfo 把 /proc/cpuinfo 按 CPU 型号合并
func ParseCPUInfo(text string) []CPUModel {
	out := []CPUModel{}
	idx := map[string]int{}
	for _, block := range splitBlocks(text) {
		kv := parseKVBlock(block)
		model := firstNonEmpty(kv["model name"], kv["model"], kv["Processor"], kv["Hardware"])
		if model == "" {
			continue
		}
		if i, ok := idx[model]; ok {
			out[i].Cores++
			continue
		}
		mhz := firstNonEmpty(kv["cpu MHz"], kv["CPU MHz"], kv["clock"])
		cache := firstNonEmpty(kv["cache size"], kv["cache"])
		bogo := firstNonEmpty(kv["bogomips"], kv["BogoMIPS"])
		idx[model] = len(out)
		out = append(out, CPUModel{Model: strings.Join(strings.Fields(model), " "), Cores: 1, MHz: mhz, Cache: cache, Bogo: bogo})
	}
	return out
}

func splitBlocks(text string) []string {
	var blocks []string
	var buf []string
	flush := func() {
		if len(buf) > 0 {
			blocks = append(blocks, strings.Join(buf, "\n"))
			buf = buf[:0]
		}
	}
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		buf = append(buf, line)
	}
	flush()
	return blocks
}

func parseKVBlock(block string) map[string]string {
	kv := map[string]string{}
	for _, line := range strings.Split(block, "\n") {
		i := strings.Index(line, ":")
		if i <= 0 {
			continue
		}
		key := strings.TrimSpace(line[:i])
		if _, ok := kv[key]; ok {
			continue
		}
		kv[key] = strings.TrimSpace(line[i+1:])
	}
	return kv
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ParseStatModes 解析 /proc/stat 里聚合的 cpu 行，返回 user nice system idle iowait irq softirq steal
func ParseStatModes(text string) []float64 {
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != "cpu" {
			continue
		}
		out := make([]float64, 8)
		for i := 0; i < 8 && i+1 < len(f); i++ {
			out[i] = atof(f[i+1])
		}
		return out
	}
	return nil
}

var modeNames = []struct {
	name string
	idx  int
}{
	{"用户", 0},
	{"系统", 2},
	{"Nice", 1},
	{"空闲", 3},
	{"IO", 4},
	{"硬件中断", 5},
	{"软件中断", 6},
	{"实时", 7},
}

// ModePercent 两次快照求各分项占比
func ModePercent(prev, cur []float64) []ModeRow {
	out := make([]ModeRow, 0, len(modeNames))
	if len(prev) < 8 || len(cur) < 8 {
		for _, m := range modeNames {
			out = append(out, ModeRow{Name: m.name, Value: 0})
		}
		return out
	}
	delta := make([]float64, 8)
	var total float64
	for i := 0; i < 8; i++ {
		d := cur[i] - prev[i]
		if d < 0 {
			d = 0
		}
		delta[i] = d
		total += d
	}
	for _, m := range modeNames {
		var pct float64
		if total > 0 {
			pct = round1(delta[m.idx] / total * 100)
		}
		out = append(out, ModeRow{Name: m.name, Value: pct})
	}
	return out
}

func parseNetRows(text string) []DetailIface {
	out := []DetailIface{}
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
		out = append(out, DetailIface{Name: name, Rx: atou(f[0]), Tx: atou(f[8])})
	}
	return out
}

// ParseDFAll 解析 `df -Plk`，保留全部挂载点（含 tmpfs），供文件系统表展示
func ParseDFAll(text string) []DFRow {
	out := []DFRow{}
	seen := map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Fields(line)
		if len(f) < 6 || f[0] == "Filesystem" {
			continue
		}
		totalKb := atof(f[1])
		if totalKb <= 0 {
			continue
		}
		mount := strings.Join(f[5:], " ")
		key := f[0] + "|" + mount
		if seen[key] {
			continue
		}
		seen[key] = true
		row := DFRow{
			FS:    f[0],
			Total: totalKb * 1024,
			Used:  atof(f[2]) * 1024,
			Avail: atof(f[3]) * 1024,
			Mount: mount,
		}
		if p := strings.TrimSuffix(f[4], "%"); p != f[4] {
			row.UsedPct = round1(atof(p))
		} else {
			row.UsedPct = round1((totalKb - atof(f[3])) / totalKb * 100)
		}
		out = append(out, row)
	}
	return out
}
