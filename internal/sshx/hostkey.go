package sshx

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// 主机密钥使用 TOFU（首次使用时记录）：第一次连接保存公钥，之后必须完全一致。
// 这样既不要求用户先手工维护 known_hosts，也能识别后续的密钥替换/中间人攻击。
var hostKeyMu sync.Mutex

func knownHostsPath() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		base, _ = os.UserConfigDir()
	}
	return filepath.Join(base, "SSH Console", "known_hosts")
}

func hostKeyCallback(host string, port int) ssh.HostKeyCallback {
	return hostKeyCallbackAt(knownHostsPath(), host, port)
}

func hostKeyCallbackAt(file, host string, port int) ssh.HostKeyCallback {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	name := net.JoinHostPort(host, strconv.Itoa(port))
	return func(_ string, remote net.Addr, key ssh.PublicKey) error {
		hostKeyMu.Lock()
		defer hostKeyMu.Unlock()

		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			return fmt.Errorf("创建主机密钥目录失败：%v", err)
		}
		// knownhosts.New 只负责读取；确保首次运行时文件已经存在。
		f, err := os.OpenFile(file, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("打开主机密钥库失败：%v", err)
		}
		_ = f.Close()

		check, err := knownhosts.New(file)
		if err != nil {
			return fmt.Errorf("读取主机密钥库失败：%v", err)
		}
		if remote == nil {
			remote = &net.TCPAddr{}
		}
		err = check(name, remote, key)
		if err == nil {
			return nil
		}
		var keyErr *knownhosts.KeyError
		if !errors.As(err, &keyErr) {
			return fmt.Errorf("校验主机密钥失败：%v", err)
		}
		if len(keyErr.Want) > 0 {
			return fmt.Errorf("主机密钥与已保存的记录不一致，可能存在中间人攻击或服务器已更换密钥；请核对 %s 中的记录", file)
		}

		line := knownhosts.Line([]string{name}, key) + "\n"
		f, err = os.OpenFile(file, os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return fmt.Errorf("保存主机密钥失败：%v", err)
		}
		defer f.Close()
		if _, err := f.WriteString(line); err != nil {
			return fmt.Errorf("保存主机密钥失败：%v", err)
		}
		return nil
	}
}
