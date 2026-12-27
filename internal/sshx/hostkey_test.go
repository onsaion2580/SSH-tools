package sshx

import (
	"crypto/ed25519"
	"crypto/rand"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func testPublicKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signer.PublicKey()
}

func TestHostKeyTOFU(t *testing.T) {
	file := filepath.Join(t.TempDir(), "SSH Console", "known_hosts")
	key1 := testPublicKey(t)
	key2 := testPublicKey(t)
	callback := hostKeyCallbackAt(file, "2001:db8::1", 222)
	remote := &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 222}

	if err := callback("", remote, key1); err != nil {
		t.Fatalf("首次连接应记录主机密钥：%v", err)
	}
	if err := callback("", remote, key1); err != nil {
		t.Fatalf("相同密钥应通过校验：%v", err)
	}
	if err := callback("", remote, key2); err == nil || !strings.Contains(err.Error(), "不一致") {
		t.Fatalf("不同密钥必须拒绝，实际：%v", err)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if len(strings.Split(strings.TrimSpace(string(b)), "\n")) != 1 {
		t.Fatalf("密钥变更不应追加第二条记录：%s", b)
	}
	if !strings.Contains(string(b), "[2001:db8::1]:222") {
		t.Fatalf("IPv6 与端口记录格式错误：%s", b)
	}
}
