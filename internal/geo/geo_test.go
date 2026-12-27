package geo

import "testing"

func TestJoin(t *testing.T) {
	cases := []struct {
		in   []string
		want string
	}{
		{[]string{"中国", "上海", "上海", "电信"}, "中国 上海 · 电信"},
		{[]string{"美国", "", "", "Amazon"}, "美国 · Amazon"},
		{[]string{"", "", "", ""}, ""},
	}
	for _, c := range cases {
		if got := join(c.in...); got != c.want {
			t.Fatalf("join(%v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestSplitURL(t *testing.T) {
	host, port, path, err := splitURL("http://ip-api.com/json/1.1.1.1?lang=zh-CN")
	if err != nil {
		t.Fatal(err)
	}
	if host != "ip-api.com" || port != "80" || path != "/json/1.1.1.1?lang=zh-CN" {
		t.Fatalf("解析错误：%q %q %q", host, port, path)
	}
}

func TestParseBatch(t *testing.T) {
	body := []byte(`[
		{"query":"202.97.12.161","status":"success","country":"中国","regionName":"北京市","city":"北京","isp":"Chinanet"},
		{"query":"8.8.8.8","status":"fail","message":"reserved range"},
		{"query":"1.1.1.1","status":"success","country":"澳大利亚","regionName":"昆士兰州","city":"布里斯班","isp":"Cloudflare"}
	]`)
	got, ok := parseBatch(body)
	if !ok {
		t.Fatal("应当解析成功")
	}
	if got["202.97.12.161"] != "中国 北京市 北京 · Chinanet" {
		t.Fatalf("第 1 条解析错误：%q", got["202.97.12.161"])
	}
	if _, has := got["8.8.8.8"]; has {
		t.Fatal("status=fail 的条目不应进结果")
	}
	if got["1.1.1.1"] != "澳大利亚 昆士兰州 布里斯班 · Cloudflare" {
		t.Fatalf("第 3 条解析错误：%q", got["1.1.1.1"])
	}
	if _, ok := parseBatch([]byte(`oops`)); ok {
		t.Fatal("非 JSON 应当返回 false")
	}
}

func TestLookupBatchLANOnly(t *testing.T) {
	// 全是内网地址，走不到网络，应当立刻返回「内网」
	out := LookupBatch([]string{"10.0.0.1", "192.168.1.1", "172.16.5.4", "10.0.0.1", ""})
	for _, ip := range []string{"10.0.0.1", "192.168.1.1", "172.16.5.4"} {
		if out[ip] != "内网" {
			t.Fatalf("%s 应返回「内网」，实际 %q", ip, out[ip])
		}
	}
	if len(out) != 3 {
		t.Fatalf("去重后应只有 3 条，实际 %d", len(out))
	}
}
