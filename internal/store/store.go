// 主机配置持久化：%APPDATA%\SSH Console\hosts.json
// 密码/私钥口令经 Windows DPAPI（CryptProtectData，仅当前用户可解）加密后落盘。
// 私钥无论来自「选择文件」还是「直接粘贴」，正文都会加密备份一份：
// 原私钥文件被删除或换机器重装后，仍能靠备份连上服务器。
package store

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"sshconsole/internal/winx"
)

type Host struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	AuthType   string `json:"authType"` // password | key
	Password   string `json:"password,omitempty"`
	KeyPath    string `json:"keyPath,omitempty"`
	KeyText    string `json:"keyText,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	Added      int64  `json:"added"`
}

// HostView 给前端的字段
type HostView struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Username   string `json:"username"`
	AuthType   string `json:"authType"`
	Password   string `json:"password,omitempty"`
	KeyPath    string `json:"keyPath,omitempty"`
	KeyText    string `json:"keyText,omitempty"`
	Passphrase string `json:"passphrase,omitempty"`
	HasKeyText bool   `json:"hasKeyText,omitempty"`
	HasSecret  bool   `json:"hasSecret,omitempty"`
}

// Resolved 连接时用：密钥已解密
type Resolved struct {
	Rec      Host
	Password string
}

func (r *Resolved) KeyText() string    { return decrypt(r.Rec.KeyText) }
func (r *Resolved) Passphrase() string { return decrypt(r.Rec.Passphrase) }

var fileMu sync.Mutex

// keyDir 只存自定义目录偏好；指针文件 settings.json 始终放在 DefaultDir()，重启能找到它。
var (
	dirMu        sync.RWMutex
	dirOnce      sync.Once
	customKeyDir string
)

type settingsFileData struct {
	KeyDir string `json:"keyDir"`
}

func settingsPath() string { return filepath.Join(DefaultDir(), "settings.json") }

// DefaultDir 默认配置目录 %APPDATA%\SSH Console（动态读环境变量，方便测试切换 APPDATA）
func DefaultDir() string {
	base := os.Getenv("APPDATA")
	if base == "" {
		base, _ = os.UserConfigDir()
	}
	return filepath.Join(base, "SSH Console")
}

func loadDirSetting() {
	b, err := os.ReadFile(settingsPath())
	if err != nil {
		return
	}
	var s settingsFileData
	if json.Unmarshal(b, &s) == nil && strings.TrimSpace(s.KeyDir) != "" {
		p := filepath.Clean(strings.TrimSpace(s.KeyDir))
		if filepath.IsAbs(p) {
			dirMu.Lock()
			customKeyDir = p
			dirMu.Unlock()
		}
	}
}

// InitSettings 启动时加载自定义密钥存放目录
func InitSettings() { dirOnce.Do(loadDirSetting) }

// Dir 当前实际存放 hosts.json（加密密钥/密码）的目录
func Dir() string {
	dirOnce.Do(loadDirSetting)
	dirMu.RLock()
	d := customKeyDir
	dirMu.RUnlock()
	if d != "" {
		return d
	}
	return DefaultDir()
}

// KeyDirInfo 返回当前生效目录与默认目录
func KeyDirInfo() (cur, def string) {
	return Dir(), DefaultDir()
}

func file() string { return filepath.Join(Dir(), "hosts.json") }

func saveDirSetting(custom string) error {
	if err := os.MkdirAll(DefaultDir(), 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(settingsFileData{KeyDir: custom}, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(DefaultDir(), "settings-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, settingsPath()); err != nil {
		return err
	}
	ok = true
	return nil
}

// SetKeyDir 切换密钥/凭据存放目录（传空字符串恢复默认目录）：
// 先把现有 hosts.json 完整写到目标目录并落盘 settings.json，成功后再切目录并清理旧文件。
func SetKeyDir(newDir string) (string, error) {
	InitSettings()
	fileMu.Lock()
	defer fileMu.Unlock()

	cur := Dir()
	trim := strings.TrimSpace(newDir)
	target := DefaultDir()
	custom := ""
	if trim != "" {
		target = filepath.Clean(trim)
		if !filepath.IsAbs(target) {
			return "", fmt.Errorf("目录必须是完整路径")
		}
		custom = target
	}

	if err := os.MkdirAll(target, 0o700); err != nil {
		return "", fmt.Errorf("无法创建目录：%v", err)
	}

	sameDir := strings.EqualFold(target, cur)
	if !sameDir {
		list, err := readRawStrictFrom(filepath.Join(cur, "hosts.json"))
		if err != nil {
			return "", err
		}
		dstFile := filepath.Join(target, "hosts.json")
		_, statErr := os.Stat(dstFile)
		targetExisted := statErr == nil
		if err := writeRawToDir(target, list); err != nil {
			return "", fmt.Errorf("写入新目录失败：%v", err)
		}
		if err := saveDirSetting(custom); err != nil {
			if !targetExisted {
				_ = os.Remove(dstFile)
			}
			return "", fmt.Errorf("保存目录设置失败：%v", err)
		}
		dirMu.Lock()
		customKeyDir = custom
		dirMu.Unlock()
		_ = os.Remove(filepath.Join(cur, "hosts.json"))
		return target, nil
	}

	// 目录本身没变，但若原来是「显式指向默认路径」现在改回空（或反过来），同步一次 settings.json
	dirMu.RLock()
	prevCustom := customKeyDir
	dirMu.RUnlock()
	if prevCustom != custom {
		if err := saveDirSetting(custom); err != nil {
			return "", fmt.Errorf("保存目录设置失败：%v", err)
		}
		dirMu.Lock()
		customKeyDir = custom
		dirMu.Unlock()
	}
	return target, nil
}

func readRawStrictFrom(path string) ([]Host, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return []Host{}, nil
		}
		return nil, err
	}
	if len(strings.TrimSpace(string(b))) == 0 {
		return []Host{}, nil
	}
	var list []Host
	if err := json.Unmarshal(b, &list); err == nil {
		return list, nil
	}
	// 兼容旧版 Electron/早期 Go 配置：{"hosts":[...]}，下次保存时迁移为数组。
	var wrap struct {
		Hosts []Host `json:"hosts"`
	}
	if err := json.Unmarshal(b, &wrap); err == nil && wrap.Hosts != nil {
		return wrap.Hosts, nil
	}
	return nil, fmt.Errorf("主机配置文件已损坏或格式不受支持，已停止覆盖保存")
}

func readRawStrict() ([]Host, error) { return readRawStrictFrom(file()) }

func readRaw() []Host {
	list, err := readRawStrict()
	if err != nil {
		return []Host{}
	}
	return list
}

func writeRaw(list []Host) error { return writeRawToDir(Dir(), list) }

func writeRawToDir(dir string, list []Host) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	// 先写同目录临时文件再替换，程序中断也不会留下半个 JSON。
	tmp, err := os.CreateTemp(dir, "hosts-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	ok := false
	defer func() {
		_ = tmp.Close()
		if !ok {
			_ = os.Remove(name)
		}
	}()
	if _, err = tmp.Write(b); err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, filepath.Join(dir, "hosts.json")); err != nil {
		return err
	}
	ok = true
	return nil
}

func encrypt(s string) (string, error) {
	if s == "" {
		return "", nil
	}
	b, err := winx.Protect(s)
	if err != nil {
		return "", fmt.Errorf("Windows 凭据保护失败，密码未保存：%v", err)
	}
	return "dp:" + base64.StdEncoding.EncodeToString(b), nil
}

func decrypt(s string) string {
	switch {
	case strings.HasPrefix(s, "dp:"):
		b, err := base64.StdEncoding.DecodeString(s[3:])
		if err != nil {
			return ""
		}
		p, err := winx.Unprotect(b)
		if err != nil {
			return ""
		}
		return string(p)
	case strings.HasPrefix(s, "raw:"): // 兼容旧版本配置
		b, _ := base64.StdEncoding.DecodeString(s[4:])
		return string(b)
	default:
		return s
	}
}

// List 只回主机的基本信息与「有没有保存过凭据」。密码/口令/私钥正文一律不出后端：
// 前端不需要它们（编辑时留空就沿用原值），连接时由 Resolve 在进程内解密使用。
func List() []HostView {
	raw := readRaw()
	out := make([]HostView, 0, len(raw))
	for _, h := range raw {
		out = append(out, HostView{
			ID: h.ID, Name: h.Name, Host: h.Host, Port: h.Port,
			Username: h.Username, AuthType: h.AuthType,
			KeyPath:    h.KeyPath,
			HasKeyText: h.KeyText != "", HasSecret: h.Password != "" || h.Passphrase != "",
		})
	}
	return out
}

// Save 新增或更新；密码/口令传空且原记录有值时保留原值（前端不必回传密文）
func Save(in HostView) ([]HostView, error) {
	fileMu.Lock()
	defer fileMu.Unlock()

	list, err := readRawStrict()
	if err != nil {
		return nil, err
	}
	in.Host = strings.TrimSpace(in.Host)
	if len(in.Host) >= 2 && strings.HasPrefix(in.Host, "[") && strings.HasSuffix(in.Host, "]") {
		in.Host = strings.TrimSuffix(strings.TrimPrefix(in.Host, "["), "]")
	}
	in.Username = strings.TrimSpace(in.Username)
	if in.Host == "" {
		return nil, fmt.Errorf("主机地址不能为空")
	}
	if in.Port == 0 {
		in.Port = 22
	}
	if in.Port < 1 || in.Port > 65535 {
		return nil, fmt.Errorf("端口必须在 1-65535 之间")
	}
	if in.Username == "" {
		return nil, fmt.Errorf("用户名不能为空")
	}
	if in.AuthType != "password" && in.AuthType != "key" {
		return nil, fmt.Errorf("认证方式无效")
	}

	var rec *Host
	for i := range list {
		if list[i].ID == in.ID {
			rec = &list[i]
			break
		}
	}
	if rec == nil {
		list = append(list, Host{ID: in.ID, Added: time.Now().UnixMilli()})
		rec = &list[len(list)-1]
		if rec.ID == "" {
			rec.ID = newID()
		}
	}
	password, err := encrypt(in.Password)
	if err != nil {
		return nil, err
	}
	passphrase, err := encrypt(in.Passphrase)
	if err != nil {
		return nil, err
	}
	rec.Name, rec.Host, rec.Port = in.Name, in.Host, in.Port
	rec.Username, rec.AuthType = in.Username, in.AuthType
	// 私钥：选了文件就把文件正文一起加密备份；只粘贴内容时就用粘贴的那份。
	// 两种情况都留在 KeyText（密文），原私钥文件丢失后仍能连上服务器。
	oldPath := rec.KeyPath
	rec.KeyPath = strings.TrimSpace(in.KeyPath)
	switch {
	case rec.KeyPath != "":
		raw, rerr := os.ReadFile(rec.KeyPath)
		switch {
		case rerr == nil && strings.TrimSpace(string(raw)) != "":
			if rec.KeyText, err = encrypt(string(raw)); err != nil {
				return nil, err
			}
		case rerr != nil && rec.KeyText != "" && rec.KeyPath == oldPath:
			// 文件后来被删/移走了，但这条记录早就有加密备份：沿用备份，
			// 不因为改个名字、换个端口就拦下来（连接时也会用备份）。
		case rerr != nil:
			return nil, fmt.Errorf("无法读取私钥文件，未保存（私钥需要备份后才能防止文件丢失）：%v", rerr)
		default:
			return nil, fmt.Errorf("私钥文件是空的：%s", rec.KeyPath)
		}
	case in.KeyText != "":
		if rec.KeyText, err = encrypt(in.KeyText); err != nil {
			return nil, err
		}
	}
	if in.Password != "" || rec.Password == "" {
		rec.Password = password
	}
	if in.Passphrase != "" || rec.Passphrase == "" {
		rec.Passphrase = passphrase
	}
	if rec.Name == "" {
		rec.Name = rec.Host
	}
	if err := writeRaw(list); err != nil {
		return nil, err
	}
	return List(), nil
}

func Delete(id string) ([]HostView, error) {
	fileMu.Lock()
	defer fileMu.Unlock()
	list, err := readRawStrict()
	if err != nil {
		return nil, err
	}
	out := list[:0]
	for _, h := range list {
		if h.ID != id {
			out = append(out, h)
		}
	}
	if err := writeRaw(out); err != nil {
		return nil, err
	}
	return List(), nil
}

// BackfillKeyBackup 给老配置补一份私钥加密备份：只在「填了文件路径、还没有备份、文件能读到」时补，
// 不改动其它字段；补不上就安安静静跳过，绝不影响连接本身。
func BackfillKeyBackup(id string) error {
	fileMu.Lock()
	defer fileMu.Unlock()
	list, err := readRawStrict()
	if err != nil {
		return err
	}
	for i := range list {
		h := &list[i]
		if h.ID != id || strings.TrimSpace(h.KeyPath) == "" || h.KeyText != "" {
			continue
		}
		raw, err := os.ReadFile(h.KeyPath)
		if err != nil {
			return nil
		}
		text := string(raw)
		if strings.TrimSpace(text) == "" {
			return nil
		}
		enc, err := encrypt(text)
		if err != nil {
			return err
		}
		h.KeyText = enc
		return writeRaw(list)
	}
	return nil
}

func Resolve(id string) (*Resolved, bool) {
	for _, h := range readRaw() {
		if h.ID == id {
			return &Resolved{Rec: h, Password: decrypt(h.Password)}, true
		}
	}
	return nil, false
}

func newID() string {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return "h_" + hex.EncodeToString(b)
}
