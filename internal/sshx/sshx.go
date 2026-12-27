// Package sshx 封装一条 SSH 会话：交互式终端 + 远端命令执行。
package sshx

import (
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// Config 连接参数
type Config struct {
	Host       string
	Port       int
	User       string
	AuthType   string // password | key；为空时按有没有私钥自动判断
	Password   string
	KeyPath    string // 私钥文件路径（仅作导入来源/兜底）
	KeyText    string // 加密备份的私钥正文，连接时优先用它
	Passphrase string
	Cols       int
	Rows       int
	OnData     func([]byte)
	OnClosed   func(string)
}

// Conn 一条已建立的会话
type Conn struct {
	client *ssh.Client
	sess   *ssh.Session
	stdin  io.WriteCloser
	mu     sync.Mutex
	closed bool
	onDone func(string)
}

// LoadKey 解析私钥。连接时统一用加密备份（keyText）——它保存时就是从文件或粘贴内容
// 生成的，所以原私钥文件在不在、后来被删被移都不影响登录；只有备份缺失（老记录、
// 首次导入）才回头去读文件路径。供「检查」与「连接」共用，保证前端显示的指纹
// 跟真正拿去登录的是同一把钥匙。
func LoadKey(keyPath, keyText, passphrase string) (ssh.Signer, error) {
	key := []byte(strings.TrimSpace(keyText))
	fromBackup := len(key) > 0
	if !fromBackup && keyPath != "" {
		b, err := os.ReadFile(keyPath)
		switch {
		case err == nil && strings.TrimSpace(string(b)) != "":
			key = b
		case err != nil:
			return nil, fmt.Errorf("读取私钥文件失败，且该主机没有加密备份：%v", err)
		default:
			return nil, fmt.Errorf("私钥文件是空的，且该主机没有加密备份：%s", keyPath)
		}
	}
	if len(key) == 0 {
		return nil, fmt.Errorf("没有可用的私钥：请选择私钥文件或粘贴私钥内容")
	}
	var signer ssh.Signer
	var err error
	if passphrase != "" {
		signer, err = ssh.ParsePrivateKeyWithPassphrase(key, []byte(passphrase))
	} else {
		signer, err = ssh.ParsePrivateKey(key)
	}
	if err != nil {
		if fromBackup {
			return nil, fmt.Errorf("解析加密备份里的私钥失败：%v（带口令的私钥请在口令栏填写口令）", err)
		}
		if keyPath == "" {
			return nil, fmt.Errorf("解析私钥失败：%v（请确认粘贴的是完整的私钥，含 -----BEGIN ... PRIVATE KEY----- 到 -----END ... PRIVATE KEY----- 全部内容）", err)
		}
		return nil, fmt.Errorf("解析私钥失败：%v", err)
	}
	return signer, nil
}

// KeyInfo 返回私钥的类型与指纹，用于界面上让用户核对
func KeyInfo(signer ssh.Signer) string {
	if signer == nil {
		return ""
	}
	return signer.PublicKey().Type() + " " + ssh.FingerprintSHA256(signer.PublicKey())
}

// Dial 建立连接并申请一个交互式 shell
func Dial(cfg Config) (*Conn, error) {
	host := strings.Trim(strings.TrimSpace(cfg.Host), "[]")
	if host == "" {
		return nil, fmt.Errorf("主机地址不能为空")
	}
	port := cfg.Port
	if port == 0 {
		port = 22
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("端口必须在 1-65535 之间")
	}
	auths := []ssh.AuthMethod{}
	var signer ssh.Signer
	// 以主机上选的认证方式为准：选了密码登录就不该被历史残留的私钥内容劫持
	useKey := cfg.AuthType == "key"
	if cfg.AuthType == "" {
		useKey = cfg.KeyPath != "" || cfg.KeyText != "" || cfg.Passphrase != ""
	}
	if useKey {
		s, err := LoadKey(cfg.KeyPath, cfg.KeyText, cfg.Passphrase)
		if err != nil {
			// 连接阶段统一给一句能照做的提示：钥匙没了就重新导入，别让用户去猜
			return nil, fmt.Errorf("密钥验证失败，请重新导入密钥（%v）", err)
		}
		signer = s
		auths = append(auths, ssh.PublicKeys(signer))
	} else {
		auths = append(auths, ssh.Password(cfg.Password))
		auths = append(auths, ssh.KeyboardInteractive(func(name, instruction string, questions []string, echos []bool) ([]string, error) {
			ans := make([]string, len(questions))
			for i := range ans {
				ans[i] = cfg.Password
			}
			return ans, nil
		}))
	}

	conf := &ssh.ClientConfig{
		User:            cfg.User,
		Auth:            auths,
		HostKeyCallback: hostKeyCallback(host, port),
		Timeout:         12 * time.Second,
	}
	addr := net.JoinHostPort(host, strconv.Itoa(port))
	client, err := ssh.Dial("tcp", addr, conf)
	if err != nil {
		if strings.Contains(err.Error(), "unable to authenticate") {
			if signer != nil {
				return nil, fmt.Errorf("密钥验证失败，请重新导入密钥：服务器拒绝了这把公钥（%s），请确认该账号的 ~/.ssh/authorized_keys 里有这把钥匙", KeyInfo(signer))
			}
			return nil, fmt.Errorf("密码验证失败，请重新输入密码")
		}
		return nil, err
	}
	sess, err := client.NewSession()
	if err != nil {
		client.Close()
		return nil, err
	}
	cols, rows := cfg.Cols, cfg.Rows
	if cols <= 0 {
		cols = 100
	}
	if rows <= 0 {
		rows = 30
	}
	modes := ssh.TerminalModes{
		ssh.ECHO:          1,
		ssh.TTY_OP_ISPEED: 14400,
		ssh.TTY_OP_OSPEED: 14400,
	}
	if err := sess.RequestPty("xterm-256color", rows, cols, modes); err != nil {
		sess.Close()
		client.Close()
		return nil, fmt.Errorf("申请终端失败：%v", err)
	}
	stdin, err := sess.StdinPipe()
	if err != nil {
		sess.Close()
		client.Close()
		return nil, err
	}
	stdout, err := sess.StdoutPipe()
	if err != nil {
		sess.Close()
		client.Close()
		return nil, err
	}
	stderr, err := sess.StderrPipe()
	if err != nil {
		sess.Close()
		client.Close()
		return nil, err
	}
	if err := sess.Shell(); err != nil {
		sess.Close()
		client.Close()
		return nil, fmt.Errorf("启动 shell 失败：%v", err)
	}

	c := &Conn{client: client, sess: sess, stdin: stdin, onDone: cfg.OnClosed}
	pump := func(r io.Reader) {
		buf := make([]byte, 32*1024)
		for {
			n, err := r.Read(buf)
			if n > 0 && cfg.OnData != nil {
				chunk := make([]byte, n)
				copy(chunk, buf[:n])
				cfg.OnData(chunk)
			}
			if err != nil {
				return
			}
		}
	}
	go pump(stdout)
	go pump(stderr)
	go func() {
		sess.Wait()
		c.mu.Lock()
		wasClosed := c.closed
		c.closed = true
		c.mu.Unlock()
		client.Close()
		if !wasClosed && c.onDone != nil {
			c.onDone("连接已断开")
		}
	}()
	return c, nil
}

// Write 把键盘输入写进远端
func (c *Conn) Write(data string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.stdin == nil {
		return
	}
	_, _ = c.stdin.Write([]byte(data))
}

// Resize 同步终端尺寸
func (c *Conn) Resize(cols, rows int) {
	if cols <= 0 || rows <= 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || c.sess == nil {
		return
	}
	_ = c.sess.WindowChange(rows, cols)
}

// Exec 在远端执行命令并取回合并输出
func (c *Conn) Exec(cmd string) (string, error) {
	c.mu.Lock()
	closed := c.closed
	client := c.client
	c.mu.Unlock()
	if closed || client == nil {
		return "", fmt.Errorf("未连接")
	}
	s, err := client.NewSession()
	if err != nil {
		return "", err
	}
	defer s.Close()
	out, err := s.CombinedOutput(cmd)
	if err != nil {
		// 命令本身返回非 0 也要把输出带回去
		if len(out) > 0 {
			return string(out), nil
		}
		return "", err
	}
	return string(out), nil
}

// Client 把底层 ssh.Client 暴露给需要另开子系统（如 SFTP）的调用方；
// 已断开时返回 nil。
func (c *Conn) Client() *ssh.Client {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	return c.client
}

// Close 主动断开
func (c *Conn) Close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	sess := c.sess
	client := c.client
	c.mu.Unlock()
	if sess != nil {
		_ = sess.Close()
	}
	if client != nil {
		_ = client.Close()
	}
}
