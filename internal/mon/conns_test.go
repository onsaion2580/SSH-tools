package mon

import "testing"

// 复现过一次真机闪退：ss 某些套接字只有 bytes_sent、没有 bytes_received，
// 老代码只判了 sent 的两个指针就去解 recv，直接 nil pointer → 进程退出。
// 这条用例把它钉死：上下行各自独立判定，缺一边就那一项留空，绝不 panic。
func TestDiffConnsPartialBytes(t *testing.T) {
	ss := `State  Recv-Q Send-Q Local Address:Port Peer Address:Port Process
ESTAB  0      0      10.0.0.1:22        10.0.0.9:51234 users:(("sshd",pid=1001,fd=3))
	 skmem:(r0,rb369280,t0,tb87040,f4096,w0,o0,bl0,d0) bytes_sent:10240
ESTAB  0      0      10.0.0.1:80        10.0.0.9:51235 users:(("nginx",pid=1002,fd=4))
	 skmem:(r0,rb369280,t0,tb87040,f4096,w0,o0,bl0,d0) bytes_sent:2048 bytes_received:8192
`
	first := ParseSs(ss)
	if len(first) != 2 {
		t.Fatalf("应解析出 2 条连接，实际 %d", len(first))
	}

	// 第一次采样作为基准
	list, snap := diffConns(nil, first, 1)
	if len(list) != 2 {
		t.Fatalf("首轮应输出 2 条，实际 %d", len(list))
	}

	// 第二轮：sshd 那条依然只有 sent（真实场景就是这样）
	second := ParseSs(ss)
	list2, _ := diffConns(snap, second, 1)
	if len(list2) != 2 {
		t.Fatalf("第二轮应输出 2 条，实际 %d", len(list2))
	}
	for _, c := range list2 {
		if c.Name == "sshd" {
			if c.Down != nil {
				t.Fatalf("缺 bytes_received 的连接不该算出下行速率：%v", *c.Down)
			}
			if c.Up == nil {
				t.Fatalf("有 bytes_sent 的连接应该算得出上行速率")
			}
		}
		if c.Name == "nginx" && (c.Up == nil || c.Down == nil) {
			t.Fatalf("两条计数都有的连接应给出双向速率：%+v", c)
		}
	}
}
