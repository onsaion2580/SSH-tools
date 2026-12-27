package mon

import "testing"

const cpuinfoSample = `processor	: 0
vendor_id	: GenuineIntel
model name	: Intel(R) Xeon(R) CPU E5-2697 v4 @ 2.30GHz
cpu MHz		: 2299.994
cache size	: 16384 KB
bogomips	: 4601.65

processor	: 1
vendor_id	: GenuineIntel
model name	: Intel(R) Xeon(R) CPU E5-2697 v4 @ 2.30GHz
cpu MHz		: 2299.994
cache size	: 16384 KB
bogomips	: 4601.65

processor	: 2
model name	: Intel(R) Xeon(R) CPU E5-2680 v4 @ 2.40GHz
cpu MHz		: 2399.998
cache size	: 16384 KB
bogomips	: 4800.00
`

func TestFormatUptime(t *testing.T) {
	cases := map[string]string{
		"3661.20 12345.67":      "1 小时 1 分钟",
		"273600.5 100.0":        "3 天 4 小时",
		"3720":                  "1 小时 2 分钟",
		"25.0 1.0":              "不足 1 分钟",
		"":                      "",
	}
	for in, want := range cases {
		if got := FormatUptime(in); got != want {
			t.Fatalf("FormatUptime(%q) = %q，期望 %q", in, got, want)
		}
	}
}

func TestParseCPUInfo(t *testing.T) {
	cpus := ParseCPUInfo(cpuinfoSample)
	if len(cpus) != 2 {
		t.Fatalf("同型号应合并成 2 行，实际 %d：%+v", len(cpus), cpus)
	}
	if cpus[0].Cores != 2 || cpus[1].Cores != 1 {
		t.Fatalf("核数统计错误：%+v", cpus)
	}
	if cpus[0].Model != "Intel(R) Xeon(R) CPU E5-2697 v4 @ 2.30GHz" {
		t.Fatalf("型号解析错误：%q", cpus[0].Model)
	}
	if cpus[0].Cache != "16384 KB" || cpus[0].Bogo != "4601.65" {
		t.Fatalf("缓存/BogoMips 解析错误：%+v", cpus[0])
	}
}

func TestParseCPUInfoARM(t *testing.T) {
	arm := `processor	: 0
BogoMIPS	: 50.00
Processor	: AArch64 Processor rev 4
clock		: 1900MHz

processor	: 1
BogoMIPS	: 50.00
Processor	: AArch64 Processor rev 4
clock		: 1900MHz
`
	cpus := ParseCPUInfo(arm)
	if len(cpus) != 1 || cpus[0].Cores != 2 || cpus[0].MHz != "1900MHz" {
		t.Fatalf("ARM 解析错误：%+v", cpus)
	}
}

func TestModePercent(t *testing.T) {
	// user nice system idle iowait irq softirq steal
	prev := []float64{100, 10, 50, 800, 10, 0, 0, 0}
	cur := []float64{106, 10, 53, 830, 10, 3, 8, 0} // 共 50 个 tick
	modes := ModePercent(prev, cur)
	if len(modes) != 8 {
		t.Fatalf("分项应有 8 个，实际 %d", len(modes))
	}
	want := map[string]float64{"用户": 12, "系统": 6, "Nice": 0, "空闲": 60, "IO": 0, "硬件中断": 6, "软件中断": 16, "实时": 0}
	for _, m := range modes {
		if want[m.Name] != m.Value {
			t.Fatalf("%s 应为 %v，实际 %v", m.Name, want[m.Name], m.Value)
		}
	}
}

func TestParseDFAllKeepsTmpfs(t *testing.T) {
	rows := ParseDFAll(dfSample)
	if len(rows) != 4 {
		t.Fatalf("设备信息页要保留 tmpfs，应为 4 行，实际 %d：%+v", len(rows), rows)
	}
	if rows[0].Mount != "/" || rows[0].UsedPct != 48 {
		t.Fatalf("首行解析错误：%+v", rows[0])
	}
	if rows[2].FS != "tmpfs" {
		t.Fatalf("第三行应为 tmpfs：%+v", rows[2])
	}
	if rows[3].UsedPct != 100 {
		t.Fatalf("满盘应为 100%%，实际 %v", rows[3].UsedPct)
	}
}

func TestParseOSRelease(t *testing.T) {
	text := `NAME="CentOS Linux"
VERSION="7 (Core)"
PRETTY_NAME="CentOS Linux 7 (Core)"
ID="centos"`
	if got := ParseOSRelease(text); got != "CentOS Linux 7 (Core)" {
		t.Fatalf("PRETTY_NAME 解析错误：%q", got)
	}
	if got := ParseOSRelease(`NAME="Debian GNU/Linux"`); got != "Debian GNU/Linux" {
		t.Fatalf("回退 NAME 错误：%q", got)
	}
	if got := ParseOSRelease(""); got != "Linux" {
		t.Fatalf("空输入应返回 Linux，实际 %q", got)
	}
}

func TestSplitSectionsWithDigits(t *testing.T) {
	text := "@@STAT1\ncpu  1 2 3\n@@STAT2\ncpu  4 5 6\n@@END\n"
	sec := SplitSections(text)
	if sec["STAT1"] == "" || sec["STAT2"] == "" {
		t.Fatalf("带数字的标记要能切开：%+v", sec)
	}
}
