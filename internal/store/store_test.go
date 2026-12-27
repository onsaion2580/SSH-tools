package store

import (
	"os"
	"path/filepath"
	"testing"
)

// 把 APPDATA 指到临时目录，避免碰到用户真实的 hosts.json
func useTempAppData(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)
	if len(readRaw()) != 0 {
		t.Fatal("临时目录里应该是空的")
	}
	if _, err := os.Stat(filepath.Join(dir, "SSH Console")); err == nil {
		t.Fatal("不该提前创建目录")
	}
}

func TestKeyTextRoundTrip(t *testing.T) {
	useTempAppData(t)
	const key = "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----\n"

	list, err := Save(HostView{Host: "1.2.3.4", Username: "root", AuthType: "key", KeyText: key})
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].HasKeyText {
		t.Fatalf("保存后应有 1 台主机且标记已存私钥：%+v", list)
	}
	id := list[0].ID

	// 落盘的应当不是明文
	raw, err := os.ReadFile(file())
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) == "" || contains(string(raw), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("hosts.json 里出现了明文私钥：%s", raw)
	}

	res, ok := Resolve(id)
	if !ok || res.KeyText() != key {
		t.Fatalf("解析出的私钥内容不一致：%q", res.KeyText())
	}

	// 只改名字、私钥留空 → 沿用
	list, err = Save(HostView{ID: id, Name: "改名", Host: "1.2.3.4", Username: "root", AuthType: "key"})
	if err != nil {
		t.Fatal(err)
	}
	if res, _ := Resolve(id); res.KeyText() != key {
		t.Fatal("留空时应沿用已保存的私钥内容")
	}

	// 选了私钥文件 → 文件正文同样要加密备份，原文件丢了也能连
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(HostView{ID: id, Host: "1.2.3.4", Username: "root", AuthType: "key", KeyPath: keyFile}); err != nil {
		t.Fatal(err)
	}
	res, _ = Resolve(id)
	if res.Rec.KeyPath != keyFile {
		t.Fatalf("文件路径没存上：%q", res.Rec.KeyPath)
	}
	if res.KeyText() != key {
		t.Fatalf("私钥文件内容应被加密备份：%q", res.KeyText())
	}
	raw, err = os.ReadFile(file())
	if err != nil {
		t.Fatal(err)
	}
	if contains(string(raw), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatalf("hosts.json 里出现了明文私钥：%s", raw)
	}
	// 原私钥文件被删掉后，备份仍要可用
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	if res, _ := Resolve(id); res.KeyText() != key {
		t.Fatal("私钥文件删除后应仍能取到加密备份")
	}
}

func TestSaveRejectsUnreadableKeyFile(t *testing.T) {
	useTempAppData(t)
	missing := filepath.Join(t.TempDir(), "not-exist")
	if _, err := Save(HostView{Host: "1.2.3.4", Username: "root", AuthType: "key", KeyPath: missing}); err == nil {
		t.Fatal("读不到的私钥文件不该被当成保存成功")
	}
}

// 已经备份过私钥的记录：原文件后来丢了，改个名字仍要能保存（沿用备份）。
func TestSaveKeepsBackupWhenKeyFileGone(t *testing.T) {
	useTempAppData(t)
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := Save(HostView{Host: "1.2.3.4", Username: "root", AuthType: "key", KeyPath: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	if _, err := Save(HostView{ID: id, Name: "改名", Host: "1.2.3.4", Username: "root", AuthType: "key", KeyPath: keyFile}); err != nil {
		t.Fatalf("已有备份时不该拦下普通编辑：%v", err)
	}
	if res, _ := Resolve(id); res.KeyText() != key || res.Rec.Name != "改名" {
		t.Fatalf("备份应沿用：name=%q key=%q", res.Rec.Name, res.KeyText())
	}
}

// 老配置（只有路径、没有备份）在连接前要被补上备份；文件已经丢了则安静跳过。
func TestBackfillKeyBackup(t *testing.T) {
	useTempAppData(t)
	key := "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"
	keyFile := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(keyFile, []byte(key), 0o600); err != nil {
		t.Fatal(err)
	}
	list, err := Save(HostView{Host: "1.2.3.4", Username: "root", AuthType: "key", KeyPath: keyFile})
	if err != nil {
		t.Fatal(err)
	}
	id := list[0].ID
	// 手动抹掉备份，模拟旧版本写下的记录
	raw, err := readRawStrict()
	if err != nil {
		t.Fatal(err)
	}
	raw[0].KeyText = ""
	if err := writeRaw(raw); err != nil {
		t.Fatal(err)
	}
	if err := BackfillKeyBackup(id); err != nil {
		t.Fatal(err)
	}
	if res, _ := Resolve(id); res.KeyText() != key {
		t.Fatalf("应补上加密备份，实际：%q", res.KeyText())
	}
	full, err := os.ReadFile(file())
	if err != nil {
		t.Fatal(err)
	}
	if contains(string(full), "BEGIN OPENSSH PRIVATE KEY") {
		t.Fatal("补写后的 hosts.json 出现明文私钥")
	}

	// 文件丢了：不能报错，也不能写坏配置
	if err := os.Remove(keyFile); err != nil {
		t.Fatal(err)
	}
	raw[0].KeyText = ""
	if err := writeRaw(raw); err != nil {
		t.Fatal(err)
	}
	if err := BackfillKeyBackup(id); err != nil {
		t.Fatalf("文件不存在时不该报错：%v", err)
	}
	if res, _ := Resolve(id); res.KeyText() != "" {
		t.Fatal("文件不存在时不该伪造备份")
	}
}

func contains(s, sub string) bool {
	return len(s) >= len(sub) && (func() bool {
		for i := 0; i+len(sub) <= len(s); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	})()
}
