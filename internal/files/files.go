// Package files 用 SFTP 子系统给「文件管理」窗口提供远端目录读写。
//
// 之所以走 SFTP 而不是 `ls`/`cat` 拼命令：SFTP 复用同一根 SSH 连接、
// 传输是二进制安全的（上传下载不会被换行/编码破坏），而且一次连接可以
// 同时列出目录、上传、下载，互不影响。
package files

import (
	"fmt"
	"io"
	"os"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// Entry 是给前端用的目录项
type Entry struct {
	Name   string `json:"name"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Mode   string `json:"mode"` // drwxr-xr-x
	IsDir  bool   `json:"isDir"`
	IsLink bool   `json:"isLink"`
	Mtime  int64  `json:"mtime"`
	Owner  string `json:"owner"` // 有就填（sftp 拿不到时为空）
}

// Client 包一层 sftp.Client，顺带记住登录用户的家目录
type Client struct {
	sc   *sftp.Client
	mu   sync.Mutex
	home string
}

// New 在已有的 SSH 连接上开一个 SFTP 会话
func New(c *ssh.Client) (*Client, error) {
	if c == nil {
		return nil, fmt.Errorf("未连接")
	}
	sc, err := sftp.NewClient(c)
	if err != nil {
		return nil, fmt.Errorf("服务器没有开启 SFTP：%v", err)
	}
	cl := &Client{sc: sc}
	if wd, err := sc.Getwd(); err == nil && wd != "" {
		cl.home = wd
	} else {
		cl.home = "/"
	}
	return cl, nil
}

// Home 登录后的默认目录（一般是 /root 或 /home/xxx）
func (c *Client) Home() string { return c.home }

// Close 关掉 SFTP 子系统（SSH 连接本身不受影响）
func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sc == nil {
		return nil
	}
	err := c.sc.Close()
	c.sc = nil
	return err
}

func (c *Client) get() (*sftp.Client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sc == nil {
		return nil, fmt.Errorf("SFTP 会话已关闭")
	}
	return c.sc, nil
}

// Clean 把前端传来的路径规整成绝对路径（远端一律 POSIX 语义）
func Clean(p, home string) string {
	p = strings.TrimSpace(strings.ReplaceAll(p, "\\", "/"))
	if p == "" {
		p = home
	}
	if !strings.HasPrefix(p, "/") {
		p = path.Join(home, p)
	}
	return path.Clean(p)
}

// Parent 上一级目录
func Parent(p string) string {
	p = path.Clean(p)
	if p == "/" || p == "." {
		return "/"
	}
	return path.Dir(p)
}

// List 列目录：目录在前，再按名称排序
func (c *Client) List(dir string) ([]Entry, error) {
	sc, err := c.get()
	if err != nil {
		return nil, err
	}
	items, err := sc.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("读取目录失败：%v", err)
	}
	out := make([]Entry, 0, len(items))
	for _, it := range items {
		name := it.Name()
		mode := it.Mode()
		e := Entry{
			Name:   name,
			Path:   path.Join(dir, name),
			Size:   it.Size(),
			Mode:   mode.String(),
			IsDir:  it.IsDir(),
			IsLink: mode&os.ModeSymlink != 0,
			Mtime:  it.ModTime().Unix(),
		}
		// 符号链接：尽量跟进去看目标是不是目录，前端才好决定能不能双击进入
		if e.IsLink {
			if st, err := sc.Stat(e.Path); err == nil {
				e.IsDir = st.IsDir()
				if st.Size() > 0 {
					e.Size = st.Size()
				}
			}
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].IsDir != out[j].IsDir {
			return out[i].IsDir
		}
		return strings.ToLower(out[i].Name) < strings.ToLower(out[j].Name)
	})
	return out, nil
}

// Exists 判断远端路径是否存在
func (c *Client) Exists(p string) bool {
	sc, err := c.get()
	if err != nil {
		return false
	}
	_, err = sc.Stat(p)
	return err == nil
}

// Create 新建一个空文件（宝塔那种「新建文件」）
func (c *Client) Create(p string) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	f, err := sc.Create(p)
	if err != nil {
		return fmt.Errorf("新建文件失败：%v", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("新建文件失败：%v", err)
	}
	return nil
}

// Chmod 改权限（前端传 755 这样的八进制字符串，这里换成 os.FileMode）
func (c *Client) Chmod(p string, mode os.FileMode) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	if err := sc.Chmod(p, mode); err != nil {
		return fmt.Errorf("修改权限失败：%v", err)
	}
	return nil
}

// Copy 复制文件或目录（目录递归）。dst 必须是不存在的路径，
// 已存在的重名由调用方先算好新名字再进来。
func (c *Client) Copy(src, dst string) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	return copyRec(sc, src, dst, 0)
}

// copyRec 递归复制，depth 防呆（符号链接互指之类不要无限钻）
func copyRec(sc *sftp.Client, src, dst string, depth int) error {
	if depth > 32 {
		return fmt.Errorf("目录层级太深，已停止")
	}
	st, err := sc.Stat(src)
	if err != nil {
		return fmt.Errorf("读取 %s 失败：%v", path.Base(src), err)
	}
	if st.IsDir() {
		if err := sc.MkdirAll(dst); err != nil {
			return fmt.Errorf("创建目录 %s 失败：%v", path.Base(dst), err)
		}
		items, err := sc.ReadDir(src)
		if err != nil {
			return fmt.Errorf("读取目录 %s 失败：%v", path.Base(src), err)
		}
		for _, it := range items {
			if err := copyRec(sc, path.Join(src, it.Name()), path.Join(dst, it.Name()), depth+1); err != nil {
				return err
			}
		}
		_ = sc.Chmod(dst, st.Mode().Perm())
		return nil
	}
	rf, err := sc.Open(src)
	if err != nil {
		return fmt.Errorf("打开 %s 失败：%v", path.Base(src), err)
	}
	defer rf.Close()
	wf, err := sc.Create(dst)
	if err != nil {
		return fmt.Errorf("创建 %s 失败：%v", path.Base(dst), err)
	}
	if _, err := io.Copy(wf, rf); err != nil {
		wf.Close()
		return fmt.Errorf("复制 %s 中断：%v", path.Base(src), err)
	}
	if err := wf.Close(); err != nil {
		return fmt.Errorf("复制 %s 收尾失败：%v", path.Base(src), err)
	}
	_ = sc.Chmod(dst, st.Mode().Perm())
	return nil
}

// Mkdir 新建目录
// WriteChunk 写文件的一段：append=false 覆盖建新文件，true 追加。
// 拖拽上传是按块发过来的，这样单条消息不会大到把桥压垮。
func (c *Client) WriteChunk(p string, data []byte, appnd bool) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	var f *sftp.File
	if appnd {
		f, err = sc.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_APPEND)
	} else {
		f, err = sc.Create(p)
	}
	if err != nil {
		return err
	}
	n, err := f.Write(data)
	if err != nil {
		f.Close()
		return err
	}
	if n != len(data) {
		f.Close()
		return io.ErrShortWrite
	}
	return f.Close()
}

func (c *Client) Mkdir(p string) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	if err := sc.Mkdir(p); err != nil {
		return fmt.Errorf("新建目录失败：%v", err)
	}
	return nil
}

// Remove 删除文件或目录。以 Lstat 为准，目录符号链接只删除链接本身，不递归目标目录。
func (c *Client) Remove(p string, _ bool) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	st, err := sc.Lstat(p)
	if err != nil {
		return fmt.Errorf("读取待删除项目失败：%v", err)
	}
	if st.IsDir() && st.Mode()&os.ModeSymlink == 0 {
		if err := sc.RemoveAll(p); err != nil {
			return fmt.Errorf("删除目录失败：%v", err)
		}
		return nil
	}
	if err := sc.Remove(p); err != nil {
		return fmt.Errorf("删除文件失败：%v", err)
	}
	return nil
}

// Rename 改名 / 移动
func (c *Client) Rename(from, to string) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	if err := sc.Rename(from, to); err != nil {
		return fmt.Errorf("重命名失败：%v", err)
	}
	return nil
}

// Stat 取单个路径的信息（下载前判断是不是目录）
func (c *Client) Stat(p string) (Entry, error) {
	sc, err := c.get()
	if err != nil {
		return Entry{}, err
	}
	st, err := sc.Stat(p)
	if err != nil {
		return Entry{}, err
	}
	return Entry{
		Name:  path.Base(p),
		Path:  p,
		Size:  st.Size(),
		Mode:  st.Mode().String(),
		IsDir: st.IsDir(),
		Mtime: st.ModTime().Unix(),
	}, nil
}

// Download 把远端文件拉到本地路径
func (c *Client) Download(remote, local string) (int64, error) {
	sc, err := c.get()
	if err != nil {
		return 0, err
	}
	rf, err := sc.Open(remote)
	if err != nil {
		return 0, fmt.Errorf("打开远端文件失败：%v", err)
	}
	defer rf.Close()
	lf, err := os.Create(local)
	if err != nil {
		return 0, fmt.Errorf("创建本地文件失败：%v", err)
	}
	n, copyErr := io.Copy(lf, rf)
	closeErr := lf.Close()
	if copyErr != nil {
		return n, fmt.Errorf("下载中断：%v", copyErr)
	}
	if closeErr != nil {
		return n, fmt.Errorf("写入本地文件收尾失败：%v", closeErr)
	}
	return n, nil
}

// progressWriter 边写边把已传字节数报给上层（上传进度用）
type progressWriter struct {
	w  io.Writer
	n  int64
	cb func(int64)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.n += int64(n)
	if p.cb != nil {
		p.cb(p.n)
	}
	return n, err
}

// UploadProgress 同 Upload，但每写一块就回调一次已传字节数（cb 可为 nil）
func (c *Client) UploadProgress(local, remotePath string, cb func(int64)) (int64, error) {
	sc, err := c.get()
	if err != nil {
		return 0, err
	}
	lf, err := os.Open(local)
	if err != nil {
		return 0, fmt.Errorf("打开本地文件失败：%v", err)
	}
	defer lf.Close()
	rf, err := sc.Create(remotePath)
	if err != nil {
		return 0, fmt.Errorf("创建远端文件失败：%v", err)
	}
	pw := &progressWriter{w: rf, cb: cb}
	n, err := io.Copy(pw, lf)
	cerr := rf.Close()
	if err != nil {
		return n, fmt.Errorf("上传中断：%v", err)
	}
	if cerr != nil {
		return n, fmt.Errorf("上传收尾失败：%v", cerr)
	}
	return n, nil
}

// ReadAll 读一个小文件的全部内容（预览用，超过 limit 直接拒绝）
func (c *Client) ReadAll(p string, limit int) ([]byte, error) {
	sc, err := c.get()
	if err != nil {
		return nil, err
	}
	st, err := sc.Stat(p)
	if err != nil {
		return nil, err
	}
	if st.Size() > int64(limit) {
		return nil, fmt.Errorf("文件太大（%d 字节），不预览", st.Size())
	}
	f, err := sc.Open(p)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, int64(limit)))
}

// WriteAll 覆盖写一个小文件（保存预览里的编辑）
func (c *Client) WriteAll(p string, data []byte) error {
	sc, err := c.get()
	if err != nil {
		return err
	}
	f, err := sc.Create(p)
	if err != nil {
		return err
	}
	n, err := f.Write(data)
	if err != nil {
		f.Close()
		return err
	}
	if n != len(data) {
		f.Close()
		return io.ErrShortWrite
	}
	return f.Close()
}

// HumanSize 前端也会算，这里只给后端日志用
func HumanSize(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for x := n / unit; x >= unit; x /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
