package store

import (
	"os"
	"testing"
)

func TestSaveValidatesHostAndPort(t *testing.T) {
	useTempAppData(t)
	cases := []HostView{
		{Username: "root", AuthType: "password"},
		{Host: "127.0.0.1", Username: "root", AuthType: "password", Port: -1},
		{Host: "127.0.0.1", Username: "root", AuthType: "password", Port: 65536},
		{Host: "127.0.0.1", AuthType: "password"},
	}
	for _, in := range cases {
		if _, err := Save(in); err == nil {
			t.Fatalf("无效主机配置应被拒绝：%+v", in)
		}
	}
}

func TestReadLegacyWrappedHosts(t *testing.T) {
	useTempAppData(t)
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	const legacy = `{"hosts":[{"id":"legacy-1","name":"旧节点","host":"127.0.0.1","port":22,"username":"root","authType":"password"}]}`
	if err := os.WriteFile(file(), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	res, ok := Resolve("legacy-1")
	if !ok || res.Rec.Name != "旧节点" {
		t.Fatalf("旧版 hosts 包装格式应可读取：%+v ok=%v", res, ok)
	}
}

func TestSaveDoesNotOverwriteCorruptConfig(t *testing.T) {
	useTempAppData(t)
	if err := os.MkdirAll(Dir(), 0o700); err != nil {
		t.Fatal(err)
	}
	const broken = `{"broken":`
	if err := os.WriteFile(file(), []byte(broken), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := Save(HostView{Host: "127.0.0.1", Username: "root", AuthType: "password"})
	if err == nil {
		t.Fatal("配置损坏时不应继续覆盖保存")
	}
	b, readErr := os.ReadFile(file())
	if readErr != nil || string(b) != broken {
		t.Fatalf("原配置被改动：%q err=%v", b, readErr)
	}
}
