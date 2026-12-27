package sshx

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/crypto/ssh"
)

// 私钥文件丢失后必须能退回加密备份，否则「文件删了就再也连不上」。
func TestLoadKeyFallsBackToBackup(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := string(pem.EncodeToMemory(block))

	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, []byte(keyPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	fromFile, err := LoadKey(path, keyPEM, "")
	if err != nil {
		t.Fatalf("读取私钥文件失败：%v", err)
	}

	// 原文件被删掉：应改用备份
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	fromBackup, err := LoadKey(path, keyPEM, "")
	if err != nil {
		t.Fatalf("私钥文件丢失时应退回加密备份：%v", err)
	}
	if !bytes.Equal(fromBackup.PublicKey().Marshal(), fromFile.PublicKey().Marshal()) {
		t.Fatal("备份解析出的公钥与文件不一致")
	}

	// 文件没有、备份也没有：必须明确报错，不能静默换成别的钥匙
	if _, err := LoadKey(path, "", ""); err == nil {
		t.Fatal("没有任何私钥来源时必须报错")
	}
}

// 连接只认加密备份：文件内容跟备份不一致（换了钥匙、文件被改）时必须用备份。
func TestLoadKeyPrefersBackup(t *testing.T) {
	newPEM := func() string {
		_, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		block, err := ssh.MarshalPrivateKey(priv, "")
		if err != nil {
			t.Fatal(err)
		}
		return string(pem.EncodeToMemory(block))
	}
	backupPEM, otherPEM := newPEM(), newPEM()

	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, []byte(otherPEM), 0o600); err != nil {
		t.Fatal(err)
	}

	backup, err := LoadKey("", backupPEM, "")
	if err != nil {
		t.Fatal(err)
	}
	got, err := LoadKey(path, backupPEM, "")
	if err != nil {
		t.Fatalf("有备份时不该去读文件：%v", err)
	}
	if !bytes.Equal(got.PublicKey().Marshal(), backup.PublicKey().Marshal()) {
		t.Fatal("连接应使用加密备份里的私钥，而不是文件里的")
	}
}
