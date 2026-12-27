package mon

import "testing"

// mock `df -Pkl` 输出：一个 tmpfs 应被过滤，"/" 应排在第一位
const dfSample = `Filesystem     1024-blocks      Used Available Capacity Mounted on
/dev/vda1         41152736  18874368  20152320      48% /
/dev/vdb1        104857600  20971520  83886080      20% /data
tmpfs              3932160         0   3932160       0% /run/user/1000
/dev/vdc1         10485760  10485760         0     100% /var/log
`

func TestParseDF(t *testing.T) {
	list := ParseDF(dfSample)
	if len(list) != 3 {
		t.Fatalf("期望 3 条（tmpfs 被过滤），实际 %d：%+v", len(list), list)
	}
	if list[0].Mount != "/" {
		t.Fatalf("根分区应排第一，实际 %q", list[0].Mount)
	}
	root := list[0]
	if root.FS != "/dev/vda1" {
		t.Fatalf("设备名解析错误：%q", root.FS)
	}
	if want := float64(41152736) * 1024; root.Total != want {
		t.Fatalf("总量应为 %.0f，实际 %.0f", want, root.Total)
	}
	if want := float64(20152320) * 1024; root.Avail != want {
		t.Fatalf("可用应为 %.0f，实际 %.0f", want, root.Avail)
	}
	if root.UsedPct != 48 {
		t.Fatalf("已用百分比应为 48，实际 %v", root.UsedPct)
	}
	// 其余按挂载点字典序
	if list[1].Mount != "/data" || list[2].Mount != "/var/log" {
		t.Fatalf("排序错误：%q %q", list[1].Mount, list[2].Mount)
	}
	if list[2].UsedPct != 100 {
		t.Fatalf("满盘应为 100%%，实际 %v", list[2].UsedPct)
	}
}

func TestParseDEmptyAndJunk(t *testing.T) {
	if got := ParseDF(""); len(got) != 0 {
		t.Fatalf("空输入应得空列表，实际 %+v", got)
	}
	if got := ParseDF("df: /mnt/x: No such file or directory\n"); len(got) != 0 {
		t.Fatalf("错误输出应得空列表，实际 %+v", got)
	}
	// 只有 overlay / tmpfs 的容器环境：退回非伪文件系统，不返回空
	container := `Filesystem     1024-blocks    Used Available Capacity Mounted on
overlay           20971520 4194304  16777216      20% /
tmpfs               204800       0    204800       0% /dev/shm
`
	list := ParseDF(container)
	if len(list) != 1 || list[0].Mount != "/" {
		t.Fatalf("容器环境应保底返回 1 条根挂载，实际 %+v", list)
	}
}

func TestParseDFLimitAndDedupe(t *testing.T) {
	text := "Filesystem     1024-blocks  Used Available Capacity Mounted on\n"
	for i := 0; i < 9; i++ {
		text += "/dev/sd" + string(rune('a'+i)) + "1   1000  100  900   10% /mnt/d" + string(rune('a'+i)) + "\n"
	}
	text += "/dev/sda1   1000  100  900   10% /mnt/da\n" // 重复挂载点
	list := ParseDF(text)
	if len(list) > 12 {
		t.Fatalf("最多 12 条，实际 %d", len(list))
	}
}
