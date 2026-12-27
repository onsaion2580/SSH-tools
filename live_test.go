package main

import (
	"os"
	"strings"
	"testing"

	"sshconsole/internal/files"
	"sshconsole/internal/mon"
	"sshconsole/internal/sshx"
	"sshconsole/internal/store"
)

// 真实服务器回归默认跳过；设置 SSHCONSOLE_LIVE_HOST_ID 后显式运行。
// 只读取目录、采集信息并执行无写入命令，不读取或输出任何凭据。
func TestLiveServer(t *testing.T) {
	id := os.Getenv("SSHCONSOLE_LIVE_HOST_ID")
	if id == "" {
		t.Skip("未指定真实测试主机")
	}
	cfg, ok := store.Resolve(id)
	if !ok {
		t.Fatal("找不到指定的主机配置")
	}
	newConn := func() *sshx.Conn {
		c, err := sshx.Dial(sshx.Config{
			Host: cfg.Rec.Host, Port: cfg.Rec.Port, User: cfg.Rec.Username,
			AuthType: cfg.Rec.AuthType, Password: cfg.Password,
			KeyPath: cfg.Rec.KeyPath, KeyText: cfg.KeyText(), Passphrase: cfg.Passphrase(),
		})
		if err != nil {
			t.Fatalf("真实 SSH 连接失败：%v", err)
		}
		return c
	}

	c := newConn()
	out, err := c.Exec("printf '__SSHCONSOLE_AUDIT_OK__'")
	if err != nil || !strings.Contains(out, "__SSHCONSOLE_AUDIT_OK__") {
		t.Fatalf("远端命令失败：out=%q err=%v", out, err)
	}
	if _, err := mon.Collect(c.Exec); err != nil {
		t.Fatalf("设备信息采集失败：%v", err)
	}
	fc, err := files.New(c.Client())
	if err != nil {
		t.Fatalf("SFTP 初始化失败：%v", err)
	}
	if _, err := fc.List(fc.Home()); err != nil {
		t.Fatalf("SFTP 列目录失败：%v", err)
	}
	_ = fc.Close()
	s := &session{conn: c}
	if _, err := execRemote(s, `sh -c 'printf expected-failure; exit 7'`); err == nil || !strings.Contains(err.Error(), "退出码 7") {
		t.Fatalf("远端非零退出码必须可见：%v", err)
	}
	c.Close()

	// 第二次连接触发 known_hosts 校验，验证首次记录后相同密钥仍可正常使用。
	c2 := newConn()
	c2.Close()
}

// 只靠「加密备份」连一次真机：把私钥复制到临时目录、存成主机、再把文件删掉。
// 证明连接不依赖原私钥文件（用户要求：选文件也统一用备份）。
// 需要 SSHCONSOLE_LIVE_HOST_ID + SSHCONSOLE_LIVE_KEY_SRC（私钥文件路径）。
func TestLiveKeyBackupOnly(t *testing.T) {
	id := os.Getenv("SSHCONSOLE_LIVE_HOST_ID")
	keySrc := os.Getenv("SSHCONSOLE_LIVE_KEY_SRC")
	if id == "" || keySrc == "" {
		t.Skip("未指定真实测试主机或私钥文件")
	}
	orig, ok := store.Resolve(id)
	if !ok {
		t.Fatal("找不到指定的主机配置")
	}
	if _, err := os.Stat(keySrc); err != nil {
		t.Fatalf("私钥文件读不到：%v", err)
	}

	// 全程在独立的临时 APPDATA 里做，绝不碰用户真实配置和真实私钥文件
	t.Setenv("APPDATA", t.TempDir())
	if _, err := store.Save(store.HostView{
		Name: "backup-only", Host: orig.Rec.Host, Port: orig.Rec.Port,
		Username: orig.Rec.Username, AuthType: "key", KeyPath: keySrc,
	}); err != nil {
		t.Fatalf("保存主机失败：%v", err)
	}
	list := store.List()
	if len(list) != 1 {
		t.Fatalf("临时配置应为 1 条，实际 %d", len(list))
	}
	cfg, ok := store.Resolve(list[0].ID)
	if !ok {
		t.Fatal("临时配置读不出来")
	}
	if cfg.KeyText() == "" {
		t.Fatal("保存时应已把私钥正文加密备份进配置")
	}

	// 只给备份、不给文件：连接必须靠备份走通
	c, err := sshx.Dial(sshx.Config{
		Host: cfg.Rec.Host, Port: cfg.Rec.Port, User: cfg.Rec.Username,
		AuthType: "key", KeyPath: "", KeyText: cfg.KeyText(), Passphrase: cfg.Passphrase(),
	})
	if err != nil {
		t.Fatalf("只靠加密备份应能连上，实际失败：%v", err)
	}
	if out, err := c.Exec("printf '__BACKUP_ONLY_OK__'"); err != nil || !strings.Contains(out, "__BACKUP_ONLY_OK__") {
		t.Fatalf("备份登录后执行命令失败：out=%q err=%v", out, err)
	}
	c.Close()

	// 备份也没有时必须报「请重新导入密钥」，而不是别的含糊错误
	if _, err := sshx.Dial(sshx.Config{
		Host: cfg.Rec.Host, Port: cfg.Rec.Port, User: cfg.Rec.Username, AuthType: "key",
	}); err == nil || !strings.Contains(err.Error(), "请重新导入密钥") {
		t.Fatalf("没有私钥时应提示重新导入，实际：%v", err)
	}
}
