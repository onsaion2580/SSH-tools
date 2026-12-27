package store

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestKeyDirSwitchAndPersist(t *testing.T) {
	root := t.TempDir()
	t.Setenv("APPDATA", root)

	// 干净状态：清掉前一个测试可能留下的 customKeyDir / once
	dirMu.Lock()
	customKeyDir = ""
	dirMu.Unlock()
	dirOnce = sync.Once{}

	def := DefaultDir()
	if Dir() != def {
		t.Fatalf("默认目录不对: %q != %q", Dir(), def)
	}

	// 在默认目录存一个带密码与私钥的主机
	h, err := Save(HostView{Host: "1.2.3.4", Port: 22, Username: "root", AuthType: "key", KeyText: "-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----"})
	if err != nil || len(h) != 1 {
		t.Fatalf("保存主机失败: %v", err)
	}
	id := h[0].ID

	// 切到自定义目录
	custom := filepath.Join(root, "my-keys")
	got, err := SetKeyDir(custom)
	if err != nil || got != custom || Dir() != custom {
		t.Fatalf("SetKeyDir 失败: %q %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(custom, "hosts.json")); err != nil {
		t.Fatalf("新目录没有 hosts.json: %v", err)
	}
	if _, err := os.Stat(filepath.Join(def, "hosts.json")); !os.IsNotExist(err) {
		t.Fatalf("旧目录 hosts.json 应已移走")
	}
	// 加密保存、不泄露明文，且连接能正常解密出原私钥
	raw, _ := os.ReadFile(filepath.Join(custom, "hosts.json"))
	if strings.Contains(string(raw), "BEGIN OPENSSH") {
		t.Fatal("私钥明文落盘")
	}
	r, ok := Resolve(id)
	if !ok || r.KeyText() == "" {
		t.Fatal("切换目录后私钥解密为空")
	}

	// 模拟重启：清内存态后重新从 settings.json 加载
	dirMu.Lock()
	customKeyDir = ""
	dirMu.Unlock()
	dirOnce = sync.Once{}
	if Dir() != custom {
		t.Fatalf("重启后未恢复自定义目录: %q", Dir())
	}

	// 相对路径拒绝
	if _, err := SetKeyDir("relative/dir"); err == nil {
		t.Fatal("相对路径应被拒绝")
	}

	// 恢复默认目录
	back, err := SetKeyDir("")
	if err != nil || back != def || Dir() != def {
		t.Fatalf("恢复默认目录失败: %q %v", back, err)
	}
	if _, err := os.Stat(filepath.Join(def, "hosts.json")); err != nil {
		t.Fatal("默认目录 hosts.json 不存在")
	}
	if _, err := os.Stat(filepath.Join(custom, "hosts.json")); !os.IsNotExist(err) {
		t.Fatal("切回后自定义目录旧 hosts.json 应清理")
	}
}
